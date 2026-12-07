package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"flowtally/internal/store"
)

// The ranking answers "who, exactly": the names of a dimension over a
// range, all of them, which a search narrows. They show as a list, each
// row tinted as far as its share of the first with a line of its traffic
// beside it; as a treemap, for how the whole is shared; or as a line each,
// for when each was busy. A click looks into a name, by the dimensions not
// chosen yet, as far as the traffic goes.

func (a *app) ranking(c *ui.Context) {
	d := &a.data
	fresh := d.key == a.question()
	if c.Shortcut(ui.Cmd, ui.KeyF) {
		a.search.SelectAll()
	}
	a.frame(c, false, func() {
		a.crumbs(c)
		if !fresh {
			ui.Spinner(c).Label("正在读取")
		}
		ui.Spacer(c)
		if len(d.sources) > 1 {
			options := []string{allSources}
			for _, key := range d.sources {
				options = append(options, sourceLabel(key))
			}
			glassSelect(c, "source", &a.source, options, rowHeight).Width(156).Label("来源")
		}
		if a.rangeIndex() == rangeCustom {
			ui.DateInput(c.Key("from"), &a.customFrom).Width(132).Height(rowHeight).Radius(rowHeight / 2).Label("开始日期")
			note(c, "至")
			ui.DateInput(c.Key("to"), &a.customTo).Width(132).Height(rowHeight).Radius(rowHeight / 2).Label("结束日期")
		}
		glassSelect(c, "range", &a.rangeName, rangeNames, rowHeight).Width(124).Label("时间范围")
	}, func() {
		dims := a.dims()
		// Narrower than its controls, the row wraps onto a second line.
		ui.Row(c).Gap(gapRow).AlignItems(ui.Center).Wrap().Children(func() {
			if len(dims) > 1 {
				names := make([]string, len(dims))
				for i, dim := range dims {
					names[i] = dimNames[dim]
				}
				glassSegmented(c, len(a.steps), &a.byIndex, compact, names...).Label("分组方式")
			} else if len(dims) == 1 {
				heading(c, "按"+dimNames[dims[0]]).Padding(0, 4)
			}
			ui.Spacer(c)
			before := a.query
			searchField(c, "search", &a.query, &a.search, "搜索"+dimNames[d.by], compact).Width(196)
			if a.query != before {
				a.selected = -1
			}
			glassSegmented(c, "form", &a.form.Rank, compact, rankFormNames...).Label("显示方式")
		})
		li := a.listed()
		a.rankSummary(c, li)
		if d.by == store.DimProcess && !a.col.ProcessTracking() {
			a.processHint(c)
		}
		switch a.form.Rank {
		case rankMap:
			a.rankMap(c, li, fresh)
		case rankTrend:
			a.rankTrend(c, li, fresh)
		default:
			a.rowsTable(c, li, fresh)
		}
		if d.cut {
			// What the rows read leave out, of what has a name at all.
			named := d.totals.Proxy.Bytes() + d.totals.Direct.Bytes() + d.totals.Reject.Bytes()
			var read int64
			for _, r := range d.rows {
				read += r.Bytes()
			}
			note(c, fmt.Sprintf("这里只读出流量最多的 %d 个%s，其余的合计 %s（占 %s），搜索也找不到它们。缩短时间范围，或先点进某一项，就能看全。",
				len(d.rows), dimNames[d.by], formatBytes(max(named-read, 0)), formatShare(max(named-read, 0), named))).FontSize(11).Padding(0, 4)
		}
		if n := d.totals.Unattributed.Bytes(); n > 0 && len(a.steps) == 0 {
			note(c, fmt.Sprintf("另有 %s 未归属（占 %s），不在上面的名称里。%s", formatBytes(n),
				formatShare(n, d.totals.All().Bytes()), unattributedHelp)).FontSize(11).Padding(0, 4)
		}
		a.errorLine(c)
	})
}

// canOpen is whether a click on a name looks into it: the last dimension
// left has nothing further to look into.
func (a *app) canOpen(fresh bool) bool {
	return fresh && len(a.dims()) > 0 && len(a.steps) < len(drillDims)-1
}

