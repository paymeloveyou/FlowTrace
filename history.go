package main

import (
	"fmt"
	"sort"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
)

// The history answers "from that day to now": the year's days as a
// calendar, darker the more traffic, each told of under the pointer; what
// the year adds up to; and the months, the weeks or the days of the week as
// columns.

func (a *app) history(c *ui.Context) {
	a.frame(c, true, func() {
		pageTitle(c, tr("历史", "History"))
		ui.Spacer(c)
	}, func() {
		a.calendarCard(c)
		a.yearTotals(c)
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

// calendarDays is the first and the last of the days the calendar shows:
// from the Monday of the year's first week to today.
func (a *app) calendarDays() (from, to time.Time) {
	today := midnight(a.now())
	monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	return monday.AddDate(0, 0, -7*(historyWeeks-1)), today
}

// calLabels is how wide the calendar's names of the days are, on its left.
const calLabels = 26

// calMaxCell is how large a day of the calendar is at the most.
const calMaxCell = 30

// calTipWidth is how wide the tip of a day is.
const calTipWidth = 184

// calendarCard is the calendar: the year's weeks across, Monday to Sunday
// down, and what a day under the pointer carried, in a tip by it.
func (a *app) calendarCard(c *ui.Context) {
	l := lookOf(c.Theme())
	h := &a.data.hist
	weeks := historyWeeks
	first, today := a.calendarDays()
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
	from, to := a.calendarDays()

	card(c).Label(tr("每天的流量", "Traffic per day")).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			kicker(c, tr("每天的流量", "Traffic per day"))
			headline(c, tr("过去一年，共 ", "Past year: ")+formatBytes(a.daysTotals(from, to).All().Bytes()))
		})
		grid := ui.Box(c).Height(20 + 7*30).Label(tr("每天的流量日历", "Calendar of daily traffic"))
		b := grid.Bounds()
		if b.W <= 0 {
			c.Invalidate()
		}
		_, rowNow, _, _ := geom(b.W)
		grid.Height(20 + 7*max(rowNow, 10))
		hover, hoverCol, hoverRow := time.Time{}, 0, 0
		if x, y, over := grid.PointerPosition(); over {
			colW, rowH, left, top := geom(b.W)
			col, row := int((x-left)/colW), int((y-top)/rowH)
			if x >= left && y >= top && col < weeks && row < 7 {
				if d := dayAt(col, row); !d.After(today) {
					hover, hoverCol, hoverRow = d, col, row
				}
			}
		}
		if !hover.Equal(a.hotDay) {
			a.hotDay = hover
			c.Invalidate()
		}
		drawn := a.drawn
		grid.Draw(func(p *ui.Painter, r ui.Rect) {
			colW, rowH, left, top := geom(r.W)
			least := min(colW, rowH)
			gap := max(least*0.14, 1.5)
			rad := min(least*0.22, 4)
			// The months above, where each starts.
			for col := range weeks {
				if d := dayAt(col, 0); d.Day() <= 7 {
					p.RichText(r.X+left+float32(col)*colW, r.Y, 0, ui.Span{Text: monthShort(d.Month()), Size: 10, Color: l.mute})
				}
			}
			for i, name := range []string{tr("一", "Mon"), tr("三", "Wed"), tr("五", "Fri"), tr("日", "Sun")} {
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
					if d.Before(recorded) {
						// Before the first record: no day of traffic, not a
						// day of none.
						if show >= 0.02 {
							p.Stroke(box, l.faint.Alpha(show), rad, 1)
						}
					} else {
						t, _ := h.day(d)
						color := l.heat[level(t.All().Bytes())]
						if show < 1 {
							color = color.Alpha(show)
						}
						p.Fill(box, color, rad)
					}
					if d.Equal(hover) {
						p.Stroke(ui.Rect{X: box.X - 1.5, Y: box.Y - 1.5, W: box.W + 3, H: box.H + 3}, l.ink, rad+1, 1.5)
					}
				}
			}
		})
		grid.Children(func() {
			if hover.IsZero() {
				return
			}
			a.dayTip(c, hover, hover.Before(recorded), b.W, func() (x, y, w, h float32) {
				colW, rowH, left, top := geom(b.W)
				return left + float32(hoverCol)*colW, top + float32(hoverRow)*rowH, colW, rowH
			})
		})
		ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
			note(c, tr("开始记录前的日子只画轮廓，不当作 0。", "Days before recording began are outlined, not counted as 0.")).FontSize(11).Grow(1).Basis(0)
			note(c, tr("少", "Less")).FontSize(10)
			for i, color := range l.heat {
				ui.Box(c.Key(i)).Size(11, 11).Radius(2.5).Background(color)
			}
			note(c, tr("多", "More")).FontSize(10)
		})
	})
}

