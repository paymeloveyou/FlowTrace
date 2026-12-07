package main

import (
	"fmt"
	"math"
	"sort"

	"github.com/egoist/mygo/ui"

	"flowtally/internal/store"
)

// Some traffic shows in more than one form, each for a question of its
// own: a list for the exact numbers, a treemap for how the whole is
// shared, lines for when; a dial for the rhythm of a day, columns to
// compare its hours. The form chosen is kept, as a setting of the store.

// forms is the form each thing that has several shows in.
type forms struct {
	Rank     int // the ranking's rows: rankList, rankMap or rankTrend
	Clock    int // the hours of the day: clockDial or clockColumns
	Domains  int // the overview's domains: domainsMap or domainsList
	Flow     int // the two ends of the flow over a period, of flowPairs
	Spans    int // the history's columns: spansMonths, spansWeeks or spansWeekdays
	FlowView int // the flow: flowLive, of this moment, or flowTotal, of a period
}

const (
	rankList  = iota // a table: every number, in any order
	rankMap          // a treemap: how the whole is shared
	rankTrend        // a line each: when each was busy
)

const (
	clockDial    = iota // round the clock: the rhythm of the day
	clockColumns        // side by side on one line: the hours against each other
)

const (
	domainsMap  = iota // a treemap: the shares
	domainsList        // a list: every name, readable however small
)

const (
	spansMonths   = iota // month by month
	spansWeeks           // week by week
	spansWeekdays        // an average Monday, Tuesday and on
)

var (
	rankFormNames    = []string{"列表", "树图", "走势"}
	clockFormNames   = []string{"钟面", "柱状"}
	domainsFormNames = []string{"树图", "列表"}
	spansFormNames   = []string{"按月", "按周", "星期几"}
)

// flowPair is the two dimensions a flow goes between.
type flowPair struct {
	From, To store.Dim
}

// flowPairs are the flows to choose from: how rules sort traffic into
// groups, which nodes the groups chose, and which nodes sites and programs
// left by.
var flowPairs = []flowPair{
	{store.DimGroup, store.DimNode},
	{store.DimRule, store.DimGroup},
	{store.DimDomain, store.DimNode},
	{store.DimProcess, store.DimNode},
}

func (p flowPair) name() string { return dimNames[p.From] + " → " + dimNames[p.To] }

// pair is the flow chosen.
func (f forms) pair() flowPair { return flowPairs[f.Flow] }

// formSetting is the store's setting of the forms chosen.
const formSetting = "forms"

func (f forms) String() string {
	return fmt.Sprintf("%d,%d,%d,%d,%d,%d", f.Rank, f.Clock, f.Domains, f.Flow, f.Spans, f.FlowView)
}

// formsOf reads the forms kept, each the first where none is kept or what
// is kept is no form of it.
func formsOf(s string) forms {
	var f forms
	// Kept before the flow had two forms, there are five: the sixth stays
	// the first.
	fmt.Sscanf(s, "%d,%d,%d,%d,%d,%d", &f.Rank, &f.Clock, &f.Domains, &f.Flow, &f.Spans, &f.FlowView)
	fit := func(v *int, n int) {
		if *v < 0 || *v >= n {
			*v = 0
		}
	}
	fit(&f.Rank, len(rankFormNames))
	fit(&f.Clock, len(clockFormNames))
	fit(&f.Domains, len(domainsFormNames))
	fit(&f.Flow, len(flowPairs))
	fit(&f.Spans, len(spansFormNames))
	fit(&f.FlowView, len(flowViewNames))
	return f
}

// keepForms keeps the forms chosen, once they changed.
func (a *app) keepForms() {
	s := a.form.String()
	if s == a.formSaved {
		return
	}
	a.formSaved = s
	if err := a.st.SetSetting(formSetting, s); err != nil {
		a.settingsErr = "保存设置失败：" + err.Error()
	}
}

// ---- A treemap ----

// A treemap shows how a whole is shared: a tile for each name, as large as
// its traffic. Its tiles are sorted by how the traffic left, so that what
// was proxied is one block and what was not another, each of one color:
// the two blocks are the split of the whole, and inside each the names
// that made it up. A name whose traffic left both ways has a tile in each.

