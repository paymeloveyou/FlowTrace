package main

import (
	"fmt"
	"maps"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
	"flowtrace/internal/tally"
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
	tiles, rects, fk, fi := mapFitFocus(m, "small", true, true, expandTargetShare, w, h)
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
	_, bigRects, bfk, bfi := mapFitFocus(bigM, "giant", true, true, expandTargetShare, w, h)
	if bfk != 0 || bfi != 0 {
		t.Fatalf("giant focused slot = (%d, %d), want (0, 0)", bfk, bfi)
	}
	bigShare := (bigRects[0][0].W * bigRects[0][0].H) / ((w + mapGap) * (h + mapGap))
	if bigShare < 0.72 {
		t.Errorf("already-large tile shrunk to %.2f, want >= 0.72", bigShare)
	}
}

// laidOut checks that the places rects, of a box w by h, fill the box
// between them and overlap nowhere.
func laidOut(t *testing.T, when string, rects [2][]ui.Rect, w, h float32) {
	t.Helper()
	var all []ui.Rect
	var sum float64
	for k := range rects {
		for _, r := range rects[k] {
			if r.W < 0 || r.H < 0 || r.X < -mapGap/2-0.01 || r.Y < -mapGap/2-0.01 ||
				r.X+r.W > w+mapGap/2+0.01 || r.Y+r.H > h+mapGap/2+0.01 {
				t.Errorf("%s: %+v is not in the box %v by %v", when, r, w, h)
			}
			all = append(all, r)
			sum += float64(r.W) * float64(r.H)
		}
	}
	if want := float64(w+mapGap) * float64(h+mapGap); math.Abs(sum-want) > want*1e-4 {
		t.Errorf("%s: the tiles cover %.1f, want the box's %.1f", when, sum, want)
	}
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			a, b := all[i], all[j]
			ox := min(a.X+a.W, b.X+b.W) - max(a.X, b.X)
			oy := min(a.Y+a.H, b.Y+b.H) - max(a.Y, b.Y)
			if ox > 0.1 && oy > 0.1 {
				t.Errorf("%s: tiles %d (%+v) and %d (%+v) overlap", when, i, a, j, b)
			}
		}
	}
}

// TestMapFitFocusShares is the share an expanded tile takes of its box: the
// one asked for, whichever of the three it is, and no place of another tile
// is lost, crossed or left bare for it.
func TestMapFitFocusShares(t *testing.T) {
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
	share := func(r ui.Rect, w, h float32) float32 { return r.W * r.H / ((w + mapGap) * (h + mapGap)) }
	for _, box := range [][2]float32{{800, 400}, {676, 280}, {420, 420}, {300, 520}} {
		w, h := box[0], box[1]
		baseTiles, base, _, _ := mapFitFocus(m, "", false, false, expandTargetShare, w, h)
		for _, target := range []float32{expandTargetShare, expandInnerTargetShare, expandNestedOuterShare} {
			for _, name := range []string{"big", "mid", "small", "direct"} {
				when := name + " to " + formatShare(int64(target*100), 100) + " of " + formatCount(int64(w)) + " by " + formatCount(int64(h))
				tiles, rects, fk, fi := mapFitFocus(m, name, name != "direct", true, target, w, h)
				if fk < 0 || fi < 0 || tiles[fk][fi].Key != name {
					t.Fatalf("%s: no tile of it, at (%d, %d)", when, fk, fi)
				}
				// The same tiles in the same order: it is stretched in place.
				for k := range tiles {
					if len(tiles[k]) != len(baseTiles[k]) {
						t.Fatalf("%s: %d tiles of kind %d, %d before", when, len(tiles[k]), k, len(baseTiles[k]))
					}
					for i := range tiles[k] {
						if tiles[k][i].Key != baseTiles[k][i].Key || tiles[k][i].Bytes != baseTiles[k][i].Bytes {
							t.Errorf("%s: tile (%d, %d) is %+v, before %+v", when, k, i, tiles[k][i], baseTiles[k][i])
						}
					}
				}
				laidOut(t, when, rects, w, h)
				got, before := share(rects[fk][fi], w, h), share(base[fk][fi], w, h)
				if got < before-1e-4 {
					t.Errorf("%s: it shrank from %.3f to %.3f", when, before, got)
				}
				if got < target-0.02 {
					t.Errorf("%s: it takes %.3f of the box, want %.2f", when, got, target)
				}
				if before < target && got > target+0.08 {
					t.Errorf("%s: it takes %.3f of the box, far more than %.2f", when, got, target)
				}
				// No tile changes sides with another: the order of their edges holds.
				for k := range rects {
					for i := range rects[k] {
						for j := range rects[k] {
							if base[k][i].X+base[k][i].W <= base[k][j].X+0.01 && rects[k][i].X+rects[k][i].W > rects[k][j].X+0.1 {
								t.Errorf("%s: tiles %d and %d of kind %d crossed", when, i, j, k)
							}
						}
					}
				}
			}
		}
	}

	// The three shares are apart enough to read, and each is reachable.
	if !(expandTargetShare < expandInnerTargetShare && expandInnerTargetShare < expandNestedOuterShare && expandNestedOuterShare < expandFillShare) {
		t.Errorf("the shares: %v, %v, %v, %v", expandTargetShare, expandInnerTargetShare, expandNestedOuterShare, expandFillShare)
	}

	// A tile across the whole of its box one way grows the other way alone:
	// the edges it reaches are not left bare.
	strip := &mapData{
		kinds: [2][]mapItem{
			{
				{Name: "wide", Key: "wide", Bytes: 770, Proxied: true},
				{Name: "side", Key: "side", Bytes: 230, Proxied: true},
			},
			nil,
		},
		sums: [2]int64{1000, 0},
	}
	const w, h = float32(560), float32(250)
	_, base, _, _ := mapFitFocus(strip, "", false, false, expandInnerTargetShare, w, h)
	_, rects, fk, fi := mapFitFocus(strip, "side", true, true, expandInnerTargetShare, w, h)
	if fk != 0 || fi != 1 {
		t.Fatalf("side at (%d, %d)", fk, fi)
	}
	laidOut(t, "a strip expanded", rects, w, h)
	b, r := base[0][1], rects[0][1]
	if got := share(r, w, h); got < expandInnerTargetShare-0.02 {
		t.Errorf("the strip takes %.3f of its box, want %.2f", got, expandInnerTargetShare)
	}
	// Whichever way it reached across the box, it still does.
	if b.H >= h && (r.Y > b.Y+0.01 || r.H < b.H-0.01) {
		t.Errorf("a tile as high as its box was pulled in from %+v to %+v", b, r)
	}
	if b.W >= w && (r.X > b.X+0.01 || r.W < b.W-0.01) {
		t.Errorf("a tile as wide as its box was pulled in from %+v to %+v", b, r)
	}
}

// TestTreemapExpandLevels is the stack of tiles expanded one inside another:
// what expands, switches, steps and collapses a level, apart from any window.
func TestTreemapExpandLevels(t *testing.T) {
	var e mapExpand
	keys := func() string {
		s := ""
		for i, f := range e.frames {
			if i > 0 {
				s += " > "
			}
			s += f.key
		}
		return s
	}
	is := func(when, want string) {
		t.Helper()
		if got := keys(); got != want || e.depth() != len(e.frames) || e.active() != (len(e.frames) > 0) {
			t.Fatalf("%s: %q (depth %d, active %v), want %q", when, got, e.depth(), e.active(), want)
		}
	}
	e.syncContext("ctx")
	is("at first", "")
	if e.wantKey(0) != "" || e.step(1) || e.stepTop(1) || e.stepDeepest(1) {
		t.Error("something of no level")
	}
	e.pop()
	e.popTo(0)
	e.collapseAll()
	e.focusChild(store.DimDomain, "x", true, store.DimHost)
	is("with nothing to expand inside", "")

	e.focusTop(store.DimGroup, "g1", true, store.DimDomain)
	is("a tile of the treemap", "g1")
	if f := e.frames[0]; f.dim != store.DimGroup || !f.proxied || f.subDim != store.DimDomain || f.name != "g1" {
		t.Errorf("the level: %+v", f)
	}
	one := e.wantKey(0)
	// A name inside it: a level deeper.
	e.focusChild(store.DimDomain, "d1", true, store.DimHost)
	is("a tile inside it", "g1 > d1")
	if e.wantKey(0) != one || e.wantKey(1) == one || e.wantKey(1) == "" || e.wantKey(2) != "" {
		t.Errorf("what the levels show: %q, %q, %q", e.wantKey(0), e.wantKey(1), e.wantKey(2))
	}
	two := e.wantKey(1)
	// A sibling of the deepest takes its place; the deepest again changes nothing.
	e.frames[1].loadedKey = "kept"
	e.focusChild(store.DimDomain, "d1", true, store.DimHost)
	if e.frames[1].loadedKey != "kept" {
		t.Error("the same tile again lost what it had read")
	}
	e.focusChild(store.DimDomain, "d2", true, store.DimHost)
	is("its sibling", "g1 > d2")
	if e.frames[1].loadedKey != "" || e.wantKey(1) == two {
		t.Errorf("the sibling keeps the other's answer: %+v", e.frames[1])
	}
	// The proxied tile of a name and its other are two tiles.
	e.focusChild(store.DimDomain, "d2", false, store.DimHost)
	if e.depth() != 2 || e.frames[1].proxied {
		t.Errorf("the other tile of the name: %+v", e.frames)
	}
	// A name of neither dimension is no tile of what shows.
	e.focusChild(store.DimProcess, "p", true, store.DimNode)
	is("a name of another dimension", "g1 > d2")
	e.focusChild(store.DimHost, "h1", false, store.DimRule)
	e.focusChild(store.DimRule, "r1", false, store.DimNode)
	is("deeper", "g1 > d2 > h1 > r1")
	e.focusChild(store.DimRule, "r2", false, store.DimNode)
	is("a sibling at the deepest", "g1 > d2 > h1 > r2")

	// Back up, a level at a time, or to a level of the trail.
	e.pop()
	is("popped", "g1 > d2 > h1")
	if !e.seedFill {
		t.Error("stepped back from three levels, the body does not start from the tile that held its names")
	}
	e.focusChild(store.DimRule, "r1", false, store.DimNode)
	e.popTo(4)
	e.popTo(-1)
	is("popped to where it is", "g1 > d2 > h1 > r1")
	e.popTo(2)
	is("popped to two", "g1 > d2")
	e.pop()
	is("popped to one", "g1")
	if e.seedFill {
		t.Error("back at one level, the body shows the same names as with two")
	}
	e.pop()
	is("popped to none", "")
	if e.contextKey != "ctx" {
		t.Errorf("collapsed, the context is %q", e.contextKey)
	}

	// The tile of the treemap: the same one closes what is inside it, another
	// takes it all.
	e.focusTop(store.DimGroup, "g1", true, store.DimDomain)
	e.focusChild(store.DimDomain, "d1", true, store.DimHost)
	e.focusChild(store.DimHost, "h1", true, store.DimRule)
	e.frames[0].loadedKey = "kept"
	e.inner.focusID, e.innerContext = "p:h1", "inner"
	e.focusTop(store.DimGroup, "g1", true, store.DimDomain)
	is("the expanded tile again", "g1")
	if e.frames[0].loadedKey != "kept" || e.innerContext != "inner" {
		t.Errorf("the same tile lost what it had: %+v, inner of %q", e.frames[0], e.innerContext)
	}
	e.focusChild(store.DimDomain, "d1", true, store.DimHost)
	e.focusTop(store.DimGroup, "g2", false, store.DimDomain)
	is("another tile", "g2")
	if e.frames[0].proxied || e.frames[0].loadedKey != "" || e.innerContext != "" || e.inner.focusID != "" {
		t.Errorf("another tile keeps the other's: %+v, inner %q of %q", e.frames[0], e.inner.focusID, e.innerContext)
	}

	// Stepping: the treemap's tile with one level, the deepest with more,
	// round the ends, and not onto itself.
	e.outer.order = []expandTarget{{"g1", true}, {"g2", false}, {"g3", true}}
	if !e.step(1) || keys() != "g3" || !e.frames[0].proxied || e.frames[0].subDim != store.DimDomain {
		t.Errorf("a step on: %q, %+v", keys(), e.frames)
	}
	if !e.step(1) || keys() != "g1" || !e.step(-1) || keys() != "g3" || !e.step(-2) || keys() != "g1" {
		t.Errorf("round the ends: %q", keys())
	}
	// The tiles in the body are those of the tile expanded now: the frame
	// that shows them lists them.
	e.focusChild(store.DimDomain, "d1", false, store.DimHost)
	e.inner.order = []expandTarget{{"d1", false}, {"d2", false}}
	if !e.step(1) || keys() != "g1 > d2" || e.frames[1].subDim != store.DimHost {
		t.Errorf("the deepest steps among its siblings: %q", keys())
	}
	if !e.step(1) || keys() != "g1 > d1" {
		t.Errorf("and round their ends: %q", keys())
	}
	if !e.stepTop(1) || keys() != "g2" {
		t.Errorf("the treemap's tile steps, and what was inside goes: %q", keys())
	}
	e.outer.order = e.outer.order[:1]
	if e.step(1) || e.stepTop(-1) || e.stepDeepest(1) {
		t.Errorf("stepped among one tile, or to a tile not there: %q", keys())
	}
	e.outer.order = []expandTarget{{"g2", false}, {"g2", false}}
	if e.stepTop(1) {
		t.Error("stepped onto itself")
	}

	// Another context forgets it all, as clear does.
	e.focusChild(store.DimDomain, "d1", false, store.DimHost)
	e.syncContext("ctx")
	is("the same context", "g2 > d1")
	e.syncContext("other")
	is("another context", "")
	if e.contextKey != "other" || len(e.outer.order) != 0 {
		t.Errorf("another context: %+v", e)
	}
	e.focusTop(store.DimGroup, "g1", true, store.DimDomain)
	e.clear()
	if e.active() || e.contextKey != "" {
		t.Errorf("cleared: %+v", e)
	}
}