// dayTip tells of a day in a tip beside its cell, at the right of it in
// the left half of the calendar, w wide, else at its left.
func (a *app) dayTip(c *ui.Context, day time.Time, unrecorded bool, w float32, cell func() (x, y, cw, ch float32)) {
	l := lookOf(c.Theme())
	x, y, cw, ch := cell()
	left := x + cw + 6
	if x+cw/2 > w/2 {
		left = x - 6 - calTipWidth
	}
	title := dayTitle(day)
	if day.Equal(midnight(a.now())) {
		title += tr("，今天", ", today")
	}
	t, _ := a.data.hist.day(day)
	ui.Box(c).Absolute().Top(max(y+ch/2-48, -8)).Left(left).Width(calTipWidth).ZIndex(10).PassThrough().Children(func() {
		tip(c, func() {
			ui.Text(c, title).FontSize(12).FontWeight(600).NoWrap()
			if unrecorded {
				ui.Text(c, tr("还没有开始记录", "Not recorded yet")).FontSize(12).TextColor(l.mute).NoWrap()
				return
			}
			tipLine(c, ui.Color{}, tr("合计", "Total"), formatBytes(t.All().Bytes()))
			tipLine(c, l.proxy, tr("代理", "Proxy"), formatBytes(t.Proxy.Bytes()))
			tipLine(c, l.direct, tr("直连", "Direct"), formatBytes(t.Direct.Bytes()+t.Reject.Bytes()))
		})
	})
}

// spanText writes a span of days: "11 月 24 日至 12 月 7 日，14 天".
func spanText(from, to time.Time) string {
	if from.Equal(to) {
		return from.Format(tr("1 月 2 日", "Jan 2"))
	}
	return fmt.Sprintf(tr("%s，%d 天", "%s, %d days"), spanDates(from, to), int(to.Sub(from).Hours()/24+0.5)+1)
}

// spanDates writes the first and the last of a span of days.
func spanDates(from, to time.Time) string {
	layout := tr("1 月 2 日", "Jan 2")
	if from.Equal(to) {
		return from.Format(layout)
	}
	if from.Year() != to.Year() {
		layout = tr("2006 年 1 月 2 日", "Jan 2, 2006")
	}
	return from.Format(layout) + tr("至 ", " – ") + to.Format(layout)
}

