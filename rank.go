package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/store"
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
			ui.Spinner(c).Label(tr("正在读取", "Loading "))
		}
		ui.Spacer(c)
		if len(d.sources) > 1 {
			options := []string{allSources()}
			for _, key := range d.sources {
				options = append(options, sourceLabel(key))
			}
			glassSelect(c, "source", &a.source, options, rowHeight).Width(156).Label(tr("来源", "Source"))
		}
		if a.rangeIndex() == rangeCustom {
			l := lookOf(c.Theme())
			applyGlass(ui.DateInput(c.Key("from"), &a.customFrom).Width(132).Height(rowHeight).Radius(rowHeight/2).Border(0, ui.Color{}), l, glassKindControl).Label(tr("开始日期", "Start date"))
			note(c, tr("至", "–"))
			applyGlass(ui.DateInput(c.Key("to"), &a.customTo).Width(132).Height(rowHeight).Radius(rowHeight/2).Border(0, ui.Color{}), l, glassKindControl).Label(tr("结束日期", "End date"))
		}
		glassSelect(c, "range", &a.rangeName, rangeNames(), rowHeight).Width(124).Label(tr("时间范围", "Time range"))
	}, func() {
		dims := a.dims()
		// Narrower than its controls, the row wraps onto a second line.
		ui.Row(c).Gap(gapRow).AlignItems(ui.Center).Wrap().Children(func() {
			if len(dims) > 1 {
				names := make([]string, len(dims))
				for i, dim := range dims {
					names[i] = dimName(dim)
				}
				glassSegmented(c, len(a.steps), &a.byIndex, compact, names...).Label(tr("分组方式", "Group by"))
			} else if len(dims) == 1 {
				heading(c, tr("按", "By ")+dimName(dims[0])).Padding(0, 4)
			}
			ui.Spacer(c)
			before := a.query
			searchField(c, "search", &a.query, &a.search, tr("搜索", "Search ")+dimNoun(d.by), compact).Width(196)
			if a.query != before {
				a.selected = -1
			}
			glassSegmented(c, "form", &a.form.Rank, compact, rankFormNames()...).Label(tr("显示方式", "View"))
		})
		li := a.listed()
		a.rankSummary(c, li)
		if d.by == store.DimProcess {
			// Whether any process is told at all: what a kernel does not say
			// the process of is listed under no name.
			named := slices.ContainsFunc(d.rows, func(r store.Row) bool { return r.Name != "" })
			if msg, canEnable := processHintKind(d.status, a.col.ProcessTracking(), named); msg != "" {
				a.processHint(c, msg, canEnable)
			}
		}
		if a.form.Rank != rankMap && a.mapExp.active() {
			a.mapExp.clear()
		}
		// The treemap's zoom is of the treemap alone, in one range, source
		// and search: the list and the lines have none, and another of those
		// lays the levels out anew.
		if a.form.Rank != rankMap {
			a.mapZoom.clear()
		} else {
			a.mapZoom.clearContext(a.zoomContext())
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
			note(c, fmt.Sprintf(tr("这里只读出流量最多的 %d 个%s，其余的合计 %s（占 %s），搜索也找不到它们。缩短时间范围，或先点进某一项，就能看全。", "Only the top %d %s are read here; the rest add up to %s (%s), and search cannot find them. Shorten the range, or open an item first, to see them all."),
				len(d.rows), dimNoun(d.by), formatBytes(max(named-read, 0)), formatShare(max(named-read, 0), named))).FontSize(11).Padding(0, 4)
		}
		// What is booked to no one stands among the numbers above, where
		// the pointer says what it is. Only when it is much is it said here
		// as well: the names then add up to clearly less than the whole.
		if n, all := d.totals.Unattributed.Bytes(), d.totals.All().Bytes(); len(a.steps) == 0 && n*unattributedMuch >= all && n > 0 {
			note(c, fmt.Sprintf(tr("有 %s 未归属（占 %s），不在上面的名称里：名称加起来比合计少这么多。", "%s (%s) is unattributed and under none of the names above, so the names add up to that much less than the total."), formatBytes(n),
				formatShare(n, all))).FontSize(11).Padding(0, 4)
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
	box := card(c)
	// The chart gives way to the numbers in a narrow window.
	chart := float32(240)
	if w := box.Bounds().W; w > 0 && w < 700 {
		chart = 150
	}
	box.Children(func() {
		ui.Row(c).Gap(24).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(gapRow).Children(func() {
				ui.Column(c).Gap(4).Children(func() {
					kicker(c, dimName(d.by)+" · "+a.rangeText())
					s := fmt.Sprintf(tr("共 %d 个%s", "%d %s"), len(d.rows), dimNoun(d.by))
					if d.cut {
						s = fmt.Sprintf(tr("流量最多的 %d 个%s", "Top %d %s"), len(d.rows), dimNoun(d.by))
					}
					if len(d.rows) > 3 && whole > 0 {
						s += tr("，前 3 个占 ", ", top 3 take ") + formatShare(first3, whole)
					}
					switch {
					case len(d.rows) == 0:
						s = tr("这段时间没有流量", "No traffic in this period")
					case searched && len(li.found) == 0:
						s = fmt.Sprintf(tr("没有名称里含“%s”的%s", "No %[2]s contain \"%[1]s\""), strings.TrimSpace(a.query), dimNoun(d.by))
					case searched:
						s = fmt.Sprintf(tr("%d 个%s含“%s”，占这段时间的 %s", "%d %s contain \"%s\", %s of this period"), len(li.found), dimNoun(d.by),
							strings.TrimSpace(a.query), formatShare(whole, named))
					}
					headline(c, s)
				})
				ui.Row(c).GapX(22).GapY(gapItem).AlignItems(ui.Start).Wrap().Children(func() {
					// A number with its name over it; one whose name needs
					// saying what it is has a mark for it, and says it once
					// the pointer rests on it.
					fig := func(name, value string, color ui.Color, help ...string) {
						e := ui.Column(c.Key(name)).Gap(2).Label(name + " " + value)
						e.Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								if color.A > 0 {
									dot(c, color)
								}
								note(c, name).FontSize(11).NoWrap()
								if len(help) > 0 {
									helpMark(c)
								}
							})
							num(c, value).FontSize(15).FontWeight(600)
						})
						if len(help) > 0 {
							hint(c, e, help...)
						}
					}
					if searched {
						// Of the names found alone.
						fig(tr("合计", "Total"), formatBytes(whole), ui.Color{})
						fig(tr("代理", "Proxy"), formatBytes(li.proxied), l.proxy)
						fig(tr("直连", "Direct"), formatBytes(whole-li.proxied), l.direct)
						fig(tr("上传", "Upload"), formatBytes(li.total.Upload), ui.Color{})
						fig(tr("下载", "Download"), formatBytes(li.total.Download), ui.Color{})
						fig(tr("连接数", "Connections"), formatCount(li.total.Conns), ui.Color{})
						return
					}
					fig(tr("合计", "Total"), formatBytes(all.Bytes()), ui.Color{})
					fig(tr("代理", "Proxy"), formatBytes(d.totals.Proxy.Bytes()), l.proxy)
					fig(tr("直连", "Direct"), formatBytes(d.totals.Direct.Bytes()+d.totals.Reject.Bytes()), l.direct)
					if n := d.totals.Unattributed.Bytes(); n > 0 {
						// So that the kinds add up to the total.
						fig(tr("未归属", "Unattributed"), formatBytes(n), l.other,
							fmt.Sprintf(tr("占这段时间的 %s，不在下面的名称里。", "%s of this period, under none of the names below."), formatShare(n, all.Bytes())), unattributedHelp())
					}
					fig(tr("上传", "Upload"), formatBytes(all.Upload), ui.Color{})
					fig(tr("下载", "Download"), formatBytes(all.Download), ui.Color{})
					fig(tr("连接数", "Connections"), formatCount(all.Conns), ui.Color{})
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
	return ui.Box(c).Shrink(0).Label(tr("这段时间的走势", "Trend over this period")).Draw(func(p *ui.Painter, r ui.Rect) {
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
		pageTitle(c, tr("排行", "Ranking"))
		return
	}
	back := -1
	if glassIconButton(c, iconChevronLeft, tr("返回上一层", "Back"), rowHeight).Clicked() {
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
		if crumb("root", tr("排行", "Ranking"), tr("返回排行", "Back to Ranking")) {
			back = 0
		}
		for i, s := range a.steps {
			ui.Icon(c.Key(-i-1), iconChevronRight).Size(12, 12).TextColor(l.mute)
			name := dimName(s.Dim) + tr("：", ": ") + displayName(s.Dim, s.Name)
			if i == len(a.steps)-1 {
				ui.Text(c.Key(i), name).FontSize(16).FontWeight(600).SingleLine().Shrink(1).MinWidth(0).Padding(0, 8)
			} else if crumb(i, name, tr("返回", "Back to ")+name) {
				back = i + 1
			}
		}
	})
	if back >= 0 {
		// In the treemap the level gone back to zooms out; elsewhere it is
		// back alone.
		a.zoomBack(back)
		c.Invalidate()
	}
}

// processHintKind says why the ranking by process may tell no processes, by
// the kernels that are connected, and whether the switch in the settings
// mends it. A mihomo is told to look processes up while it runs, which the
// switch does; a sing-box looks them up when its own configuration says so,
// and is said so only while it tells none (hasRows is whether any process
// is listed by name); a v2ray and an Xray count by outbound and know of no
// process. With no kernel connected the switch is offered as it was, and
// with nothing to say msg is empty.
func processHintKind(status []collector.Status, tracking, hasRows bool) (msg string, canEnable bool) {
	var connected, aggregate int
	var mihomo, singbox bool
	for _, s := range status {
		if !s.Connected {
			continue
		}
		connected++
		if s.Aggregate {
			aggregate++
		}
		switch s.Kernel {
		case "", collector.KernelMihomo:
			mihomo = true
		case collector.KernelSingBox:
			singbox = true
		}
	}
	switch {
	case !tracking && (mihomo || connected == 0):
		return tr("按进程统计尚未开启，内核不会报告连接属于哪个进程。", "Counting by process is off, so the kernel does not report which process a connection belongs to."), true
	case connected > 0 && aggregate == connected:
		return tr("当前连接的 v2ray / xray 仅提供按出站统计，不报告连接所属进程。", "The connected v2ray / xray counts by outbound only and reports no processes."), false
	case singbox && !mihomo && !hasRows:
		return tr("sing-box 需要在自身配置中开启 route.find_process 才会报告连接所属进程。", "sing-box reports the process of a connection only when its own config turns on route.find_process."), false
	}
	return "", false
}

// processHint says why no processes are told, with a button to the switch
// in the settings where that mends it.
func (a *app) processHint(c *ui.Context, msg string, canEnable bool) {
	l := lookOf(c.Theme())
	// A card, its button a pill gapItem in; as high without one.
	applyGlassCard(ui.Row(c).Gap(gapRow).Padding(gapItem, gapItem, gapItem, cardPad).MinHeight(compact+2*gapItem), l, cardRadius).
		AlignItems(ui.Center).Children(func() {
		ui.Text(c, msg).FontSize(13).Grow(1).Basis(0)
		if canEnable && primaryButton(c, tr("去开启", "Turn on"), compact).Clicked() {
			a.page = pageSettings
			c.Invalidate()
		}
	})
}

func tableColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{Title: tr("名称", "Name"), ID: colName, MinWidth: 180, Sortable: true},
		{Title: tr("走势", "Trend"), ID: colTrend, Width: 96},
		{Title: tr("合计", "Total"), ID: colTotal, Width: 88, Align: ui.End, Sortable: true},
		{Title: tr("上传", "Up"), ID: colUp, Width: 84, Align: ui.End, Sortable: true},
		{Title: tr("下载", "Down"), ID: colDown, Width: 84, Align: ui.End, Sortable: true},
		{Title: tr("连接数", "Conns"), ID: colConns, Width: 72, Align: ui.End, Sortable: true},
	}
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
	columns := tableColumns()
	table := ui.Table(c.Key("rows"), &a.table, columns, len(rows), func(row, col int) {
		r := rows[row]
		id := columns[col].ID
		color := a.rowColor(l, r)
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
				// A group shows its own icon, in the color of the node most
				// of it left by; other names that of their dimension.
				if icon := groupIcon(d.by, r.Name); icon != nil {
					ui.Icon(c, icon).Size(16, 16).TextColor(color)
				} else {
					ui.Icon(c, dimIcon(d.by)).Size(16, 16).TextColor(l.mute)
				}
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(5).Children(func() {
					ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
						name := ui.Text(c, displayName(d.by, r.Name)).FontWeight(500).SingleLine().Shrink(1).MinWidth(0)
						if r.Name == "" {
							name.TextColor(l.mute)
						}
						// How it left, where the name does not say: a word,
						// never the color alone.
						if kind := kindOf(r); kind == tr("混合", "Mixed") || (kind != "" && d.by != store.DimNode) {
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
	}).Grow(1).Basis(0).MinHeight(160).Label(tr("流量明细", "Traffic details"))
	// The table is a surface of glass, as a card: its header and its rows
	// have no background of their own, so the glass shows under them.
	applyGlassCard(table, l, cardRadius)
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
		return tr("没有匹配的名称", "No matching names")
	}
	return tr("这段时间没有流量", "No traffic in this period")
}

// rankMap shows the names as a treemap: how the whole is shared between
// what was proxied and what was not, and among the names of each. A click
// expands a name in place to show its next dimension while keeping siblings
// visible around it, and a click on a name inside it expands that one in
// its turn, in place as well, as deep as there are dimensions. A container
// has no buttons: a click on its bar, a right click, Escape or the button
// over the treemap collapses it, and the arrows step it. Clicking the rest
// of a kind lists them.
func (a *app) rankMap(c *ui.Context, li *listing, fresh bool) {
	l := lookOf(c.Theme())
	d := &a.data
	if li.tiles == nil {
		li.tiles = mapOf(d.by, li.found, [2]int64{}, [2]int{})
	}
	m := li.tiles
	whole := m.whole()
	canOpen := a.canOpen(fresh)
	exp := &a.mapExp
	exp.syncContext(d.key + "\x00" + li.query)
	if exp.active() && !canOpen {
		exp.clear()
	}
	// Escape goes one way out at a time: it collapses the deepest tile
	// expanded in place, one level each time, and with none expanded steps
	// back up a level of the page, zooming out. In the search it is the
	// field's own.
	escBack := false
	switch {
	case exp.active():
		if c.Shortcut(0, ui.KeyEscape) {
			exp.pop()
			c.Invalidate()
		}
	case len(a.steps) > 0 && !a.search.Focused(c):
		escBack = c.Shortcut(0, ui.KeyEscape)
	}
	if whole == 0 && fresh {
		// Nothing to zoom into, or back out to.
		a.mapZoom.settle()
	}
	// The arrows step the deepest tile expanded among its siblings.
	if exp.active() && !a.search.Focused(c) {
		switch {
		case c.Shortcut(0, ui.KeyLeft):
			if exp.step(-1) {
				a.loadMapSub()
				c.Invalidate()
			}
		case c.Shortcut(0, ui.KeyRight):
			if exp.step(1) {
				a.loadMapSub()
				c.Invalidate()
			}
		}
	}
	if exp.active() && fresh {
		a.loadMapSub()
	}
	var res rankMapResult
	resetClicked := false
	card(c).Grow(1).Basis(0).MinHeight(200).Gap(gapItem).Label(dimName(d.by) + tr("的份额", " share")).Children(func() {
		if whole == 0 {
			if fresh {
				ui.Text(c, emptyText(li)).TextColor(l.mute).Padding(24).TextAlign(ui.Center)
			}
			return
		}
		// What the colors are, and how the whole splits between them: the
		// nodes it left by, the most first, and what went direct.
		ui.Row(c).Height(24).Gap(16).AlignItems(ui.Center).Children(func() {
			for i, part := range exitLegend(l, a.exitParts(l, m.exits(), m.sums[1]), mapLegend) {
				share := formatShare(part.bytes, whole)
				ui.Row(c.Key(i)).Gap(6).AlignItems(ui.Center).Shrink(0).Label(part.name + tr("占 ", " ") + share).Children(func() {
					dot(c, part.color)
					name := ui.Text(c, part.name).FontSize(11).SingleLine().TruncateMiddle().MaxWidth(132)
					if part.direct || part.nodes > 0 {
						name.TextColor(l.mute)
					}
					num(c, share).FontSize(11).FontWeight(600)
				})
			}
			ui.Spacer(c).MinWidth(0)
			if exp.active() {
				reset := ui.ButtonBase(c.Key("reset-expand")).Height(24).Padding(0, 8, 0, 10).Radius(12).
					Row().Gap(4).AlignItems(ui.Center).Shrink(0).
					Background(l.faint).
					Label(tr("恢复全部比例", "Show all")).Tooltip(tr("收起展开的块，恢复原始流量比例 (Esc)", "Collapse the expanded blocks and show all at their true sizes (Esc)"))
				if reset.Hovered() {
					reset.Background(l.hover)
				}
				if reset.Clicked() {
					resetClicked = true
				}
				reset.Children(func() {
					ui.Text(c, tr("恢复全部比例", "Show all")).FontSize(11).FontWeight(500).TextColor(l.ink).NoWrap()
					ui.Icon(c, iconClose).Size(11, 11).TextColor(l.mute)
				})
			} else {
				hint := tr("每块的大小是它的流量", "Each block's size is its traffic")
				if canOpen {
					hint += tr("，点一块展开里面", "; click one to open it")
				}
				note(c, hint).FontSize(11).SingleLine().Shrink(1).MinWidth(0)
			}
		})
		area := ui.Box(c).Grow(1).Basis(0)
		res = a.rankTreemap(c, area, m, d.spark, 780, 320)
		// The largest tiles show the line of their traffic: read for those
		// that have none yet.
		var missing []string
		for _, name := range res.lined {
			if _, ok := d.spark[name]; !ok {
				missing = append(missing, name)
			}
		}
		a.lines(res.lined, missing)
	})
	// What was clicked, the nearest way out first. The levels are as they
	// were built: a click is on what a frame showed.
	depth := exp.depth()
	switch {
	case escBack:
		a.zoomBack(len(a.steps) - 1)
		c.Invalidate()
	case resetClicked || res.collapsed:
		exp.collapseAll()
		c.Invalidate()
	case res.popped && depth > 0:
		exp.pop()
		c.Invalidate()
	case res.popTo > 0 && depth > 0:
		// A level of the outer container's trail: back to it.
		exp.popTo(res.popTo)
		c.Invalidate()
	case res.leafClick != nil && depth >= 2:
		// A name inside the nested container.
		it := res.leafClick
		if it.Rest > 0 {
			// The rest are in the list, which has no zoom.
			a.mapZoom.clear()
			a.listPath(exp.frames)
		} else if subDim, ok := a.nextExpandDim(exp.frames); ok {
			// It expands in place in its turn, a level deeper. With no
			// dimension left to show inside it, it stays as it is.
			exp.focusChild(exp.frames[depth-1].subDim, it.Key, it.Proxied, subDim)
			a.loadMapSub()
		}
		c.Invalidate()
	case res.bodyClick != nil && depth > 0:
		// A name in the outer container's body: one inside the tile of the
		// treemap, or, with a tile expanded there, one of that tile's
		// siblings.
		it := res.bodyClick
		switch {
		case it.Rest > 0:
			// The rest are in the list, which has no zoom: those of the
			// level the body shows the names of.
			a.mapZoom.clear()
			a.listPath(exp.frames[:max(depth-1, 1)])
		case depth >= 2:
			// A sibling takes the deepest level's place, and is asked for
			// what the deepest was.
			deepest := exp.frames[depth-1]
			exp.focusChild(deepest.dim, it.Key, it.Proxied, deepest.asks())
			a.loadMapSub()
		default:
			// It expands in place inside the tile of the treemap. With no
			// dimension left to show inside it, it stays as it is.
			if subDim, ok := a.nextExpandDim(exp.frames); ok {
				exp.focusChild(exp.frames[0].subDim, it.Key, it.Proxied, subDim)
				a.loadMapSub()
			}
		}
		c.Invalidate()
	case res.clicked != nil:
		if res.clicked.Rest > 0 {
			// The rest are in the list, past the first.
			exp.clear()
			a.form.Rank = rankList
			c.Invalidate()
		} else if canOpen {
			// A tile of the treemap itself: it expands in place, in the
			// place of another that was, with what was expanded inside that.
			if subDim, ok := a.nextExpandDim(nil); ok {
				exp.focusTop(d.by, res.clicked.Key, res.clicked.Proxied, subDim)
				a.loadMapSub()
				c.Invalidate()
			} else {
				a.open(res.clicked.Key)
				c.Invalidate()
			}
		}
	}
}

// mapLegend is how many colors the treemap's legend names at the most: the
// nodes past it are one.
const mapLegend = 5

// trendTiles is how many names the ranking draws a line of traffic for.
const trendTiles = 24

// rankTrend shows the traffic of the first names over the range: the first
// few together in one chart, at one scale, and under it a line for each,
// side by side: when each was busy. Each of those is drawn to its own peak,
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
	per := tr("天", "day")
	if d.lineHourly {
		per = tr("时", "hour")
	}
	t := a.drawn
	box := ui.Scroll(c.Key("trend")).Grow(1).Basis(0).MinHeight(160).Gap(gapRow).Label(tr("各项的走势", "Trends of the items"))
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
		// Together first, at one scale; then each alone, to its own peak.
		together, lacking, over, clicked := a.trendTogether(c, li, canOpen)
		seen, missing = append(seen, together...), append(missing, lacking...)
		if clicked != "" {
			opened, open = clicked, true
		}
		// The step the pointer is over there is read in every line here.
		shared := a.hotGet("trend")
		ui.Row(c).Padding(4, 4, 0, 4).Gap(gapItem).AlignItems(ui.Baseline).Children(func() {
			if len(rows) > n {
				kicker(c, fmt.Sprintf(tr("前 %d 个各自的走势", "Trends of the top %d"), n))
			} else {
				kicker(c, tr("各自的走势", "Trends, one by one"))
			}
			caption := tr("各按自己的最高点画，格子之间不比高低", "Each is drawn to its own peak; the cells do not compare")
			if len(rows) > n {
				caption += fmt.Sprintf(tr("；其余 %d 个在列表里", "; the other %d are in the list"), len(rows)-n)
			}
			note(c, caption).FontSize(11).SingleLine().Shrink(1).MinWidth(0)
		})
		ui.Grid(c).Columns(cols).Gap(inset).Children(func() {
			for i := range n {
				r := rows[i]
				name := displayName(d.by, r.Name)
				color := a.rowColor(l, r)
				hue := a.hueOf(r.Name)
				line, ok := d.spark[r.Name]
				seen = append(seen, r.Name)
				if !ok {
					missing = append(missing, r.Name)
				}
				var peak int64
				for _, v := range line {
					peak = max(peak, v)
				}
				// A tile of glass drawn with gradients: there are two dozen
				// of them, which panes reading what is behind them would
				// cost too much for.
				tile := ui.ButtonBase(c.Key("row:"+r.Name)).Column().AlignItems(ui.Stretch).Padding(12, 14).Gap(6).
					Label(name + tr(" 的走势", " trend"))
				if !canOpen {
					applyGlassTile(tile, l, cardRadius, ui.Color{}, false)
					tile.Disabled(true).DimDisabled(false)
				} else if tile.Hovered() {
					// Under the pointer its rim lights in its color, and it
					// lifts a little.
					applyGlassTile(tile, l, cardRadius, color, true)
				} else {
					applyGlassTile(tile, l, cardRadius, ui.Color{}, false)
				}
				if hue >= 0 && tile.Hovered() {
					over = hue
				}
				if tile.Clicked() && canOpen {
					opened, open = r.Name, true
				}
				tile.Children(func() {
					ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
						// Its color in the chart of them together, when it
						// has one.
						if hue >= 0 && hue < len(a.huedColors) {
							ui.Box(c).Size(10, 10).Radius(3).Shrink(0).Background(a.huedColors[hue])
						}
						if icon := groupIcon(d.by, r.Name); icon != nil {
							ui.Icon(c, icon).Size(14, 14).Shrink(0).TextColor(color)
						}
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
					if hover < 0 && shared >= 0 && shared < len(line) {
						hover = shared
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
							fillCircle(p, at.X, at.Y, 3, color)
						}
					})
					ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
						switch {
						case hover >= 0:
							note(c, d.stepName(hover)).FontSize(11).SingleLine().Grow(1).Basis(0).MinWidth(0)
							num(c, formatBytes(line[hover])).FontSize(11).FontWeight(600)
						case !ok:
							note(c, tr("正在读取…", "Loading…")).FontSize(11)
						default:
							if kind := kindOf(r); kind != "" {
								note(c, kind).FontSize(11).NoWrap()
							}
							ui.Spacer(c)
							num(c, tr("最高 ", "Peak ")+formatBytes(peak)+"/"+per).FontSize(11).TextColor(l.mute)
						}
					})
				})
			}
		})
		a.hotSet(c, "trendLayer", over)
	})
	if fresh {
		a.lines(seen, missing)
	}
	if open {
		a.open(opened)
		c.Invalidate()
	}
}
