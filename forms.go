package main

import (
	"fmt"
	"math"
	"sort"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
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

func rankFormNames() []string {
	return []string{tr("列表", "List"), tr("树图", "Treemap"), tr("走势", "Trends")}
}

func clockFormNames() []string { return []string{tr("钟面", "Clock"), tr("柱状", "Bars")} }

func domainsFormNames() []string { return []string{tr("树图", "Treemap"), tr("列表", "List")} }

func spansFormNames() []string {
	return []string{tr("按月", "Monthly"), tr("按周", "Weekly"), tr("按天", "By weekday")}
}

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

func (p flowPair) name() string { return dimName(p.From) + " → " + dimName(p.To) }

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
	fit(&f.Rank, len(rankFormNames()))
	fit(&f.Clock, len(clockFormNames()))
	fit(&f.Domains, len(domainsFormNames()))
	fit(&f.Flow, len(flowPairs))
	fit(&f.Spans, len(spansFormNames()))
	fit(&f.FlowView, len(flowViewNames()))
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
		a.settingsErr = tr("保存设置失败：", "Could not save the setting: ") + err.Error()
	}
}

// ---- A treemap ----

// A treemap shows how a whole is shared: a tile for each name, as large as
// its traffic. Its tiles are sorted by how the traffic left, so that what
// was proxied is one block and what was not another: the two blocks are
// the split of the whole, and inside each the names that made it up. A
// name whose traffic left both ways has a tile in each. A tile is of the
// color of the node its traffic left by, so that the proxied block shows
// which names went by which node, and the direct one is all sand.