// rangeText names the range of the ranking, in a sentence.
func (a *app) rangeText() string {
	if a.rangeIndex() == rangeCustom {
		return spanText(midnight(a.customFrom), midnight(a.customTo))
	}
	return a.rangeName
}

// rankSummary says how the traffic of the range is spread, its numbers,
// and its course over the range; or, of a search, what the names found
// add up to.
func (a *app) rankSummary(c *ui.Context, li *listing) {
	l := lookOf(c.Theme())
	d := &a.data
	all := d.totals.All()
	searched := li.query != ""
	whole := li.total.Bytes()
	var first3 int64
	for i, r := range li.found {
		if i == 3 {
			break
		}
		first3 += r.Bytes()
	}
	// What has a name in the dimension: all but what is booked to no one.
	named := d.totals.Proxy.Bytes() + d.totals.Direct.Bytes() + d.totals.Reject.Bytes()
	box := card(c).Padding(padding, padding+4)
	// The chart gives way to the numbers in a narrow window.
	chart := float32(240)
	if w := box.Bounds().W; w > 0 && w < 700 {
		chart = 150
	}
	box.Children(func() {
		ui.Row(c).Gap(24).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(gapRow).Children(func() {
				ui.Column(c).Gap(4).Children(func() {
					kicker(c, dimNames[d.by]+" · "+a.rangeText())
					s := fmt.Sprintf("共 %d 个%s", len(d.rows), dimNames[d.by])
					if d.cut {
						s = fmt.Sprintf("流量最多的 %d 个%s", len(d.rows), dimNames[d.by])
					}
					if len(d.rows) > 3 && whole > 0 {
						s += "，前 3 个占 " + formatShare(first3, whole)
					}
					switch {
					case len(d.rows) == 0:
						s = "这段时间没有流量"
					case searched && len(li.found) == 0:
						s = fmt.Sprintf("没有名称里含“%s”的%s", strings.TrimSpace(a.query), dimNames[d.by])
					case searched:
						s = fmt.Sprintf("%d 个%s含“%s”，占这段时间的 %s", len(li.found), dimNames[d.by],
							strings.TrimSpace(a.query), formatShare(whole, named))
					}
					headline(c, s)
				})
				ui.Row(c).GapX(22).GapY(gapItem).AlignItems(ui.Start).Wrap().Children(func() {
					fig := func(name, value string, color ui.Color) {
						ui.Column(c.Key(name)).Gap(2).Label(name + " " + value).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								if color.A > 0 {
									dot(c, color)
								}
								note(c, name).FontSize(11).NoWrap()
							})
							num(c, value).FontSize(15).FontWeight(600)
						})
					}
					if searched {
						// Of the names found alone.
						fig("合计", formatBytes(whole), ui.Color{})
						fig("代理", formatBytes(li.proxied), l.proxy)
						fig("直连", formatBytes(whole-li.proxied), l.direct)
						fig("上传", formatBytes(li.total.Upload), ui.Color{})
						fig("下载", formatBytes(li.total.Download), ui.Color{})
						fig("连接数", formatCount(li.total.Conns), ui.Color{})
						return
					}
					fig("合计", formatBytes(all.Bytes()), ui.Color{})
					fig("代理", formatBytes(d.totals.Proxy.Bytes()), l.proxy)
					fig("直连", formatBytes(d.totals.Direct.Bytes()+d.totals.Reject.Bytes()), l.direct)
					if n := d.totals.Unattributed.Bytes(); n > 0 {
						// So that the kinds add up to the total.
						fig("未归属", formatBytes(n), l.other)
					}
					fig("上传", formatBytes(all.Upload), ui.Color{})
					fig("下载", formatBytes(all.Download), ui.Color{})
					fig("连接数", formatCount(all.Conns), ui.Color{})
				})
			})
			// The course of the whole range: not of a search's names.
			if !searched {
				a.trendLine(c).Size(chart, 84)
			}
		})
	})
}

