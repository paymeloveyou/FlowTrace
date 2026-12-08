# In-Place Nested Elastic Treemap Expansion Spec

> Author: Neon 4 (Design & Architecture)  
> Target Executor: Opus 5.5 Extra High (`effort: xhigh`)  
> Branch: `feat/zoomable-treemap`

---

## 1. Problem & User Feedback

With the previous two-step interaction:
- **Click 1** on a top-level tile (e.g. `AI 服务`) expanded it in place via Scheme C elastic stretch while shrinking and greying out unrelated sibling groups (`云服务`, `漏网之鱼`, `国内服务`, etc.).
- **Click 2** on a child tile inside it (e.g. `daily-cloudcode-pa.googleapis.com` or `anthropic.com`) navigated into a separate standalone drilled-down view (`排行 > 策略组: AI 服务 > 域名: ...`), wiping out the surrounding greyed-out sibling tiles. Even with the Zoomable Treemap transition, this still feels like opening a separate screen.

**User requirement**:
> "按照不开新窗口的逻辑的话，第二下点击会像第一步那样放大点击的块，把无关的块缩小并且设置为灰色。"

**Goal**: Make clicking any child tile inside an expanded treemap container perform **in-place nested elastic expansion** (same Scheme C fluid spring + elastic stretch + monochrome sibling dim) **without navigating away from the current page**. Only clicking **`明细 >`** explicitly zooms into the full standalone detail page (retaining our existing Zoomable Treemap zoom-in / zoom-out transition), and clicking **`其他 N 个`** still jumps to the List view.

---

## 2. Visual & Interaction Design

### 2.1 Multi-Level Expansion Stack (`mapExpand`)
Replace the single-level fields on `mapExpand` with a stack of expanded frames `frames []expandLevel` (while keeping the API clean and self-contained in `treemap_expand.go`):

```go
type expandLevel struct {
    dim       store.Dim  // dimension of the tile expanded at this level
    key       string     // raw mapItem.Key
    name      string     // display label (from displayName(dim, key))
    proxied   bool       // distinguishes proxied vs direct tile
    color     ui.Color   // cached node color (optional, can be derived from item)
    subDim    store.Dim  // child dimension rendered inside this level
    sub       *mapData   // loaded child mapData
    subCount  int
    subAt     time.Time
    loading   bool
    loadedKey string
}
```

And a reusable animation state struct `expandAnim`:
```go
type expandAnim struct {
    animState string
    animStart time.Time
    opening   bool
    fromRects map[string]ui.Rect // normalized 0..1 rects at transition start
    lastRects map[string]ui.Rect // normalized 0..1 rects from last frame
    order     []expandTarget     // visible expandable tiles in visual order
}
```

`mapExpand` holds:
- `contextKey string`
- `frames []expandLevel` (empty = collapsed / Depth 0; `len == 1` = Depth 1; `len == 2` = Depth 2; `len >= 3` = Depth 3+)
- `outer expandAnim` (drives top-level canvas elastic stretch)
- `inner expandAnim` (drives the inner body elastic stretch for Depth >= 2)
- `innerContext string` (identifies which parent `sub` dataset `inner` belongs to, e.g. `parent.wantKey()`, so switching outer tile resets `inner.fromRects`/`inner.lastRects` cleanly)

Helper methods on `mapExpand`:
- `active() bool` (`len(e.frames) > 0`)
- `depth() int` (`len(e.frames)`)
- `clear()` (resets everything)
- `collapseAll()` (clears `frames` while allowing outer `expandAnim` to spring smoothly back to full proportions!)
- `pop()` (pops `frames[len-1]`, or collapses to Depth 0 if `len == 1`; if `len` drops from 2 to 1, `inner` smoothly springs back to unexpanded while `outer` smoothly springs from nested share back to Level-1 share!)
- `popTo(n int)` (truncates `frames` to `n` levels, `0 <= n < len(frames)`)
- `focusTop(dim store.Dim, key string, proxied bool, subDim store.Dim)` (sets/switches Depth 1; clears any deeper levels and resets `inner` state if switching top tile)
- `focusChild(dim store.Dim, key string, proxied bool, subDim store.Dim)` (pushes a new deeper level, or if clicking a sibling at the currently displayed inner level, replaces `frames[len-1]`)

