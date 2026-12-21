# Minimal Depth Chrome & Smart Duplicate-Host Auto-Skip Spec

> Author: Neon 4 (Design & Architecture)  
> Target Executor: Opus 5.5 Extra High (`effort: xhigh`)  
> Branch: `feat/zoomable-treemap`

---

## 1. Goal

Refine the in-place nested elastic treemap (`treemap_expand.go`, `rank.go`, `app.go`) based on user approval of **Variant B (轻景深无分割)** and user feedback on duplicate domain/host nesting:

1. **Zero-Button Minimal Header Chrome (Variant B)**:
   - Remove `<` / `>` stepper buttons, `明细 >` buttons, and permanent `×` close buttons from both outer and inner expanded containers.
   - Keep keyboard `←` / `→` stepping, `Esc` layered collapse, right-click collapse, header-click collapse, and the top-right `"恢复全部比例"` pill in the legend bar.
   - Shrink and left-align the slim headers (`24px` outer, `22px` inner), remove the top luminous accent beam and the horizontal 1px divider line, and show a whisper-light hover-only `"收起"` cue on the right when hovering a header bar.
   - **Depth recession**: when Depth ≥ 2 (an inner container is expanded), the **outer container automatically recedes** into a calm fog surface with a quiet 1px neutral border and muted header text, while the **inner container** takes focus with a bright elevated surface (`l.surface` in light mode), refined 1px node-tinted rim, and soft elevation shadow.
2. **Smart Trivial-Level Auto-Skip (智能跳过同名单一主机名)**:
   - When expanding a `DimDomain` tile whose `DimHost` query returns **exactly 1 row whose `Name == lvl.key`** (a 100% self-duplicate such as `daily-cloudcode-pa.googleapis.com` → `daily-cloudcode-pa.googleapis.com`), automatically skip `DimHost` inside the background loader and load the next informative dimension instead (preferring `DimProcess` if named processes exist, else `DimRule` / `DimNode` / `DimGroup`).
   - Show a subtle dimension indicator (`· 按进程` / `· 按主机名` / `· 按规则` / `· 按节点`) in the slim header so the user always knows what the tiles inside represent.

---

## 2. Detailed Specification

### 2.1 Chrome & Visual Hierarchy (`treemap_expand.go`)

1. **Updated `expandChrome`**:
   - Remove `accentH` (no top luminous gradient beam).
   - Remove the `1px` horizontal rule between `bar` and `body`.
   - `outerChrome`:
     - `headerH: 24`, `innerPad: 5`, `frameBorder: 1`, `frameRad: innerRadius + 2`, `barL: 8`, `barR: 6`, `barGap: 5`, `minW: 120`, `minH: 80`.
     - Body padding: `Padding(2, 5, 5, 5)` (tight 2px top gap under the slim bar, 5px sides & bottom).
   - `innerChrome`:
     - `headerH: 22`, `innerPad: 4`, `frameBorder: 1`, `frameRad: innerRadius`, `barL: 7`, `barR: 5`, `barGap: 4`, `minW: 60`, `minH: 40`.
     - Body padding: `Padding(2, 4, 4, 4)`.
   - Update `ch.body(r ui.Rect)` accurately to match the exact new geometry (no `accentH`, no `1px` divider, top padding `2` instead of `innerPad`)!

2. **Outer vs Inner Depth Recession (`expandedSpec.receded bool`)**:
   - Add `receded bool` to `expandedSpec`:
     - At Depth 1 (`outerContainer`, `depth == 1`): `receded = false`.
     - At Depth ≥ 2 (`outerContainer`, `depth >= 2`): `receded = true`!
     - At Depth ≥ 2 (`innerContainer`): `receded = false` (always the active elevated focus!).
   - Surface & rim styling in `expandedTile`:
     - **When `s.receded == true`** (quiet fog outer container behind active inner focus):
       - Light mode: `bg = l.bg.Mix(l.surface, 0.55)`, `rim = l.line`, quiet shadow `Shadow(0, 2, 10, -2, ui.RGBA(20, 22, 28, 0.06))`. No colored halo!
       - Dark mode: `bg = l.surface.Mix(l.bg, 0.35)`, `rim = l.line`, quiet shadow `Shadow(0, 2, 10, -2, ui.RGBA(0, 0, 0, 0.25))`.
     - **When `s.receded == false` (active focus — Depth 1 outer or Depth ≥ 2 inner)**:
       - Light mode:
         - Inner (`s.elevated` / bright focus): `bg = l.surface` (crisp white!), `rim = color.Alpha(0.48)`, `Shadow(0, 8, 20, -4, color.Alpha(0.18))` + `Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.05))`.
         - Outer Depth 1: `bg = l.surface.Mix(color, 0.035)`, `rim = color.Alpha(0.38)`, `Shadow(0, 8, 22, -6, color.Alpha(0.15))` + `Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.04))`.
       - Dark mode:
         - Inner: `bg = l.surface.Mix(color, 0.14)`, `rim = color.Mix(white, 0.18).Alpha(0.52)`, `Shadow(0, 8, 20, -4, color.Alpha(0.34))`.
         - Outer Depth 1: `bg = l.surface.Mix(color, 0.10)`, `rim = color.Mix(white, 0.14).Alpha(0.42)`, `Shadow(0, 8, 22, -6, color.Alpha(0.28))`.
     - Remove the `bar` linear gradient wash (`LinearGradient(...)`) so the slim header blends seamlessly into the frame surface with zero toolbar feel!