// trendLine is the traffic of the range over its steps, proxied and the
// rest apart: two lines of light over their fading areas.
func (a *app) trendLine(c *ui.Context) ui.Element {
	l := lookOf(c.Theme())
	bars := a.data.bars
	t := a.drawn
	return ui.Box(c).Shrink(0).Label("这段时间的走势").Draw(func(p *ui.Painter, r ui.Rect) {
		if len(bars) < 2 {
			return
		}
		var top int64
		for _, b := range bars {
			top = max(top, b.Proxy.Bytes(), b.Direct.Bytes()+b.Reject.Bytes())
		}
		plot := ui.Rect{X: r.X, Y: r.Y + 4, W: r.W, H: r.H - 22}
		line := func(v func(bar) int64) []ui.Point {
			pts := make([]ui.Point, len(bars))
			for i, b := range bars {
				y := plot.Y + plot.H
				if top > 0 {
					y -= plot.H * float32(v(b)) / float32(top)
				}
				pts[i] = ui.Point{X: plot.X + plot.W*float32(i)/float32(len(bars)-1), Y: y}
			}
			return pts
		}
		base := plot.Y + plot.H
		direct := line(func(b bar) int64 { return b.Direct.Bytes() + b.Reject.Bytes() })
		proxy := line(func(b bar) int64 { return b.Proxy.Bytes() })
		p.Line(plot.X, base, plot.X+plot.W, base, 1, l.line)
		traceArea(p, direct, base, l.direct, 0.22, t)
		p.StrokePath(curve(direct).Trim(0, t), 1.4, l.direct)
		traceArea(p, proxy, base, l.proxy, 0.26, t)
		glowStroke(p, curve(proxy).Trim(0, t), 1.6, l.proxy, l.halo)
		label := func(s string, end bool) {
			span := ui.Span{Text: s, Size: 10, Color: l.mute, Features: "tnum"}
			x := plot.X
			if end {
				w, _ := p.MeasureText(0, span)
				x = plot.X + plot.W - w
			}
			p.RichText(x, base+5, 0, span)
		}
		label(bars[0].Label, false)
		label(bars[len(bars)-1].Label, true)
	})
}

// crumbs is the page's title, and the way back out of what was chosen.
func (a *app) crumbs(c *ui.Context) {
	l := lookOf(c.Theme())
	if len(a.steps) == 0 {
		pageTitle(c, "排行")
		return
	}
	back := -1
	if glassIconButton(c, iconChevronLeft, "返回上一层", rowHeight).Clicked() {
		back = len(a.steps) - 1
	}
	// A step on the way in, which a click goes back to.
	crumb := func(key any, name, label string) bool {
		b := ui.ButtonBase(c.Key(key)).Height(compact).Padding(0, 8).Radius(8).AlignItems(ui.Center).Label(label)
		if b.Hovered() {
			b.Background(l.hover)
		}
		b.Children(func() { ui.Text(c, name).FontSize(14).TextColor(l.mute).NoWrap() })
		return b.Clicked()
	}
	ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
		if crumb("root", "排行", "返回排行") {
			back = 0
		}
		for i, s := range a.steps {
			ui.Icon(c.Key(-i-1), iconChevronRight).Size(12, 12).TextColor(l.mute)
			name := dimNames[s.Dim] + "：" + displayName(s.Dim, s.Name)
			if i == len(a.steps)-1 {
				ui.Text(c.Key(i), name).FontSize(16).FontWeight(600).SingleLine().Shrink(1).MinWidth(0).Padding(0, 8)
			} else if crumb(i, name, "返回"+name) {
				back = i + 1
			}
		}
	})
	if back >= 0 {
		a.back(back)
		c.Invalidate()
	}
}

func (a *app) processHint(c *ui.Context) {
	l := lookOf(c.Theme())
	// The button's corners follow the row's: 24 less the 8 around it.
	ui.Row(c).Gap(gapRow).Padding(gapItem, gapItem, gapItem, padding).Radius(compact/2+gapItem).
		Background(l.card).Border(1, l.cardEdge).Shadow(0, 8, 24, -6, l.shadow).
		AlignItems(ui.Center).Children(func() {
		ui.Text(c, "按进程统计尚未开启，内核不会报告连接属于哪个进程。").FontSize(13).Grow(1).Basis(0)
		if primaryButton(c, "去开启", compact).Clicked() {
			a.page = pageSettings
			c.Invalidate()
		}
	})
}