// TestTreemapNextExpandDim is the dimension that shows inside a tile
// expanded: the first left after the choices made, the one listed, and the
// levels expanded above it.
func TestTreemapNextExpandDim(t *testing.T) {
	a, _ := newTestApp(t)
	a.page = pageRank
	lv := func(dims ...store.Dim) []expandLevel {
		var out []expandLevel
		for i := 0; i+1 < len(dims); i++ {
			out = append(out, newExpandLevel(dims[i], "x", true, dims[i+1]))
		}
		return out
	}
	for _, tc := range []struct {
		when   string
		steps  []step
		by     store.Dim
		frames []expandLevel
		want   store.Dim
		ok     bool
	}{
		{"inside a group", nil, store.DimGroup, nil, store.DimDomain, true},
		{"inside a domain of a group", nil, store.DimGroup, lv(store.DimGroup, store.DimDomain), store.DimHost, true},
		{"inside a host of that", nil, store.DimGroup, lv(store.DimGroup, store.DimDomain, store.DimHost), store.DimRule, true},
		{"four deep", nil, store.DimGroup, lv(store.DimGroup, store.DimDomain, store.DimHost, store.DimRule), store.DimNode, true},
		{"five deep", nil, store.DimGroup, lv(store.DimGroup, store.DimDomain, store.DimHost, store.DimRule, store.DimNode), store.DimProcess, true},
		{"with none left", nil, store.DimGroup, lv(store.DimGroup, store.DimDomain, store.DimHost, store.DimRule, store.DimNode, store.DimProcess), 0, false},
		// A host is of one domain: no domains inside it, nor below it.
		{"inside a host", nil, store.DimHost, nil, store.DimGroup, true},
		{"inside a group of a host", nil, store.DimHost, lv(store.DimHost, store.DimGroup), store.DimRule, true},
		{"inside a domain", nil, store.DimDomain, nil, store.DimHost, true},
		{"inside a rule", nil, store.DimRule, nil, store.DimDomain, true},
		// What was chosen on the way in is not looked into again.
		{"after a choice", []step{{store.DimGroup, "g"}}, store.DimDomain, nil, store.DimHost, true},
		{"after a host chosen", []step{{store.DimHost, "h"}}, store.DimGroup, nil, store.DimRule, true},
		{"after choices, a level in", []step{{store.DimGroup, "g"}, {store.DimDomain, "d"}}, store.DimHost, lv(store.DimHost, store.DimRule), store.DimNode, true},
		{"the last one listed", []step{{store.DimGroup, "g"}, {store.DimDomain, "d"}, {store.DimHost, "h"}, {store.DimRule, "r"}, {store.DimNode, "n"}}, store.DimProcess, nil, 0, false},
	} {
		a.steps = tc.steps
		a.byIndex = 0
		for i, d := range a.dims() {
			if d == tc.by {
				a.byIndex = i
			}
		}
		if a.by() != tc.by {
			t.Fatalf("%s: listed by %v, want %v", tc.when, a.by(), tc.by)
		}
		if got, ok := a.nextExpandDim(tc.frames); ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("%s: %v, %v, want %v, %v", tc.when, got, ok, tc.want, tc.ok)
		}
	}

	// The levels expanded are choices made, the outermost first, as far as a
	// dimension is left to list by; nothing stays expanded on their page.
	a.steps, a.byIndex, a.query, a.selected = nil, 3, "x", 4
	a.mapExp.syncContext("ctx")
	a.mapExp.focusTop(store.DimGroup, "g", true, store.DimDomain)
	a.mapExp.focusChild(store.DimDomain, "d", true, store.DimHost)
	a.openPath(a.mapExp.frames)
	if len(a.steps) != 2 || a.steps[0] != (step{store.DimGroup, "g"}) || a.steps[1] != (step{store.DimDomain, "d"}) ||
		a.mapExp.active() || a.mapExp.contextKey != "" || a.byIndex != 0 || a.query != "" || a.selected != -1 {
		t.Errorf("the path opened: steps %+v, expanded %+v, by %d, searching %q, selected %d", a.steps, a.mapExp, a.byIndex, a.query, a.selected)
	}
	a.steps = nil
	a.openPath(lv(store.DimGroup, store.DimDomain, store.DimHost, store.DimRule, store.DimNode, store.DimProcess, store.DimSource))
	if len(a.steps) != len(drillDims)-1 || a.steps[4].Dim != store.DimNode || len(a.dims()) != 1 {
		t.Errorf("a path past the last dimension: steps %+v, left %v", a.steps, a.dims())
	}
	a.openPath(nil)
	if len(a.steps) != len(drillDims)-1 {
		t.Errorf("no path changed the choices: %+v", a.steps)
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
	if !a.mapExp.active() || expKey(a, 0) != "🤖 AI 服务" || len(a.steps) != 0 {
		t.Fatalf("after AI click: active=%v key=%q steps=%+v", a.mapExp.active(), expKey(a, 0), a.steps)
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
	prevKey := expKey(a, 0)
	tt.Key(0, ui.KeyRight)
	settle()
	if !a.mapExp.active() || expKey(a, 0) == prevKey {
		t.Errorf("KeyRight did not step focus: active=%v key=%q", a.mapExp.active(), expKey(a, 0))
	}
	tt.Key(0, ui.KeyLeft)
	settle()
	if !a.mapExp.active() || expKey(a, 0) != prevKey {
		t.Errorf("KeyLeft did not step back to %q: key=%q", prevKey, expKey(a, 0))
	}

	// 3. Click a sibling directly -> switches focus immediately.
	if err := tt.Click(streamLabel); err != nil {
		t.Fatal(err)
	}
	settle()
	if !a.mapExp.active() || expKey(a, 0) != "📺 流媒体" {
		t.Fatalf("after sibling click: active=%v key=%q", a.mapExp.active(), expKey(a, 0))
	}
	if !tt.HasText("googlevideo.com") {
		t.Errorf("expanded 流媒体 missing sub-domain: %q", tt.Texts())
	}

	// 4. Switch to calm (reduced-motion) for the remaining close/drill checks
	// so both animated spring and instant reduced-motion paths are covered fast.
	// The container has no close button: a click on its bar collapses it.
	a.calm = true
	if err := tt.Click("收起 流媒体"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mapExp.active() || tt.HasText("恢复全部比例") {
		t.Errorf("still expanded after a click on its bar: active=%v", a.mapExp.active())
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
	if a.mapExp.active() {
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
	if a.mapExp.active() {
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
	if a.mapExp.active() {
		t.Errorf("still expanded after right-click")
	}

	// 8. Re-expand and click a nested sub-tile -> it expands in place in its
	// turn: the page stays, nothing is chosen, and its hosts show inside it.
	if err := tt.Click(streamLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(subLabel(t, a, 0, "googlevideo.com")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if len(a.steps) != 0 || a.mapExp.depth() != 2 || expKey(a, 0) != "📺 流媒体" || expKey(a, 1) != "googlevideo.com" {
		t.Errorf("after sub-tile click: steps=%+v expanded=%+v", a.steps, a.mapExp.frames)
	}
	if !tt.HasText("rr3---sn-abc.googlevideo.com") || !tt.HasText("恢复全部比例") || !tt.HasText("策略组的份额") {
		t.Errorf("the hosts inside the domain, in place: %q", tt.Texts())
	}

	// 9. The bars are the way back out, a level each: the outer one's
	// collapses the tile inside it, and then the tile itself.
	if err := tt.Click("回到 流媒体"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mapExp.depth() != 1 || expKey(a, 0) != "📺 流媒体" || len(a.steps) != 0 {
		t.Errorf("after the outer bar with two levels: expanded=%+v steps=%+v", a.mapExp.frames, a.steps)
	}
	if err := tt.Click("收起 流媒体"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mapExp.active() || len(a.steps) != 0 || tt.HasText("恢复全部比例") {
		t.Errorf("after the outer bar with one level: expanded=%+v steps=%+v", a.mapExp.frames, a.steps)
	}
}

// openTreemap is the ranking as a treemap, with motion on. The page opens
// without its draw-in, which these tests are not of: the frames of a motion
// are what a test here takes its time over. Each of setup changes the app,
// or its ledger, before its window is built.
func openTreemap(t *testing.T, setup ...func(a *app)) (*app, *ui.Tester) {
	t.Helper()
	a, _ := newTestApp(t)
	for _, fn := range setup {
		fn(a)
	}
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
	if a.mapExp.depth() != 1 || expKey(a, 0) != name || expSub(a, 0) == nil {
		t.Fatalf("%q did not expand: %+v", name, a.mapExp.frames)
	}
	return displayName(a.data.by, name) + " 已展开，" + formatBytes(bytes) + "，占 " + formatShare(bytes, a.list.tiles.whole())
}

// treemapBox is the box of the treemap in the window while a tile is
// expanded in it: where its container, labeled frame, stands, against the
// place the layout has for it as shares of the box.
func treemapBox(t *testing.T, a *app, tt *ui.Tester, frame string) ui.Rect {
	t.Helper()
	f, ok := tt.Find(frame)
	n := a.mapExp.outer.lastRects[a.mapExp.outer.focusID]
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

// subLabel is the label of the tile of the name key among those that show
// inside the level idx of the tiles expanded.
func subLabel(t *testing.T, a *app, idx int, key string) string {
	t.Helper()
	if m := expSub(a, idx); m != nil {
		for k := range m.kinds {
			for _, it := range m.kinds[k] {
				if it.Key == key {
					return it.Name + " " + formatBytes(it.Bytes)
				}
			}
		}
	}
	t.Fatalf("no %q inside level %d of %+v", key, idx, a.mapExp.frames)
	return ""
}

// childLabel is the label of a child tile of the expanded container.
func childLabel(t *testing.T, a *app, key string) string {
	t.Helper()
	return subLabel(t, a, 0, key)
}

// nestedLabel is the label of the container nested in the outer one: that
// of the deepest level expanded, which says its share of the level above.
func nestedLabel(t *testing.T, a *app) string {
	t.Helper()
	idx := a.mapExp.depth() - 1
	if idx < 1 || expSub(a, idx-1) == nil {
		t.Fatalf("no nested container: %+v", a.mapExp.frames)
	}
	lvl, above := a.mapExp.frames[idx], a.mapExp.frames[idx-1]
	k := 1
	if lvl.proxied {
		k = 0
	}
	for _, it := range above.sub.kinds[k] {
		if it.Key == lvl.key {
			return it.Name + " 已展开，" + formatBytes(it.Bytes) + "，占 " + above.name + " " + formatShare(it.Bytes, above.sub.whole())
		}
	}
	t.Fatalf("no %q inside %q", lvl.key, above.key)
	return ""
}

// expandChild expands the tile of the name key that shows inside the level
// idx, in place and at once: a level deeper where idx is the deepest, and in
// the place of the level below it where one is expanded there.
func expandChild(t *testing.T, a *app, tt *ui.Tester, idx int, key string) {
	t.Helper()
	label := subLabel(t, a, idx, key)
	steps := len(a.steps)
	quietly(a, tt, func() {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	})
	// In place: the page is the one it was.
	if a.mapExp.depth() != idx+2 || expKey(a, idx+1) != key || expSub(a, idx+1) == nil || len(a.steps) != steps {
		t.Fatalf("%q did not expand inside level %d: %+v, steps %+v", key, idx, a.mapExp.frames, a.steps)
	}
}

// nestIn expands a tile of the treemap and a tile inside it, in place and at
// once: two levels, and still the same page.
func nestIn(t *testing.T, a *app, tt *ui.Tester, name, child string) (outer, nested string) {
	t.Helper()
	outer = expandTile(t, a, tt, name)
	expandChild(t, a, tt, 0, child)
	return outer, nestedLabel(t, a)
}

// escape presses Escape with the pointer clear of the tiles, so that no
// tooltip resting over one takes the key.
func escape(tt *ui.Tester) {
	tt.Move(0, 0)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
}

// listInto looks into names from the list, one after another, each a row of
// the page the one before led to, and shows the page they lead to as a
// treemap again: at once, and with no way in kept, as the list has no zoom.
// The treemap's containers have no way to the page of a name: the list has.
func listInto(t *testing.T, a *app, tt *ui.Tester, names ...string) {
	t.Helper()
	steps := len(a.steps)
	quietly(a, tt, func() {
		for _, s := range append(append([]string{"列表"}, names...), "树图") {
			if err := tt.Click(s); err != nil {
				t.Fatal(err)
			}
		}
	})
	if z := &a.mapZoom; len(a.steps) != steps+len(names) || a.form.Rank != rankMap || a.mapExp.active() || !zoomIdle(z) || a.data.key != a.question() {
		t.Fatalf("looked into %q from the list: steps %+v, form %d, expanded %+v, zoom %+v", names, a.steps, a.form.Rank, a.mapExp.frames, *z)
	}
}

// TestTreemapZoomIn is the zoom into a level. Nothing in the treemap arms it
// since its containers have no way to the page of a name: it is armed here
// as a control would arm it, by zoomInto, out of the rectangle of an expanded
// container. The level below waits for its answer, then unfolds out of the
// rectangle on a spring, and comes to rest; the way in is kept for the way
// back.
func TestTreemapZoomIn(t *testing.T) {
	a, tt := openTreemap(t)
	frame := expandTile(t, a, tt, "📺 流媒体")
	box := treemapBox(t, a, tt, frame)
	at, _ := tt.Find(frame)
	origin := cellIn(at, box)
	color := lightLook.proxy
	if origin.W < 0.5 || origin.H < 0.5 {
		t.Fatalf("the container at %+v of a box %+v", origin, box)
	}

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

	a.zoomInto(origin, color, func() { a.open("📺 流媒体") })
	tt.Frame()
	z := &a.mapZoom
	if len(a.steps) != 1 || a.steps[0] != (step{store.DimGroup, "📺 流媒体"}) || a.mapExp.active() {
		t.Fatalf("looked in: steps %+v, expanded %+v", a.steps, a.mapExp.frames)
	}
	// Armed, and waiting for the level below.
	if !z.pending || z.active || !z.zoomIn || z.targetSteps != 1 || z.targetKey != a.question() || a.data.key == a.question() {
		t.Fatalf("armed: %+v, the answer shown is of %q", *z, a.data.key)
	}
	if z.origin != origin || z.color != color || len(z.stack) != 1 || z.stack[0] != (zoomOrigin{steps: 0, norm: origin, color: color}) {
		t.Errorf("out of %+v in %+v, kept for the way back %+v, want out of %+v", z.origin, z.color, z.stack, origin)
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
	domain, _ := tileLabel(t, a, "googlevideo.com")
	// On its way the level shows through a clip that opens from the rectangle.
	started, ok := tt.Find(domain)
	if !ok {
		t.Fatalf("no tile %q among %q", domain, tt.Texts())
	}
	tt.Advance(80 * time.Millisecond)
	mid, _ := tt.Find(domain)
	if !z.active || !tt.FramePending() {
		t.Errorf("80 ms in: active %v, frames asked for %v", z.active, tt.FramePending())
	}
	settleZoom(tt)
	deliver()
	rest, _ := tt.Find(domain)
	if z.active || z.pending {
		t.Errorf("at rest: %+v", *z)
	}
	if !(started.W*started.H < mid.W*mid.H && mid.W*mid.H < rest.W*rest.H) {
		t.Errorf("the level did not unfold: %+v, then %+v, at rest %+v", started, mid, rest)
	}
	// The group's domains: the large one, and the other as the rest.
	if !tt.HasText("其他 1 个") || !tt.HasText("域名的份额") {
		t.Errorf("the level below: %q", tt.Texts())
	}
	// Once the page has drawn itself in, the tiles are the page's again, and
	// nothing moves any more.
	tt.Advance(drawInTime)
	tt.Frame()
	deliver()
	if z.drawKey != "" || tt.FramePending() {
		t.Errorf("drawn in: the zoom holds the tiles of %q, frames asked for %v", z.drawKey, tt.FramePending())
	}
	// The tiles of the level can be expanded in their turn.
	a.update = func(fn func()) { fn() }
	expandTile(t, a, tt, "googlevideo.com")
	if !tt.HasText("rr3---sn-abc.googlevideo.com") {
		t.Errorf("the hosts of the domain: %q", tt.Texts())
	}
	// Escape collapses it, and then zooms back out about the rectangle kept.
	quietly(a, tt, func() { escape(tt) })
	if a.mapExp.active() || len(a.steps) != 1 || len(z.stack) != 1 {
		t.Fatalf("Escape over an expanded tile: expanded %+v, steps %+v, zoom %+v", a.mapExp.frames, a.steps, *z)
	}
	escape(tt)
	if len(a.steps) != 0 || !z.active || z.zoomIn || z.origin != origin || z.color != color || len(z.stack) != 0 {
		t.Errorf("Escape from the level: steps %+v, zoom %+v, want it back out about %+v", a.steps, *z, origin)
	}
	settleZoom(tt)
	if z.active || !tt.HasText("策略组的份额") {
		t.Errorf("back at the groups: zoom %+v", *z)
	}
}

// TestTreemapZoomAbandoned is a level left before its answer came: the zoom
// armed for it is dropped, and none starts when answers do come.
func TestTreemapZoomAbandoned(t *testing.T) {
	a, tt := openTreemap(t)
	listInto(t, a, tt, "流媒体")
	z := &a.mapZoom
	var answers []func()
	a.update = func(fn func()) { answers = append(answers, fn) }
	// Back up a level: armed, and waiting for the answer of the groups.
	escape(tt)
	if !z.pending || z.active || z.zoomIn || len(a.steps) != 0 || z.targetSteps != 0 || z.targetKey != a.question() || a.data.key == a.question() {
		t.Fatalf("armed: %+v, steps %+v, the answer shown is of %q", *z, a.steps, a.data.key)
	}
	// Another dimension is another question.
	if err := tt.Click("规则"); err != nil {
		t.Fatal(err)
	}
	if z.pending || z.active {
		t.Errorf("after asking for another dimension: %+v", *z)
	}
	for range 8 {
		due := answers
		answers = nil
		for _, fn := range due {
			fn()
		}
		tt.Frame()
	}
	if !zoomIdle(z) || a.data.key != a.question() || a.by() != store.DimRule {
		t.Errorf("with the answers in: %+v, showing %q by %v", *z, a.data.key, a.by())
	}
}

// TestTreemapZoomOut goes back up from the page of a name, by Escape and by
// the breadcrumbs: the level above zooms back out, about its middle, as the
// page was looked into from the list, which keeps no tile for it; and Escape
// collapses a tile expanded in place before it leaves a level.
func TestTreemapZoomOut(t *testing.T) {
	a, tt := openTreemap(t)
	z := &a.mapZoom
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	// zoomedOut is a zoom back out under way to steps choices, about the
	// middle of the level. It runs to rest on its spring, the tile named
	// moving with the level, or, with no tile named, is ended at once.
	zoomedOut := func(when string, steps int, tile string) {
		t.Helper()
		if len(a.steps) != steps || a.mapExp.active() {
			t.Fatalf("%s: steps %+v, expanded %v", when, a.steps, a.mapExp.active())
		}
		if z.pending || !z.active || z.zoomIn || z.origin != zoomCenter || z.targetSteps != steps || len(z.stack) != 0 {
			t.Fatalf("%s: %+v, want a zoom out about the middle to %d choices", when, *z, steps)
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

	// Two levels in, by the list: the hosts of a domain of a group.
	listInto(t, a, tt, "流媒体", "googlevideo.com")
	if a.by() != store.DimHost || !tt.HasText("主机名的份额") {
		t.Fatalf("two levels in: steps %+v by %v", a.steps, a.by())
	}

	// Escape goes back one level.
	escape(tt)
	zoomedOut("Escape", 1, "googlevideo.com")
	if !tt.HasText("域名的份额") {
		t.Errorf("after Escape: %q", tt.Texts())
	}

	// With a tile expanded in place, Escape collapses it and stays.
	expandTile(t, a, tt, "googlevideo.com")
	quietly(a, tt, func() { escape(tt) })
	if a.mapExp.active() || len(a.steps) != 1 || !zoomIdle(z) {
		t.Fatalf("Escape over an expanded tile: expanded %v, steps %+v, zoom %+v", a.mapExp.active(), a.steps, *z)
	}

	// The crumb of a level goes back to it.
	listInto(t, a, tt, "googlevideo.com")
	click("返回策略组：流媒体")
	zoomedOut("the crumb of the level above", 1, "")

	// The first crumb goes back to the top, past the levels between.
	listInto(t, a, tt, "googlevideo.com")
	click("返回排行")
	zoomedOut("the first crumb", 0, "📺 流媒体")
	if !tt.HasText("策略组的份额") || !tt.HasText("全球直连") {
		t.Errorf("back at the top: %q", tt.Texts())
	}

	// The page of the levels expanded in place, each a choice made at once
	// (openPath): its crumbs are those levels, and the button goes back as
	// Escape does.
	nestIn(t, a, tt, "📺 流媒体", "googlevideo.com")
	quietly(a, tt, func() { a.openPath(a.mapExp.frames) })
	if len(a.steps) != 2 || a.steps[0] != (step{store.DimGroup, "📺 流媒体"}) || a.steps[1] != (step{store.DimDomain, "googlevideo.com"}) ||
		a.mapExp.active() || a.form.Rank != rankMap || !zoomIdle(z) {
		t.Fatalf("the page of the levels: steps %+v, expanded %+v, zoom %+v", a.steps, a.mapExp.frames, *z)
	}
	for _, s := range []string{"返回排行", "返回策略组：流媒体"} {
		if _, ok := tt.Find(s); !ok {
			t.Errorf("no crumb %q among %q", s, tt.Texts())
		}
	}
	if !tt.HasText("域名：googlevideo.com") || !tt.HasText("主机名的份额") {
		t.Errorf("the page of the levels: %q", tt.Texts())
	}
	click("返回上一层")
	zoomedOut("the button", 1, "")
	escape(tt)
	zoomedOut("Escape, to the top", 0, "")

	// At the top Escape has nowhere to go.
	escape(tt)
	if len(a.steps) != 0 || z.pending || z.active {
		t.Errorf("Escape at the top: steps %+v, zoom %+v", a.steps, *z)
	}
}

// TestTreemapZoomReducedMotion is the zoom where less motion is asked for:
// the levels change at once, in the frame of the input, and nothing moves.
func TestTreemapZoomReducedMotion(t *testing.T) {
	a, tt := openTreemap(t)
	a.calm = true
	z := &a.mapZoom
	label, _ := tileLabel(t, a, "📺 流媒体")
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// A tile inside expands in place at once, and nothing moves for it.
	if err := tt.Click(childLabel(t, a, "googlevideo.com")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.steps) != 0 || a.mapExp.depth() != 2 || tt.FramePending() || !zoomIdle(z) {
		t.Fatalf("expanded inside at once: steps %+v, levels %+v, frames asked for %v, zoom %+v", a.steps, a.mapExp.frames, tt.FramePending(), *z)
	}
	// The page of the domain, two levels in.
	listInto(t, a, tt, "流媒体", "googlevideo.com")
	if tt.FramePending() {
		t.Error("frames are asked for after looking in with less motion")
	}
	host, _ := tileLabel(t, a, "rr3---sn-abc.googlevideo.com")
	at, ok := tt.Find(host)
	tt.Advance(zoomInSettle)
	tt.Frame()
	if later, _ := tt.Find(host); !ok || later != at {
		t.Errorf("the level moved: %+v, then %+v", at, later)
	}

	escape(tt)
	if len(a.steps) != 1 || z.pending || z.active || z.drawKey != "" {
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

// TestTreemapZoomCleanup is what ends a zoom under way and leaves nothing of
// it: the list, another range, a search, another page, and the window
// closing.
func TestTreemapZoomCleanup(t *testing.T) {
	a, tt := openTreemap(t)
	z := &a.mapZoom
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	// out looks into the streaming group's largest domain from the list, two
	// levels in, and goes back out a level by Escape: it leaves the zoom back
	// out to the group's domains under way.
	out := func() {
		t.Helper()
		quietly(a, tt, func() { a.back(0) })
		listInto(t, a, tt, "流媒体", "googlevideo.com")
		escape(tt)
		tt.Advance(50 * time.Millisecond)
		if len(a.steps) != 1 || !z.active || z.zoomIn || z.origin != zoomCenter || z.drawKey == "" || z.contextKey == "" {
			t.Fatalf("on the way back out: steps %+v, zoom %+v", a.steps, *z)
		}
	}

	// The list has no zoom: it ends the one under way, and coming back to
	// the treemap starts without.
	out()
	click("列表")
	if !zoomIdle(z) || len(a.steps) != 1 {
		t.Errorf("in the list: zoom %+v, steps %+v", *z, a.steps)
	}
	click("树图")
	if !zoomIdle(z) {
		t.Errorf("back in the treemap: %+v", *z)
	}

	// Another range lays the levels out anew.
	out()
	a.rangeName = rangeNames()[range7Days]
	tt.Frame()
	if !zoomIdle(z) || len(a.steps) != 1 {
		t.Errorf("after another range: zoom %+v, steps %+v", *z, a.steps)
	}
	quietly(a, tt, func() { a.rangeName = rangeNames()[rangeToday] })

	// So does a search.
	out()
	click("搜索域名")
	tt.Type("goo")
	tt.Frame()
	if !zoomIdle(z) || a.query != "goo" {
		t.Errorf("after a search for %q: %+v", a.query, *z)
	}

	// Another page leaves the ranking, and its zoom.
	out()
	quietly(a, tt, func() { click("总览") })
	if !zoomIdle(z) || z.contextKey != "" {
		t.Errorf("on another page: %+v", *z)
	}
	quietly(a, tt, func() { click("排行") })

	// The window closing forgets it with what the window showed.
	out()
	a.forget()
	if !zoomIdle(z) || z.contextKey != "" || z.targetKey != "" {
		t.Errorf("after forget: %+v", *z)
	}
	tt.Frame()
	tt.Frame()
	if z.pending || z.active || len(a.steps) != 1 || a.data.key != a.question() {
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

// expKey is the name expanded at the level idx, or "" with none there.
func expKey(a *app, idx int) string {
	if idx < 0 || idx >= a.mapExp.depth() {
		return ""
	}
	return a.mapExp.frames[idx].key
}

// expSub is what shows inside the level idx, or nil with none there.
func expSub(a *app, idx int) *mapData {
	if idx < 0 || idx >= a.mapExp.depth() {
		return nil
	}
	return a.mapExp.frames[idx].sub
}

// booked is traffic of a host booked to the ledger by book: down bytes an
// hour today, of its domain, its own as the public suffixes have it where
// domain is "".
type booked struct {
	kind                       tally.Kind
	host, domain               string
	node, group, rule, process string
	down                       int64
}

// book books flows to the ledger.
func book(t *testing.T, a *app, flows ...booked) {
	t.Helper()
	l := tally.Ledger{}
	today := midnight(testNow)
	for _, f := range flows {
		domain := f.domain
		if domain == "" {
			domain = tally.DomainOf(f.host)
		}
		for _, hour := range []int{9, 13, 14, 15} {
			at := today.Add(time.Duration(hour) * time.Hour)
			k := tally.Key{Hour: at.Unix(), Dims: tally.Dims{Kind: f.kind, Host: f.host, Domain: domain,
				Node: f.node, Group: f.group, Rule: f.rule, Process: f.process}}
			c := l[k]
			c.Download += f.down
			c.Conns++
			l[k] = c
		}
	}
	if err := a.st.Write(`pipe:Sparkle\mihomo`, l); err != nil {
		t.Fatal(err)
	}
}

// streamHost books traffic of another host of googlevideo.com to the ledger,
// down bytes an hour today, through the streaming group's node as the rest.
func streamHost(t *testing.T, a *app, host string, down int64) {
	t.Helper()
	book(t, a, booked{tally.Proxy, host, "", "香港 01", "📺 流媒体", "RuleSet(youtube)", "chrome.exe", down})
}

// tileChroma is how far from gray the element labeled label shows, a tile:
// the spread of the channels of its pixels, on average, 0 for one all gray.
func tileChroma(t *testing.T, tt *ui.Tester, label string) float64 {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok || r.W < 14 || r.H < 14 {
		t.Fatalf("no tile %q to look at: %+v", label, r)
	}
	img := tt.Image()
	k := float32(img.Bounds().Dx()) / 1060
	var sum float64
	const n = 8
	for i := range n {
		for j := range n {
			x := r.X + 4 + (r.W-8)*(float32(i)+0.5)/n
			y := r.Y + 4 + (r.H-8)*(float32(j)+0.5)/n
			c := img.RGBAAt(int(x*k), int(y*k))
			sum += float64(max(c.R, c.G, c.B)) - float64(min(c.R, c.G, c.B))
		}
	}
	return sum / (n * n)
}

// containers is how many expanded containers the window shows.
func containers(tt *ui.Tester) (n int) {
	for _, s := range tt.Texts() {
		if strings.Contains(s, " 已展开，") {
			n++
		}
	}
	return n
}

// containerLabel is the label of the container of the treemap's own tile of
// a name, expanded.
func containerLabel(t *testing.T, a *app, name string) string {
	t.Helper()
	_, bytes := tileLabel(t, a, name)
	return displayName(a.data.by, name) + " 已展开，" + formatBytes(bytes) + "，占 " + formatShare(bytes, a.list.tiles.whole())
}

// restLabel is the label of the tile that stands for the rest of the names
// inside the level idx, those too small to stand apart, as it shows now.
func restLabel(t *testing.T, a *app, tt *ui.Tester, idx int) string {
	t.Helper()
	if m := expSub(a, idx); m != nil {
		for k := range m.kinds {
			items, sum := m.kinds[k], m.rest[k].Bytes
			for n := 1; n <= len(items); n++ {
				sum += items[len(items)-n].Bytes
				label := fmt.Sprintf("其他 %d 个 %s", n+m.rest[k].Rest, formatBytes(sum))
				if _, ok := tt.Find(label); ok {
					return label
				}
			}
		}
	}
	t.Fatalf("no rest of the names inside level %d among %q", idx, tt.Texts())
	return ""
}

// rectArea is the area of r: of a place as shares of its box, its share.
func rectArea(r ui.Rect) float32 { return r.W * r.H }

// nestedFixture is a treemap for the tests of tiles expanded one inside
// another: its levels, and what brings them to rest.
type nestedFixture struct {
	t   *testing.T
	a   *app
	tt  *ui.Tester
	exp *mapExpand
}

func newNested(t *testing.T, setup ...func(a *app)) *nestedFixture {
	t.Helper()
	a, tt := openTreemap(t, setup...)
	return &nestedFixture{t: t, a: a, tt: tt, exp: &a.mapExp}
}

// settle lets what moves come to rest, the pointer clear of the tiles: a
// tile under it keeps its color, and a tip over it takes Escape.
func (f *nestedFixture) settle() {
	f.t.Helper()
	f.tt.Move(0, 0)
	f.tt.Frame()
	f.tt.Advance(expandOpenSettle + 80*time.Millisecond)
	f.tt.Frame()
	if f.tt.FramePending() || len(f.exp.outer.fromRects) != 0 || len(f.exp.inner.fromRects) != 0 {
		f.t.Errorf("at rest: frames asked for %v, outer from %d places, inner from %d", f.tt.FramePending(),
			len(f.exp.outer.fromRects), len(f.exp.inner.fromRects))
	}
}

func (f *nestedFixture) click(label string) {
	f.t.Helper()
	if err := f.tt.Click(label); err != nil {
		f.t.Fatal(err)
	}
	f.settle()
}

func (f *nestedFixture) rightClick(label string) {
	f.t.Helper()
	if err := f.tt.RightClick(label); err != nil {
		f.t.Fatal(err)
	}
	f.settle()
}

func (f *nestedFixture) key(k ui.Key) {
	f.t.Helper()
	f.tt.Move(0, 0)
	f.tt.Frame()
	f.tt.Key(0, k)
	f.settle()
}

// levels checks the tiles expanded, the outermost first, and that they are
// expanded in place: on the page of the groups, with nothing chosen.
func (f *nestedFixture) levels(when string, keys ...string) {
	f.t.Helper()
	if len(f.a.steps) != 0 || f.a.form.Rank != rankMap || !f.tt.HasText("策略组的份额") {
		f.t.Fatalf("%s: the page changed: steps %+v, form %d", when, f.a.steps, f.a.form.Rank)
	}
	got := make([]string, f.exp.depth())
	for i := range got {
		got[i] = expKey(f.a, i)
	}
	if strings.Join(got, " > ") != strings.Join(keys, " > ") {
		f.t.Fatalf("%s: expanded %q, want %q", when, got, keys)
	}
	if _, ok := f.tt.Find("恢复全部比例"); ok != (len(keys) > 0) {
		f.t.Errorf("%s: the button back to the true proportions shows: %v", when, ok)
	}
	// Two containers at the most, however deep.
	if n, want := containers(f.tt), min(len(keys), 2); n != want {
		f.t.Errorf("%s: %d containers, want %d: %q", when, n, want, f.tt.Texts())
	}
}

// shows checks that the window shows each of labels.
func (f *nestedFixture) shows(when string, labels ...string) {
	f.t.Helper()
	for _, s := range labels {
		if _, ok := f.tt.Find(s); !ok {
			f.t.Errorf("%s: no %q among %q", when, s, f.tt.Texts())
		}
	}
}

// hides checks that the window shows none of labels.
func (f *nestedFixture) hides(when string, labels ...string) {
	f.t.Helper()
	for _, s := range labels {
		if _, ok := f.tt.Find(s); ok {
			f.t.Errorf("%s: %q still shows", when, s)
		}
	}
}

// TestTreemapNestedExpand expands a tile inside an expanded tile, in place:
// no page is opened, the outer container takes more of the treemap while the
// treemap's other tiles stay small and gray round it, and inside it the tile
// clicked grows among its own siblings, which shrink and turn gray, with the
// names of the next dimension inside it. Siblings switch at either level,
// the arrows step the deepest, Escape goes back up a level at a time.
func TestTreemapNestedExpand(t *testing.T) {
	f := newNested(t)
	a, tt, exp := f.a, f.tt, f.exp
	const stream, direct, ai = "p:📺 流媒体", "d:🎯 全球直连", "p:🤖 AI 服务"
	streamTile, _ := tileLabel(t, a, "📺 流媒体")
	directTile, _ := tileLabel(t, a, "🎯 全球直连")
	aiTile, _ := tileLabel(t, a, "🤖 AI 服务")
	f.levels("at first")
	base := maps.Clone(exp.outer.lastRects)
	if len(base) < 4 || rectArea(base[stream]) <= 0 || rectArea(base[direct]) <= 0 || rectArea(base[ai]) <= 0 {
		t.Fatalf("the tiles at first: %+v", base)
	}
	colored := tileChroma(t, tt, streamTile)
	if colored < 8 {
		t.Fatalf("a tile in color shows chroma %.1f", colored)
	}

	// 1. A tile of the treemap expands, as before: its domains show inside,
	// and the others recede.
	f.click(directTile)
	f.levels("a tile expanded", "🎯 全球直连")
	one := maps.Clone(exp.outer.lastRects)
	if s := rectArea(one[direct]); s < 0.50 || s > 0.68 {
		t.Errorf("one level: the tile takes %.2f of the treemap, want about %.2f", s, expandTargetShare)
	}
	// It was most of the treemap already: the others give it no more room
	// than it had, and none of them grows.
	for _, id := range []string{stream, ai} {
		if rectArea(one[id]) > rectArea(base[id]) {
			t.Errorf("one level: %s grew: %+v, before %+v", id, one[id], base[id])
		}
	}
	if gray := tileChroma(t, tt, streamTile); 3*gray > colored || exp.outer.dimNow != 1 {
		t.Errorf("one level: the other tiles are not gray: chroma %.1f, before %.1f, receded %v", gray, colored, exp.outer.dimNow)
	}
	baidu, bili := subLabel(t, a, 0, "baidu.com"), subLabel(t, a, 0, "bilibili.com")
	frame := containerLabel(t, a, "🎯 全球直连")
	// Its bar is all its chrome: its name, and the dimension of what is in it.
	f.shows("one level", frame, baidu, bili, "收起 全球直连", "· 按域名")
	f.hides("one level", "查看 全球直连 的明细", "收起", "上一个", "下一个")
	before, _ := tt.Find(frame)
	in1 := maps.Clone(exp.inner.lastRects)
	inColor := tileChroma(t, tt, baidu)
	if rectArea(in1["d:baidu.com"]) <= rectArea(in1["d:bilibili.com"]) || rectArea(in1["d:bilibili.com"]) > 0.4 || exp.inner.dimNow != 0 {
		t.Fatalf("one level: the tiles inside stand at %+v, receded %v", in1, exp.inner.dimNow)
	}

	// 2. A tile inside it expands in place in its turn. The page is the same
	// one; the outer container takes more of the treemap, the treemap's
	// other tiles are smaller still, and gray as they were.
	f.click(bili)
	f.levels("a tile expanded inside it", "🎯 全球直连", "bilibili.com")
	two := maps.Clone(exp.outer.lastRects)
	if s := rectArea(two[direct]); s < 0.70 || s > 0.82 {
		t.Errorf("two levels: the outer tile takes %.2f of the treemap, want about %.2f", s, expandNestedOuterShare)
	}
	for _, id := range []string{stream, ai} {
		if rectArea(two[id]) >= rectArea(one[id]) || rectArea(two[id]) <= 0 {
			t.Errorf("two levels: %s did not shrink further: %+v, with one level %+v", id, two[id], one[id])
		}
	}
	after, _ := tt.Find(frame)
	if after.W*after.H < 1.15*before.W*before.H {
		t.Errorf("two levels: the outer container went from %+v to %+v", before, after)
	}
	if gray := tileChroma(t, tt, streamTile); 3*gray > colored || exp.outer.dimNow != 1 {
		t.Errorf("two levels: the treemap's other tiles are not gray: chroma %.1f of %.1f, receded %v", gray, colored, exp.outer.dimNow)
	}

	// Inside the outer container the tile clicked grew among its own
	// siblings, which shrank and turned gray beside it; the hosts of the
	// domain show in a container of its own, nested in the outer one.
	in2 := maps.Clone(exp.inner.lastRects)
	if s := rectArea(in2["d:bilibili.com"]); s < expandInnerTargetShare-0.04 || s > expandInnerTargetShare+0.12 {
		t.Errorf("two levels: the nested tile takes %.2f of the body, from %.2f, want about %.2f", s, rectArea(in1["d:bilibili.com"]), expandInnerTargetShare)
	}
	if rectArea(in2["d:baidu.com"]) >= rectArea(in1["d:baidu.com"]) || rectArea(in2["d:baidu.com"]) <= 0 {
		t.Errorf("two levels: its sibling did not shrink: %+v, before %+v", in2["d:baidu.com"], in1["d:baidu.com"])
	}
	if gray := tileChroma(t, tt, baidu); inColor < 8 || 3*gray > inColor || exp.inner.dimNow != 1 {
		t.Errorf("two levels: its sibling is not gray: chroma %.1f, before %.1f, receded %v", gray, inColor, exp.inner.dimNow)
	}
	nested := nestedLabel(t, a)
	f.shows("two levels", frame, nested, subLabel(t, a, 1, "www.bilibili.com"), baidu, "回到 全球直连", "收起 bilibili.com",
		"· 按域名", "· 按主机名")
	f.hides("two levels", bili, "收起 全球直连", "查看 全球直连 的明细", "查看 bilibili.com 的明细", "收起", "收起内层",
		"上一个", "下一个", "内层上一个", "内层下一个")
	in, _ := tt.Find(nested)
	if in.W <= 0 || in.X < after.X || in.Y < after.Y || in.X+in.W > after.X+after.W || in.Y+in.H > after.Y+after.H {
		t.Errorf("two levels: the nested container %+v is not inside the outer %+v", in, after)
	}

	// 3. Its gray sibling takes its place, at the same depth.
	f.click(baidu)
	f.levels("the sibling inside", "🎯 全球直连", "baidu.com")
	f.shows("the sibling inside", nestedLabel(t, a), subLabel(t, a, 1, "d.pcs.baidu.com"), bili)
	f.hides("the sibling inside", baidu)
	if s := rectArea(exp.inner.lastRects["d:bilibili.com"]); s >= rectArea(in1["d:bilibili.com"]) || s <= 0 {
		t.Errorf("the tile left takes %.2f of the body, %.2f before any was expanded", s, rectArea(in1["d:bilibili.com"]))
	}
	if got := exp.outer.lastRects[direct]; !rectNear(got, two[direct], 0.002) {
		t.Errorf("the outer tile moved for a sibling inside: %+v, was %+v", got, two[direct])
	}

	// 4. The arrows step the deepest level among its siblings, round their
	// ends, and leave the treemap's own tile alone. (At once: how a sibling
	// takes the place was just seen.)
	a.calm = true
	f.key(ui.KeyRight)
	f.levels("→ with two levels", "🎯 全球直连", "bilibili.com")
	f.key(ui.KeyRight)
	f.levels("→ round the end", "🎯 全球直连", "baidu.com")
	f.key(ui.KeyLeft)
	f.levels("← round the end", "🎯 全球直连", "bilibili.com")
	f.key(ui.KeyLeft)
	f.levels("← with two levels", "🎯 全球直连", "baidu.com")
	a.calm = false

	// 5. A tile inside the nested one expands in place as well: three levels,
	// in two containers. The outer one's bar is the way back up, its body the
	// hosts of the domain, the host clicked expanded there with its rules.
	f.click(subLabel(t, a, 1, "d.pcs.baidu.com"))
	f.levels("three levels", "🎯 全球直连", "baidu.com", "d.pcs.baidu.com")
	f.shows("three levels", frame, "回到 全球直连", "回到 baidu.com", nestedLabel(t, a), "收起 d.pcs.baidu.com",
		subLabel(t, a, 2, "GeoSite(cn)"), "· 按主机名", "· 按规则")
	f.hides("three levels", baidu, bili, "回到 d.pcs.baidu.com", "收起 全球直连", "收起一层", "收起", "收起内层",
		"查看 全球直连 的明细", "查看 baidu.com 的明细", "查看 d.pcs.baidu.com 的明细", "上一个", "下一个")
	if s := rectArea(exp.outer.lastRects[direct]); s < 0.70 || s > 0.82 {
		t.Errorf("three levels: the outer tile takes %.2f of the treemap, want about %.2f", s, expandNestedOuterShare)
	}
	if gray := tileChroma(t, tt, streamTile); 3*gray > colored || exp.outer.dimNow != 1 {
		t.Errorf("three levels: the treemap's other tiles are not gray: chroma %.1f", gray)
	}
	if got := exp.frames[2]; got.dim != store.DimHost || got.subDim != store.DimRule {
		t.Errorf("three levels: the deepest is %+v", got)
	}

	// 6. Escape steps back one level at a time, down to none.
	escape(tt)
	f.settle()
	f.levels("Escape from three", "🎯 全球直连", "baidu.com")
	f.shows("Escape from three", nestedLabel(t, a), subLabel(t, a, 1, "d.pcs.baidu.com"), bili, "回到 全球直连", "收起 baidu.com")
	escape(tt)
	f.settle()
	f.levels("Escape from two", "🎯 全球直连")
	f.shows("Escape from two", baidu, bili, "收起 全球直连")
	// The outer tile gave the room back, and stands where it stood with one
	// level; the tiles inside it are in their true proportions, and in color.
	if got := exp.outer.lastRects[direct]; !rectNear(got, one[direct], 0.002) {
		t.Errorf("back at one level the tile is at %+v, want %+v", got, one[direct])
	}
	for id, want := range in1 {
		if got := exp.inner.lastRects[id]; !rectNear(got, want, 0.004) {
			t.Errorf("back at one level, %s inside is at %+v, want %+v", id, got, want)
		}
	}
	if got := tileChroma(t, tt, baidu); 3*got < 2*inColor || exp.inner.dimNow != 0 {
		t.Errorf("back at one level, the tiles inside are not in color: chroma %.1f of %.1f, receded %v", got, inColor, exp.inner.dimNow)
	}
	escape(tt)
	f.settle()
	f.levels("Escape from one")
	for id, want := range base {
		if got := exp.outer.lastRects[id]; !rectNear(got, want, 0.002) {
			t.Errorf("collapsed, %s is at %+v, want %+v", id, got, want)
		}
	}
	if got := tileChroma(t, tt, streamTile); 3*got < 2*colored || exp.outer.dimNow != 0 {
		t.Errorf("collapsed, the tiles are not in color again: chroma %.1f of %.1f", got, colored)
	}
	// With nothing expanded and nothing chosen, Escape has nothing to do.
	escape(tt)
	f.settle()
	f.levels("Escape at the top")

	// 7. The button over the treemap collapses every level at once. (From
	// here on the levels change at once.)
	a.calm = true
	nestIn(t, a, tt, "🎯 全球直连", "bilibili.com")
	expandChild(t, a, tt, 1, "www.bilibili.com")
	f.click("恢复全部比例")
	f.levels("the true proportions, from three levels")
	if exp.inner.focusID != "" || exp.innerContext != "" || len(exp.leafRects) != 0 {
		t.Errorf("collapsed, the body keeps its motion: %q in %q, %d places", exp.inner.focusID, exp.innerContext, len(exp.leafRects))
	}
	// The outer container's bar is the way back a level at a time: to the
	// tile alone, and then to none.
	nestIn(t, a, tt, "🎯 全球直连", "bilibili.com")
	f.click("回到 全球直连")
	f.levels("the outer bar, from two levels", "🎯 全球直连")
	f.click("收起 全球直连")
	f.levels("the outer bar, from one level")

	// 8. A gray tile of the treemap takes the expansion from two levels: it
	// is expanded alone, with nothing inside it.
	nestIn(t, a, tt, "🎯 全球直连", "bilibili.com")
	f.click(aiTile)
	f.levels("another tile, from two levels", "🤖 AI 服务")
	f.shows("another tile, from two levels", subLabel(t, a, 0, "anthropic.com"), "收起 AI 服务", directTile)
	small := maps.Clone(exp.outer.lastRects)
	if s := rectArea(small[ai]); s < 0.50 || s > 0.62 || s < 4*rectArea(base[ai]) || exp.inner.focusID != "" {
		t.Errorf("another tile: it takes %.2f of the treemap, %.2f at first, with %q expanded inside", s, rectArea(base[ai]), exp.inner.focusID)
	}
	// A small tile takes its room from the others, which shrink.
	for _, id := range []string{stream, direct} {
		if rectArea(small[id]) >= rectArea(base[id]) || rectArea(small[id]) <= 0 {
			t.Errorf("another tile: %s did not shrink: %+v, at first %+v", id, small[id], base[id])
		}
	}

	// 9. With one level the arrows step the treemap's own tile.
	f.key(ui.KeyRight)
	if exp.depth() != 1 || expKey(a, 0) == "🤖 AI 服务" || len(a.steps) != 0 {
		t.Errorf("→ with one level: %+v", exp.frames)
	}
	f.key(ui.KeyLeft)
	f.levels("← with one level", "🤖 AI 服务")
}

// TestTreemapNestedOuterGrows is the outer container making room for a tile
// expanded inside it, and giving it back: the same container, it grows and
// shrinks where it stands on the spring, and is not unfolded anew; the
// treemap's other tiles stay gray throughout. The container nested in it is
// another, and unfolds; so does that of another tile of the treemap.
func TestTreemapNestedOuterGrows(t *testing.T) {
	f := newNested(t)
	a, tt, exp := f.a, f.tt, f.exp
	frame := expandTile(t, a, tt, "🎯 全球直连")
	streamTile, _ := tileLabel(t, a, "📺 流媒体")
	one, _ := tt.Find(frame)
	gray := tileChroma(t, tt, streamTile)
	size := func(r ui.Rect) float32 { return r.W * r.H }

	if err := tt.Click(subLabel(t, a, 0, "bilibili.com")); err != nil {
		t.Fatal(err)
	}
	tt.Move(0, 0)
	tt.Advance(70 * time.Millisecond)
	mid, _ := tt.Find(frame)
	if !tt.FramePending() || len(exp.outer.fromRects) == 0 || len(exp.inner.fromRects) == 0 {
		t.Fatalf("70 ms in: frames asked for %v, outer from %d places, inner from %d", tt.FramePending(), len(exp.outer.fromRects), len(exp.inner.fromRects))
	}
	// The outer one only grows; the nested one is another container, and unfolds.
	if exp.outer.unfold || !exp.outer.opening || exp.outer.animState != exp.outer.focusID+":2" {
		t.Errorf("70 ms in: the outer container unfolds %v, opening %v, as %q", exp.outer.unfold, exp.outer.opening, exp.outer.animState)
	}
	if !exp.inner.unfold || !exp.inner.opening || exp.inner.focusID != "d:bilibili.com" {
		t.Errorf("70 ms in: the nested container unfolds %v, opening %v, of %q", exp.inner.unfold, exp.inner.opening, exp.inner.focusID)
	}
	if exp.outer.dimNow != 1 {
		t.Errorf("70 ms in: the treemap's other tiles came back in color: receded %v", exp.outer.dimNow)
	}
	if got := tileChroma(t, tt, streamTile); got > gray+3 {
		t.Errorf("70 ms in: a tile of the treemap shows chroma %.1f, gray it was %.1f", got, gray)
	}
	// The tiles inside turn gray as the one clicked grows.
	if d := exp.inner.dimNow; d <= 0 || d >= 1 {
		t.Errorf("70 ms in: the tiles inside have receded %v", d)
	}
	f.settle()
	two, _ := tt.Find(frame)
	if !(size(one) < size(mid) && size(mid) < size(two)) {
		t.Errorf("the outer container did not grow where it stands: %+v, then %+v, at rest %+v", one, mid, two)
	}
	if exp.outer.unfold || exp.depth() != 2 || len(a.steps) != 0 {
		t.Errorf("at rest: outer unfolds %v, levels %+v, steps %+v", exp.outer.unfold, exp.frames, a.steps)
	}

	// Back: it shrinks the same way, on the spring that does not overshoot.
	escape(tt)
	tt.Advance(60 * time.Millisecond)
	back, _ := tt.Find(frame)
	if exp.outer.unfold || exp.outer.opening || exp.outer.animState != exp.outer.focusID+":1" || exp.outer.dimNow != 1 {
		t.Errorf("60 ms back: the outer container unfolds %v, opening %v, as %q, the others receded %v",
			exp.outer.unfold, exp.outer.opening, exp.outer.animState, exp.outer.dimNow)
	}
	if got := tileChroma(t, tt, streamTile); got > gray+3 {
		t.Errorf("60 ms back: a tile of the treemap shows chroma %.1f, gray it was %.1f", got, gray)
	}
	f.settle()
	rest, _ := tt.Find(frame)
	if !(size(two) > size(back) && size(back) > size(rest)) || !rectNear(rest, one, 0.5) {
		t.Errorf("the outer container did not shrink back: %+v, then %+v, at rest %+v, at first %+v", two, back, rest, one)
	}

	// A step deeper, and back: the outer container stays as large as it is.
	expandChild(t, a, tt, 0, "baidu.com")
	two, _ = tt.Find(frame)
	if err := tt.Click(subLabel(t, a, 1, "d.pcs.baidu.com")); err != nil {
		t.Fatal(err)
	}
	tt.Move(0, 0)
	tt.Advance(70 * time.Millisecond)
	if at, _ := tt.Find(frame); !rectNear(at, two, 0.5) || len(exp.outer.fromRects) != 0 || exp.outer.dimNow != 1 {
		t.Errorf("a level deeper, 70 ms in: the outer container is at %+v, was %+v, from %d places", at, two, len(exp.outer.fromRects))
	}
	if exp.depth() != 3 || len(exp.inner.fromRects) == 0 || !exp.inner.unfold {
		t.Errorf("a level deeper, 70 ms in: levels %+v, inner from %d places, unfolds %v", exp.frames, len(exp.inner.fromRects), exp.inner.unfold)
	}
	f.settle()
	escape(tt)
	tt.Advance(60 * time.Millisecond)
	// The tile stepped back out of settles into its place: nothing unfolds.
	if at, _ := tt.Find(frame); !rectNear(at, two, 0.5) || len(exp.outer.fromRects) != 0 {
		t.Errorf("back a level, 60 ms in: the outer container is at %+v, was %+v", at, two)
	}
	if exp.depth() != 2 || len(exp.inner.fromRects) == 0 || exp.inner.unfold || exp.inner.focusID != "d:baidu.com" {
		t.Errorf("back a level, 60 ms in: levels %+v, inner from %d places, unfolds %v, of %q", exp.frames, len(exp.inner.fromRects), exp.inner.unfold, exp.inner.focusID)
	}
	f.settle()

	// Another tile of the treemap is another container: that one unfolds.
	if err := tt.Click(streamTile); err != nil {
		t.Fatal(err)
	}
	tt.Advance(60 * time.Millisecond)
	if !exp.outer.unfold || !exp.outer.opening || expKey(a, 0) != "📺 流媒体" || exp.depth() != 1 {
		t.Errorf("another tile: the outer container unfolds %v, opening %v, levels %+v", exp.outer.unfold, exp.outer.opening, exp.frames)
	}
	f.settle()
}

// TestTreemapNestedDeep goes deeper than two levels, as far as there are
// dimensions: two containers at the most, the outer one's bar the way back
// up to any level, siblings switching and stepping at the deepest, and the
// last dimension's tiles left as they are.
func TestTreemapNestedDeep(t *testing.T) {
	f := newNested(t, func(a *app) { streamHost(t, a, "rr1---sn-xyz.googlevideo.com", 60<<20) })
	a, tt, exp := f.a, f.tt, f.exp
	// The levels change at once here: how they move is another test's.
	a.calm = true
	const rr3, rr1 = "rr3---sn-abc.googlevideo.com", "rr1---sn-xyz.googlevideo.com"

	// Three levels, with a sibling at the deepest.
	nestIn(t, a, tt, "📺 流媒体", "googlevideo.com")
	f.shows("two hosts in the domain", subLabel(t, a, 1, rr3), subLabel(t, a, 1, rr1))
	f.click(subLabel(t, a, 1, rr3))
	f.levels("a host of two", "📺 流媒体", "googlevideo.com", rr3)
	f.shows("a host of two", subLabel(t, a, 1, rr1), nestedLabel(t, a), "回到 流媒体", "回到 googlevideo.com")
	f.hides("a host of two", "收起一层", "收起", "收起内层", "上一个", "下一个", "内层上一个", "内层下一个")
	hosts := maps.Clone(exp.inner.lastRects)
	if s := rectArea(hosts["p:"+rr3]); s < expandInnerTargetShare-0.04 || rectArea(hosts["p:"+rr1]) <= 0 {
		t.Errorf("the host takes %.2f of the body, its sibling %+v", s, hosts["p:"+rr1])
	}
	// Its gray sibling takes its place, three levels deep still.
	f.click(subLabel(t, a, 1, rr1))
	f.levels("the sibling host", "📺 流媒体", "googlevideo.com", rr1)
	f.shows("the sibling host", subLabel(t, a, 1, rr3), nestedLabel(t, a))
	if got := rectArea(exp.inner.lastRects["p:"+rr1]); got < expandInnerTargetShare-0.04 || got <= rectArea(hosts["p:"+rr1]) {
		t.Errorf("the sibling host takes %.2f of the body, %.2f as a sibling", got, rectArea(hosts["p:"+rr1]))
	}
	// The arrows step it: no container has steppers of its own.
	f.key(ui.KeyRight)
	f.levels("→ with three levels", "📺 流媒体", "googlevideo.com", rr3)
	f.key(ui.KeyLeft)
	f.levels("← with three levels", "📺 流媒体", "googlevideo.com", rr1)
	// Back at one level they step the treemap's own tile, and round again.
	f.click("回到 流媒体")
	f.levels("the first level of the trail", "📺 流媒体")
	f.key(ui.KeyRight)
	if exp.depth() != 1 || expKey(a, 0) == "📺 流媒体" || len(a.steps) != 0 || containers(tt) != 1 {
		t.Fatalf("→ with one level: %+v, steps %+v", exp.frames, a.steps)
	}
	f.key(ui.KeyLeft)
	f.levels("← with one level", "📺 流媒体")

	// As deep as there are dimensions: a group, a domain of it, a host, the
	// rule, the node, and the processes inside that.
	f.click("恢复全部比例")
	nestIn(t, a, tt, "🎯 全球直连", "baidu.com")
	path := []string{"🎯 全球直连", "baidu.com"}
	for i, name := range []string{"d.pcs.baidu.com", "GeoSite(cn)", "DIRECT"} {
		f.click(subLabel(t, a, i+1, name))
		path = append(path, name)
		f.levels("down to "+name, path...)
	}
	if got := exp.frames[4]; got.dim != store.DimNode || got.subDim != store.DimProcess {
		t.Errorf("five levels: the deepest is %+v", got)
	}
	back := func(i int) string { return "回到 " + exp.frames[i].name }
	detail := func(i int) string { return "查看 " + exp.frames[i].name + " 的明细" }
	// The outer bar is the trail of the levels above the deepest and no more;
	// the nested one names the deepest, and says its tiles are processes.
	f.shows("five levels", back(0), back(1), back(2), back(3), nestedLabel(t, a), "收起 "+exp.frames[4].name, "· 按进程")
	f.hides("five levels", back(4), "收起一层", "收起", "收起内层", detail(0), detail(1), detail(2), detail(3), detail(4))
	// No dimension is left to show inside a process: its tile stays as it is.
	process := subLabel(t, a, 4, "BaiduNetdisk.exe")
	if d, ok := a.nextExpandDim(exp.frames); ok {
		t.Errorf("a dimension is left below the last: %v", d)
	}
	f.click(process)
	f.levels("a tile of the last dimension", path...)
	f.shows("a tile of the last dimension", process)

	// A level of the trail is the deepest again, those below it collapsed.
	f.click(back(2))
	f.levels("a level of the trail", path[:3]...)
	f.click(back(1))
	f.levels("the level above it", path[:2]...)
	f.shows("the level above it", nestedLabel(t, a), "回到 全球直连", subLabel(t, a, 0, "bilibili.com"))
	for _, name := range []string{"d.pcs.baidu.com", "GeoSite(cn)"} {
		f.click(subLabel(t, a, exp.depth()-1, name))
	}
	f.levels("four levels again", path[:4]...)
	// The last of the trail is the level the body shows the names of: a click
	// on it collapses the deepest alone, as Escape does.
	f.click(back(2))
	f.levels("the last level of the trail", path[:3]...)
	f.click(subLabel(t, a, 2, "GeoSite(cn)"))
	f.click(back(0))
	f.levels("the first level of the trail", path[:1]...)
	f.shows("the first level of the trail", subLabel(t, a, 0, "baidu.com"), subLabel(t, a, 0, "bilibili.com"), "收起 全球直连")

	// The last level of the outer bar's trail, the nested container's own
	// bar, and the outer container's bar with two levels: each collapses the
	// deepest level alone.
	expandChild(t, a, tt, 0, "baidu.com")
	expandChild(t, a, tt, 1, "d.pcs.baidu.com")
	f.click("回到 baidu.com")
	f.levels("the last level of the trail, with three levels", path[:2]...)
	expandChild(t, a, tt, 1, "d.pcs.baidu.com")
	f.click("收起 d.pcs.baidu.com")
	f.levels("the nested container's bar, with three levels", path[:2]...)
	f.click("收起 baidu.com")
	f.levels("the nested container's bar, with two levels", path[:1]...)
	expandChild(t, a, tt, 0, "baidu.com")
	f.click("回到 全球直连")
	f.levels("the outer container's bar, with two levels", path[:1]...)

	// A right click inside the container steps back a level, as Escape; on
	// a gray tile of the treemap it collapses everything.
	expandChild(t, a, tt, 0, "baidu.com")
	expandChild(t, a, tt, 1, "d.pcs.baidu.com")
	f.rightClick(subLabel(t, a, 2, "GeoSite(cn)"))
	f.levels("a right click in the nested container", path[:2]...)
	f.rightClick(subLabel(t, a, 0, "bilibili.com"))
	f.levels("a right click on a sibling inside", path[:1]...)
	expandChild(t, a, tt, 0, "baidu.com")
	f.rightClick("收起 baidu.com")
	f.levels("a right click on the nested bar", path[:1]...)
	f.rightClick("收起 全球直连")
	f.levels("a right click on the outer bar, with one level")
	nestIn(t, a, tt, "🎯 全球直连", "baidu.com")
	stream, _ := tileLabel(t, a, "📺 流媒体")
	f.rightClick(stream)
	f.levels("a right click on a tile of the treemap")
}

// TestTreemapNestedSameName expands a host inside the domain of its own
// name: the two are tiles of different layers, each with its own identity,
// and the trail and the containers tell them apart. The domain has another
// host as well, so that its hosts tell its traffic apart and are what shows
// inside it: one host of its own name alone is skipped (loadMapLevel).
func TestTreemapNestedSameName(t *testing.T) {
	f := newNested(t, func(a *app) {
		book(t, a, booked{tally.Proxy, "api.github.com", "", "香港 01", "🚀 节点选择", "RuleSet(github)", "gh.exe", 12 << 20})
	})
	a, tt, exp := f.a, f.tt, f.exp
	deeper := func() {
		t.Helper()
		f.click(subLabel(t, a, 1, "github.com"))
		f.levels("a host of its domain's name", "🚀 节点选择", "github.com", "github.com")
		if exp.frames[1].dim != store.DimDomain || exp.frames[2].dim != store.DimHost {
			t.Fatalf("the levels: %+v", exp.frames)
		}
		f.shows("a host of its domain's name", "回到 节点选择", "回到 github.com", "收起 github.com",
			nestedLabel(t, a), subLabel(t, a, 2, "RuleSet(github)"))
	}
	// On its way: the host goes on from where its tile stood in the domain's
	// container, and the domain settles back from the whole of the body.
	nestIn(t, a, tt, "🚀 节点选择", "github.com")
	if got := exp.frames[1]; got.subDim != store.DimHost || got.skippedHost {
		t.Fatalf("a domain of two hosts shows by %v, skipped its host %v", got.subDim, got.skippedHost)
	}
	f.shows("the hosts of the domain", subLabel(t, a, 1, "github.com"), subLabel(t, a, 1, "api.github.com"), "· 按主机名")
	deeper()
	escape(tt)
	f.settle()
	f.levels("back at the domain", "🚀 节点选择", "github.com")
	f.shows("back at the domain", nestedLabel(t, a), subLabel(t, a, 1, "github.com"), "回到 节点选择")

	// At once: on through the rule, and back, each level its own.
	a.calm = true
	deeper()
	f.click(subLabel(t, a, 2, "RuleSet(github)"))
	f.levels("a rule of the host", "🚀 节点选择", "github.com", "github.com", "RuleSet(github)")
	for n := 3; n >= 0; n-- {
		escape(tt)
		f.settle()
		if exp.depth() != n || len(a.steps) != 0 {
			t.Fatalf("Escape to %d levels: %+v, steps %+v", n, exp.frames, a.steps)
		}
	}
}

// TestTreemapNestedRest clicks the rest of a level, "其他 N 个", in either
// container: the names of that level are in the list, on the page of the
// name they are inside of, and nothing stays expanded or armed.
func TestTreemapNestedRest(t *testing.T) {
	// Another host of the domain, too small to stand apart.
	f := newNested(t, func(a *app) { streamHost(t, a, "rr5---sn-tiny.googlevideo.com", 1<<20) })
	a, tt, exp := f.a, f.tt, f.exp
	a.calm = true
	listed := func(when string, by store.Dim, steps ...step) {
		t.Helper()
		tt.Frame()
		if a.form.Rank != rankList || exp.active() || len(exp.frames) != 0 || !zoomIdle(&a.mapZoom) {
			t.Errorf("%s: form %d, expanded %+v, zoom %+v", when, a.form.Rank, exp.frames, a.mapZoom)
		}
		if len(a.steps) != len(steps) || a.by() != by || a.data.key != a.question() {
			t.Fatalf("%s: steps %+v listed by %v, want %+v by %v", when, a.steps, a.by(), steps, by)
		}
		for i := range steps {
			if a.steps[i] != steps[i] {
				t.Fatalf("%s: steps %+v, want %+v", when, a.steps, steps)
			}
		}
		if _, ok := tt.Find("流量明细"); !ok || containers(tt) != 0 {
			t.Errorf("%s: no table of the names: %q", when, tt.Texts())
		}
		// Back to the treemap of the groups.
		a.form.Rank = rankMap
		a.back(0)
		tt.Frame()
		tt.Frame()
		if len(a.steps) != 0 || exp.active() || !tt.HasText("策略组的份额") {
			t.Fatalf("%s, back at the groups: steps %+v, expanded %+v", when, a.steps, exp.frames)
		}
	}
	group := step{store.DimGroup, "📺 流媒体"}
	domain := step{store.DimDomain, "googlevideo.com"}

	// The rest of the tile's domains, with one level.
	expandTile(t, a, tt, "📺 流媒体")
	domains := restLabel(t, a, tt, 0)
	f.click(domains)
	listed("the rest of one level", store.DimDomain, group)

	// The same tile, beside the nested container: still the tile's domains.
	nestIn(t, a, tt, "📺 流媒体", "googlevideo.com")
	domains, hosts := restLabel(t, a, tt, 0), restLabel(t, a, tt, 1)
	if hosts == domains {
		t.Fatalf("the rests of the two levels say the same: %q", hosts)
	}
	f.click(domains)
	listed("the rest of the outer body, with two levels", store.DimDomain, group)

	// The rest inside the nested container: the hosts of the domain.
	nestIn(t, a, tt, "📺 流媒体", "googlevideo.com")
	f.click(restLabel(t, a, tt, 1))
	listed("the rest of the nested container", store.DimHost, group, domain)

	// Three levels: the outer body shows the hosts, and its rest is theirs.
	nestIn(t, a, tt, "📺 流媒体", "googlevideo.com")
	expandChild(t, a, tt, 1, "rr3---sn-abc.googlevideo.com")
	f.click(restLabel(t, a, tt, 1))
	listed("the rest of the outer body, with three levels", store.DimHost, group, domain)
}

// TestTreemapNestedPathPage is the page of the levels expanded one inside
// another, every one of them a choice made at once, as the rest of the
// deepest opens it: in the list (listPath), as no container has a way to
// the page of its name. Shown as a treemap, its crumbs are those levels, and
// Escape and the crumbs go back up out of it, the level above zooming back
// out about its middle, as the list kept no tile it was looked into from.
func TestTreemapNestedPathPage(t *testing.T) {
	// Rules of the host too small to stand apart: the rest of the nested
	// container with three levels.
	f := newNested(t, func(a *app) {
		book(t, a,
			booked{tally.Direct, "d.pcs.baidu.com", "", "DIRECT", "🎯 全球直连", "DOMAIN,d.pcs.baidu.com", "BaiduNetdisk.exe", 1 << 20},
			booked{tally.Direct, "d.pcs.baidu.com", "", "DIRECT", "🎯 全球直连", "MATCH", "BaiduNetdisk.exe", 1 << 20})
	})
	a, tt, exp := f.a, f.tt, f.exp
	z := &a.mapZoom
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	// out checks a zoom back out under way to steps choices, about the
	// middle of the level, and lets it come to rest.
	out := func(when string, steps int) {
		t.Helper()
		if len(a.steps) != steps || exp.active() {
			t.Fatalf("%s: steps %+v, expanded %+v", when, a.steps, exp.frames)
		}
		if z.pending || !z.active || z.zoomIn || z.origin != zoomCenter || z.targetSteps != steps || len(z.stack) != 0 {
			t.Fatalf("%s: zoom %+v, want one out about the middle to %d choices", when, *z, steps)
		}
		settleZoom(tt)
		tt.Advance(drawInTime)
		tt.Frame()
		if z.active || z.pending || tt.FramePending() || containers(tt) != 0 {
			t.Errorf("%s, at rest: zoom %+v, frames asked for %v", when, *z, tt.FramePending())
		}
	}
	group := step{store.DimGroup, "🎯 全球直连"}
	domain := step{store.DimDomain, "baidu.com"}
	host := step{store.DimHost, "d.pcs.baidu.com"}

	// Three levels, in two containers: neither has a way to a page.
	nestIn(t, a, tt, "🎯 全球直连", "baidu.com")
	expandChild(t, a, tt, 1, "d.pcs.baidu.com")
	f.levels("three levels", "🎯 全球直连", "baidu.com", "d.pcs.baidu.com")
	f.hides("three levels", "查看 全球直连 的明细", "查看 baidu.com 的明细", "查看 d.pcs.baidu.com 的明细")

	// The rest of the deepest: its rules, on the page of the host, with every
	// level a choice made, and no zoom kept on the way in.
	click(restLabel(t, a, tt, 2))
	tt.Frame()
	if a.form.Rank != rankList || exp.active() || !zoomIdle(z) || a.by() != store.DimRule {
		t.Fatalf("the rest of the deepest: form %d, expanded %+v, zoom %+v, by %v", a.form.Rank, exp.frames, *z, a.by())
	}
	if len(a.steps) != 3 || a.steps[0] != group || a.steps[1] != domain || a.steps[2] != host {
		t.Fatalf("the rest of the deepest: steps %+v", a.steps)
	}
	quietly(a, tt, func() { click("树图") })
	if !tt.HasText("规则的份额") || exp.active() || !zoomIdle(z) || a.data.key != a.question() {
		t.Fatalf("the page as a treemap: %q, expanded %+v, zoom %+v", tt.Texts(), exp.frames, *z)
	}
	// Its crumbs are the levels that were expanded.
	f.shows("the crumbs of the page", "返回排行", "返回策略组：全球直连", "返回域名：baidu.com")
	if !tt.HasText("主机名：d.pcs.baidu.com") {
		t.Errorf("the crumbs of the page: %q", tt.Texts())
	}

	// Escape goes up a level, zooming out about its middle.
	escape(tt)
	out("Escape", 2)
	if a.by() != store.DimHost || !tt.HasText("主机名的份额") {
		t.Errorf("after Escape: by %v, %q", a.by(), tt.Texts())
	}
	// The first crumb goes back to the top, past the level between.
	click("返回排行")
	out("the first crumb", 0)
	f.levels("back at the groups")
}

// TestTreemapNestedReducedMotion is the nested expansion where less motion
// is asked for: every level shows at once, at rest, and asks for no frame.
func TestTreemapNestedReducedMotion(t *testing.T) {
	f := newNested(t)
	a, tt, exp := f.a, f.tt, f.exp
	a.calm = true
	// rests checks that the levels are as said in the frame of the input,
	// and that nothing of them moves afterwards.
	rests := func(when string, keys ...string) {
		t.Helper()
		tt.Move(0, 0)
		tt.Frame()
		f.levels(when, keys...)
		if tt.FramePending() || len(exp.outer.fromRects) != 0 || len(exp.inner.fromRects) != 0 {
			t.Errorf("%s: frames asked for %v, outer from %d places, inner from %d", when, tt.FramePending(), len(exp.outer.fromRects), len(exp.inner.fromRects))
		}
		outer, inner := maps.Clone(exp.outer.lastRects), maps.Clone(exp.inner.lastRects)
		texts := tt.Texts()
		at := make([]ui.Rect, len(texts))
		for i, s := range texts {
			at[i], _ = tt.Find(s)
		}
		tt.Advance(expandOpenSettle + expandSweepTime)
		tt.Frame()
		for i, s := range tt.Texts() {
			if r, _ := tt.Find(s); i >= len(texts) || s != texts[i] || r != at[i] {
				t.Fatalf("%s: %q moved after the frame of the input", when, s)
			}
		}
		if !maps.Equal(outer, exp.outer.lastRects) || !maps.Equal(inner, exp.inner.lastRects) {
			t.Errorf("%s: the tiles moved after the frame of the input", when)
		}
	}
	press := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	const direct = "d:🎯 全球直连"
	directTile, _ := tileLabel(t, a, "🎯 全球直连")
	press(directTile)
	rests("one level", "🎯 全球直连")
	if s := rectArea(exp.outer.lastRects[direct]); s < 0.50 || s > 0.68 {
		t.Errorf("one level: it takes %.2f of the treemap", s)
	}
	press(subLabel(t, a, 0, "bilibili.com"))
	rests("two levels", "🎯 全球直连", "bilibili.com")
	if s := rectArea(exp.outer.lastRects[direct]); s < 0.70 || s > 0.82 {
		t.Errorf("two levels: the outer tile takes %.2f of the treemap", s)
	}
	if s := rectArea(exp.inner.lastRects["d:bilibili.com"]); s < expandInnerTargetShare-0.04 || exp.inner.dimNow != 1 || exp.outer.dimNow != 1 {
		t.Errorf("two levels: the nested tile takes %.2f of the body, the others receded %v inside, %v outside", s, exp.inner.dimNow, exp.outer.dimNow)
	}
	press(subLabel(t, a, 0, "baidu.com"))
	rests("its sibling", "🎯 全球直连", "baidu.com")
	press(subLabel(t, a, 1, "d.pcs.baidu.com"))
	rests("three levels", "🎯 全球直连", "baidu.com", "d.pcs.baidu.com")
	tt.Key(0, ui.KeyEscape)
	rests("Escape from three", "🎯 全球直连", "baidu.com")
	tt.Key(0, ui.KeyRight)
	rests("→", "🎯 全球直连", "bilibili.com")
	tt.Key(0, ui.KeyEscape)
	rests("Escape from two", "🎯 全球直连")
	tt.Key(0, ui.KeyEscape)
	rests("Escape from one")

	// Windows asking for less motion does as the setting here.
	a.calm = false
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	press(directTile)
	rests("one level, as Windows asks", "🎯 全球直连")
	press(subLabel(t, a, 0, "bilibili.com"))
	rests("two levels, as Windows asks", "🎯 全球直连", "bilibili.com")
	press(subLabel(t, a, 1, "www.bilibili.com"))
	rests("three levels, as Windows asks", "🎯 全球直连", "bilibili.com", "www.bilibili.com")
	press("恢复全部比例")
	rests("collapsed, as Windows asks")
}

// TestTreemapNestedCleanup is what ends the nested expansion and leaves
// nothing of it: the list, another range, a search, another dimension,
// another page, the window closing; and the answers that come for a level
// that is no longer the one that asked.
func TestTreemapNestedCleanup(t *testing.T) {
	f := newNested(t)
	a, tt, exp := f.a, f.tt, f.exp
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	// deep expands three levels in place, at once, from the top.
	deep := func() {
		t.Helper()
		nestIn(t, a, tt, "🎯 全球直连", "baidu.com")
		expandChild(t, a, tt, 1, "d.pcs.baidu.com")
		if exp.innerContext == "" || exp.inner.focusID == "" || len(exp.leafRects) == 0 || exp.leafContext == "" {
			t.Fatalf("three levels: the body is of %q, %q expanded, %d places kept of %q", exp.innerContext, exp.inner.focusID, len(exp.leafRects), exp.leafContext)
		}
	}
	// gone is that nothing is left of the expansion, in the state or shown.
	gone := func(when string) {
		t.Helper()
		if exp.active() || len(exp.frames) != 0 || exp.innerContext != "" || exp.inner.focusID != "" || len(exp.inner.fromRects) != 0 ||
			len(exp.inner.lastRects) != 0 || len(exp.leafRects) != 0 || exp.leafContext != "" || exp.seedFill {
			t.Errorf("%s: left of the expansion: %+v", when, *exp)
		}
		if n := containers(tt); n != 0 || tt.HasText("恢复全部比例") {
			t.Errorf("%s: %d containers show: %q", when, n, tt.Texts())
		}
	}

	// The list has no tiles to expand; back in the treemap none is expanded.
	deep()
	click("列表")
	gone("in the list")
	if len(a.steps) != 0 {
		t.Errorf("in the list: steps %+v", a.steps)
	}
	click("树图")
	tt.Frame()
	gone("back in the treemap")

	// Another range is another answer: its tiles are others.
	deep()
	quietly(a, tt, func() { a.rangeName = rangeNames()[range7Days] })
	gone("after another range")
	quietly(a, tt, func() { a.rangeName = rangeNames()[rangeToday] })
	gone("back in the range")

	// So is a search, and what is found can be expanded in its turn.
	deep()
	click("搜索策略组")
	tt.Type("直连")
	tt.Frame()
	gone("after a search")
	if a.query != "直连" {
		t.Fatalf("searching %q", a.query)
	}
	nestIn(t, a, tt, "🎯 全球直连", "bilibili.com")
	quietly(a, tt, func() { a.query = "" })
	gone("after the search is emptied")

	// Another dimension lists other names.
	deep()
	quietly(a, tt, func() { click("规则") })
	gone("after another dimension")
	quietly(a, tt, func() { click("策略组") })
	gone("back at the groups")

	// Another page leaves the ranking, and coming back starts with none.
	deep()
	quietly(a, tt, func() { click("总览") })
	if exp.active() || exp.contextKey != "" {
		t.Errorf("on another page: %+v", *exp)
	}
	quietly(a, tt, func() { click("排行") })
	gone("back from another page")
	if a.form.Rank != rankMap || len(a.steps) != 0 {
		t.Fatalf("back from another page: form %d, steps %+v", a.form.Rank, a.steps)
	}

	// The window closing forgets it with what the window showed, at once.
	deep()
	a.forget()
	if exp.active() || exp.contextKey != "" || exp.innerContext != "" || len(exp.outer.lastRects) != 0 || len(exp.leafRects) != 0 {
		t.Errorf("after forget: %+v", *exp)
	}
	tt.Frame()
	tt.Frame()
	gone("the window open again")
	if a.data.key != a.question() {
		t.Errorf("the window open again shows %q", a.data.key)
	}

	// The answers come when the test hands them over, as from a goroutine.
	var answers []func()
	a.update = func(fn func()) { answers = append(answers, fn) }
	deliver := func() {
		t.Helper()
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
	a.calm = true
	direct, _ := tileLabel(t, a, "🎯 全球直连")
	stream, _ := tileLabel(t, a, "📺 流媒体")
	// A tile waits for what is inside it, and says so.
	click(direct)
	tt.Frame()
	if exp.depth() != 1 || !exp.frames[0].loading || exp.frames[0].sub != nil || !tt.HasText("正在读取域名") {
		t.Fatalf("waiting for the domains: %+v, %q", exp.frames, tt.Texts())
	}
	// Another tile meanwhile: the first answer is not its own.
	click(stream)
	tt.Frame()
	if len(answers) != 2 || expKey(a, 0) != "📺 流媒体" || !exp.frames[0].loading {
		t.Fatalf("another tile meanwhile: %d answers due, %+v", len(answers), exp.frames)
	}
	first := answers[0]
	answers = answers[1:]
	first()
	tt.Frame()
	if exp.frames[0].sub != nil || !exp.frames[0].loading {
		t.Errorf("the answer for the tile left was taken: %+v", exp.frames[0])
	}
	deliver()
	if exp.frames[0].loading || exp.frames[0].sub == nil || !tt.HasText("googlevideo.com") {
		t.Fatalf("its own answer: %+v, %q", exp.frames[0], tt.Texts())
	}
	// A tile inside waits likewise, in its own container; collapsed before
	// its answer comes, the answer is no one's.
	click(subLabel(t, a, 0, "googlevideo.com"))
	tt.Frame()
	if exp.depth() != 2 || !exp.frames[1].loading || exp.frames[1].sub != nil || !tt.HasText("正在读取主机名") || len(a.steps) != 0 {
		t.Fatalf("waiting for the hosts: %+v, %q", exp.frames, tt.Texts())
	}
	tt.Move(0, 0)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	deliver()
	if exp.depth() != 1 || exp.frames[0].sub == nil || exp.frames[0].loading {
		t.Errorf("an answer for a level collapsed: %+v", exp.frames)
	}
	// Expanded again, it asks again and is answered.
	click(subLabel(t, a, 0, "googlevideo.com"))
	deliver()
	if exp.depth() != 2 || exp.frames[1].sub == nil || exp.frames[1].loading || !tt.HasText("rr3---sn-abc.googlevideo.com") {
		t.Errorf("expanded again: %+v", exp.frames)
	}
	// Answers that come after everything is collapsed find no level.
	click(subLabel(t, a, 1, "rr3---sn-abc.googlevideo.com"))
	tt.Frame()
	if exp.depth() != 3 || !exp.frames[2].loading {
		t.Fatalf("waiting for the rules: %+v", exp.frames)
	}
	click("恢复全部比例")
	deliver()
	tt.Frame()
	gone("answers after everything is collapsed")
}

// TestTreemapNestedOnDrilledPage expands tiles one inside another on the
// page of a name looked into, from the list, as the treemap's containers
// have no way to it: the dimensions left below it are what shows inside
// them, and Escape collapses them a level at a time before it steps back up
// a level of the page, zooming out about its middle, as the list kept no
// tile it was looked into from.
func TestTreemapNestedOnDrilledPage(t *testing.T) {
	a, tt := openTreemap(t)
	exp, z := &a.mapExp, &a.mapZoom
	// The page of the streaming group, from the list, at once.
	listInto(t, a, tt, "流媒体")
	page := step{store.DimGroup, "📺 流媒体"}
	on := func(when string, keys ...string) {
		t.Helper()
		if len(a.steps) != 1 || a.steps[0] != page || a.by() != store.DimDomain || !tt.HasText("域名的份额") {
			t.Fatalf("%s: the page changed: steps %+v by %v", when, a.steps, a.by())
		}
		got := make([]string, exp.depth())
		for i := range got {
			got[i] = expKey(a, i)
		}
		if strings.Join(got, " > ") != strings.Join(keys, " > ") || containers(tt) != min(len(keys), 2) {
			t.Fatalf("%s: expanded %q in %d containers, want %q", when, got, containers(tt), keys)
		}
	}
	on("the page of the group")

	// A domain, a host inside it, and the rule inside that: the group is
	// chosen already, and is not among them.
	const domain, host, rule = "googlevideo.com", "rr3---sn-abc.googlevideo.com", "RuleSet(youtube)"
	expandTile(t, a, tt, domain)
	expandChild(t, a, tt, 0, host)
	on("a host in its domain", domain, host)
	expandChild(t, a, tt, 1, rule)
	on("the rule of the host", domain, host, rule)
	if got := exp.frames; got[0].dim != store.DimDomain || got[1].dim != store.DimHost || got[2].dim != store.DimRule || got[2].subDim != store.DimNode {
		t.Errorf("the levels: %+v", got)
	}
	if _, ok := tt.Find("回到 " + host); !ok {
		t.Errorf("no trail back to the host: %q", tt.Texts())
	}

	// Escape: a level at a time, with no zoom meanwhile.
	for n := 2; n >= 0; n-- {
		escape(tt)
		tt.Advance(expandOpenSettle + 80*time.Millisecond)
		tt.Frame()
		on("Escape", []string{domain, host, rule}[:n]...)
		if !zoomIdle(z) {
			t.Fatalf("Escape to %d levels: zoom %+v", n, *z)
		}
	}
	// With none expanded it steps back up a level of the page, zooming out
	// about its middle.
	escape(tt)
	if len(a.steps) != 0 || exp.active() || !z.active || z.zoomIn || len(z.stack) != 0 || z.origin != zoomCenter {
		t.Errorf("Escape with none expanded: steps %+v, expanded %+v, zoom %+v", a.steps, exp.frames, *z)
	}
	settleZoom(tt)
	if z.active || !tt.HasText("策略组的份额") {
		t.Errorf("back at the groups: zoom %+v", *z)
	}
}

// TestTreemapZeroChromeButtons is the Minimal Depth Chrome of the expanded
// containers: no button in a container's bar but the bar itself, flush left
// and from one end of it to the other, which says what a click on it does
// at its far end under the pointer alone; no way to a page of details; the
// outer container receding behind the nested one; and the bar, Escape, the
// arrows and the button over the treemap the ways about.
func TestTreemapZeroChromeButtons(t *testing.T) {
	f := newNested(t)
	a, tt, exp := f.a, f.tt, f.exp
	a.calm = true
	directTile, directBytes := tileLabel(t, a, "🎯 全球直连")
	frame := containerLabel(t, a, "🎯 全球直连")
	// The buttons the containers had: none of them is left.
	gone := []string{"上一个", "下一个", "内层上一个", "内层下一个", "收起一层", "收起", "收起内层"}
	// noDetail checks that nothing the window shows speaks of a page of details.
	noDetail := func(when string) {
		t.Helper()
		for _, s := range tt.Texts() {
			if strings.Contains(s, "明细") {
				t.Errorf("%s: %q shows", when, s)
			}
		}
	}
	// bar checks the bar of the container labeled frame, of the measures ch:
	// the buttons in it are heads and no other, and one alone stretches from
	// its padding at the left to its padding at the right, as high as the bar
	// less a little. It returns the box of the first.
	bar := func(when, frame string, ch *expandChrome, heads ...string) ui.Rect {
		t.Helper()
		fr, ok := tt.Find(frame)
		if !ok {
			t.Fatalf("%s: no container %q among %q", when, frame, tt.Texts())
		}
		strip := ui.Rect{X: fr.X, Y: fr.Y, W: fr.W, H: ch.frameBorder + ch.headerH}
		var names []string
		var boxes []ui.Rect
		for _, n := range tt.AccessAll() {
			b := n.Bounds
			if n.Role != ui.RoleButton || b.W <= 0 || b.X < strip.X-0.5 || b.Y < strip.Y-0.5 ||
				b.X+b.W > strip.X+strip.W+0.5 || b.Y+b.H > strip.Y+strip.H+0.5 {
				continue
			}
			names = append(names, n.Name)
			boxes = append(boxes, b)
		}
		if strings.Join(names, " | ") != strings.Join(heads, " | ") {
			t.Fatalf("%s: the buttons in the bar of %q are %q, want %q", when, frame, names, heads)
		}
		b := boxes[0]
		near := func(x, y float32) bool { return math.Abs(float64(x-y)) <= 1 }
		if !near(b.X-fr.X, ch.frameBorder+ch.barL) || !near(b.H, ch.headerH-2) {
			t.Errorf("%s: the bar's button %+v in the container %+v: not flush left, or not slim", when, b, fr)
		}
		if len(heads) == 1 && !near(fr.X+fr.W-(b.X+b.W), ch.frameBorder+ch.barR) {
			t.Errorf("%s: the bar's button %+v does not reach the right of the container %+v", when, b, fr)
		}
		return b
	}
	// cue checks that the bar's button at r says cue at its far end while the
	// pointer is over it, and at no other time.
	cue := func(when string, r ui.Rect, cue string) {
		t.Helper()
		if _, ok := tt.Find(cue); ok {
			t.Errorf("%s: %q shows with the pointer away", when, cue)
		}
		tt.Move(r.X+r.W/3, r.Y+r.H/2)
		tt.Frame()
		if at, ok := tt.Find(cue); !ok || math.Abs(float64(at.X+at.W-(r.X+r.W-4))) > 1.5 {
			t.Errorf("%s: under the pointer, %q at %+v, want it at the right of %+v", when, cue, at, r)
		}
		tt.Move(0, 0)
		tt.Frame()
		if _, ok := tt.Find(cue); ok {
			t.Errorf("%s: %q still shows with the pointer gone", when, cue)
		}
	}

	// 1. One level: its bar is one button, which names it from the left.
	f.click(directTile)
	f.levels("one level", "🎯 全球直连")
	noDetail("one level")
	f.hides("one level", gone...)
	head := bar("one level", frame, &outerChrome, "收起 全球直连")
	cue("one level", head, "收起")
	f.shows("one level", "· 按域名")
	// What it says reads from the left: the far right is left to the cue.
	if at, ok := tt.Find("· " + formatBytes(directBytes)); !ok || at.X < head.X+20 || at.X+at.W > head.X+head.W/2 {
		t.Errorf("one level: its traffic at %+v in a bar at %+v", at, head)
	}
	// Its body stands close under the bar, inside the frame's padding: as
	// body says, and as its tiles, each in its cell of half gaps, are laid
	// out in.
	fr, _ := tt.Find(frame)
	top, left, right, bottom := float32(math.MaxFloat32), float32(math.MaxFloat32), float32(0), float32(0)
	for _, key := range []string{"baidu.com", "bilibili.com"} {
		r, ok := tt.Find(subLabel(t, a, 0, key))
		if !ok {
			t.Fatalf("one level: no tile of %q", key)
		}
		top, left = min(top, r.Y), min(left, r.X)
		right, bottom = max(right, r.X+r.W), max(bottom, r.Y+r.H)
	}
	in := outerChrome.body(ui.Rect{X: fr.X - mapGap/2, Y: fr.Y - mapGap/2, W: fr.W + mapGap, H: fr.H + mapGap})
	if !rectNear(ui.Rect{X: left, Y: top, W: right - left, H: bottom - top}, in, 1) {
		t.Errorf("one level: the tiles inside span %v..%v by %v..%v, want %+v in the container %+v", left, right, top, bottom, in, fr)
	}
	if d := top - fr.Y; math.Abs(float64(d-(outerChrome.frameBorder+outerChrome.headerH+expandBodyTop))) > 1 {
		t.Errorf("one level: the cells of the tiles start %v under the top of their container", d)
	}

	// 2. Two levels: one button in each bar. The outer one's goes back to it
	// alone, and says so under the pointer.
	f.click(subLabel(t, a, 0, "bilibili.com"))
	f.levels("two levels", "🎯 全球直连", "bilibili.com")
	nested := nestedLabel(t, a)
	noDetail("two levels")
	f.hides("two levels", gone...)
	outer := bar("two levels, outer", frame, &outerChrome, "回到 全球直连")
	inner := bar("two levels, nested", nested, &innerChrome, "收起 bilibili.com")
	cue("two levels, outer", outer, "收起内层")
	cue("two levels, nested", inner, "收起")
	f.shows("two levels", "· 按域名", "· 按主机名")

	// 3. Three levels: the outer bar is the trail and no more.
	f.click(subLabel(t, a, 1, "www.bilibili.com"))
	f.levels("three levels", "🎯 全球直连", "bilibili.com", "www.bilibili.com")
	noDetail("three levels")
	f.hides("three levels", gone...)
	bar("three levels, outer", frame, &outerChrome, "回到 全球直连", "回到 bilibili.com")
	bar("three levels, nested", nestedLabel(t, a), &innerChrome, "收起 www.bilibili.com")

	// 4. The bars collapse a level at a time: the nested one's, the outer
	// one's back to it alone, and then that of the tile alone.
	f.click("收起 www.bilibili.com")
	f.levels("the nested bar, from three", "🎯 全球直连", "bilibili.com")
	f.click("回到 全球直连")
	f.levels("the outer bar, from two", "🎯 全球直连")
	f.click("收起 全球直连")
	f.levels("the outer bar, from one")

	// 5. The button over the treemap collapses every level at once.
	nestIn(t, a, tt, "🎯 全球直连", "bilibili.com")
	expandChild(t, a, tt, 1, "www.bilibili.com")
	f.click("恢复全部比例")
	f.levels("the true proportions")

	// 6. The arrows step: the treemap's tile with one level, the deepest
	// with two, round and back; Escape goes back up.
	f.click(directTile)
	f.key(ui.KeyRight)
	if exp.depth() != 1 || expKey(a, 0) == "🎯 全球直连" || len(a.steps) != 0 {
		t.Errorf("→ with one level: %+v", exp.frames)
	}
	f.key(ui.KeyLeft)
	f.levels("← with one level", "🎯 全球直连")
	expandChild(t, a, tt, 0, "bilibili.com")
	f.key(ui.KeyRight)
	f.levels("→ with two levels", "🎯 全球直连", "baidu.com")
	f.key(ui.KeyLeft)
	f.levels("← with two levels", "🎯 全球直连", "bilibili.com")
	f.key(ui.KeyEscape)
	f.levels("Escape from two", "🎯 全球直连")
	f.key(ui.KeyEscape)
	f.levels("Escape from one")

	// 7. Depth: the outer container behind a nested one is fog, its rim and
	// its shadow of no color; the nested one is the bright surface, a clean
	// card by day; one looked into alone is in its tile's color.
	for _, l := range []*look{&lightLook, &darkLook} {
		color := l.proxy
		// Gray, or as near as a cool shade of it is.
		gray := func(c ui.Color) bool { return max(c.R, c.G, c.B)-min(c.R, c.G, c.B) <= 10 }
		bg, rim, shadows := (&expandedSpec{color: color, receded: true}).surface(l)
		if rim != l.line || bg == l.surface {
			t.Errorf("dark %v: the outer container behind a nested one is %+v, rimmed %+v", l.dark, bg, rim)
		}
		for _, sh := range shadows {
			if sh.color.A > 0 && !gray(sh.color) {
				t.Errorf("dark %v: the outer container behind a nested one casts a shadow in color: %+v", l.dark, sh.color)
			}
		}
		nbg, nrim, _ := (&expandedSpec{color: color, elevated: true}).surface(l)
		if (!l.dark && nbg != l.surface) || nrim == l.line || nrim.A == 0 {
			t.Errorf("dark %v: the nested container is %+v, rimmed %+v", l.dark, nbg, nrim)
		}
		obg, orim, oshadows := (&expandedSpec{color: color}).surface(l)
		if obg == bg || obg == l.surface || orim == l.line || oshadows[0].color.A == 0 || gray(oshadows[0].color) {
			t.Errorf("dark %v: the container looked into alone is %+v, rimmed %+v, casting %+v", l.dark, obg, orim, oshadows)
		}
	}
}

// TestTreemapAutoSkipIdenticalHost is a domain whose hosts come to one host
// of its own name: it shows the next dimension that tells its traffic apart
// instead, processes where they have names, else rules, and says so in its
// bar; a domain with one host of another name shows that host. Below it,
// hosts are not gone back to, and the level, once read, is not read again.
func TestTreemapAutoSkipIdenticalHost(t *testing.T) {
	const cloud, noProc = "daily-cloudcode-pa.googleapis.com", "no-proc.example.com"
	f := newNested(t, func(a *app) {
		ai := func(host, domain, rule, process string, down int64) booked {
			return booked{tally.Proxy, host, domain, "美国 02", "🤖 AI 服务", rule, process, down}
		}
		book(t, a,
			ai(cloud, "", "RuleSet(google)", "Antigravity.exe", 40<<20),
			ai(cloud, "", "RuleSet(google)", "Code.exe", 16<<20),
			// Processes too small to stand apart, the rest of them wide enough
			// to keep the others whole.
			ai(cloud, "", "RuleSet(google)", "tiny-a.exe", 768<<10),
			ai(cloud, "", "RuleSet(google)", "tiny-b.exe", 768<<10),
			ai(cloud, "", "RuleSet(google)", "tiny-c.exe", 768<<10),
			ai(cloud, "", "RuleSet(google)", "tiny-d.exe", 768<<10),
			// A host booked as its own domain, with no process told.
			ai(noProc, noProc, "DOMAIN-SUFFIX,example.com", "", 24<<20))
	})
	a, tt, exp := f.a, f.tt, f.exp
	// The levels change at once: how they move is other tests'.
	a.calm = true
	if d := tally.DomainOf(cloud); d != cloud {
		t.Fatalf("%q is of the domain %q", cloud, d)
	}
	aiTile, _ := tileLabel(t, a, "🤖 AI 服务")

	// The answers come when the test hands them over, as from a goroutine.
	var answers []func()
	a.update = func(fn func()) { answers = append(answers, fn) }
	deliver := func() {
		t.Helper()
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
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		deliver()
		f.settle()
	}
	// keys is the names that show inside the level idx.
	keys := func(idx int) map[string]bool {
		out := map[string]bool{}
		if m := expSub(a, idx); m != nil {
			for k := range m.kinds {
				for _, it := range m.kinds[k] {
					out[it.Key] = true
				}
			}
		}
		return out
	}
	// still checks that the levels, read, ask for nothing more: frames go
	// on, and asked again, the levels are of the answers they have.
	still := func(when string) {
		t.Helper()
		for idx := range exp.frames {
			if lvl := &exp.frames[idx]; lvl.loading || lvl.loadedKey != exp.wantKey(idx) {
				t.Errorf("%s: level %d is read as %q, loading %v, wants %q", when, idx, lvl.loadedKey, lvl.loading, exp.wantKey(idx))
			}
		}
		for range 3 {
			tt.Frame()
		}
		a.loadMapSub()
		if len(answers) != 0 || tt.FramePending() {
			t.Errorf("%s: read again: %d answers due, frames asked for %v", when, len(answers), tt.FramePending())
		}
		answers = nil
	}
	// level checks the deepest level: the name, what shows inside it, and
	// whether its host was skipped.
	level := func(when, key string, by store.Dim, skipped bool) {
		t.Helper()
		lvl := &exp.frames[exp.depth()-1]
		if lvl.key != key || lvl.dim != store.DimDomain || lvl.subDim != by || lvl.skippedHost != skipped || lvl.sub == nil {
			t.Fatalf("%s: the deepest level is %+v, want %q by %v, skipped %v", when, *lvl, key, by, skipped)
		}
		if skipped && keys(exp.depth() - 1)[key] {
			t.Errorf("%s: %q shows inside itself", when, key)
		}
	}

	// 1. The domain asks for its hosts, and finds the one of its own name:
	// its processes show in its place.
	click(aiTile)
	f.levels("the group", "🤖 AI 服务")
	if err := tt.Click(subLabel(t, a, 0, cloud)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if lvl := &exp.frames[1]; !lvl.loading || lvl.subDim != store.DimHost || lvl.skippedHost || !tt.HasText("正在读取主机名") {
		t.Fatalf("waiting for the hosts: %+v", *lvl)
	}
	deliver()
	f.settle()
	f.levels("the domain of one host of its name", "🤖 AI 服务", cloud)
	level("the domain of one host of its name", cloud, store.DimProcess, true)
	f.shows("the domain of one host of its name", nestedLabel(t, a), subLabel(t, a, 1, "Antigravity.exe"), subLabel(t, a, 1, "Code.exe"), "· 按进程")
	if got := keys(1); !got["Antigravity.exe"] || !got["Code.exe"] {
		t.Errorf("the processes of the domain: %v", got)
	}
	still("the domain of one host of its name")

	// 2. Below it no host is gone back to: down to the rules and the nodes,
	// and with those no dimension is left.
	if d, ok := a.nextExpandDim(exp.frames); !ok || d != store.DimRule {
		t.Errorf("below the domain: %v, %v, want the rules", d, ok)
	}
	click(subLabel(t, a, 1, "Antigravity.exe"))
	click(subLabel(t, a, 2, "RuleSet(google)"))
	f.levels("down to the rule", "🤖 AI 服务", cloud, "Antigravity.exe", "RuleSet(google)")
	if got := exp.frames[3]; got.dim != store.DimRule || got.subDim != store.DimNode {
		t.Errorf("down to the rule: the deepest is %+v", got)
	}
	if d, ok := a.nextExpandDim(exp.frames); ok {
		t.Errorf("below the node a dimension is left: %v", d)
	}
	click(subLabel(t, a, 3, "美国 02"))
	f.levels("a node with no dimension left", "🤖 AI 服务", cloud, "Antigravity.exe", "RuleSet(google)")
	still("four levels")

	// 3. A domain of one host of another name shows that host.
	click("回到 AI 服务")
	f.levels("back at the group", "🤖 AI 服务")
	click(subLabel(t, a, 0, "anthropic.com"))
	level("a host of another name", "anthropic.com", store.DimHost, false)
	f.shows("a host of another name", subLabel(t, a, 1, "api.anthropic.com"), "· 按主机名")
	still("a host of another name")

	// 4. A sibling asks for its hosts again, as the one before it would:
	// skipped for processes, or, with none named, for rules.
	click(subLabel(t, a, 0, cloud))
	level("the sibling of one host of its name", cloud, store.DimProcess, true)
	click(subLabel(t, a, 0, noProc))
	level("one host of its name, no process", noProc, store.DimRule, true)
	f.shows("one host of its name, no process", subLabel(t, a, 1, "DOMAIN-SUFFIX,example.com"), "· 按规则")
	if got := keys(1); len(got) != 1 || !got["DOMAIN-SUFFIX,example.com"] {
		t.Errorf("the rules of the domain with no process: %v", got)
	}
	if d, ok := a.nextExpandDim(exp.frames); !ok || d == store.DimHost || d == store.DimRule {
		t.Errorf("below the domain with no process: %v, %v", d, ok)
	}
	still("one host of its name, no process")
	// The arrows step the deepest among them, each as it is.
	for i := range 3 {
		f.key(ui.KeyRight)
		deliver()
		f.settle()
		lvl := &exp.frames[exp.depth()-1]
		switch lvl.key {
		case "anthropic.com":
			level(fmt.Sprintf("→ %d", i), lvl.key, store.DimHost, false)
		case cloud:
			level(fmt.Sprintf("→ %d", i), lvl.key, store.DimProcess, true)
		case noProc:
			level(fmt.Sprintf("→ %d", i), lvl.key, store.DimRule, true)
		default:
			t.Fatalf("→ %d: %+v", i, exp.frames)
		}
		still(fmt.Sprintf("→ %d", i))
	}

	// 5. The rest of its processes are in the list, by process: what its
	// tile showed them by, not its hosts.
	click(subLabel(t, a, 0, cloud))
	level("the processes again", cloud, store.DimProcess, true)
	if err := tt.Click(restLabel(t, a, tt, 1)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	deliver()
	if a.form.Rank != rankList || exp.active() || a.by() != store.DimProcess || len(a.steps) != 2 ||
		a.steps[0] != (step{store.DimGroup, "🤖 AI 服务"}) || a.steps[1] != (step{store.DimDomain, cloud}) {
		t.Fatalf("the rest of the processes: form %d, expanded %+v, steps %+v by %v", a.form.Rank, exp.frames, a.steps, a.by())
	}

	// 6. A domain of the treemap's own is skipped as well, and steps as one.
	quietly(a, tt, func() { a.back(0) })
	deliver()
	quietly(a, tt, func() {
		a.form.Rank = rankMap
		if err := tt.Click("域名"); err != nil {
			t.Fatal(err)
		}
	})
	deliver()
	tt.Frame()
	if a.by() != store.DimDomain || !tt.HasText("域名的份额") {
		t.Fatalf("the domains: by %v, %q", a.by(), tt.Texts())
	}
	a.update = func(fn func()) { fn() }
	expandTile(t, a, tt, cloud)
	if got := exp.frames[0]; got.subDim != store.DimProcess || !got.skippedHost || keys(0)[cloud] {
		t.Fatalf("a domain of the treemap: %+v", got)
	}
	if _, ok := tt.Find("· 按进程"); !ok {
		t.Errorf("a domain of the treemap: its bar does not say its processes show: %q", tt.Texts())
	}
	f.key(ui.KeyRight)
	if got := exp.frames[0]; exp.depth() != 1 || got.key == cloud || got.skippedHost == (got.subDim == store.DimHost) || got.loadedKey != exp.wantKey(0) {
		t.Errorf("→ among the domains of the treemap: %+v", got)
	}
}
