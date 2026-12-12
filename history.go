package main

import (
	"fmt"
	"sort"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
)

// The history answers "from that day to now": the days of the year as a
// calendar, darker the more traffic, in which the last so many days are
// chosen at a click or any days by a drag; what the days chosen add up to;
// and the months, the weeks or the days of the week as columns.

// histPresets are the quick choices of days: the last so many, to today.
var histPresets = []struct {
	name string
	days int
}{{"一个月", 30}, {"三个月", 90}, {"半年", 182}, {"全年", 365}}

func (a *app) history(c *ui.Context) {
	a.frame(c, true, func() {
		pageTitle(c, "历史")
		ui.Spacer(c)
		names := make([]string, len(histPresets))
		for i, p := range histPresets {
			names[i] = p.name
		}
		// None of them is lit while the days chosen are dragged out; one
		// clicked then chooses its days again.
		if a.selFrom.IsZero() {
			glassSegmented(c, "span", &a.histSpan, rowHeight, names...).Label("选最近的日子")
		} else {
			pick := -1
			glassSegmented(c, "span", &pick, rowHeight, names...).Label("选最近的日子")
			if pick >= 0 {
				a.histSpan, a.selFrom, a.selTo = pick, time.Time{}, time.Time{}
				c.Invalidate()
			}
		}
	}, func() {
		a.calendarCard(c)
		a.chosenDays(c)
		a.spansCard(c)
		a.errorLine(c)
	})
}

// dayIndex is the place of a day in the history's days.
func (h *historyData) dayIndex(day time.Time) int {
	if h.start.IsZero() {
		return -1
	}
	return int(midnight(day).Sub(h.start).Hours()/24 + 0.5)
}

func (h *historyData) day(day time.Time) (store.Totals, bool) {
	i := h.dayIndex(day)
	if i < 0 || i >= len(h.days) {
		return store.Totals{}, false
	}
	return h.days[i], true
}

// selection is the days chosen, the first and the last: those dragged out,
// or the last so many of the quick choice, by default 30. Days before the
// first record are among them, drawn as they are, in outline.
func (a *app) selection() (from, to time.Time) {
	if !a.selFrom.IsZero() {
		return a.selFrom, a.selTo
	}
	today := midnight(a.now())
	n := histPresets[min(max(a.histSpan, 0), len(histPresets)-1)].days
	return today.AddDate(0, 0, -(n - 1)), today
}

// calLabels is how wide the calendar's names of the days are, on its left.
const calLabels = 26

// calMaxCell is how large a day of the calendar is at the most.
const calMaxCell = 30

// calSweep is how long the days chosen take to grow or shrink to those of
// another quick choice.
const calSweep = 280 * time.Millisecond

