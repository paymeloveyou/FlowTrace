package main

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
)

func TestMapFitFocusBoostsSmallTile(t *testing.T) {
	m := &mapData{
		kinds: [2][]mapItem{
			{
				{Name: "big", Key: "big", Bytes: 470, Proxied: true},
				{Name: "mid", Key: "mid", Bytes: 300, Proxied: true},
				{Name: "small", Key: "small", Bytes: 50, Proxied: true},
			},
			{
				{Name: "direct", Key: "direct", Bytes: 180, Proxied: false},
			},
		},
		sums: [2]int64{820, 180},
	}
	const w, h = float32(800), float32(400)
	tiles, rects, fk, fi := mapFitFocus(m, "small", true, true, w, h)
	// Topology preserved: "small" stays at its original index (0, 2) instead
	// of teleporting to (0, 0).
	if fk != 0 || fi != 2 {
		t.Fatalf("focused slot = (%d, %d), want (0, 2)", fk, fi)
	}
	// Displayed bytes remain honest (50), while visual area expands to ~56%.
	if got := tiles[fk][fi].Bytes; got != 50 {
		t.Errorf("focused item Bytes = %d, want honest 50", got)
	}
	r := rects[fk][fi]
	share := (r.W * r.H) / ((w + mapGap) * (h + mapGap))
	if share < 0.50 || share > 0.62 {
		t.Errorf("expanded small tile area share = %.2f, want around %.2f", share, expandTargetShare)
	}
	// Exact area conservation and zero overlap across all stretched tiles.
	var all []ui.Rect
	var areaSum float64
	for k := range rects {
		for _, rr := range rects[k] {
			all = append(all, rr)
			areaSum += float64(rr.W) * float64(rr.H)
		}
	}
	wantArea := float64(w+mapGap) * float64(h+mapGap)
	if math.Abs(areaSum-wantArea) > 1.0 {
		t.Errorf("stretched area sum = %.1f, want %.1f", areaSum, wantArea)
	}
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			a, b := all[i], all[j]
			ox := min(a.X+a.W, b.X+b.W) - max(a.X, b.X)
			oy := min(a.Y+a.H, b.Y+b.H) - max(a.Y, b.Y)
			if ox > 0.1 && oy > 0.1 {
				t.Errorf("tiles %d (%v) and %d (%v) overlap", i, a, j, b)
			}
		}
	}

	// An already-dominant tile (> expandTargetShare) is never shrunk.
	bigM := &mapData{
		kinds: [2][]mapItem{
			{
				{Name: "giant", Key: "giant", Bytes: 750, Proxied: true},
				{Name: "tiny", Key: "tiny", Bytes: 250, Proxied: true},
			},
			nil,
		},
		sums: [2]int64{1000, 0},
	}
	_, bigRects, bfk, bfi := mapFitFocus(bigM, "giant", true, true, w, h)
	if bfk != 0 || bfi != 0 {
		t.Fatalf("giant focused slot = (%d, %d), want (0, 0)", bfk, bfi)
	}
	bigShare := (bigRects[0][0].W * bigRects[0][0].H) / ((w + mapGap) * (h + mapGap))
	if bigShare < 0.72 {
		t.Errorf("already-large tile shrunk to %.2f, want >= 0.72", bigShare)
	}
}