var tableColumns = []ui.TableColumn{
	{Title: "名称", ID: colName, MinWidth: 180, Sortable: true},
	{Title: "走势", ID: colTrend, Width: 96},
	{Title: "合计", ID: colTotal, Width: 88, Align: ui.End, Sortable: true},
	{Title: "上传", ID: colUp, Width: 84, Align: ui.End, Sortable: true},
	{Title: "下载", ID: colDown, Width: 84, Align: ui.End, Sortable: true},
	{Title: "连接数", ID: colConns, Width: 72, Align: ui.End, Sortable: true},
}

// rowsTable lists the names of the dimension, which a click looks into.
func (a *app) rowsTable(c *ui.Context, li *listing, fresh bool) {
	l := lookOf(c.Theme())
	d := &a.data
	rows := li.sorted
	var top int64
	if len(li.found) > 0 {
		top = li.found[0].Bytes()
	}
	icon := dimIcon(d.by)
	t := a.drawn
	canOpen := a.canOpen(fresh)
	var opened string
	open := false
	// The rows in view, and those of them without a line yet.
	var seen, missing []string

	a.table.Selected = &a.selected
	a.table.Sort = &a.sort
	a.table.Key = func(i int) any { return rows[i].Name }
	a.table.Label = func(i int) string { return displayName(d.by, rows[i].Name) }
	table := ui.Table(c.Key("rows"), &a.table, tableColumns, len(rows), func(row, col int) {
		r := rows[row]
		id := tableColumns[col].ID
		color := l.kindColor(proxiedMostly(r))
		// The cell fills its column, so that a click anywhere in the row
		// is over one.
		cell := ui.Row(c).Gap(gapItem).AlignItems(ui.Center).FillWidth()
		if id != colName && id != colTrend {
			cell.Justify(ui.End)
		}
		if canOpen && cell.RowClicked() {
			opened, open = r.Name, true
		}
		if id == colName {
			cell.Height(40).Gap(10).Padding(0, gapRow, 0, 4)
		}
		cell.Children(func() {
			switch id {
			case colName:
				share := float32(0)
				if top > 0 {
					share = float32(r.Bytes()) / float32(top)
				}
				ui.Icon(c, icon).Size(16, 16).TextColor(l.mute)
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(5).Children(func() {
					ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
						name := ui.Text(c, displayName(d.by, r.Name)).FontWeight(500).SingleLine().Shrink(1).MinWidth(0)
						if r.Name == "" {
							name.TextColor(l.mute)
						}
						// How it left, where the name does not say: a word,
						// never the color alone.
						if kind := kindOf(r); kind == "混合" || (kind != "" && d.by != store.DimNode) {
							note(c, kind).FontSize(11).NoWrap()
						}
					})
					shareBar(c, share*stagger(t, min(row, 10), 11, 0.3), color)
				})
			case colTrend:
				seen = append(seen, r.Name)
				if s, ok := d.spark[r.Name]; ok {
					sparkline(c, s, color, t).Size(80, 22)
				} else {
					missing = append(missing, r.Name)
				}
			case colTotal:
				num(c, formatBytes(r.Bytes())).FontWeight(600)
			case colUp:
				num(c, formatBytes(r.Upload)).TextColor(l.mute)
			case colDown:
				num(c, formatBytes(r.Download)).TextColor(l.mute)
			case colConns:
				num(c, formatCount(r.Conns)).TextColor(l.mute)
			}
		})
	}).Grow(1).Basis(0).MinHeight(160).Radius(cardRadius).Background(l.card).Border(1, l.cardEdge).
		InsetShadow(0, 1, 0, 0, l.cardHi).Shadow(0, 12, 32, -8, l.shadow).Label("流量明细")
	if canOpen && table.Submitted() && a.selected >= 0 && a.selected < len(rows) {
		opened, open = rows[a.selected].Name, true
	}
	table.Children(func() {
		if len(rows) == 0 && fresh {
			ui.Text(c, emptyText(li)).TextColor(l.mute).Padding(24).TextAlign(ui.Center)
		}
	})
	if fresh {
		a.lines(seen, missing)
	}
	if open {
		a.open(opened)
		c.Invalidate()
	}
}