// calendarCard is the calendar: the year's weeks across, Monday to Sunday
// down, always all of them, so that a day keeps its place whatever is
// chosen.
func (a *app) calendarCard(c *ui.Context) {
	l := lookOf(c.Theme())
	h := &a.data.hist
	weeks := historyWeeks
	today := midnight(a.now())
	monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	first := monday.AddDate(0, 0, -7*(weeks-1))
	recorded := today.AddDate(0, 0, 1)
	if a.data.hasFirst {
		recorded = midnight(a.data.first.In(today.Location()))
	}
	dayAt := func(col, row int) time.Time { return first.AddDate(0, 0, 7*col+row) }

	// The steps of color: by fifths of the days with traffic, so that a
	// day of one large download does not leave the rest pale.
	var vals []int64
	for col := range weeks {
		for row := range 7 {
			if t, ok := h.day(dayAt(col, row)); ok && t.All().Bytes() > 0 {
				vals = append(vals, t.All().Bytes())
			}
		}
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	level := func(v int64) int {
		if v <= 0 || len(vals) == 0 {
			return 0
		}
		lv := 1
		for k := 1; k < 5; k++ {
			if v > vals[len(vals)*k/5] {
				lv = k + 1
			}
		}
		return lv
	}

	// The weeks fill the card from its left, a day up to calMaxCell.
	geom := func(w float32) (colW, rowH, left, top float32) {
		top = 20
		colW = min(max((w-calLabels)/float32(weeks), 1), calMaxCell)
		rowH = colW
		left = calLabels
		return
	}
	hover := a.hotDay
	from, to := a.selection()

	card(c).Label("每天的流量").Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			kicker(c, "每天的流量")
			if !hover.IsZero() {
				t, _ := h.day(hover)
				s := hover.Format("2006 年 1 月 2 日 ") + weekdays[hover.Weekday()] + "："
				switch {
				case hover.Before(recorded):
					s += "还没有开始记录"
				default:
					s += formatBytes(t.All().Bytes())
					if p := t.Proxy.Bytes(); p > 0 {
						s += "，代理 " + formatBytes(p)
					}
				}
				headline(c, s)
			} else {
				headline(c, "已选 "+spanText(from, to)+"，共 "+formatBytes(a.chosenTotals(from, to).All().Bytes()))
			}
		})
		grid := ui.Box(c).Height(20 + 7*30).Label("每天的流量日历")
		b := grid.Bounds()
		if b.W <= 0 {
			c.Invalidate()
		}
		_, rowNow, _, _ := geom(b.W)
		grid.Height(20 + 7*max(rowNow, 10))
		hover := time.Time{}
		if x, y, over := grid.PointerPosition(); over {
			colW, rowH, left, top := geom(b.W)
			col, row := int((x-left)/colW), int((y-top)/rowH)
			if x >= left && y >= top && col < weeks && row < 7 {
				if d := dayAt(col, row); !d.After(today) {
					hover = d
				}
			}
		}
		pressed := grid.Pressed()
		switch {
		case pressed && !hover.IsZero() && !a.selecting:
			a.selecting, a.selAnchor = true, hover
			a.selFrom, a.selTo = hover, hover
		case pressed && !hover.IsZero():
			a.selFrom, a.selTo = a.selAnchor, hover
			if a.selTo.Before(a.selFrom) {
				a.selFrom, a.selTo = a.selTo, a.selFrom
			}
		case !pressed && a.selecting:
			a.selecting = false
		}
		// What the heading says follows in the next frame.
		if nf, nt := a.selection(); !hover.Equal(a.hotDay) || !nf.Equal(from) || !nt.Equal(to) {
			a.hotDay = hover
			c.Invalidate()
		}
		from, to := a.selection()
		drawn := a.drawn
		// The days chosen as places in the calendar: they sweep to those of
		// another quick choice, and follow a drag at once.
		place := func(d time.Time) float32 { return float32(int(d.Sub(first).Hours()/24 + 0.5)) }
		lo, hi := place(from), place(to)
		if a.selecting {
			lo, hi = grid.Jump("from", lo), grid.Jump("to", hi)
		} else {
			lo = grid.AnimateTo("from", lo, ui.Animation{Duration: calSweep})
			hi = grid.AnimateTo("to", hi, ui.Animation{Duration: calSweep})
		}
		last := int(place(today))
		edgeFrom, edgeTo := max(int(lo+0.5), 0), min(int(hi+0.5), last)
		grid.Draw(func(p *ui.Painter, r ui.Rect) {
			colW, rowH, left, top := geom(r.W)
			least := min(colW, rowH)
			gap := max(least*0.14, 1.5)
			rad := min(least*0.22, 4)
			// The months above, where each starts.
			for col := range weeks {
				if d := dayAt(col, 0); d.Day() <= 7 {
					p.RichText(r.X+left+float32(col)*colW, r.Y, 0, ui.Span{Text: fmt.Sprintf("%d月", d.Month()), Size: 10, Color: l.mute})
				}
			}
			for i, name := range []string{"一", "三", "五", "日"} {
				row := []int{0, 2, 4, 6}[i]
				span := ui.Span{Text: name, Size: 10, Color: l.mute}
				_, th := p.MeasureText(0, span)
				p.RichText(r.X+left-calLabels, r.Y+top+float32(row)*rowH+(rowH-gap-th)/2, 0, span)
			}
			for col := range weeks {
				// Drawing in, the weeks fill from the oldest to now.
				show := stagger(drawn, col, weeks, 0.6)
				for row := range 7 {
					d := dayAt(col, row)
					if d.After(today) {
						continue
					}
					box := ui.Rect{X: r.X + left + float32(col)*colW, Y: r.Y + top + float32(row)*rowH, W: colW - gap, H: rowH - gap}
					i := col*7 + row
					chosen := i >= edgeFrom && i <= edgeTo
					if d.Before(recorded) {
						// Before the first record: no day of traffic, not a
						// day of none. Chosen, its outline is darker.
						edge := l.faint
						if chosen {
							edge = l.mute.Alpha(0.45)
						}
						if show >= 0.02 {
							p.Stroke(box, edge.Alpha(show), rad, 1)
						}
					} else {
						t, _ := h.day(d)
						color := l.heat[level(t.All().Bytes())]
						if !chosen {
							color = color.Alpha(0.5 * show)
						} else if show < 1 {
							color = color.Alpha(show)
						}
						p.Fill(box, color, rad)
					}
					if d.Equal(hover) {
						p.Stroke(ui.Rect{X: box.X - 1.5, Y: box.Y - 1.5, W: box.W + 3, H: box.H + 3}, l.ink, rad+1, 1.5)
					}
				}
			}
			if edgeFrom <= edgeTo && drawn >= 0.02 {
				daysEdge(p, r.X+left, r.Y+top, colW, rowH, gap, edgeFrom, edgeTo, l.proxy.Alpha(drawn))
			}
		})
		ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
			note(c, "按住拖动可以选一段日子。开始记录前的日子只画轮廓，不当作 0。").FontSize(11).Grow(1).Basis(0)
			note(c, "少").FontSize(10)
			for i, color := range l.heat {
				ui.Box(c.Key(i)).Size(11, 11).Radius(2.5).Background(color)
			}
			note(c, "多").FontSize(10)
		})
	})
}