// mapItem is a tile of a treemap: the traffic of a name that left one way.
type mapItem struct {
	Name    string  // as it shows
	Key     string  // the name, as the store has it
	Icon    *ui.SVG // shown before its name: a group's own, or nil
	Bytes   int64
	Proxied bool // it left through a proxy
	// Node is the node that carried the most of it: its color.
	Node string
	Rest int // how many names it holds, when it is the rest of its kind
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

// exits is what of the treemap's proxied traffic each node carried: the
// names of each node together. The rest of the names left by nodes that
// are not known.
func (m *mapData) exits() map[string]int64 {
	out := map[string]int64{}
	for _, it := range m.kinds[0] {
		out[it.Node] += it.Bytes
	}
	if n := m.rest[0].Bytes; n > 0 {
		out[""] += n
	}
	return out
}

// mapOf sorts the traffic of rows by how it left. restBytes and restCount
// are the traffic of the names that are not among the rows, proxied and
// not, and how many names have such traffic.
func mapOf(by store.Dim, rows []store.Row, restBytes [2]int64, restCount [2]int) *mapData {
	m := &mapData{}
	for _, r := range rows {
		parts := [2]int64{min(r.Proxied, r.Bytes()), max(r.Bytes()-r.Proxied, 0)}
		// What of it was proxied left by its proxy node; the rest by the node
		// most of it left by when that is no proxy, and else direct.
		nodes := [2]string{r.ProxyNode, r.Node}
		if proxiedMostly(r) {
			nodes = [2]string{r.Node, "DIRECT"}
		}
		for k, n := range parts {
			if n <= 0 {
				continue
			}
			m.kinds[k] = append(m.kinds[k], mapItem{
				Name: displayName(by, r.Name), Key: r.Name, Icon: groupIcon(by, r.Name), Bytes: n, Proxied: k == 0, Node: nodes[k],
				Whole: 10*n >= 9*r.Bytes(),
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
	// smaller, it could not show its name whole, and joins the rest of its
	// kind rather than show a name cut to a few letters.
	mapTileArea = 2400
	// mapGap is between any two tiles, the same everywhere: each tile is
	// half of it in from its place, and the tiles along the treemap's
	// edges reach the edges.
	mapGap = 6
	// mapTilesMost is how many names of a kind stand apart at the most.
	mapTilesMost = 60
	// tileNamedW and tileNamedH are the least a tile of a name is: smaller,
	// a sliver along a larger or a scrap too small to name, it joins the
	// rest of its kind.
	tileNamedW = 72
	tileNamedH = 28
	// mapThin is the least the rest of a kind is across, either way: a
	// thinner rest, a sliver, takes in another name, to grow.
	mapThin = 20
)

// mapTiles are the tiles of a kind: its names that are large enough to
// read, at area DIPs squared a byte, most of them at the most, and the
// others as one.
func mapTiles(items []mapItem, rest mapItem, area float64, most int) []mapItem {
	n := 0
	for n < len(items) && n < most && float64(items[n].Bytes)*area >= mapTileArea {
		n++
	}
	// The only one left over is itself, however small, unless it was too
	// thin.
	if len(items)-n == 1 && rest.Rest == 0 && n < most {
		n = len(items)
	}
	out := append(make([]mapItem, 0, n+1), items[:n]...)
	for _, it := range items[n:] {
		rest.Bytes += it.Bytes
		rest.Rest++
	}
	if rest.Rest > 0 && rest.Bytes > 0 {
		rest.Name = fmt.Sprintf(tr("其他 %d 个", "%d others"), rest.Rest)
		out = append(out, rest)
	}
	return out
}

// layoutMap places the tiles of the kind with more traffic and of the
// other in a box w by h, edge to edge: mapPlaces sets them apart. The other kind is a block of its own: the right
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
	return a, lay(nv, ui.Rect{X: w - col, Y: h - tall, W: col, H: tall})
}

// mapPlaces lays the tiles out as layoutMap does in a box w by h, in
// places half of mapGap larger each way than the tiles: inset by that,
// the tiles are mapGap apart everywhere, and those along the box's edges
// reach them.
func mapPlaces(major, minor []mapItem, w, h float32) (a, b []ui.Rect) {
	const half = mapGap / 2
	a, b = layoutMap(major, minor, w+mapGap, h+mapGap)
	for _, rs := range [2][]ui.Rect{a, b} {
		for i := range rs {
			rs[i].X -= half
			rs[i].Y -= half
		}
	}
	return a, b
}

// mapFit lays out the tiles of m in a box w by h, at per DIPs squared a
// byte, the kind major first: the names large enough, but for those that
// came out too small to name, thin or short, which join the rest of their
// kind, the smallest first, until none is. The rest of a kind may be too
// small to name, its color alone with its count in its tooltip, but no
// sliver.
func mapFit(m *mapData, per float64, major int, w, h float32) (tiles [2][]mapItem, rects [2][]ui.Rect) {
	most := [2]int{mapTilesMost, mapTilesMost}
	for range 2 * mapTilesMost {
		tiles = [2][]mapItem{mapTiles(m.kinds[0], m.rest[0], per, most[0]), mapTiles(m.kinds[1], m.rest[1], per, most[1])}
		rects[major], rects[1-major] = mapPlaces(tiles[major], tiles[1-major], w, h)
		thin := false
		for k := range tiles {
			named := len(tiles[k])
			if named > 0 && tiles[k][named-1].Rest > 0 {
				named--
			}
			for i, r := range rects[k] {
				tw, th := r.W-mapGap, r.H-mapGap
				switch {
				case named == 0:
					continue
				case i >= named && min(tw, th) >= mapThin:
					continue
				case i < named && tw >= tileNamedW && th >= tileNamedH:
					continue
				}
				// A name too small joins the rest, with those smaller than
				// it; a rest too small takes in one more, to grow.
				most[k], thin = min(i, named-1), true
				break
			}
		}
		if !thin {
			break
		}
	}
	return tiles, rects
}

// mapTileRadius is the radius of a tile tw by th: innerRadius, as what is
// set inside a card, less on a small tile, never more than a quarter of
// its shorter side.
func mapTileRadius(tw, th float32) float32 {
	return max(min(innerRadius, tw/4, th/4), 0)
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
	major := 0
	if m.sums[1] > m.sums[0] {
		major = 1
	}
	tiles, rects := mapFit(m, per, major, w, h)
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

// nameReads reports whether a name w wide reads in room: whole, or cut in
// its middle to no less than the share least of it, which still reads as
// the name rather than as a few letters of it. A large tile, whose room
// shows much of any name, shows it however cut (least 0).
func nameReads(w, room, least float32) bool {
	return room > 0 && w*least <= room
}

// mapTile is a tile of a treemap at r of the w by h its area is, half of
// mapGap in from r: glass tinted in the color of the node its traffic left by,
// lit along its upper left, saying as much as its size has room for, at
// least 8 in from its edges, where its corners cannot cut it. The largest say their share of the whole in large figures,
// and show when the traffic flowed; smaller ones their name and numbers,
// then their name alone; the smallest are color, with their name in their
// tooltip. It reports whether it was clicked, and whether it has room for
// the line of its name's traffic.
func (a *app) mapTile(c *ui.Context, it *mapItem, r ui.Rect, rank, of int, whole int64, lines map[string][]int64, w, h, shown float32) (clicked, lined bool) {
	clicked, _, lined = a.mapTileEx(c, it, r, rank, of, whole, lines, w, h, shown, mapTileOpts{})
	return clicked, lined
}

// mapTileOpts customizes a treemap tile when rendered as a dimmed monochrome
// sibling or as a nested child inside an expanded parent tile.
type mapTileOpts struct {
	dimMix     float32 // 0..1 monochrome recede while a sibling tile is expanded
	parentName string  // non-empty for sub-tiles inside an expanded container
	tierW      float32 // optional destination width/height to lock typography tier during motion
	tierH      float32
	slideY     float32 // optional vertical entrance offset in DIPs
	// keyPrefix sets the tile's key apart from those of the other layers of
	// the treemap: a name may be a tile of several at once, as a domain and
	// the host of its own name.
	keyPrefix string
}

func (a *app) mapTileEx(c *ui.Context, it *mapItem, r ui.Rect, rank, of int, whole int64, lines map[string][]int64, w, h, shown float32, opts mapTileOpts) (clicked, rightClicked, lined bool) {
	l := lookOf(c.Theme())
	baseColor := a.nodeColor(l, it.Node, it.Proxied)
	kind, key := tr("直连", "Direct"), "d:"+it.Key
	if it.Proxied {
		kind, key = tr("代理", "Proxy"), "p:"+it.Key
	}
	// via is the node it left by, where its own name does not say it.
	via := ""
	if it.Proxied && it.Rest == 0 && it.Node != "" && it.Node != it.Key {
		via = it.Node
	}
	how := kind
	if via != "" {
		how += tr("，经 ", " via ") + via
	}
	if it.Rest > 0 {
		// The rest of a kind left by more than one node.
		key, baseColor = kind+" rest", restColor(l, it.Proxied)
	}
	bytes, share := formatBytes(it.Bytes), formatShare(it.Bytes, whole)
	shareText := tr("占 ", "") + share
	if opts.parentName != "" {
		shareText = tr("占 ", "") + opts.parentName + " " + share
	}
	cell := ui.Box(c.Key(opts.keyPrefix + key)).Absolute().LeftPercent(100 * r.X / w).TopPercent(100 * r.Y / h).
		WidthPercent(100 * r.W / w).HeightPercent(100 * r.H / h).Padding(mapGap / 2)
	tw, th := r.W-mapGap, r.H-mapGap
	cw, ch := tw, th
	if opts.tierW > 0 && opts.tierH > 0 {
		cw, ch = opts.tierW, opts.tierH
	}
	const (
		tileBare = iota
		tileNamed
		tileCompact
		tileMedium
		tileHero
	)
	size := tileBare
	switch {
	case cw >= 150 && ch >= 104:
		size = tileHero
	case cw >= 100 && ch >= 78:
		size = tileMedium
	case cw >= 88 && ch >= 48:
		size = tileCompact
	case cw >= tileNamedW && ch >= tileNamedH:
		size = tileNamed
	}
	// Suppress sparklines on dimmed monochrome siblings so the expanded tile
	// commands visual focus cleanly.
	lined = size == tileHero && ch >= 150 && it.Whole && it.Rest == 0 && opts.parentName == "" && opts.dimMix < 0.25
	cell.Children(func() {
		tile := ui.ButtonBase(c.Key("tile")).Fill().Radius(mapTileRadius(tw, th)).Clip().
			Column().AlignItems(ui.Start).Justify(ui.Start).
			Label(it.Name + " " + bytes).Tooltip(it.Name + tr("：", ": ") + bytes + tr("，", ", ") + shareText + tr("，", ", ") + how)
		hot := tile.Hovered()
		color := baseColor
		op := shown
		if opts.dimMix > 0 && !hot {
			gray := ui.Hex("#9da2ac")
			if l.dark {
				gray = ui.Hex("#565d6b")
			}
			color = baseColor.Mix(gray, 0.86*opts.dimMix)
			op *= 1 - 0.50*opts.dimMix
		}
		if op < 1 {
			tile.Opacity(op)
		}
		if opts.slideY != 0 {
			tile.Translate(0, opts.slideY)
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
			tile.Padding(8, pad).Gap(1)
		case tileNamed:
			pad = 8
			tile.Padding(0, pad).Justify(ui.Center)
		}
		// The tiles are glass of their nodes' colors, the larger of a kind a
		// little the stronger; the rest of the names is the faintest. Light falls
		// on their rims from the upper left, and their color gathers at the
		// lower right.
		alpha := 0.50 - 0.2*float32(rank)/float32(max(of-1, 5))
		if it.Rest > 0 {
			alpha = 0.13
		}
		white := ui.RGB(255, 255, 255)
		lit, back := white.Alpha(0.22), color.Alpha(0.36)
		if !l.dark {
			alpha *= 0.66
			lit, back = white.Alpha(0.85), color.Alpha(0.30)
		}
		if hot {
			alpha += 0.1
			back = color.Alpha(0.8)
		}
		tile.LinearGradient(ui.LinearGradient{Angle: 160, From: color.Mix(white, 0.18).Alpha(alpha), To: color.Alpha(alpha * 0.82)}).
			Border(1, white).BorderLinearGradient(rimGradient(lit, color.Alpha(0.14), back)).
			InsetShadow(0, 1, 0, 0, white.Alpha(0.14))
		clicked = tile.Clicked()
		rightClicked = tile.RightClicked()
		soft := l.ink.Alpha(0.68)
		// Inside the padding and the border, less a little for what
		// measuring a name with an emoji in it misses.
		room := tw - 2*pad - 2 - 2
		// A group's icon stands before its name, a little larger than its
		// letters, in the color of the tile toward the ink, by night further,
		// as there the tile is nearly as bright as its color: the name has
		// the room less it.
		iconInk := color.Mix(l.ink, 0.22)
		if l.dark {
			iconInk = color.Mix(l.ink, 0.55)
		}
		const iconGap = 5
		iconAt := func(fs float32) float32 { return float32(math.Round(float64(fs) + 1.5)) }
		nameRoom := func(fs float32) float32 {
			if it.Icon == nil {
				return room
			}
			return room - iconAt(fs) - iconGap
		}
		// title is the name at fs, on as many lines as rows, set as style
		// says, its icon before it.
		title := func(fs float32, rows int, style func(ui.Element)) {
			row := ui.Row(c).Gap(iconGap).AlignItems(ui.Center).MaxWidth(room)
			if rows > 1 {
				row.AlignItems(ui.Start)
			}
			row.Children(func() {
				if it.Icon != nil {
					s := iconAt(fs)
					icon := ui.Icon(c, it.Icon).Size(s, s).Shrink(0).TextColor(iconInk)
					if rows > 1 {
						icon.Margin((fs*1.35-s)/2, 0, 0, 0)
					}
				}
				style(ui.Text(c, it.Name).FontSize(fs).MaxWidth(nameRoom(fs)))
			})
		}
		// A name shows whole where it can, a little smaller if it must, on
		// as many lines as a large tile gives it, never broken in a small;
		// cut in its middle only where enough of it reads (least of it),
		// else the tile says its numbers, or is its color, and its
		// tooltip names it. named is the size it shows at, or 0.
		named := func(size float32, lines int, least float32) float32 {
			var w float32
			for _, s := range [3]float32{size, size - 1, size - 1.5} {
				w, _ = c.MeasureText(0, ui.Span{Text: it.Name, Size: s, Weight: 600})
				if w <= nameRoom(s)*float32(lines) {
					return s
				}
			}
			if nameReads(w, nameRoom(size-1.5)*float32(lines), least) {
				return size - 1.5
			}
			return 0
		}
		tile.Children(func() {
			switch size {
			case tileHero:
				rows := 1
				if th >= 150 {
					rows = 2
				}
				if fs := named(13, rows, 0); fs > 0 {
					title(fs, rows, func(t ui.Element) { t.FontWeight(600).TruncateMiddle().MaxLines(rows) })
				}
				figure := float32(24)
				if tw >= 260 && th >= 170 {
					figure = 30
				}
				num(c, share).FontSize(figure).FontWeight(600).LetterSpacing(-figure * 0.02)
				// After its traffic, the node it left by, where the line has
				// room for both.
				way := "→ " + via
				ww, _ := c.MeasureText(0, ui.Span{Text: bytes + way, Size: 12})
				if via != "" && ww+12 <= room {
					ui.Row(c).Gap(8).AlignItems(ui.Baseline).Children(func() {
						num(c, bytes).FontSize(12).TextColor(soft)
						ui.Text(c, way).FontSize(12).TextColor(iconInk).NoWrap()
					})
				} else {
					num(c, bytes).FontSize(12).TextColor(soft)
				}
				if lined && len(lines[it.Key]) > 1 {
					sparkline(c, lines[it.Key], color, a.drawn).Absolute().Left(0).Right(0).Bottom(0).
						Height(min(max(th*0.34, 40), 110)).PassThrough()
				}
			case tileMedium:
				if fs := named(12, 1, 0.6); fs > 0 {
					title(fs, 1, func(t ui.Element) { t.FontWeight(600).SingleLine().TruncateMiddle() })
				}
				num(c, share).FontSize(17).FontWeight(600).LetterSpacing(-0.3)
				num(c, bytes).FontSize(11).TextColor(soft)
			case tileCompact:
				// Small tiles show a name whole or not at all: cut, it is
				// a few letters of it.
				if fs := named(12, 1, 1); fs > 0 {
					title(fs, 1, func(t ui.Element) { t.FontWeight(600).SingleLine() })
					num(c, bytes+" · "+share).FontSize(11).TextColor(soft).SingleLine().MaxWidth(room)
				} else {
					num(c, share).FontSize(15).FontWeight(600)
					num(c, bytes).FontSize(11).TextColor(soft).SingleLine().MaxWidth(room)
				}
			case tileNamed:
				if fs := named(11.5, 1, 1); fs > 0 {
					title(fs, 1, func(t ui.Element) { t.FontWeight(500).SingleLine() })
				}
			}
		})
	})
	return clicked, rightClicked, lined
}