// emptyText says why a listing has no rows.
func emptyText(li *listing) string {
	if li.query != "" && len(li.src) > 0 {
		return "没有匹配的名称"
	}
	return "这段时间没有流量"
}

// rankMap shows the names as a treemap: how the whole is shared between
// what was proxied and what was not, and among the names of each. A click
// looks into a name, and one on the rest of a kind lists them.
func (a *app) rankMap(c *ui.Context, li *listing, fresh bool) {
	l := lookOf(c.Theme())
	d := &a.data
	if li.tiles == nil {
		li.tiles = mapOf(d.by, li.found, [2]int64{}, [2]int{})
	}
	m := li.tiles
	whole := m.whole()
	canOpen := a.canOpen(fresh)
	var opened string
	open := false
	card(c).Grow(1).Basis(0).MinHeight(200).Padding(padding).Gap(gapItem).Label(dimNames[d.by] + "的份额").Children(func() {
		if whole == 0 {
			if fresh {
				ui.Text(c, emptyText(li)).TextColor(l.mute).Padding(24).TextAlign(ui.Center)
			}
			return
		}
		// What the two colors are, and how the whole splits between them.
		ui.Row(c).Gap(16).Padding(0, 4).AlignItems(ui.Center).Children(func() {
			for k, name := range [2]string{"代理", "直连"} {
				if m.sums[k] == 0 {
					continue
				}
				share := formatShare(m.sums[k], whole)
				ui.Row(c.Key(k)).Gap(6).AlignItems(ui.Center).Label(name + "占 " + share).Children(func() {
					dot(c, l.kindColor(k == 0))
					note(c, name).FontSize(11).NoWrap()
					num(c, share).FontSize(11).FontWeight(600)
				})
			}
			ui.Spacer(c)
			hint := "每块的大小是它的流量"
			if canOpen {
				hint += "，点一块看它里面"
			}
			note(c, hint).FontSize(11).SingleLine()
		})
		area := ui.Box(c).Grow(1).Basis(0)
		it, lined := a.treemap(c, area, m, d.spark, 780, 320)
		// The largest tiles show the line of their traffic: read for those
		// that have none yet.
		var missing []string
		for _, name := range lined {
			if _, ok := d.spark[name]; !ok {
				missing = append(missing, name)
			}
		}
		a.lines(lined, missing)
		switch {
		case it == nil:
		case it.Rest > 0:
			// The rest are in the list, past the first.
			a.form.Rank = rankList
			c.Invalidate()
		case canOpen:
			opened, open = it.Key, true
		}
	})
	if open {
		a.open(opened)
		c.Invalidate()
	}
}

// trendTiles is how many names the ranking draws a line of traffic for.
const trendTiles = 24