3. **Left-Aligned Slim Header Bars (Zero Permanent Buttons, Hover-Only Cue)**:
   - IMPORTANT: Explicitly align header button contents to the **left** (`JustifyContent(ui.Start)` on the `Row` inside `head`, or `ui.ButtonBase(...).Row().JustifyContent(ui.Start)` — verify in MyGo that `ButtonBase` does NOT center the row content!).
   - **Outer Header (`depth == 1` or `depth == 2`)**:
     - Full-width clickable `head` (`Grow(1).Basis(0).MinWidth(0).Height(ch.headerH - 2).Radius(5).Padding(0, 4).Row().JustifyContent(ui.Start).Gap(5).AlignItems(ui.Center)`).
     - Content (left-to-right):
       - 5px dot (in `color` when `depth == 1`, muted `l.mute.Alpha(0.7)` when `receded` at `depth == 2`) or 12px icon.
       - Name (`FontSize(11.5)`, `FontWeight(600)`, `l.ink` when active, `l.mute` when receded, `SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)`).
       - Share (`FontSize(10.5)`, `NoWrap()`: `expandInk` when active, `l.mute` when receded — plain clean tabular text like `15%`, no heavy background pill!).
       - `· <bytes>` (`FontSize(10.5)`, `l.mute`, `NoWrap()`).
       - Optional dimension tag when `tw >= 320 && par.sub != nil && par.subCount > 0`: `· 按<dimNames[par.subDim]>` (`FontSize(10.5)`, `l.mute`, `NoWrap()`).
       - `ui.Spacer(c).MinWidth(0)`
       - **Hover-only cue**: if `head.Hovered()`: `note(c, "收起").FontSize(10.5).NoWrap()` (at Depth 2, `"收起内层"`).
     - Click behavior:
       - `depth == 1`: clicking `head` collapses all (`res.collapsed = true`).
       - `depth == 2`: clicking `head` pops back to Depth 1 (`res.popTo = 1`).
       - Right-clicking `head` calls `back()`.
   - **Outer Header (`depth >= 3`, ancestor trail)**:
     - Clean left-aligned clickable trail (`AI 服务 › anthropic.com`) with no extra buttons!
     - Each ancestor `i` in `0..parIdx` is a slim button (`Height(ch.headerH-2)`, `Radius(5)`, `Padding(0, 5)`), clicking calls `res.popTo = i + 1` (and clicking the last crumb `parIdx`, which is already the outer body's level, also cleanly pops the deepest inner level to show `parIdx` alone!).
     - Muted `· 按<dimNames[par.subDim]>` on the right when room permits (`tw >= 380`).
   - **Inner Header (`innerContainer`)**:
     - Full-width clickable `head` (`Grow(1).Basis(0).MinWidth(0).Height(ch.headerH - 2).Radius(5).Padding(0, 4).Row().JustifyContent(ui.Start).Gap(5).AlignItems(ui.Center)`).
     - Content (left-to-right):
       - 5px node dot (or 12px icon in `ink`).
       - Name (`FontSize(11)`, `FontWeight(600)`, `l.ink`, `SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)`).
       - Honest local share (`FontSize(10.5)`, `FontWeight(600)`, `ink`, `NoWrap()` — e.g. `63%`, no heavy pill).
       - When `tw >= 210`: `· <bytes>` (`FontSize(10.5)`, `l.mute`, `NoWrap()`).
       - When `tw >= 290 && lvl.sub != nil && lvl.subCount > 0`: `· 按<dimNames[lvl.subDim]>` (`FontSize(10.5)`, `l.mute`, `NoWrap()`).
       - `ui.Spacer(c).MinWidth(0)`
       - **Hover-only cue**: if `head.Hovered()`: `note(c, "收起").FontSize(10.5).NoWrap()`.
     - Click or right-click on `head`: `res.popped = true`.
   - **Remove unused helpers & fields**:
     - Remove `detailButton`, `roundButton` (unless still needed), `openFull`, `innerOpenFull`, `stepDelta`, `innerStep`, `focusRect`, `focusColor`, `innerFocusRect`, `innerFocusColor` from `rankMapResult` if no longer triggered in `rankMap`.
     - Keep `mapZoom` and `a.zoomBack` working seamlessly for breadcrumbs / `Esc` when the user is on a drilled-down standalone page (entered from List view or Overview chart)!

### 2.2 Smart Duplicate-Host Auto-Skip (`treemap_expand.go`, `app.go`)

1. Add `skippedHost bool` to `expandLevel` (true when this `DimDomain` level auto-skipped a trivial 1-to-1 `DimHost` whose sole row equaled `key`).
2. Update `a.nextExpandDim(frames []expandLevel)` in `app.go`:
   - In addition to marking `f.dim` and `f.subDim` as taken, if `f.skippedHost` is true, also mark `store.DimHost` as taken so deeper expansions never circle back to the skipped identical `DimHost`!
3. Add a pure helper `skipHostFallbacks(taken func(store.Dim) bool) []store.Dim` (or compute candidate slice directly before launching the goroutine in `loadMapLevel`):
   - Priority order for skipping a redundant identical `DimHost`:
     `[]store.Dim{store.DimProcess, store.DimRule, store.DimNode, store.DimGroup}`
   - Filter to dims NOT already taken by `a.steps`, `a.by()`, `frames[:idx+1]` (their `dim`, `subDim`, `skippedHost`), or `store.DimHost`.
4. Inside `loadMapLevel(idx int, want string)`:
   - Pass `dim := frames[idx].dim`, `key := frames[idx].key`, and `fallbacks` (non-empty only when `dim == store.DimDomain && subDim == store.DimHost`) into the `answer` closure.
   - After `rows, err := st.Top(f, subDim, rankLimit+1)`:
     - Check `if err == nil && dim == store.DimDomain && subDim == store.DimHost && len(rows) == 1 && rows[0].Name == key`:
       - Loop `for _, cand := range fallbacks`:
         - `altRows, altErr := st.Top(f, cand, rankLimit+1)`
         - If `altErr != nil || len(altRows) == 0`: continue.
         - If `cand == store.DimProcess && len(altRows) == 1 && altRows[0].Name == ""`: continue (skip empty/unrecorded-only process list so we show real Rules or Nodes instead!).
         - Found a real informative dimension! Set `rows = altRows`, `resolvedDim = cand`, `skippedHost = true`, and break!
   - Inside `a.update(func() { ... })`:
     - Verify `idx < len(now.frames) && now.wantKey(idx) == want` BEFORE mutating.
     - If `skippedHost`: set `got.subDim = resolvedDim`, `got.skippedHost = true`.
     - **CRITICAL**: Set `got.loadedKey = now.wantKey(idx)` (computed AFTER updating `got.subDim`, so `wantKey(idx)` matches `loadedKey` on subsequent frames and never triggers a reload loop!).
     - Populate `got.loading = false`, `got.subAt = dataAt`, `got.sub = sub`, `got.subCount = count`.

### 2.3 Tests (`treemap_expand_test.go`)
Update existing tests that previously clicked removed header buttons (`"查看 ... 的明细"`, `"上一个"`, `"下一个"`, `"收起内层"`, `"收起"`) to reflect the new zero-button interaction:
- Use header clicks (`"收起 <name>"` / `"回到 <name>"`), keyboard `←` / `→`, `Esc`, right-click, and `"恢复全部比例"`.
- Keep Zoom-Out tests active by entering a drilled-down standalone page via List view (`a.open` / `a.openPath`) and switching to Treemap, then testing breadcrumb / `Esc` zoom-out!
- Add dedicated tests for the new behavior:
  1. **`TestTreemapZeroChromeButtons`**: expand to Depth 1 and Depth 2, assert NO `"明细"`, NO `"上一个"`, NO `"下一个"`, NO separate close button inside frames; assert header click collapses Depth 2 → Depth 1 → Depth 0, `"恢复全部比例"` collapses all, and `←` / `→` keyboard stepping still works!
  2. **`TestTreemapAutoSkipIdenticalHost`**:
     - Seed store with:
       - `daily-cloudcode-pa.googleapis.com` (domain = host = `daily-cloudcode-pa.googleapis.com`) with processes `Antigravity.exe` and `Code.exe` → expanding it auto-skips `DimHost`, sets `subDim == DimProcess`, `skippedHost == true`, displays `Antigravity.exe` and `Code.exe` (and `"按进程"`), NEVER shows a duplicate `daily-cloudcode-pa.googleapis.com` tile inside!
       - `no-proc.example.com` (domain = host = `no-proc.example.com`, empty `Process == ""`, rule `DOMAIN-SUFFIX,example.com`) → skips `DimHost` AND empty-only `DimProcess`, falls through to `DimRule`, displays `DOMAIN-SUFFIX,example.com`!
       - `anthropic.com` (domain `anthropic.com`, single distinct host `api.anthropic.com`) → does NOT skip `DimHost`, shows `api.anthropic.com` normally!
       - Verify `nextExpandDim` after an auto-skipped frame never returns `DimHost`!
       - Verify zero reload loops (`loadedKey == wantKey(idx)` after load, `tt.FramePending() == false` at rest)!

---

## 3. Verification Checklist
1. `go tool mygo vet .`
2. `CGO_ENABLED=0 go test -v -count=1 -run "TestMapFitFocus|TestTreemap" .`
3. `CGO_ENABLED=0 go test -count=1 ./...`
4. `CGO_ENABLED=0 go build ./...`
5. `git diff go.mod go.sum` is empty.
6. NEVER launch any native GUI binary during testing.
