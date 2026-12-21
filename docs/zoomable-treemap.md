# Zoomable Treemap Transition Spec

> Author: Neon 4 (Design & Architecture)  
> Target Executor: Opus 5.5 Extra High (`effort: xhigh`)  
> Branch: `feat/zoomable-treemap` (stacked on `feat/perf-optimize`)

---

## 1. Problem & Goal

In the ranking treemap ([treemap_expand.go](file:///H:/Claude%20Code/FlowTally/treemap_expand.go)), clicking a top-level tile smoothly expands it in place via a damped fluid spring while dimming siblings. However, clicking a nested sub-tile inside the expanded container (or clicking `"明细 >"`) abruptly cuts to the drilled-down page with zero spatial transition — breaking the visual continuity between the first click (fluid spring) and the second click (hard page jump), and likewise when stepping back via breadcrumbs.

**Goal**: Evolve the ranking treemap into a seamless **Zoomable Treemap**:
1. **Zoom-In Transition**: Clicking a nested sub-tile (e.g. `anthropic.com` inside `AI 服务`) or `"明细 >"` captures that tile's exact normalized rectangle in the treemap canvas and smoothly unfolds the next treemap level **out of that exact rectangle to fill 100% of the canvas** using the same fluid-spring motion language (`ClipInset` + `Translate`/`Scale` + subtle optical de-blur + node-tinted glass specular sweep), while the top breadcrumbs, dimension bar, and summary card update cleanly in sync.
2. **Zoom-Out Transition**: Returning upward via breadcrumbs (`<` back button, clicking a parent crumb, or pressing `Esc` when drilled down with no tile expanded in place) smoothly **zooms back out** into the parent treemap centered on the tile we zoomed into!
3. **Zero regressions**: Preserve every existing interaction (elastic in-place expand, `←`/`→` stepping, sibling switch, `Esc` collapse, right-click collapse, `"恢复全部比例"`, `"其他 N 个"` -> List view, `a.still(c)` / ReduceMotion instant mode, and `forget()` cleanup on window close).

---

## 2. Detailed Design

### 2.1 State on `app` (`app.go`, `treemap_expand.go`)
Add `mapZoom mapZoomState` on `app` (and clear it in `a.forget()` in `main.go` and whenever leaving `rankMap` / changing range/source/search!).

```go
// zoomOrigin remembers where a drilled-down treemap level came from so that
// navigating back via breadcrumbs can zoom out toward the same tile.
type zoomOrigin struct {
    steps   int      // len(a.steps) BEFORE drilling down
    norm    ui.Rect  // normalized 0..1 rect of the clicked tile in the treemap area
    color   ui.Color // node accent color of the clicked tile
}

// mapZoomState drives fluid zoom-in / zoom-out transitions across treemap
// drill-down levels.
type mapZoomState struct {
    // pending is armed when a treemap click / breadcrumb back triggers a
    // level change, and starts animating once the new level's fresh data lands.
    pending     bool
    active      bool
    zoomIn      bool
    targetSteps int      // len(a.steps) we are transitioning into
    targetKey   string   // a.question() we are transitioning into
    origin      ui.Rect  // normalized 0..1 rect in treemap area
    color       ui.Color // accent color for sweep/rim
    startedAt   time.Time

    // stack stores zoom origins for each drill-down hop so back/breadcrumb
    // can zoom out toward the matching tile.
    stack []zoomOrigin
}
```

### 2.2 Capturing Exact Source Geometry (`treemap_expand.go`)
In `rankTreemap` / `expandedTile` / `treemapInner`:
- Extend `rankMapResult` with:
  - `subRect ui.Rect` (the clicked sub-tile's **normalized `0..1` rectangle relative to the outer treemap `area`**!)
  - `subColor ui.Color` (the clicked sub-tile's node color)
  - `focusRect ui.Rect` (the expanded parent container's normalized `0..1` rect in `area`)
  - `focusColor ui.Color` (the expanded parent's node color)
- How to compute `subRect` accurately:
  - Inside `expandedTile`, the body area inside `target` (in `area` coordinates) starts at:
    - `bodyX = target.X + mapGap/2 + innerPad`
    - `bodyY = target.Y + mapGap/2 + accentH + headerH + 1 + innerPad`
  - Inside `treemapInner`, each sub-tile has local rect `sr := rects[k][i]` inside `subArea`.
  - Therefore, the clicked sub-tile's rect in outer `area` coordinates is:
    - `gx = clampRange(bodyX + sr.X, 0, w)`
    - `gy = clampRange(bodyY + sr.Y, 0, h)`
    - `gw = clampRange(sr.W, 1, w-gx)`
    - `gh = clampRange(sr.H, 1, h-gy)`
  - Normalized `0..1`: `{X: gx / w, Y: gy / h, W: gw / w, H: gh / h}`!
  - And for `openFull` (`"明细 >"`): `focusRect` is `{X: target.X / w, Y: target.Y / h, W: target.W / w, H: target.H / h}`!

### 2.3 Arming Zoom-In & Zoom-Out (`rank.go`, `app.go`)
1. **Zoom-In** (in `rank.go` lines 609–625):
   - When `res.openFull && a.mapExp.active`:
     - Call `a.mapZoom.armIn(len(a.steps), res.focusRect, res.focusColor)` before `a.open(a.mapExp.key)`, then bind `a.mapZoom.setTarget(len(a.steps), a.question())`.
   - When `res.subClick != nil && a.mapExp.active`:
     - If `res.subClick.Rest > 0` (switching to `rankList`): call `a.mapZoom.clear()`.
     - Else (`a.openSub(...)` or `a.open(parent)`):
       - Arm zoom-in with `res.subRect` and `res.subColor`, run `a.openSub(...)` / `a.open(...)`, then bind `a.mapZoom.setTarget(len(a.steps), a.question())`!
2. **Zoom-Out** (in `rank.go` `crumbs()` / `a.back(n)` and `Esc` shortcut):
   - When `a.form.Rank == rankMap` and `a.back(n)` steps back from `len(a.steps)` to `n < len(a.steps)`:
     - Pop matching `zoomOrigin` from `a.mapZoom.stack` (the entry whose `steps == n`, or the top entry with `steps >= n`), arm zoom-out (`armOut(origin.norm, origin.color)`), run `a.back(n)`, and bind `a.mapZoom.setTarget(len(a.steps), a.question())`!
     - If no saved origin exists (e.g. user drilled down from List view and later switched to Treemap), fallback cleanly to a subtle centered zoom-out (`{0.2, 0.2, 0.6, 0.6}`).
   - **`Esc` key hierarchy** in `rankMap`:
     - If `a.mapExp.active`: `Esc` collapses the expanded tile (unchanged!).
     - Else if `len(a.steps) > 0 && !a.search.Focused(c)`: `Esc` zooms out one level (`a.zoomBack(len(a.steps) - 1)`)!
3. **Reset / Cancellation Guardrails**:
   - Switching away from `rankMap` (`a.form.Rank != rankMap`), switching away from `pageRank`, changing date range / source / search query, or `a.forget()` clears `a.mapZoom` cleanly!
   - If `a.still(c)` (ReduceMotion / `a.calm`), `mapZoom` completes immediately on arrival (`pending = false, active = false`) with zero animation frames.

### 2.4 Rendering the Fluid Zoom Transition (`treemap_expand.go`)
Inside `rankTreemap(c, area, m, lines, w, h)` (or wrapping `area` cleanly):
- **Activation**:
  - When `a.mapZoom.pending && a.data.key == a.mapZoom.targetKey && len(a.steps) == a.mapZoom.targetSteps`:
    - If `still`: immediately clear `pending` and `active` (instant cut for calm/reduced-motion).
    - Else: transition `pending -> active`, `startedAt = c.Now()`, `area.Jump("zoom", 0)`, `area.Jump("zoom-sweep", 0)`.
- **Spring & Settle**:
  - Use dedicated crisp zoom springs:
    - Zoom-In: `zoomInSpring = ui.SpringOptions{Stiffness: 270, Damping: 26}` (lively, tight ~1.5% settle, ~380ms)
    - Zoom-Out: `zoomOutSpring = ui.SpringOptions{Stiffness: 320, Damping: 32}` (critically damped crisp return, ~300ms)
  - Drive `zp := area.Spring("zoom", 1, opts)` and `clampedZ := clamp01(zp)`.
  - Mark `active = false` once settled (`c.Now().Sub(startedAt) >= settle && math.Abs(float64(zp-1)) < 0.002`).
- **GPU Transform on the Treemap Content Container** (`zoomLayer := ui.Box(c.Key("zoom-layer")).Fill()`):
  - **When `zoomIn == true`**:
    - Source rect in current canvas pixels: `ox, oy, ow, oh := origin.X*w, origin.Y*h, origin.W*w, origin.H*h`.
    - Clip insets interpolated smoothly from `(oy, w-(ox+ow), h-(oy+oh), ox)` → `(0, 0, 0, 0)` by `1 - clampedZ`, with corner radius `innerRadius * (1 - clampedZ)`.
    - Center ride: `dx = (ox + ow/2 - w/2) * (1 - clampedZ) * 0.25`, `dy = (oy + oh/2 - h/2) * (1 - clampedZ) * 0.25`.
    - Scale: `scale = 0.88 + 0.12*zp` (clamped safely to `[0.86, 1.015]`).
    - Subtle optical de-blur: when `clampedZ < 0.94`, `sigma = (1 - clampedZ) * 2.5` (if `> 0.15`).
    - Diagonal glass specular sweep (same clean `Draw` overlay as `expandedTile`) over `zoom-sweep` tinted in `a.mapZoom.color`!
    - Also suppress the normal per-tile `a.drawn` stagger fade during an active zoom (use `t = 1` when `a.mapZoom.active`) so tiles don't double-animate!
  - **When `zoomOut == true`**:
    - Starts slightly zoomed-in toward the origin tile's center and settles back out to `1.0`:
    - `dx = (w/2 - (ox + ow/2)) * (1 - clampedZ) * 0.18`, `dy = (h/2 - (oy + oh/2)) * (1 - clampedZ) * 0.18`.
    - `scale = 1.0 + 0.10*(1-clampedZ)` (gently pulls back from `1.10x` → `1.0x`), subtle `Opacity(0.55 + 0.45*clampedZ)`.
    - No harsh clip inset on zoom-out so the surrounding parent context gracefully reveals itself around the returning tile!

### 2.5 Tests (`treemap_expand_test.go`)
Add thorough headless `ui.NewTester` tests covering:
1. **Zoom-In on sub-tile click** (with `a.calm = false`): verifies `a.mapZoom` captures valid non-zero normalized `origin` inside `(0..1)`, arms & runs the zoom-in spring once the new level loads, pushes onto `a.mapZoom.stack`, settles cleanly to `active == false`, and reaches `[group, domain]`!
2. **Zoom-In on `"明细 >"` click**: captures parent `focusRect`, zooms into `[group]` cleanly.
3. **Zoom-Out via Breadcrumb & `Esc`**:
   - Pressing `Esc` when drilled down (and `!a.mapExp.active`) steps back one level and triggers zoom-out animation, settling cleanly.
   - Clicking a breadcrumb parent crumb steps back and triggers zoom-out animation.
4. **Reduced-Motion (`a.calm = true`)**: zoom transitions complete immediately with `active == false` and zero extra frames.
5. **Cleanup**: switching to `rankList` or calling `a.forget()` clears `a.mapZoom`.

---

## 3. Verification Checklist
1. `go tool mygo vet .`
2. `CGO_ENABLED=0 go test -v -count=1 -run "TestMapFitFocus|TestTreemap" .`
3. `CGO_ENABLED=0 go test -count=1 ./...`
4. `CGO_ENABLED=0 go build ./...`
5. `git diff go.mod go.sum` is empty.
