# Fix: Eliminate MaskAtlas Overflow (300+ MB Memory & 8% CPU on Live Charts / Intel iGPU)

## Root Cause (Empirically Verified on Live PID 31368)

On live `FlowTrace.exe` (PID 31368, `1532×1003` window running on Intel UHD Graphics 770), Task Manager Private Working Set climbed to **301.8 MB** (Committed **397.3 MB**, Peak WS **564.5 MB**) with continuous **~8.3% CPU** on the UI thread (`TID 31588`, 115s CPU in 29 minutes).

Evidence captured directly from the live process and `%APPDATA%\FlowTrace\flowtrace.log`:
1. `flowtrace.log` repeatedly logged (both on RTX 3080 at `11:10:26` and Intel UHD 770 at `20:59:29`):
   ```
   mygo: drawing paths on the CPU: the mask atlas has no room for their masks, as for many large paths that change every frame; opaque StrokePolyline lines draw without masks on a GPU
   ```
2. Live process memory breakdown (`QueryWorkingSetEx` / `VirtualQueryEx`):
   - **Go heap**: contained a single **16.00 MB** allocation (`4096×4096` R8 `MaskAtlas.Pix`, grown to `scene.MaxAtlasSize`) plus CPU `pathSpill` RGBA layer buffers (~6 MB each).
   - **Intel UHD 770 D3D11 driver (`igd10um64xe.dll` / `igdgmm64.dll`)**: **~230–250 MB** across **10+ blocks of `15.5–16.12 MB`** and **2 blocks of `21–24.5 MB`** (`PAGE_WRITECOMBINE`), fluctuating ±35 MB every few seconds.
3. Exact mechanism in MyGo (`v0.11.1`):
   - Every `FillPath`, `StrokePath`, `FillPathGradient`, and `StrokePathGradient` hashes its flattened pixel coordinates and rasterizes a grayscale mask into `MaskAtlas` (`ui/path.go`).
   - Whenever FlowTrace draws large paths whose geometry changes every frame, `MaskAtlas` rapidly grows to `4096×4096` (16 MB), fills up, resets (`Generation()` increments), and forces `d3d11.syncAtlas()` (`internal/gpu/d3d11/d3d11.go:903-913`) to destroy and re-create a **16 MB D3D11 texture** via `CreateTexture2D`.
   - Once a single frame overflows the maxed-out atlas, MyGo falls back to **CPU path spilling** (`ui/path_spill.go`), rasterizing full-window RGBA bitmaps on the CPU and uploading them every frame via `UpdateSubresource` (explaining the continuous 8.3% CPU).
   - On dedicated GPUs (RTX 3080), the churned 16 MB D3D11 textures live in VRAM (hiding the memory bloat from Task Manager, though CPU spill still happens). On integrated GPUs (Intel UHD 770) with shared system RAM, every deferred/pooled 16 MB D3D11 texture shows up directly in `FlowTrace.exe`'s Private Working Set (**300–564 MB**).

## MyGo GPU Fast Paths (Zero `MaskAtlas` Usage)

Confirmed in `mygo@v0.11.1/ui/paint.go` and `mygo@v0.11.1/ui/polyline.go`:
- `p.Fill(r, c, radius)` and `p.FillGradient(r, g, radius)` (including under `p.Transform(...)`): always emit `scene.OpFill` drawn directly by the GPU instanced SDF shader — **0 bytes in `MaskAtlas`**.
  - A circle of radius `r` at `(cx, cy)` is simply `p.Fill(ui.Rect{X: cx - r, Y: cy - r, W: 2*r, H: 2*r}, c, r)`.
- `p.StrokePolyline(points, width, c)`:
  - When **opaque** (`c.A == 255 && p.opacity == 1`) on GPU: emits rotated rounded-rect `scene.OpFill` segments — **0 bytes in `MaskAtlas`**.
  - When **2 points only** (`len(points) == 2`) even if translucent (`c.A < 255`): ALSO emits a single rotated rounded-rect `scene.OpFill` — **0 bytes in `MaskAtlas`**.
  - Note: in headless/software `ui.NewTester` (`onGPU == false`), `StrokePolyline` cleanly falls back to `drawPath` so visual tests continue to work identically.

---

## Fix Plan

### 1. `live.go`: Eliminate Per-Frame `MaskAtlas` Churn in Live Flow (30 FPS)

1. **Flowing lights (`liveBand`, lines 815–866)** — *Primary 30 FPS culprit*:
   - Currently calls `p.StrokePathGradient(path.Trim(shown0, shown1), width, ...)` for every active band × 1–4 lights on every 30 FPS paint (hundreds of unique large masks per second).
   - **Fix**: Remove `path.Trim` and `p.StrokePathGradient` completely. Evaluate points along the cubic Bezier centerline `(x0, y0) -> (mid, y0) -> (mid, y1) -> (x1, y1)` over `[shown0, shown1]` (using `curve` / cubic evaluation in ~8–12 short segments):
     - Draw each short sub-segment as a **rotated `OpFill` quad with `p.Transform(ui.Rotation(angle), ax, ay, ...)` + `p.FillGradient(ui.Rect{X: 0, Y: -width/2, W: segLen, H: width}, ...)`** interpolating alpha smoothly from `liveGlowAt` along `liveTrail` (avoiding overlap darkening at joints!).
     - Optionally cap the glowing leading head with a tiny GPU SDF circle `p.Fill(ui.Rect{...}, hi.Alpha(...), width/2)`.
     - **Result**: Visually indistinguishable smooth glowing comet along every Bezier band, **0 bytes** added to `MaskAtlas`, **zero** `ui.Path` allocations per frame!