// mapItem is a tile of a treemap: the traffic of a name that left one way.
type mapItem struct {
	Name    string // as it shows
	Key     string // the name, as the store has it
	Bytes   int64
	Proxied bool // it left through a proxy
	Rest    int  // how many names it holds, when it is the rest of its kind
	// Whole is that nearly all of its name's traffic left this way: the
	// line of the name's traffic is its line.
	Whole bool
}

// mapData is what a treemap shows: the traffic of names by how it left,
// proxied first, each the most first. rest is the traffic of names that
// are not among them, and how many of those have any.
type mapData struct {
	kinds [2][]mapItem
	rest  [2]mapItem
	sums  [2]int64 // of each kind, the rest too
}

func (m *mapData) whole() int64 { return m.sums[0] + m.sums[1] }

// mapOf sorts the traffic of rows by how it left. restBytes and restCount
// are the traffic of the names that are not among the rows, proxied and
// not, and how many names have such traffic.
func mapOf(by store.Dim, rows []store.Row, restBytes [2]int64, restCount [2]int) *mapData {
	m := &mapData{}
	for _, r := range rows {
		parts := [2]int64{min(r.Proxied, r.Bytes()), max(r.Bytes()-r.Proxied, 0)}
		for k, n := range parts {
			if n <= 0 {
				continue
			}
			m.kinds[k] = append(m.kinds[k], mapItem{
				Name: displayName(by, r.Name), Key: r.Name, Bytes: n, Proxied: k == 0, Whole: 10*n >= 9*r.Bytes(),
			})
			m.sums[k] += n
		}
	}
	for k := range m.kinds {
		items := m.kinds[k]
		sort.SliceStable(items, func(i, j int) bool { return items[i].Bytes > items[j].Bytes })
		m.rest[k] = mapItem{Bytes: restBytes[k], Proxied: k == 0, Rest: restCount[k]}
		m.sums[k] += restBytes[k]
	}
	return m
}

const (
	// mapTileArea is the least a tile is, in DIPs squared, to stand apart:
	// smaller, it could not show its name, and joins the rest of its kind.
	mapTileArea = 1500
	// mapTilesMost is how many names of a kind stand apart at the most.
	mapTilesMost = 60
)

// mapTiles are the tiles of a kind: its names that are large enough to
// read, at area DIPs squared a byte, and the others as one.
func mapTiles(items []mapItem, rest mapItem, area float64) []mapItem {
	n := 0
	for n < len(items) && n < mapTilesMost && float64(items[n].Bytes)*area >= mapTileArea {
		n++
	}
	// The only one left over is itself, however small.
	if len(items)-n == 1 && rest.Rest == 0 {
		n = len(items)
	}
	out := append(make([]mapItem, 0, n+1), items[:n]...)
	for _, it := range items[n:] {
		rest.Bytes += it.Bytes
		rest.Rest++
	}
	if rest.Rest > 0 && rest.Bytes > 0 {
		rest.Name = fmt.Sprintf("其他 %d 个", rest.Rest)
		out = append(out, rest)
	}
	return out
}

