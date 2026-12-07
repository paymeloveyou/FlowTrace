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