// rankTrend shows a line of traffic over the range for each of the first
// names, side by side: when each was busy. Each is drawn to its own peak,
// which it names, as the first would flatten the others.
func (a *app) rankTrend(c *ui.Context, li *listing, fresh bool) {
	l := lookOf(c.Theme())
	d := &a.data
	rows := li.sorted
	n := min(len(rows), trendTiles)
	canOpen := a.canOpen(fresh)
	var opened string
	open := false
	var seen, missing []string
	per := "天"
	if d.lineHourly {
		per = "时"
	}
	stepName := func(i int) string {
		at := d.lineStep(i)
		if d.lineHourly {
			return fmt.Sprintf("%s %d 时", at.Format("1 月 2 日"), at.Hour())
		}
		return at.Format("1 月 2 日")
	}
	t := a.drawn
	box := ui.Scroll(c.Key("trend")).Grow(1).Basis(0).MinHeight(160).Gap(gapRow).Label("各项的走势")
	cols := 3
	if w := box.Bounds().W; w > 0 {
		cols = min(max(int(w/250), 1), 4)
	}
	box.Children(func() {
		if n == 0 {
			if fresh {
				card(c).Children(func() {
					ui.Text(c, emptyText(li)).TextColor(l.mute).Padding(24).TextAlign(ui.Center).FillWidth()
				})
			}
			return
		}
		ui.Grid(c).Columns(cols).Gap(inset).Children(func() {
			for i := range n {
				r := rows[i]
				name := displayName(d.by, r.Name)
				color := l.kindColor(proxiedMostly(r))
				line, ok := d.spark[r.Name]
				seen = append(seen, r.Name)
				if !ok {
					missing = append(missing, r.Name)
				}
				var peak int64
				for _, v := range line {
					peak = max(peak, v)
				}
				tile := ui.ButtonBase(c.Key("row:"+r.Name)).Column().AlignItems(ui.Stretch).Padding(12, 14, 10, 14).Gap(6).
					Radius(16).Background(l.card).Border(1, l.cardEdge).InsetShadow(0, 1, 0, 0, l.cardHi).
					Label(name + " 的走势")
				if !canOpen {
					tile.Disabled(true).DimDisabled(false)
				} else if tile.Hovered() {
					tile.Border(1, color.Alpha(0.6))
				}
				if tile.Clicked() && canOpen {
					opened, open = r.Name, true
				}
				tile.Children(func() {
					ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
						ui.Text(c, name).FontSize(13).FontWeight(500).SingleLine().Grow(1).Basis(0).MinWidth(0)
						num(c, formatBytes(r.Bytes())).FontSize(13).FontWeight(600)
					})
					// The chart leaves the pointer to the tile, which a click
					// anywhere looks into; the step under the pointer is read
					// from anywhere over the tile, above or below the line.
					chart := ui.Box(c).Height(56).PassThrough()
					hover := -1
					if x, _, over := tile.PointerPosition(); over && len(line) > 1 {
						if cb := chart.Bounds(); cb.W > 0 {
							x -= cb.X - tile.Bounds().X
							hover = min(max(int(x/cb.W*float32(len(line)-1)+0.5), 0), len(line)-1)
						}
					}
					k := stagger(t, min(i, 11), 12, 0.3)
					chart.Draw(func(p *ui.Painter, r ui.Rect) {
						base := r.Y + r.H - 1
						p.Line(r.X, base, r.X+r.W, base, 1, l.line)
						if len(line) < 2 || peak == 0 {
							return
						}
						pts := make([]ui.Point, len(line))
						for j, v := range line {
							pts[j] = ui.Point{X: r.X + r.W*float32(j)/float32(len(line)-1), Y: base - (r.H-5)*float32(v)/float32(peak)}
						}
						traceArea(p, pts, base, color, 0.24, k)
						p.StrokePath(curve(pts).Trim(0, k), 1.5, color)
						if hover >= 0 {
							at := pts[hover]
							p.Line(at.X, r.Y, at.X, base, 1, l.mute.Alpha(0.5))
							p.FillPath((&ui.Path{}).Circle(at.X, at.Y, 3), color)
						}
					})
					ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
						switch {
						case hover >= 0:
							note(c, stepName(hover)).FontSize(11).SingleLine().Grow(1).Basis(0).MinWidth(0)
							num(c, formatBytes(line[hover])).FontSize(11).FontWeight(600)
						case !ok:
							note(c, "正在读取…").FontSize(11)
						default:
							if kind := kindOf(r); kind != "" {
								note(c, kind).FontSize(11).NoWrap()
							}
							ui.Spacer(c)
							num(c, "最高 "+formatBytes(peak)+"/"+per).FontSize(11).TextColor(l.mute)
						}
					})
				})
			}
		})
		if len(rows) > n {
			note(c, fmt.Sprintf("这里画出前 %d 个的走势，各按自己的最高点画；其余 %d 个在列表里。", n, len(rows)-n)).FontSize(11).Padding(0, 4)
		} else {
			note(c, "每一格按自己的最高点画，高度不能在格子之间比较。").FontSize(11).Padding(0, 4)
		}
	})
	if fresh {
		a.lines(seen, missing)
	}
	if open {
		a.open(opened)
		c.Invalidate()
	}
}