// layoutMap places the tiles of the kind with more traffic and of the
// other in a box w by h. The other kind is a block of its own: the right
// of the box when it is a large part of the whole, and else its lower
// right corner, as near to the shape of a card as the tiles above it
// allow, where a thin strip down the side would show nothing.
func layoutMap(major, minor []mapItem, w, h float32) (a, b []ui.Rect) {
	vals := func(items []mapItem) (v []float64, sum float64) {
		v = make([]float64, len(items))
		for i, it := range items {
			v[i] = float64(it.Bytes)
			sum += v[i]
		}
		return v, sum
	}
	mv, ms := vals(major)
	nv, ns := vals(minor)
	// The tiles are wider than high where they can be: they hold names.
	lay := func(v []float64, box ui.Rect) []ui.Rect { return squarifyWide(v, box, 1.6) }
	box := ui.Rect{W: w, H: h}
	switch {
	case ns == 0:
		return lay(mv, box), nil
	case ms == 0:
		return nil, lay(nv, box)
	}
	total := ms + ns
	// shape is the block's width over its height, with so much of the
	// first kind's traffic above it in its column.
	shape := func(above float64) float64 {
		return (above + ns) / total * float64(w) / (ns / (above + ns) * float64(h))
	}
	// The first kind's tiles from split on are above the block.
	split := len(mv)
	if shape(0) < 0.55 {
		best, above := math.Inf(1), 0.0
		for j := len(mv); j >= 0; j-- {
			if j < len(mv) {
				above += mv[j]
			}
			if s := math.Abs(math.Log(shape(above) / 1.4)); s < best {
				best, split = s, j
			}
		}
	}
	var above float64
	for _, v := range mv[split:] {
		above += v
	}
	col := float32((above+ns)/total) * w
	tall := float32(ns/(above+ns)) * h
	a = append(lay(mv[:split], ui.Rect{W: w - col, H: h}),
		lay(mv[split:], ui.Rect{X: w - col, W: col, H: h - tall})...)
	// A little apart from the first kind's tiles, so that it reads as one.
	block := ui.Rect{X: w - col, Y: h - tall, W: col, H: tall}
	const apart = 4
	if split > 0 && block.W > 6*apart {
		block.X, block.W = block.X+apart, block.W-apart
	}
	if split < len(mv) && block.H > 6*apart {
		block.Y, block.H = block.Y+apart, block.H-apart
	}
	return a, lay(nv, block)
}

// treemap fills area with the tiles of m, and returns the one clicked, if
// any, and the names of the tiles large enough to show the line of their
// traffic, which lines holds for those that have one read. w and h are a
// size to lay the tiles out in until the area has its own.
func (a *app) treemap(c *ui.Context, area ui.Element, m *mapData, lines map[string][]int64, w, h float32) (clicked *mapItem, lined []string) {
	if b := area.Bounds(); b.W > 0 && b.H > 0 {
		w, h = b.W, b.H
	} else {
		// Laid out again at its size, once it has one.
		c.Invalidate()
	}
	whole := m.whole()
	if whole <= 0 {
		return nil, nil
	}
	per := float64(w) * float64(h) / float64(whole)
	tiles := [2][]mapItem{mapTiles(m.kinds[0], m.rest[0], per), mapTiles(m.kinds[1], m.rest[1], per)}
	major := 0
	if m.sums[1] > m.sums[0] {
		major = 1
	}
	var rects [2][]ui.Rect
	rects[major], rects[1-major] = layoutMap(tiles[major], tiles[1-major], w, h)
	t := a.drawn
	n := len(tiles[0]) + len(tiles[1])
	area.Children(func() {
		at := 0
		for _, k := range [2]int{major, 1 - major} {
			if len(rects[k]) != len(tiles[k]) {
				continue
			}
			for i := range tiles[k] {
				it := &tiles[k][i]
				// Drawing in, the tiles light up from the largest.
				hit, line := a.mapTile(c, it, rects[k][i], i, len(tiles[k]), whole, lines, w, h, stagger(t, at, n, 0.45))
				if hit {
					clicked = it
				}
				if line {
					lined = append(lined, it.Key)
				}
				at++
			}
		}
	})
	return clicked, lined
}