// daysTotals adds up the days from to to.
func (a *app) daysTotals(from, to time.Time) store.Totals {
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

// yearTotals is what the calendar's days add up to, and the way to rank
// them.
func (a *app) yearTotals(c *ui.Context) {
	from, to := a.calendarDays()
	t := a.daysTotals(from, to)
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
		tile("all", tr("合计", "Total"), v, u, fmt.Sprintf(tr("%s起", "Since %s"), from.Format(tr("2006 年 1 月 2 日", "Jan 2, 2006"))))
		perDay := int64(0)
		if counted > 0 {
			perDay = all / int64(counted)
		}
		v, u = splitBytes(perDay)
		tile("avg", tr("日均", "Daily average"), v, u, fmt.Sprintf(tr("按有记录的 %d 天", "Over %d recorded days"), counted))
		v, u = splitBytes(most)
		sub := tr("没有流量", "No traffic")
		if most > 0 {
			sub = dayShort(mostDay)
		}
		tile("most", tr("最多的一天", "Busiest day"), v, u, sub)
		proxy, direct := t.Proxy.Bytes(), t.Direct.Bytes()+t.Reject.Bytes()
		share := "0"
		if proxy+direct > 0 {
			share = fmt.Sprintf("%.0f", 100*float64(proxy)/float64(proxy+direct))
		}
		tile("share", tr("代理占比", "Proxied"), share, "%", tr("代理 ", "Proxy ")+formatBytes(proxy)+tr("，直连 ", ", direct ")+formatBytes(direct))
	})
	ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
		ui.Spacer(c)
		if button(c, tr("在排行里查看这一年", "See this year in Ranking"), iconChevronRight, compact).Clicked() {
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
				title: start.Format(tr("1 月 2 日", "Jan 2")) + tr("至", "–") + start.AddDate(0, 0, 6).Format(tr("1 月 2 日", "Jan 2"))}
			add(&out[i], start, start.AddDate(0, 0, 7))
		}
		return out, tr("每周的流量", "Traffic per week")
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
			out[k].label = weekdays()[(k+1)%7]
			out[k].title = out[k].label + tr("平均", " average")
			out[k].lit = k == place(today)
			out[k].recorded = days[k] > 0
			if days[k] > 0 {
				out[k].proxy /= days[k]
				out[k].dir /= days[k]
			}
		}
		return out, tr("一周七天，各自的平均", "Each day of the week, on average")
	}
	shown := 6
	if hasFirst {
		since := (now.Year()-first.Year())*12 + int(now.Month()-first.Month()) + 1
		shown = min(max(since, 6), 12)
	}
	out = make([]span, shown)
	for i := range out {
		start := time.Date(now.Year(), now.Month()-time.Month(shown-1-i), 1, 0, 0, 0, 0, now.Location())
		out[i] = span{label: monthShort(start.Month()), title: start.Format(tr("2006 年 1 月", "Jan 2006")), lit: i == shown-1}
		add(&out[i], start, start.AddDate(0, 1, 0))
	}
	return out, tr("每月的流量", "Traffic per month")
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
			return tr("还没有记录", "Nothing recorded yet")
		case most == least:
			return tr("记录还不满两天，比不出哪天多", "Less than two days recorded; nothing to compare yet")
		}
		return fmt.Sprintf(tr("%s最多，平均 %s；%s最少，平均 %s", "%s is the busiest, %s on average; %s the quietest, %s on average"), spans[most].label, formatBytes(spans[most].proxy+spans[most].dir),
			spans[least].label, formatBytes(spans[least].proxy+spans[least].dir))
	case spansWeeks:
		s := tr("本周 ", "This week ") + formatBytes(spans[n-1].proxy+spans[n-1].dir)
		if prev := spans[n-2]; prev.recorded && prev.proxy+prev.dir > 0 {
			s += tr("，上周 ", ", last week ") + formatBytes(prev.proxy+prev.dir)
		}
		return s
	}
	s := tr("本月 ", "This month ") + formatBytes(spans[n-1].proxy+spans[n-1].dir)
	if prev := spans[n-2]; prev.recorded && prev.proxy+prev.dir > 0 {
		s += tr("，上月 ", ", last month ") + formatBytes(prev.proxy+prev.dir)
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
				segmented(c, "spansForm", &a.form.Spans, 26, spansFormNames()...).Label(tr("历史柱状图：分段方式", "History chart: periods"))
			})
			if hover >= 0 {
				m := spans[hover]
				s := m.title + tr("：", ": ")
				if !m.recorded {
					s += tr("还没有开始记录", "Not recorded yet")
				} else {
					s += formatBytes(m.proxy+m.dir) + tr("，代理 ", ", proxy ") + formatBytes(m.proxy)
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