// daysEdge draws the edge of the days lo to hi of the calendar, counted
// from its first Monday, in the gaps around them: a box within a week, else
// the shape of steps the weeks make, or two boxes where the two weeks only
// touch at a corner. Its lines are bars, not a path (see charts.go).
func daysEdge(p *ui.Painter, x, y, colW, rowH, gap float32, lo, hi int, color ui.Color) {
	const w = 1.5
	for _, ring := range edgeRings(lo, hi) {
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			ax, ay := x+float32(a[0])*colW-gap/2, y+float32(a[1])*rowH-gap/2
			bx, by := x+float32(b[0])*colW-gap/2, y+float32(b[1])*rowH-gap/2
			p.Fill(ui.Rect{X: min(ax, bx) - w/2, Y: min(ay, by) - w/2, W: abs32(bx-ax) + w, H: abs32(by-ay) + w}, color, 0)
		}
	}
}

// edgeRings are the rings round the days lo to hi, their corners as weeks
// across and days down, between the days.
func edgeRings(lo, hi int) [][][2]int {
	c0, r0, c1, r1 := lo/7, lo%7, hi/7, hi%7
	switch {
	case c0 == c1:
		return [][][2]int{{{c0, r0}, {c0 + 1, r0}, {c0 + 1, r1 + 1}, {c0, r1 + 1}}}
	case c1 == c0+1 && r1 < r0:
		return [][][2]int{
			{{c0, r0}, {c0 + 1, r0}, {c0 + 1, 7}, {c0, 7}},
			{{c1, 0}, {c1 + 1, 0}, {c1 + 1, r1 + 1}, {c1, r1 + 1}},
		}
	}
	return [][][2]int{{{c0, r0}, {c0 + 1, r0}, {c0 + 1, 0}, {c1 + 1, 0},
		{c1 + 1, r1 + 1}, {c1, r1 + 1}, {c1, 7}, {c0, 7}}}
}