func TestTreemapExpandInteractions(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("树图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(drawInTime + 100*time.Millisecond)
	tt.Frame()

	settle := func() {
		tt.Frame()
		tt.Advance(expandOpenSettle + 80*time.Millisecond)
		tt.Frame()
	}

	var aiRow, streamRow store.Row
	for _, r := range a.data.rows {
		switch r.Name {
		case "🤖 AI 服务":
			aiRow = r
		case "📺 流媒体":
			streamRow = r
		}
	}
	aiLabel := "AI 服务 " + formatBytes(aiRow.Bytes())
	streamLabel := "流媒体 " + formatBytes(streamRow.Bytes())
	beforeAI, ok := tt.Find(aiLabel)
	if !ok {
		t.Fatalf("no AI tile %q in %q", aiLabel, tt.Texts())
	}

	// 1. Click small tile -> expands in place via fluid spring and grows substantially.
	if err := tt.Click(aiLabel); err != nil {
		t.Fatal(err)
	}
	settle()
	if !a.mapExp.active || a.mapExp.key != "🤖 AI 服务" || len(a.steps) != 0 {
		t.Fatalf("after AI click: active=%v key=%q steps=%+v", a.mapExp.active, a.mapExp.key, a.steps)
	}
	if !tt.HasText("anthropic.com") || !tt.HasText("恢复全部比例") {
		t.Errorf("expanded AI missing sub-domain or reset button: %q", tt.Texts())
	}
	expandedBox, ok := tt.Find("AI 服务 已展开，" + formatBytes(aiRow.Bytes()) + "，占 " + formatShare(aiRow.Bytes(), a.list.tiles.whole()))
	if !ok {
		t.Fatalf("no expanded container for AI 服务")
	}
	if expandedBox.W*expandedBox.H <= beforeAI.W*beforeAI.H*1.5 {
		t.Errorf("expected AI tile to expand substantially: before %.0f, after %.0f", beforeAI.W*beforeAI.H, expandedBox.W*expandedBox.H)
	}

	// 2. Step to next/prev tile via keyboard → / ← without collapsing.
	prevKey := a.mapExp.key
	tt.Key(0, ui.KeyRight)
	settle()
	if !a.mapExp.active || a.mapExp.key == prevKey {
		t.Errorf("KeyRight did not step focus: active=%v key=%q", a.mapExp.active, a.mapExp.key)
	}
	tt.Key(0, ui.KeyLeft)
	settle()
	if !a.mapExp.active || a.mapExp.key != prevKey {
		t.Errorf("KeyLeft did not step back to %q: key=%q", prevKey, a.mapExp.key)
	}

	// 3. Click a sibling directly -> switches focus immediately.
	if err := tt.Click(streamLabel); err != nil {
		t.Fatal(err)
	}
	settle()
	if !a.mapExp.active || a.mapExp.key != "📺 流媒体" {
		t.Fatalf("after sibling click: active=%v key=%q", a.mapExp.active, a.mapExp.key)
	}
	if !tt.HasText("googlevideo.com") {
		t.Errorf("expanded 流媒体 missing sub-domain: %q", tt.Texts())
	}

	// 4. Switch to calm (reduced-motion) for the remaining close/drill checks
	// so both animated spring and instant reduced-motion paths are covered fast.
	a.calm = true
	if err := tt.Click("收起"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mapExp.active || tt.HasText("恢复全部比例") {
		t.Errorf("still expanded after close button: active=%v", a.mapExp.active)
	}

	// 5. Re-expand and collapse via Escape key (move pointer clear so a
	// resting tooltip doesn't consume the first Escape).
	if err := tt.Click(streamLabel); err != nil {
		t.Fatal(err)
	}
	tt.Move(0, 0)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.mapExp.active {
		t.Errorf("still expanded after Escape")
	}

	// 6. Re-expand and collapse via top-bar "恢复全部比例".
	if err := tt.Click(streamLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("恢复全部比例"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mapExp.active {
		t.Errorf("still expanded after 恢复全部比例")
	}

	// 7. Re-expand and collapse via right-click on expanded header.
	if err := tt.Click(streamLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.RightClick("收起 流媒体"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mapExp.active {
		t.Errorf("still expanded after right-click")
	}

	// 8. Re-expand and click a nested sub-tile -> drills into [group, domain].
	if err := tt.Click(streamLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	var gvBytes int64
	for _, it := range a.mapExp.sub.kinds[0] {
		if it.Key == "googlevideo.com" {
			gvBytes = it.Bytes
		}
	}
	subLabel := "googlevideo.com " + formatBytes(gvBytes)
	if err := tt.Click(subLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.mapExp.active || len(a.steps) != 2 ||
		a.steps[0] != (step{store.DimGroup, "📺 流媒体"}) ||
		a.steps[1] != (step{store.DimDomain, "googlevideo.com"}) {
		t.Errorf("after sub-tile click: active=%v steps=%+v", a.mapExp.active, a.steps)
	}
}

// openTreemap is the ranking as a treemap, with motion on. The page opens
// without its draw-in, which these tests are not of: the frames of a motion
// are what a test here takes its time over.
func openTreemap(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	a, _ := newTestApp(t)
	a.calm = true
	tt := ui.NewTester(a.view, 1060, 740)
	for _, name := range []string{"排行", "树图"} {
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()
	a.calm = false
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("the treemap at rest asks for frames")
	}
	return a, tt
}

// quietly does fn with less motion asked for, so that what it changes shows
// at once, and has motion back as it was after.
func quietly(a *app, tt *ui.Tester, fn func()) {
	calm := a.calm
	a.calm = true
	fn()
	tt.Frame()
	a.calm = calm
	tt.Frame()
}

// tileLabel is the label of the treemap's tile of a name of the dimension
// listed, as the kernel has it, with the traffic the tile says.
func tileLabel(t *testing.T, a *app, name string) (label string, bytes int64) {
	t.Helper()
	for _, r := range a.data.rows {
		if r.Name == name {
			return displayName(a.data.by, name) + " " + formatBytes(r.Bytes()), r.Bytes()
		}
	}
	t.Fatalf("no row %q among %+v", name, a.data.rows)
	return "", 0
}

// expandTile expands the tile of a name in place, at once, and returns the
// label of its container.
func expandTile(t *testing.T, a *app, tt *ui.Tester, name string) string {
	t.Helper()
	label, bytes := tileLabel(t, a, name)
	quietly(a, tt, func() {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	})
	if !a.mapExp.active || a.mapExp.key != name || a.mapExp.sub == nil {
		t.Fatalf("%q did not expand: %+v", name, a.mapExp)
	}
	return displayName(a.data.by, name) + " 已展开，" + formatBytes(bytes) + "，占 " + formatShare(bytes, a.list.tiles.whole())
}

// treemapBox is the box of the treemap in the window while a tile is
// expanded in it: where its container, labeled frame, stands, against the
// place the layout has for it as shares of the box.
func treemapBox(t *testing.T, a *app, tt *ui.Tester, frame string) ui.Rect {
	t.Helper()
	f, ok := tt.Find(frame)
	n := a.mapExp.lastRects[mapFocusID(a.mapExp.key, a.mapExp.proxied)]
	if !ok || n.W <= 0 || n.H <= 0 {
		t.Fatalf("no expanded container %q at %+v, placed at %+v", frame, f, n)
	}
	w, h := (f.W+mapGap)/n.W, (f.H+mapGap)/n.H
	return ui.Rect{X: f.X - mapGap/2 - n.X*w, Y: f.Y - mapGap/2 - n.Y*h, W: w, H: h}
}

// cellIn is the place of a tile standing at r in the window, the half gaps
// around it included, as shares of box.
func cellIn(r, box ui.Rect) ui.Rect {
	return normRect(ui.Rect{X: r.X - mapGap/2 - box.X, Y: r.Y - mapGap/2 - box.Y, W: r.W + mapGap, H: r.H + mapGap}, box.W, box.H)
}

func rectNear(a, b ui.Rect, tol float32) bool {
	near := func(x, y float32) bool { return math.Abs(float64(x-y)) <= float64(tol) }
	return near(a.X, b.X) && near(a.Y, b.Y) && near(a.W, b.W) && near(a.H, b.H)
}

// zoomIdle reports whether no zoom is armed, under way, or remembered.
func zoomIdle(z *mapZoomState) bool {
	return !z.pending && !z.active && len(z.stack) == 0 && z.drawKey == ""
}

// settleZoom lets a zoom under way come to rest.
func settleZoom(tt *ui.Tester) {
	tt.Advance(zoomInSettle + 80*time.Millisecond)
	tt.Frame()
}

// childLabel is the label of a child tile of the expanded container.
func childLabel(t *testing.T, a *app, key string) string {
	t.Helper()
	for _, it := range a.mapExp.sub.kinds[0] {
		if it.Key == key {
			return it.Name + " " + formatBytes(it.Bytes)
		}
	}
	t.Fatalf("no child %q in the expanded %q", key, a.mapExp.key)
	return ""
}

// escape presses Escape with the pointer clear of the tiles, so that no
// tooltip resting over one takes the key.
func escape(tt *ui.Tester) {
	tt.Move(0, 0)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
}

// TestTreemapZoomInOnSubTile looks into a child tile of an expanded
// container: the level below waits for its answer, then unfolds out of the
// tile's own rectangle on a spring, and comes to rest.
func TestTreemapZoomInOnSubTile(t *testing.T) {
	a, tt := openTreemap(t)
	frame := expandTile(t, a, tt, "🤖 AI 服务")
	box := treemapBox(t, a, tt, frame)
	sub := childLabel(t, a, "anthropic.com")
	subAt, ok := tt.Find(sub)
	if !ok {
		t.Fatalf("no child tile %q among %q", sub, tt.Texts())
	}
	want := cellIn(subAt, box)

	// The answers come when the test hands them over, as from a goroutine.
	var answers []func()
	a.update = func(fn func()) { answers = append(answers, fn) }
	deliver := func() {
		for range 8 {
			if len(answers) == 0 {
				break
			}
			due := answers
			answers = nil
			for _, fn := range due {
				fn()
			}
			tt.Frame()
		}
	}

	if err := tt.Click(sub); err != nil {
		t.Fatal(err)
	}
	z := &a.mapZoom
	if len(a.steps) != 2 || a.steps[0] != (step{store.DimGroup, "🤖 AI 服务"}) || a.steps[1] != (step{store.DimDomain, "anthropic.com"}) {
		t.Fatalf("after the click: steps %+v", a.steps)
	}
	// Armed, and waiting for the level below.
	if !z.pending || z.active || !z.zoomIn || z.targetSteps != 2 || z.targetKey != a.question() || a.data.key == a.question() {
		t.Fatalf("armed: %+v, the answer shown is of %q", *z, a.data.key)
	}
	// Out of the tile's own rectangle, within the treemap.
	o := z.origin
	if o.W <= 0 || o.H <= 0 || o.X < 0 || o.Y < 0 || o.X+o.W > 1.0001 || o.Y+o.H > 1.0001 {
		t.Errorf("origin %+v is not a rectangle within the treemap", o)
	}
	if tol := 1 / min(box.W, box.H); !rectNear(o, want, tol) {
		t.Errorf("origin %+v, want the tile's place %+v (within a DIP of a box %+v)", o, want, box)
	}
	if len(z.stack) != 1 || z.stack[0].steps != 0 || z.stack[0].norm != o || z.stack[0].color != z.color || z.color.A == 0 {
		t.Errorf("kept for the way back: %+v, of a zoom out of %+v in %+v", z.stack, o, z.color)
	}
	// It does not start before the answer is in.
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if !z.pending || z.active {
		t.Errorf("before the answer: pending %v, active %v", z.pending, z.active)
	}

	deliver()
	// Under way, and the tiles are the zoom's to bring in, not the page's.
	if z.pending || !z.active || !z.zoomIn || a.data.key != z.targetKey || z.drawKey != z.targetKey {
		t.Fatalf("with the answer in: %+v", *z)
	}
	host, _ := tileLabel(t, a, "api.anthropic.com")
	// On its way the level shows through a clip that opens from the tile.
	started, ok := tt.Find(host)
	if !ok {
		t.Fatalf("no tile %q among %q", host, tt.Texts())
	}
	tt.Advance(80 * time.Millisecond)
	mid, _ := tt.Find(host)
	if !z.active || !tt.FramePending() {
		t.Errorf("80 ms in: active %v, frames asked for %v", z.active, tt.FramePending())
	}
	settleZoom(tt)
	deliver()
	rest, _ := tt.Find(host)
	if z.active || z.pending {
		t.Errorf("at rest: %+v", *z)
	}
	if !(started.W*started.H < mid.W*mid.H && mid.W*mid.H < rest.W*rest.H) {
		t.Errorf("the level did not unfold: %+v, then %+v, at rest %+v", started, mid, rest)
	}
	// It started at the tile, and fills the treemap at rest.
	if at := cellIn(started, box); !rectNear(ui.Rect{X: at.X, W: at.W}, ui.Rect{X: o.X, W: o.W}, 0.02) {
		t.Errorf("it started at %+v of the box across, want the tile's %+v", at, o)
	}
	if rest.W < box.W-1 || rest.X > box.X+1 {
		t.Errorf("at rest the level is at %+v, want it across the box %+v", rest, box)
	}
	// Still two levels in, with the origin kept for the way back.
	if len(a.steps) != 2 || len(z.stack) != 1 || a.mapExp.active {
		t.Errorf("at rest: steps %+v, kept %+v, expanded %v", a.steps, z.stack, a.mapExp.active)
	}
	// Once the page has drawn itself in, the tiles are the page's again, and
	// nothing moves any more.
	tt.Advance(drawInTime)
	tt.Frame()
	deliver()
	if z.drawKey != "" || tt.FramePending() {
		t.Errorf("drawn in: the zoom holds the tiles of %q, frames asked for %v", z.drawKey, tt.FramePending())
	}
}

// TestTreemapZoomAbandoned is a level left before its answer came: the zoom
// armed for it is dropped, and none starts when answers do come.
func TestTreemapZoomAbandoned(t *testing.T) {
	a, tt := openTreemap(t)
	frame := expandTile(t, a, tt, "📺 流媒体")
	var answers []func()
	a.update = func(fn func()) { answers = append(answers, fn) }
	if err := tt.Click("查看 流媒体 的明细"); err != nil {
		t.Fatal(err)
	}
	if !a.mapZoom.pending || len(a.steps) != 1 {
		t.Fatalf("armed: %+v, steps %+v (container %q)", a.mapZoom, a.steps, frame)
	}
	// Another dimension is another question.
	if err := tt.Click("规则"); err != nil {
		t.Fatal(err)
	}
	if a.mapZoom.pending || a.mapZoom.active {
		t.Errorf("after asking for another dimension: %+v", a.mapZoom)
	}
	for range 8 {
		due := answers
		answers = nil
		for _, fn := range due {
			fn()
		}
		tt.Frame()
	}
	if a.mapZoom.pending || a.mapZoom.active || a.data.key != a.question() {
		t.Errorf("with the answers in: %+v, showing %q", a.mapZoom, a.data.key)
	}
	// The way in is still known for the way back.
	if len(a.mapZoom.stack) != 1 || a.mapZoom.stack[0].steps != 0 {
		t.Errorf("kept: %+v", a.mapZoom.stack)
	}
}

// TestTreemapZoomInOnDetail looks into an expanded container by its "明细"
// button: the level below unfolds out of the container's rectangle.
func TestTreemapZoomInOnDetail(t *testing.T) {
	a, tt := openTreemap(t)
	frame := expandTile(t, a, tt, "📺 流媒体")
	box := treemapBox(t, a, tt, frame)
	at, _ := tt.Find(frame)
	want := cellIn(at, box)
	if err := tt.Click("查看 流媒体 的明细"); err != nil {
		t.Fatal(err)
	}
	z := &a.mapZoom
	if len(a.steps) != 1 || a.steps[0] != (step{store.DimGroup, "📺 流媒体"}) || a.mapExp.active {
		t.Fatalf("after 明细: steps %+v, expanded %v", a.steps, a.mapExp.active)
	}
	// The answer is in at once here: the zoom is under way.
	if z.pending || !z.active || !z.zoomIn || z.targetSteps != 1 || z.targetKey != a.question() {
		t.Fatalf("under way: %+v", *z)
	}
	if tol := 1 / min(box.W, box.H); !rectNear(z.origin, want, tol) || z.origin.W < 0.5 {
		t.Errorf("origin %+v, want the container's place %+v", z.origin, want)
	}
	if len(z.stack) != 1 || z.stack[0].steps != 0 || z.stack[0].norm != z.origin {
		t.Errorf("kept for the way back: %+v", z.stack)
	}
	domain, _ := tileLabel(t, a, "googlevideo.com")
	started, ok := tt.Find(domain)
	if !ok {
		t.Fatalf("no tile %q among %q", domain, tt.Texts())
	}
	tt.Advance(100 * time.Millisecond)
	if !z.active {
		t.Errorf("100 ms in: %+v", *z)
	}
	settleZoom(tt)
	rest, _ := tt.Find(domain)
	if z.active || z.pending || started.W*started.H >= rest.W*rest.H {
		t.Errorf("at rest: %+v, the tile from %+v to %+v", *z, started, rest)
	}
	// The group's domains: the large one, and the other as the rest.
	if !tt.HasText("其他 1 个") || !tt.HasText("域名的份额") {
		t.Errorf("the level below: %q", tt.Texts())
	}
	// The tiles of the level can be expanded in their turn.
	expandTile(t, a, tt, "googlevideo.com")
	if !tt.HasText("rr3---sn-abc.googlevideo.com") {
		t.Errorf("the hosts of the domain: %q", tt.Texts())
	}
}

// TestTreemapZoomOut goes back up, by Escape and by the breadcrumbs: the
// level above zooms out about the tile it was looked into by, and Escape
// collapses a tile expanded in place before it leaves a level.
func TestTreemapZoomOut(t *testing.T) {
	a, tt := openTreemap(t)
	z := &a.mapZoom
	// detail looks into a name by its container's button, at once: the way
	// in is kept all the same.
	detail := func(name, shown string) {
		t.Helper()
		expandTile(t, a, tt, name)
		quietly(a, tt, func() {
			if err := tt.Click("查看 " + shown + " 的明细"); err != nil {
				t.Fatal(err)
			}
		})
		if z.active || z.pending {
			t.Fatalf("into %s: %+v", shown, *z)
		}
	}
	// zoomedOut is a zoom back out under way to steps choices, about origin,
	// with kept ways in left. It runs to rest on its spring, the tile named
	// moving with the level, or, with no tile named, is ended at once.
	zoomedOut := func(when string, steps int, origin ui.Rect, kept int, tile string) {
		t.Helper()
		if len(a.steps) != steps || a.mapExp.active {
			t.Fatalf("%s: steps %+v, expanded %v", when, a.steps, a.mapExp.active)
		}
		if z.pending || !z.active || z.zoomIn || z.origin != origin || z.targetSteps != steps || len(z.stack) != kept {
			t.Fatalf("%s: %+v, want a zoom out about %+v with %d kept", when, *z, origin, kept)
		}
		if tile == "" {
			quietly(a, tt, func() {})
			if z.active || z.pending {
				t.Errorf("%s, ended at once: %+v", when, *z)
			}
			return
		}
		label, _ := tileLabel(t, a, tile)
		started, ok := tt.Find(label)
		tt.Advance(60 * time.Millisecond)
		if !z.active || !tt.FramePending() {
			t.Errorf("%s, 60 ms in: active %v, frames asked for %v", when, z.active, tt.FramePending())
		}
		tt.Advance(zoomOutSettle + 80*time.Millisecond)
		tt.Frame()
		if z.active || z.pending || a.data.key != a.question() {
			t.Errorf("%s, at rest: %+v", when, *z)
		}
		if rest, _ := tt.Find(label); !ok || rest == started || rest.W <= 0 {
			t.Errorf("%s: the level did not move, %q from %+v to %+v", when, label, started, rest)
		}
		// Once the page has drawn itself in as well, nothing moves any more.
		tt.Advance(drawInTime)
		tt.Frame()
		if tt.FramePending() || z.drawKey != "" {
			t.Errorf("%s, drawn in: frames asked for %v, the zoom holds the tiles of %q", when, tt.FramePending(), z.drawKey)
		}
	}

	// Two levels in, each by its container.
	detail("📺 流媒体", "流媒体")
	detail("googlevideo.com", "googlevideo.com")
	if len(a.steps) != 2 || len(z.stack) != 2 || z.stack[0].steps != 0 || z.stack[1].steps != 1 {
		t.Fatalf("two levels in: steps %+v, kept %+v", a.steps, z.stack)
	}
	first, second := z.stack[0], z.stack[1]

	// Escape goes back one level, about the tile of that level.
	escape(tt)
	zoomedOut("Escape", 1, second.norm, 1, "googlevideo.com")
	if !tt.HasText("域名的份额") {
		t.Errorf("after Escape: %q", tt.Texts())
	}

	// With a tile expanded in place, Escape collapses it and stays.
	expandTile(t, a, tt, "googlevideo.com")
	quietly(a, tt, func() { escape(tt) })
	if a.mapExp.active || len(a.steps) != 1 || z.pending || z.active || len(z.stack) != 1 {
		t.Fatalf("Escape over an expanded tile: expanded %v, steps %+v, zoom %+v", a.mapExp.active, a.steps, *z)
	}

	// The crumb of a level goes back to it.
	detail("googlevideo.com", "googlevideo.com")
	second = z.stack[1]
	if err := tt.Click("返回策略组：流媒体"); err != nil {
		t.Fatal(err)
	}
	zoomedOut("the crumb of the level above", 1, second.norm, 1, "")

	// The first crumb goes back to the top, past the levels between.
	detail("googlevideo.com", "googlevideo.com")
	if err := tt.Click("返回排行"); err != nil {
		t.Fatal(err)
	}
	zoomedOut("the first crumb", 0, first.norm, 0, "📺 流媒体")
	if !tt.HasText("策略组的份额") || !tt.HasText("全球直连") {
		t.Errorf("back at the top: %q", tt.Texts())
	}

	// A child tile goes two levels in at once: back one level there is no
	// tile kept, and the level zooms out about its middle; the button goes
	// back as Escape does.
	expandTile(t, a, tt, "📺 流媒体")
	sub := childLabel(t, a, "googlevideo.com")
	quietly(a, tt, func() {
		if err := tt.Click(sub); err != nil {
			t.Fatal(err)
		}
	})
	if len(a.steps) != 2 || len(z.stack) != 1 || z.stack[0].steps != 0 {
		t.Fatalf("two levels in at once: steps %+v, kept %+v", a.steps, z.stack)
	}
	first = z.stack[0]
	if err := tt.Click("返回上一层"); err != nil {
		t.Fatal(err)
	}
	zoomedOut("the button, with no tile kept", 1, zoomCenter, 1, "")
	escape(tt)
	zoomedOut("Escape, to the top", 0, first.norm, 0, "")

	// At the top Escape has nowhere to go.
	escape(tt)
	if len(a.steps) != 0 || z.pending || z.active {
		t.Errorf("Escape at the top: steps %+v, zoom %+v", a.steps, *z)
	}
}

// TestTreemapZoomReducedMotion is the zoom where less motion is asked for:
// the levels change at once, in the frame of the click, and nothing moves.
func TestTreemapZoomReducedMotion(t *testing.T) {
	a, tt := openTreemap(t)
	a.calm = true
	z := &a.mapZoom
	label, _ := tileLabel(t, a, "📺 流媒体")
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(childLabel(t, a, "googlevideo.com")); err != nil {
		t.Fatal(err)
	}
	if len(a.steps) != 2 || z.pending || z.active || z.drawKey != "" {
		t.Fatalf("in at once: steps %+v, zoom %+v", a.steps, *z)
	}
	if tt.FramePending() {
		t.Error("frames are asked for after looking in with less motion")
	}
	// The way in is kept all the same, for when motion is back.
	if len(z.stack) != 1 || z.stack[0].steps != 0 {
		t.Errorf("kept: %+v", z.stack)
	}
	host, _ := tileLabel(t, a, "rr3---sn-abc.googlevideo.com")
	at, ok := tt.Find(host)
	tt.Advance(zoomInSettle)
	tt.Frame()
	if later, _ := tt.Find(host); !ok || later != at {
		t.Errorf("the level moved: %+v, then %+v", at, later)
	}

	escape(tt)
	if len(a.steps) != 1 || z.pending || z.active {
		t.Fatalf("back at once: steps %+v, zoom %+v", a.steps, *z)
	}
	if tt.FramePending() {
		t.Error("frames are asked for after going back with less motion")
	}
	domain, _ := tileLabel(t, a, "googlevideo.com")
	at, ok = tt.Find(domain)
	tt.Advance(zoomOutSettle)
	tt.Frame()
	if later, _ := tt.Find(domain); !ok || later != at {
		t.Errorf("the level above moved: %+v, then %+v", at, later)
	}

	// Windows asking for less motion does as the setting here.
	a.calm = false
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	if err := tt.Click("返回排行"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.steps) != 0 || z.pending || z.active {
		t.Errorf("back to the top at once: steps %+v, zoom %+v", a.steps, *z)
	}
}

// TestTreemapZoomCleanup is what ends the zoom and forgets the ways in:
// the list, another range, a search, another page, and the window closing.
func TestTreemapZoomCleanup(t *testing.T) {
	a, tt := openTreemap(t)
	z := &a.mapZoom
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	// into looks into the streaming group's largest domain from the top,
	// two levels in. Moving, it leaves the zoom under way; else the levels
	// change at once, and the way in is kept all the same.
	into := func(moving bool) {
		t.Helper()
		quietly(a, tt, func() { a.back(0) })
		expandTile(t, a, tt, "📺 流媒体")
		sub := childLabel(t, a, "googlevideo.com")
		if !moving {
			quietly(a, tt, func() { click(sub) })
			if len(a.steps) != 2 || z.active || z.pending || len(z.stack) != 1 {
				t.Fatalf("looked in: steps %+v, zoom %+v", a.steps, *z)
			}
			return
		}
		click(sub)
		tt.Advance(50 * time.Millisecond)
		if len(a.steps) != 2 || !z.active || len(z.stack) != 1 || z.drawKey == "" {
			t.Fatalf("looked in: steps %+v, zoom %+v", a.steps, *z)
		}
	}

	// The list has no zoom: it ends the one under way, and coming back to
	// the treemap starts without.
	into(true)
	click("列表")
	if !zoomIdle(z) || len(a.steps) != 2 {
		t.Errorf("in the list: zoom %+v, steps %+v", *z, a.steps)
	}
	click("树图")
	if !zoomIdle(z) {
		t.Errorf("back in the treemap: %+v", *z)
	}
	// Looked into elsewhere than the treemap, a level zooms out about the
	// middle of the one above.
	escape(tt)
	if len(a.steps) != 1 || !z.active || z.zoomIn || z.origin != zoomCenter {
		t.Errorf("Escape with no way in kept: steps %+v, zoom %+v", a.steps, *z)
	}

	// Another range lays the levels out anew.
	into(false)
	quietly(a, tt, func() { a.rangeName = rangeNames[range7Days] })
	if !zoomIdle(z) || len(a.steps) != 2 {
		t.Errorf("after another range: zoom %+v, steps %+v", *z, a.steps)
	}
	quietly(a, tt, func() { a.rangeName = rangeNames[rangeToday] })

	// So does a search.
	into(false)
	click("搜索主机名")
	tt.Type("rr3")
	tt.Frame()
	if !zoomIdle(z) || a.query != "rr3" {
		t.Errorf("after a search for %q: %+v", a.query, *z)
	}
	// Looking in from a search empties it, and the zoom is of what shows then.
	quietly(a, tt, func() { a.back(0) })
	click("搜索策略组")
	tt.Type("流")
	tt.Frame()
	expandTile(t, a, tt, "📺 流媒体")
	sub := childLabel(t, a, "googlevideo.com")
	quietly(a, tt, func() { click(sub) })
	if a.query != "" || len(a.steps) != 2 || len(z.stack) != 1 {
		t.Errorf("looked in from a search: query %q, steps %+v, zoom %+v", a.query, a.steps, *z)
	}

	// Another page leaves the ranking, and its zoom.
	into(false)
	quietly(a, tt, func() { click("总览") })
	if !zoomIdle(z) || z.contextKey != "" {
		t.Errorf("on another page: %+v", *z)
	}
	quietly(a, tt, func() { click("排行") })

	// The window closing forgets it with what the window showed.
	into(true)
	a.forget()
	if !zoomIdle(z) || z.contextKey != "" || z.targetKey != "" {
		t.Errorf("after forget: %+v", *z)
	}
	tt.Frame()
	tt.Frame()
	if z.pending || z.active || len(a.steps) != 2 || a.data.key != a.question() {
		t.Errorf("the window open again: zoom %+v, steps %+v, showing %q", *z, a.steps, a.data.key)
	}
}

// TestTreemapZoomOrigins is the ways in the zoom keeps: one for each hop,
// the shallowest first, taken on the way back by the level gone back to.
func TestTreemapZoomOrigins(t *testing.T) {
	var z mapZoomState
	r := func(x float32) ui.Rect { return ui.Rect{X: x, Y: x, W: 0.2, H: 0.2} }
	red := ui.RGB(200, 40, 40)

	z.armIn(0, r(0.1), red)
	z.setTarget(1, "one", "ctx")
	if !z.pending || z.active || !z.zoomIn || z.origin != r(0.1) || z.color != red || z.targetSteps != 1 || z.targetKey != "one" {
		t.Fatalf("armed in: %+v", z)
	}
	// A hop from one choice to three, past two.
	z.armIn(1, r(0.3), red)
	z.setTarget(3, "three", "ctx")
	z.armIn(3, r(0.5), red)
	z.setTarget(4, "four", "ctx")
	if len(z.stack) != 3 {
		t.Fatalf("kept: %+v", z.stack)
	}

	// Back to two choices, where no hop started: the deepest below it.
	o, ok := z.take(2)
	if !ok || o.steps != 3 || o.norm != r(0.5) || len(z.stack) != 2 {
		t.Errorf("take(2) = %+v, %v, leaving %+v", o, ok, z.stack)
	}
	// Back to one: the hop that started there.
	o, ok = z.take(1)
	if !ok || o.steps != 1 || o.norm != r(0.3) || len(z.stack) != 1 {
		t.Errorf("take(1) = %+v, %v, leaving %+v", o, ok, z.stack)
	}
	// Looking in again from the top forgets what was kept there and below.
	z.armIn(0, r(0.7), red)
	if len(z.stack) != 1 || z.stack[0].norm != r(0.7) {
		t.Errorf("kept after looking in anew: %+v", z.stack)
	}
	// Back to the top past everything: the hop from the top, and none left.
	z.armIn(1, r(0.9), red)
	o, ok = z.take(0)
	if !ok || o.steps != 0 || o.norm != r(0.7) || len(z.stack) != 0 {
		t.Errorf("take(0) = %+v, %v, leaving %+v", o, ok, z.stack)
	}
	if _, ok := z.take(0); ok {
		t.Error("an origin is taken where none is kept")
	}

	// A tile with no place zooms about the middle.
	z.armOut(ui.Rect{}, ui.Color{})
	if !z.pending || z.zoomIn || z.origin != zoomCenter {
		t.Errorf("armed out with no place: %+v", z)
	}
	z.settle()
	if z.pending || z.active {
		t.Errorf("settled: %+v", z)
	}

	// Another context forgets it all; the same one keeps it.
	z.armIn(0, r(0.1), red)
	z.setTarget(1, "one", "ctx")
	z.clearContext("ctx")
	if !z.pending || len(z.stack) != 1 {
		t.Errorf("the same context cleared it: %+v", z)
	}
	z.clearContext("other")
	if z.pending || z.active || len(z.stack) != 0 || z.targetKey != "" || z.contextKey != "other" {
		t.Errorf("another context: %+v", z)
	}
	z.armIn(0, r(0.1), red)
	z.clear()
	if z.pending || len(z.stack) != 0 || z.contextKey != "" {
		t.Errorf("cleared: %+v", z)
	}
}

// TestTreemapZoomGeometry is the zoom's arithmetic: a tile's place as
// shares of the box, and the clip that shows as a given window whatever the
// layer's scale and ride.
func TestTreemapZoomGeometry(t *testing.T) {
	const w, h = float32(800), float32(400)
	for _, tc := range []struct{ in, want ui.Rect }{
		{ui.Rect{X: 200, Y: 100, W: 400, H: 200}, ui.Rect{X: 0.25, Y: 0.25, W: 0.5, H: 0.5}},
		// A tile along the edges reaches half a gap past them: it is cut there.
		{ui.Rect{X: -3, Y: -3, W: 403, H: 203}, ui.Rect{X: 0, Y: 0, W: 0.5, H: 0.5}},
		{ui.Rect{X: 600, Y: 300, W: 203, H: 103}, ui.Rect{X: 0.75, Y: 0.75, W: 0.25, H: 0.25}},
		// A sliver is a DIP across at the least, and one outside the box is on its edge.
		{ui.Rect{X: 100, Y: 100, W: 0, H: 0}, ui.Rect{X: 0.125, Y: 0.25, W: 1.0 / 800, H: 1.0 / 400}},
		{ui.Rect{X: 900, Y: 500, W: 50, H: 50}, ui.Rect{X: 1, Y: 1, W: 0, H: 0}},
	} {
		if got := normRect(tc.in, w, h); !rectNear(got, tc.want, 1e-5) {
			t.Errorf("normRect(%+v) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
	if got := normRect(ui.Rect{W: 10, H: 10}, 0, 0); got != (ui.Rect{}) {
		t.Errorf("normRect in no box = %+v", got)
	}

	// Scaled about the middle and then moved, the clip is the window asked for.
	for _, tc := range []struct {
		win       ui.Rect
		s, dx, dy float32
	}{
		{ui.Rect{X: 500, Y: 40, W: 240, H: 150}, 0.88, 55, -32.5},
		{ui.Rect{W: w, H: h}, 1.10, -30, 12},
		{ui.Rect{X: 10, Y: 300, W: 60, H: 90}, 1, 0, 0},
	} {
		top, right, bottom, left := zoomInsets(tc.win, w, h, tc.s, tc.dx, tc.dy)
		show := func(x, y float32) (float32, float32) {
			return w/2 + (x-w/2)*tc.s + tc.dx, h/2 + (y-h/2)*tc.s + tc.dy
		}
		x0, y0 := show(left, top)
		x1, y1 := show(w-right, h-bottom)
		if got := (ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}); !rectNear(got, tc.win, 1e-2) {
			t.Errorf("zoomInsets(%+v, s %v, by %v, %v) shows %+v", tc.win, tc.s, tc.dx, tc.dy, got)
		}
	}

	// At rest the layer is as it stands, in or out; under way it is placed.
	for _, in := range []bool{true, false} {
		f := zoomFrame{in: in, p: 1, sweepT: 0.5, origin: zoomCenter}
		if f.sweeps() {
			t.Errorf("a zoom at rest (in %v) sweeps", in)
		}
		f.flying = true
		if f.sweeps() != in {
			t.Errorf("a zoom under way (in %v) sweeps: %v", in, f.sweeps())
		}
	}
	if zoomInSettle <= 0 || zoomInSettle > time.Second || zoomOutSettle <= 0 || zoomOutSettle > zoomInSettle {
		t.Errorf("the springs settle in %v and %v", zoomInSettle, zoomOutSettle)
	}
}