2. **Ribbon bands (`liveBand`, line 811)** — *Secondary churn during rate jitter & card gliding*:
   - Currently calls `p.FillPathGradient(band(x0, x1, shape), ...)` whenever `k.h`, `k.y0`, or `k.y1` changes (every 0.5s on rate fluctuations and at 30 FPS during card glides).
   - **Fix**: Evaluate whether bands themselves can also be rendered without `MaskAtlas` (or with negligible mask count):
     - **Preferred (100% zero-mask)**: Render the Bezier ribbon directly with GPU `OpFill` primitives — e.g., horizontal strip of contiguous vertical `p.FillGradient` slices (or solid vertical columns with horizontal color interpolation from `from.Alpha(alpha)` to `to.Alpha(alpha)` using Oklab/RGB mix; note `band(x0, x1, shape)` has constant vertical height `H = k.h` at every `x`! Check `charts.go` `band()`: top curve is `y(t)`, bottom curve is `y(t) + H`! Because the vertical thickness is literally constant `k.h` at every `x`, drawing `N` contiguous 2–3 DIP wide vertical `p.Fill` rects `[x_i, x_{i+1}]` of height `k.h` centered on `y(x_mid)` has **ZERO seams, ZERO overlap darkening, 100% exact constant-height geometry, smooth left-to-right color gradient, and 0 bytes in `MaskAtlas`**!!).
     - Wait: verify `charts.go`'s `band()` definition and compare visual quality (especially anti-aliasing on steep edges) in headless render test! If `2px` columns look slightly stepped on steep diagonal ribbons on 1x DPI, either use rotated quad strips or use **1px–1.5px** device-pixel steps / anti-aliased edge, OR quantize `liveBand` geometry cleanly — **test and inspect rendered PNG output** to ensure visual polish stays high while `MaskAtlas` stays completely bounded and NEVER overflows even over 600 animated frames!

### 2. `overview.go` & `charts.go`: Eliminate 1-Second `MaskAtlas` Churn in Live 5-Minute Chart

In `overview.go` (`liveChart`, lines 198–225), which redraws every 1 second while Overview is open:
1. **Download & Upload lines (`glowStroke` / `StrokePath`)**:
   - Sample the clamped Catmull-Rom spline (`dp`, `upPts`) into `[][2]float32` points (reusable slice, trimmed to `t` during entrance animation).
   - Draw the download & upload lines using **opaque GPU-native `p.StrokePolyline(pts, width, color)`** (for the subtle halo behind the download line, mix `l.live` into `l.surface` at `l.halo` alpha so it is opaque `A == 255` and ALSO hits the zero-mask `StrokePolyline` GPU fast path!).
2. **Under-curve gradient area (`traceArea` in `liveChart`)**:
   - Instead of `FillPathGradient(&path, g)` (which rasterizes two full-width `~700×120` masks into `MaskAtlas` every second), fill the area under the sampled spline using contiguous vertical `p.FillGradient` slices from `mid` to `y_i` (zero `MaskAtlas` usage, smooth vertical fade).
   - Note: `todayCard`, `monthCard`, and `rankSummary` only change once per hour or on user navigation (not every second), so they don't churn `MaskAtlas` — keep them clean or also swap their small circle dots to `p.Fill(..., r)`.
3. **Circle markers (`FillPath(Circle)`)**:
   - Replace moving circle dots (`liveChart` end dot & hover dots, `todayCard` / `monthCard` end dots, `trend.go` hover dots) with `fillCircle(p, cx, cy, r, color)` using `p.Fill(ui.Rect{X: cx - r, Y: cy - r, W: 2*r, H: 2*r}, color, r)` — exact GPU SDF circle with **0 bytes** in `MaskAtlas`!

### 3. Audit Remaining Dynamic `FillPath` / `StrokePath` Call Sites

Check all remaining call sites (`overview.go`, `flow.go`, `rank.go`, `trend.go`, `treemap_expand.go`):
- In `treemap_expand.go:822`: the glass shimmer sweep runs only during short ~300ms spring transitions (not continuously), so confirm it doesn't accumulate or leave any spill.
- Verify no other continuously animating (`AnimationFrameRate` / 1s tick) draw callback creates unbounded unique path masks.

---

## Verification Plan

1. **Automated Regression Tests** (new test in `live_test.go` / `forms_test.go` or `mask_atlas_test.go`):
   - Drive **300+ animated frames** of `live.go` (active multi-band flowing lights + fluctuating rates + card glides) in `ui.NewTester` and assert:
     - **Zero** `"drawing paths on the CPU"` / mask-atlas spill warnings;
     - `MaskAtlas` stays compact (well below `4096×4096`, ideally never growing past `512×512`–`1024×1024` during animation!).
   - Drive **120+ 1-second ticks** of `overview.go` (`liveChart` with changing live traffic) and assert:
     - **Zero** mask-atlas spill warnings;
     - `MaskAtlas` does not grow across ticks.
   - Visually inspect rendered snapshots of both `live.go` and `overview.go` (`liveChart`) in Light and Dark mode to confirm visual fidelity (smooth ribbons, glowing comets, crisp curves and gradient fills, no stair-stepping or seam darkening).
2. **Full Repository Verification**:
   - `go tool mygo vet .`
   - `CGO_ENABLED=0 go test -count=1 ./...`
   - `CGO_ENABLED=0 go build ./...`
   - Confirm `go.mod` / `go.sum` untouched.
3. **Do NOT commit and do NOT kill/restart the user's running `FlowTrace.exe`** (parent will review, commit, and rebuild/relaunch after confirming).