// spanText writes a span of days: "11 月 24 日至 12 月 7 日，14 天".
func spanText(from, to time.Time) string {
	if from.Equal(to) {
		return from.Format("1 月 2 日")
	}
	return fmt.Sprintf("%s，%d 天", spanDates(from, to), int(to.Sub(from).Hours()/24+0.5)+1)
}

// spanDates writes the first and the last of a span of days.
func spanDates(from, to time.Time) string {
	layout := "1 月 2 日"
	if from.Equal(to) {
		return from.Format(layout)
	}
	if from.Year() != to.Year() {
		layout = "2006 年 1 月 2 日"
	}
	return from.Format(layout) + "至 " + to.Format(layout)
}

// chosenTotals adds up the days chosen.
func (a *app) chosenTotals(from, to time.Time) store.Totals {
	var t store.Totals
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if v, ok := a.data.hist.day(d); ok {
			t.Proxy = sum(t.Proxy, v.Proxy)
			t.Direct = sum(t.Direct, v.Direct)
			t.Reject = sum(t.Reject, v.Reject)
			t.Unattributed = sum(t.Unattributed, v.Unattributed)
		}
	}
	return t
}

// chosenDays is what the days chosen add up to, and the way to rank them.
func (a *app) chosenDays(c *ui.Context) {
	from, to := a.selection()
	t := a.chosenTotals(from, to)
	all := t.All().Bytes()
	var most int64
	var mostDay time.Time
	counted := 0
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if v, ok := a.data.hist.day(d); ok {
			if a.data.hasFirst && d.Before(midnight(a.data.first)) {
				continue
			}
			counted++
			if b := v.All().Bytes(); b > most {
				most, mostDay = b, d
			}
		}
	}
	tile := func(key, title string, value, unit, sub string) {
		card(c.Key(key)).Grow(1).Basis(0).MinWidth(0).Gap(6).Label(title).Children(func() {
			kicker(c, title)
			figure(c, value, unit, 28)
			note(c, sub).FontSize(11).SingleLine()
		})
	}
	ui.Row(c).Gap(inset).AlignItems(ui.Stretch).Children(func() {
		v, u := splitBytes(all)
		tile("all", "合计", v, u, spanDates(from, to))
		perDay := int64(0)
		if counted > 0 {
			perDay = all / int64(counted)
		}
		v, u = splitBytes(perDay)
		tile("avg", "日均", v, u, fmt.Sprintf("按有记录的 %d 天", counted))
		v, u = splitBytes(most)
		sub := "没有流量"
		if most > 0 {
			sub = mostDay.Format("1 月 2 日 ") + weekdays[mostDay.Weekday()]
		}
		tile("most", "最多的一天", v, u, sub)
		proxy, direct := t.Proxy.Bytes(), t.Direct.Bytes()+t.Reject.Bytes()
		share := "0"
		if proxy+direct > 0 {
			share = fmt.Sprintf("%.0f", 100*float64(proxy)/float64(proxy+direct))
		}
		tile("share", "代理占比", share, "%", "代理 "+formatBytes(proxy)+"，直连 "+formatBytes(direct))
	})
	ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
		ui.Spacer(c)
		if button(c, "在排行里查看这些日子", iconChevronRight, compact).Clicked() {
			a.customFrom, a.customTo = from, to
			a.rank(store.DimGroup, rangeCustom)
		}
	})
}

// span is a column of the history's chart: a month, a week, or a day of
// the week.
type span struct {
	label      string // under the column
	title      string // what the headline calls it, under the pointer
	proxy, dir int64
	recorded   bool // the record had begun by its end
	lit        bool // the one now is in
}

// spanWeeks is how many weeks the history's chart shows.
const spanWeeks = 12