### 2.2 Next Dimension Calculation (`nextExpandDim`)
Add a pure helper in `treemap_expand.go` (or `app.go`):
```go
// nextExpandDim returns the next available drill dimension after a.steps,
// a.by(), and the given expanded frames, respecting the rule that DimHost
// excludes DimDomain.
func (a *app) nextExpandDim(frames []expandLevel) (store.Dim, bool)
```
Check taken dims across `a.steps`, `a.by()`, and every `f.dim` in `frames`. Return the first untaken dim in `drillDims`, or `(0, false)` when exhausted.

### 2.3 Two-Layer Visual Window (Zero Space Collapse at Any Depth!)
- **Depth 0 (`len(frames) == 0`)**:
  - Normal top-level treemap.
- **Depth 1 (`len(frames) == 1`)**:
  - Outer canvas stretches `frames[0]` to `expandTargetShare = 0.56`.
  - Outer unrelated sibling tiles shrink and turn monochrome grey (`dimMix`).
  - Inside `frames[0]`'s body: child treemap (`frames[0].sub`, dimension `frames[0].subDim`) with full-color clickable sub-tiles.
- **Depth 2 (`len(frames) == 2`)**:
  - **Stays on the exact same page!**
  - Outer canvas smoothly stretches `frames[0]` from `0.56` → `expandNestedOuterShare = 0.74` (on the fluid spring, **without** re-triggering outer blur or outer glass sweep because the focused outer tile identity didn't change — only its target share grew!).
  - Outer unrelated sibling groups (`云服务`, `RN 白名单`, `漏网之鱼`, `国内服务`, etc.) remain visibly shrunk & greyed out around `frames[0]`.
  - Inside `frames[0]`'s body (`subArea`): runs the **exact same Scheme C elastic stretch + fluid spring + monochrome grey dim** on `frames[1]` with `expandInnerTargetShare = 0.64`!
    - Unrelated sibling tiles inside `frames[0]` (e.g., `anthropic.com`, `gstatic.com`, `chatgpt.com`, `datadoghq.com`) **shrink and turn monochrome grey** right next to `frames[1]`!
    - `frames[1]` renders as a crisp nested expanded glass container (header height `32px`, `innerPad = 5`, `accentH = 2`, `frameBorder = 1.5`, slightly tighter typography so it stays airy and legible):
      - Unfolds from its sub-tile rect via `ClipInset` + center ride + overshoot scale + subtle de-blur + node-colored diagonal glass sweep!
      - Header shows: icon/dot, name, honest share pill (`占 xx%`), bytes, optional child count (`· N 个主机名`), `< >` sibling steppers (if `canStep && tw >= 260`), **`明细 >`** button (label `"查看 " + it.Name + " 的明细"`), and `×` close button (label `"收起 " + it.Name` or `"收起内层"`).
      - Body shows `frames[1].sub` (`frames[1].subDim`, e.g. Hostnames) as clickable tiles!
- **Depth 3+ (`len(frames) >= 3`)**:
  - Still stays on the exact same page with **at most 2 nested visual frames** (never collapses into unusable slivers):
  - Outer canvas keeps `frames[0]` expanded at `expandNestedOuterShare = 0.74` (top-level outer siblings remain shrunk & greyed out).
  - Outer frame header shows a compact clickable ancestor trail for `frames[0..len-2]` (e.g. `‹` button to pop one level + `AI 服务 › anthropic.com` where clicking `AI 服务` calls `popTo(1)`).
  - Outer frame body displays `frames[len-2].sub` (the siblings of the deepest expanded tile) with `frames[len-1]` elastically expanded in place at `expandInnerTargetShare = 0.64`, its siblings shrunk & greyed out, and `frames[len-1].sub` inside!

### 2.4 Data Loading (`loadMapSub`)
Generalize `loadMapSub()` to load every `expandLevel` in `a.mapExp.frames` that needs data (`!f.loading && (f.loadedKey != want || !f.subAt.Equal(a.data.at))`):
- For level `idx` (`0 <= idx < len(frames)`):
  - `where` copies `a.data.rankFilter.Where`, plus `where[frames[i].dim] = frames[i].key` for all `i <= idx`.
  - `kinds` follows `frames[idx].proxied` (`Proxy` vs `Direct+Reject`).
  - `want` key uniquely identifies `(contextKey, idx, path of (dim, key, proxied) up to idx, subDim)`.
  - Async completion checks the frame at `idx` still has matching `wantKey` before populating `sub`, `subCount`, `subAt`, `loadedKey`.
  - In `a.inline` test mode, runs synchronously as before.

### 2.5 Exact Click, Keyboard & Explicit Drill-Down Rules
1. **Clicking a tile in Depth 0 (unexpanded)**: expands it as Depth 1 (`focusTop`), unchanged.
2. **Clicking an outer greyed-out sibling tile** (at Depth 1 or Depth ≥ 2): switches Depth 1 to that sibling (`focusTop`, collapsing any inner depth), smoothly springing outer rects!
3. **Clicking a child tile inside Depth 1's body**:
   - If `Rest > 0` (`其他 N 个`): opens parent in List view (`a.mapZoom.clear()`, `a.openPath(frames[:1])`, `a.form.Rank = rankList`).
   - Else if `nextExpandDim(frames)` has a next dim: **expands it IN PLACE as Depth 2** (`focusChild`), NO page jump!
   - Else (no deeper dim left): no-op (keep in place).
4. **Clicking a greyed-out sibling tile inside Depth ≥ 2's outer body**:
   - If `Rest > 0`: opens `frames[:len-1]` in List view.
   - Else: switches the deepest expanded frame (`frames[len-1]`) smoothly to that sibling with fluid spring!
5. **Clicking a grandchild tile inside Depth ≥ 2's inner body**:
   - If `Rest > 0`: opens `frames` in List view (`a.openPath(frames)`, `a.form.Rank = rankList`).
   - Else if `nextExpandDim(frames)` has a next dim: **expands it IN PLACE as Depth + 1** (`pushChild`), NO page jump!
   - Else (no deeper dim left): no-op.
6. **Clicking `明细 >` (explicit standalone detail page)**:
   - On outer frame (Depth 1): `a.zoomInto(res.focusRect, res.focusColor, func() { a.open(frames[0].key) })`.
   - On inner frame (Depth ≥ 2): `a.zoomInto(res.innerFocusRect, res.innerFocusColor, func() { a.openPath(frames) })` — smoothly zooms from the inner expanded container into the full standalone page with breadcrumbs for the full path!
   - Note: `a.openPath(frames)` pushes each `step{Dim: f.dim, Name: f.key}` onto `a.steps` (respecting `len(a.steps) < len(drillDims)-1`), clears `a.mapExp`, and resets `byIndex, selected, query`.
7. **Collapsing & Back**:
   - Inner header click / inner `×` / right-click on inner frame: `a.mapExp.pop()` (Depth 2 → Depth 1, Depth 3 → Depth 2).
   - Outer header click (at Depth 1) / outer `×` / right-click on outer sibling / `"恢复全部比例"` button: `a.mapExp.collapseAll()` (back to Depth 0).
   - Outer ancestor breadcrumb click (at Depth ≥ 3): `a.mapExp.popTo(idx+1)`.
   - **`Esc` key hierarchy** in `rankMap`:
     - If `a.mapExp.depth() >= 2`: `a.mapExp.pop()` (collapses inner level first!).
     - Else if `a.mapExp.depth() == 1`: `a.mapExp.collapseAll()` (collapses outer level!).
     - Else if `len(a.steps) > 0 && !a.search.Focused(c)`: `a.zoomBack(len(a.steps) - 1)` (zooms back one standalone page level!).
8. **Steppers (`←` / `→` keyboard & `<` / `>` buttons)**:
   - Keyboard `←` / `→` steps the **deepest** active frame (inner frame when `depth >= 2`, outer frame when `depth == 1`).
   - Outer `<` / `>` button steps Depth 1 (`frames[0]`, collapsing inner depth).
   - Inner `<` / `>` button steps the deepest inner frame (`frames[len-1]`).
9. **Outer Elastic Share Transition Without Redundant Sweep**:
   - Track `outerFocusID` separately from `outerAnimKey`:
     - `outerFocusID` = `mapFocusID(frames[0].key, frames[0].proxied)` (or `""` at Depth 0).
     - `outerAnimKey` = `outerFocusID` + `":1"` (Depth 1) or `":2"` (Depth ≥ 2).
     - When `outerAnimKey != outer.animState`: start elastic spring from `outer.lastRects`.
     - ONLY jump `"sweep"` (and apply outer `ClipInset`/blur) when `outerFocusID` actually changed (new outer tile opened)! When the same outer tile merely grows `0.56 → 0.74` or shrinks `0.74 → 0.56` because an inner child opened/closed, animate ONLY its rectangle smoothly without re-blurring or re-sweeping the outer container!

### 2.6 Subtle Detail: `mapFitFocus` Target Share Parameter
Update `mapFitFocus` to accept `targetShare float32` (so outer passes `0.56` at Depth 1 and `0.74` at Depth ≥ 2, and inner passes `0.64`). Keep `mapFitFocus` clean and well-tested!

### 2.7 Updating Existing & New Tests (`treemap_expand_test.go`)
Update and add comprehensive headless `ui.NewTester` tests:
1. **In-Place Depth 2 Expansion (`TestTreemapNestedExpand`)**:
   - Click `📺 流媒体` → Depth 1 (`len(a.steps) == 0`, `a.mapExp.depth() == 1`), `googlevideo.com` and `netflix.com` visible inside.
   - Click `googlevideo.com` → **stays on same page (`len(a.steps) == 0`)**, `a.mapExp.depth() == 2`, outer `📺 流媒体` stretches wider (~74%) while outer siblings (`全球直连`, `🤖 AI`) stay shrunk & dimmed; inside `📺 流媒体`, `googlevideo.com` stretches in place while sibling `netflix.com` shrinks & dims; `rr3---sn-abc.googlevideo.com` (hostname) renders inside!
   - Click greyed-out inner sibling `netflix.com` → smoothly switches Depth 2 to `netflix.com` (`len(a.steps) == 0`, `a.mapExp.depth() == 2`).
   - Click grandchild tile inside Depth 2 → **Depth 3 in place (`len(a.steps) == 0`, `a.mapExp.depth() == 3`)**, ancestor trail visible, sibling hostnames dimmed, next dim shown!
   - `Esc` steps back one level at a time: Depth 3 → Depth 2 → Depth 1 → Depth 0!
   - `"恢复全部比例"` collapses straight from Depth 2 → Depth 0!
   - Clicking outer greyed-out sibling (`🤖 AI`) from Depth 2 switches cleanly to Depth 1 on `🤖 AI`!
   - `←` / `→` steps the inner siblings at Depth 2 and outer siblings at Depth 1!
2. **Explicit `明细 >` Zoom-In & Zoom-Out**:
   - Clicking outer `"查看 流媒体 的明细"` zooms smoothly into `len(a.steps) == 1` (`[group]`).
   - Expanding `📺 流媒体` → clicking `googlevideo.com` (in-place Depth 2) → clicking inner `"查看 googlevideo.com 的明细"` zooms smoothly from the inner container into `len(a.steps) == 2` (`[group, domain]`), and `Esc` / breadcrumbs zoom smoothly back out!
3. **Reduced-Motion (`a.calm = true`) & Cleanup (`rankList`, range change, search, `forget()`)**:
   - All verified cleanly with zero dangling frames or leaks.

---

## 3. Verification Checklist
1. `go tool mygo vet .`
2. `CGO_ENABLED=0 go test -v -count=1 -run "TestMapFitFocus|TestTreemap" .`
3. `CGO_ENABLED=0 go test -count=1 ./...`
4. `CGO_ENABLED=0 go build ./...`
5. `git diff go.mod go.sum` is empty.
6. NEVER launch any native GUI binary during testing (use headless `ui.NewTester` only).