// mapTile is a tile of a treemap at r of the w by h its area is: glass
// tinted in the color of how its traffic left, saying as much as its size
// has room for. The largest say their share of the whole in large figures,
// and show when the traffic flowed; smaller ones their name and numbers,
// then their name alone; the smallest are color, with their name in their
// tooltip. It reports whether it was clicked, and whether it has room for
// the line of its name's traffic.
func (a *app) mapTile(c *ui.Context, it *mapItem, r ui.Rect, rank, of int, whole int64, lines map[string][]int64, w, h, shown float32) (clicked, lined bool) {
	l := lookOf(c.Theme())
	color := l.kindColor(it.Proxied)
	kind, key := "直连", "d:"+it.Key
	if it.Proxied {
		kind, key = "代理", "p:"+it.Key
	}
	if it.Rest > 0 {
		key = kind + " rest"
	}
	bytes, share := formatBytes(it.Bytes), formatShare(it.Bytes, whole)
	cell := ui.Box(c.Key(key)).Absolute().LeftPercent(100 * r.X / w).TopPercent(100 * r.Y / h).
		WidthPercent(100 * r.W / w).HeightPercent(100 * r.H / h).Padding(2)
	tw, th := r.W-4, r.H-4
	const (
		tileBare = iota
		tileNamed
		tileCompact
		tileMedium
		tileHero
	)
	size := tileBare
	switch {
	case tw >= 150 && th >= 104:
		size = tileHero
	case tw >= 100 && th >= 78:
		size = tileMedium
	case tw >= 84 && th >= 46:
		size = tileCompact
	case tw >= 46 && th >= 22:
		size = tileNamed
	}
	lined = size == tileHero && th >= 150 && it.Whole && it.Rest == 0
	cell.Children(func() {
		tile := ui.ButtonBase(c.Key("tile")).Fill().Radius(min(10, tw/3, th/3)).Clip().
			Column().AlignItems(ui.Start).Justify(ui.Start).
			Label(it.Name + " " + bytes).Tooltip(it.Name + "：" + bytes + "，占 " + share + "，" + kind)
		if shown < 1 {
			tile.Opacity(shown)
		}
		pad := float32(0)
		switch size {
		case tileHero:
			pad = 14
			tile.Padding(12, pad).Gap(2)
		case tileMedium:
			pad = 11
			tile.Padding(9, pad).Gap(1)
		case tileCompact:
			pad = 10
			tile.Padding(7, pad).Gap(1)
		case tileNamed:
			pad = 7
			tile.Padding(0, pad).Justify(ui.Center)
		}
		// The tiles of a kind are of one color, the larger a little the
		// stronger; the rest of the names is the faintest, with a rim.
		alpha := 0.54 - 0.2*float32(rank)/float32(max(of-1, 5))
		if it.Rest > 0 {
			alpha = 0.13
		}
		if !l.dark {
			alpha *= 0.8
		}
		hot := tile.Hovered()
		if hot {
			alpha += 0.12
		}
		tile.LinearGradient(ui.LinearGradient{Angle: 180, From: color.Alpha(alpha), To: color.Alpha(alpha * 0.8)}).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.16))
		switch {
		case hot:
			tile.Border(1, color)
		case it.Rest > 0:
			tile.Border(1, color.Alpha(0.32))
		}
		clicked = tile.Clicked()
		soft := l.ink.Alpha(0.68)
		room := tw - 2*pad
		tile.Children(func() {
			switch size {
			case tileHero:
				name := ui.Text(c, it.Name).FontSize(13).FontWeight(600).MaxWidth(room).TruncateMiddle()
				if th >= 150 {
					name.MaxLines(2)
				} else {
					name.SingleLine()
				}
				figure := float32(24)
				if tw >= 260 && th >= 170 {
					figure = 30
				}
				num(c, share).FontSize(figure).FontWeight(700).LetterSpacing(-figure * 0.02)
				num(c, bytes).FontSize(12).TextColor(soft)
				if lined && len(lines[it.Key]) > 1 {
					sparkline(c, lines[it.Key], color, a.drawn).Absolute().Left(0).Right(0).Bottom(0).
						Height(min(max(th*0.34, 40), 110)).PassThrough()
				}
			case tileMedium:
				ui.Text(c, it.Name).FontSize(12).FontWeight(600).SingleLine().MaxWidth(room).TruncateMiddle()
				num(c, share).FontSize(17).FontWeight(700).LetterSpacing(-0.3)
				num(c, bytes).FontSize(11).TextColor(soft)
			case tileCompact:
				ui.Text(c, it.Name).FontSize(12).FontWeight(600).SingleLine().MaxWidth(room).TruncateMiddle()
				num(c, bytes+" · "+share).FontSize(11).TextColor(soft).SingleLine().MaxWidth(room)
			case tileNamed:
				ui.Text(c, it.Name).FontSize(11).FontWeight(500).SingleLine().MaxWidth(room).TruncateMiddle()
			}
		})
	})
	return clicked, lined
}