// spans are the columns of the history's chart in the form chosen, and
// what the chart is called: the months since the first record, the last 12
// at the most and 6 at the least; the last weeks; or the days of the week,
// each the average of its days on record.
func (a *app) spans() (out []span, name string) {
	h := &a.data.hist
	now := a.now()
	today := midnight(now)
	first, hasFirst := today, a.data.hasFirst
	if hasFirst {
		first = midnight(a.data.first.In(now.Location()))
	}
	// add books the days from start up to end to a span.
	add := func(s *span, start, end time.Time) {
		for i, j := max(h.dayIndex(start), 0), min(h.dayIndex(end), len(h.days)); i < j; i++ {
			t := h.days[i]
			s.proxy += t.Proxy.Bytes()
			s.dir += t.Direct.Bytes() + t.Reject.Bytes() + t.Unattributed.Bytes()
		}
		s.recorded = hasFirst && first.Before(end)
	}
	switch a.form.Spans {
	case spansWeeks:
		monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
		out = make([]span, spanWeeks)
		for i := range out {
			start := monday.AddDate(0, 0, -7*(spanWeeks-1-i))
			out[i] = span{label: start.Format("1/2"), lit: i == spanWeeks-1,
				title: start.Format("1 月 2 日") + "至" + start.AddDate(0, 0, 6).Format("1 月 2 日")}
			add(&out[i], start, start.AddDate(0, 0, 7))
		}
		return out, "每周的流量"
	case spansWeekdays:
		out = make([]span, 7)
		days := make([]int64, 7)
		// Monday first. Today is not over: it counts only where it is the
		// one day of its kind on record.
		place := func(d time.Time) int { return (int(d.Weekday()) + 6) % 7 }
		for d := first; d.Before(today); d = d.AddDate(0, 0, 1) {
			add(&out[place(d)], d, d.AddDate(0, 0, 1))
			days[place(d)]++
		}
		if k := place(today); hasFirst && days[k] == 0 {
			add(&out[k], today, today.AddDate(0, 0, 1))
			days[k] = 1
		}
		for k := range out {
			out[k].label = weekdays[(k+1)%7]
			out[k].title = out[k].label + "平均"
			out[k].lit = k == place(today)
			out[k].recorded = days[k] > 0
			if days[k] > 0 {
				out[k].proxy /= days[k]
				out[k].dir /= days[k]
			}
		}
		return out, "一周七天，各自的平均"
	}
	shown := 6
	if hasFirst {
		since := (now.Year()-first.Year())*12 + int(now.Month()-first.Month()) + 1
		shown = min(max(since, 6), 12)
	}
	out = make([]span, shown)
	for i := range out {
		start := time.Date(now.Year(), now.Month()-time.Month(shown-1-i), 1, 0, 0, 0, 0, now.Location())
		out[i] = span{label: fmt.Sprintf("%d月", start.Month()), title: start.Format("2006 年 1 月"), lit: i == shown-1}
		add(&out[i], start, start.AddDate(0, 1, 0))
	}
	return out, "每月的流量"
}

// spansHeadline says what the chart of spans shows: how now compares with
// before, or which day of the week carries the most.
func (a *app) spansHeadline(spans []span) string {
	n := len(spans)
	switch a.form.Spans {
	case spansWeekdays:
		most, least := -1, -1
		for k, s := range spans {
			if !s.recorded {
				continue
			}
			if most < 0 || s.proxy+s.dir > spans[most].proxy+spans[most].dir {
				most = k
			}
			if least < 0 || s.proxy+s.dir < spans[least].proxy+spans[least].dir {
				least = k
			}
		}
		switch {
		case most < 0:
			return "还没有记录"
		case most == least:
			return "记录还不满两天，比不出哪天多"
		}
		return fmt.Sprintf("%s最多，平均 %s；%s最少，平均 %s", spans[most].label, formatBytes(spans[most].proxy+spans[most].dir),
			spans[least].label, formatBytes(spans[least].proxy+spans[least].dir))
	case spansWeeks:
		s := "本周 " + formatBytes(spans[n-1].proxy+spans[n-1].dir)
		if prev := spans[n-2]; prev.recorded && prev.proxy+prev.dir > 0 {
			s += "，上周 " + formatBytes(prev.proxy+prev.dir)
		}
		return s
	}
	s := "本月 " + formatBytes(spans[n-1].proxy+spans[n-1].dir)
	if prev := spans[n-2]; prev.recorded && prev.proxy+prev.dir > 0 {
		s += "，上月 " + formatBytes(prev.proxy+prev.dir)
	}
	return s
}

// spansCard is the history as columns of tinted glass, proxied under
// direct, the one now lit: month by month, for the long run; week by week,
// for the last quarter; or an average Monday to Sunday, for the rhythm of
// the week.
func (a *app) spansCard(c *ui.Context) {
	l := lookOf(c.Theme())
	spans, name := a.spans()
	shown := len(spans)
	var top int64
	for _, s := range spans {
		top = max(top, s.proxy+s.dir)
	}
	hover := a.hotGet("spans")
	if hover >= shown {
		hover = -1
	}
	card(c).Label(name).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			cardTop(c, name, func() {
				segmented(c, "spansForm", &a.form.Spans, 26, spansFormNames...).Label("历史柱状图：分段方式")
			})
			if hover >= 0 {
				m := spans[hover]
				s := m.title + "："
				if !m.recorded {
					s += "还没有开始记录"
				} else {
					s += formatBytes(m.proxy+m.dir) + "，代理 " + formatBytes(m.proxy)
				}
				headline(c, s)
			} else {
				headline(c, a.spansHeadline(spans))
			}
		})
		box := ui.Box(c).Height(180).Label(name)
		hover := -1
		if x, _, over := box.PointerPosition(); over {
			if b := box.Bounds(); b.W > 0 {
				hover = min(max(int(x/(b.W/float32(shown))), 0), shown-1)
			}
		}
		a.hotSet(c, "spans", hover)
		drawn := a.drawn
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			slot := r.W / float32(shown)
			w := min(slot*0.56, 44)
			base := r.Y + r.H - 22
			for k, m := range spans {
				x := r.X + slot*float32(k) + (slot-w)/2
				label := ui.Span{Text: m.label, Size: 10, Color: l.mute}
				lw, _ := p.MeasureText(0, label)
				p.RichText(x+(w-lw)/2, base+8, 0, label)
				if !m.recorded {
					p.Line(x, base-1, x+w, base-1, 1, l.mute.Alpha(0.35))
					continue
				}
				all := m.proxy + m.dir
				hgt := float32(3)
				if top > 0 {
					hgt = max((r.H-56)*float32(all)/float32(top), 3)
				}
				// Drawing in, the columns rise one after another.
				grow := stagger(drawn, k, shown, 0.4)
				if grow < 1 {
					hgt = max(hgt*grow, 0.5)
				}
				lit := m.lit || k == hover
				alpha := float32(0.42)
				if lit {
					alpha = 0.78
				}
				// Proxied at the foot, direct above it.
				ph := hgt * float32(m.proxy) / float32(max(all, 1))
				column := func(y, hh float32, color ui.Color) {
					if hh > 0 {
						p.FillGradient(ui.Rect{X: x, Y: y, W: w, H: hh}, ui.LinearGradient{Angle: 180, From: color.Alpha(alpha), To: color.Alpha(alpha * 0.45)}, 0)
					}
				}
				// One column, rounded at the top, its two parts inside.
				p.Clip(ui.Rect{X: x, Y: base - hgt, W: w, H: hgt + 8}, min(8, w/2), func() {
					column(base-ph, ph, l.proxy)
					column(base-hgt, hgt-ph, l.direct)
				})
				p.Fill(ui.Rect{X: x + 6, Y: base - hgt, W: w - 12, H: 1}, ui.RGBA(255, 255, 255, 0.35), 0)
				// A color without alpha is the theme's to text: not yet shown.
				if all > 0 && grow*grow >= 0.02 {
					v := ui.Span{Text: formatBytes(all), Size: 11, Weight: 600, Color: l.ink, Features: "tnum"}
					if !lit {
						v.Color = l.mute
					}
					if grow < 1 {
						v.Color = v.Color.Alpha(grow * grow)
					}
					vw, vh := p.MeasureText(0, v)
					p.RichText(x+(w-vw)/2, base-hgt-vh-4, 0, v)
				}
			}
		})
	})
}
