package main

import (
	"fmt"
	"math"
	"sort"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
)

// The ranking's lines, together: the traffic of the first names over the
// range in one chart at one scale, each a curve in a color of its own over
// an area that lets the others through, and what the other names carried
// as one line of dashes behind them. It answers what a line each cannot:
// how they compare, and who carried the most of a step. More than a few
// colors cannot be told apart, so only the first names have one; the lines
// of all are below it, each to its own peak. Where the names are nodes the
// colors are the nodes' own, the same as on every page.

// trendHues is how many names have a color of their own.
const trendHues = 5

// trendLayer is a name drawn there, or the rest of them as one.
type trendLayer struct {
	name  string // "" for the rest
	show  string
	icon  *ui.SVG // a group's own, or nil
	color ui.Color
	line  []int64
	total int64 // over the range
}

// hueSlots gives the first names their places among the colors. One that
// had a place keeps it, and with it its color, as long as it is among them: the
// names would else change colors whenever two of them change ranks, which
// traffic that is still coming in makes them do. The others take the places
// left, the busiest first.
func hueSlots(prev, first []string) []string {
	out := make([]string, len(first))
	among := map[string]bool{}
	for _, name := range first {
		among[name] = true
	}
	kept := map[string]bool{}
	for i, name := range prev {
		if i < len(out) && among[name] && !kept[name] {
			out[i], kept[name] = name, true
		}
	}
	free := 0
	for _, name := range first {
		if kept[name] {
			continue
		}
		for out[free] != "" {
			free++
		}
		out[free] = name
	}
	return out
}

// niceTop is the least round number of bytes that n is not over, in n's
// unit: one whose half is round as well, as the scale of a chart names
// both. Past 800 of a unit it is one of the next.
func niceTop(n int64) int64 {
	if n <= 0 {
		return 1
	}
	unit := float64(1)
	for float64(n)/unit > 800 && unit < 1<<40 {
		unit *= 1024
	}
	v := float64(n) / unit
	if v <= 1 {
		return int64(unit)
	}
	pow := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 1.2, 1.6, 2, 3, 4, 5, 6, 8, 10} {
		if m*pow >= v {
			return int64(math.Ceil(m * pow * unit))
		}
	}
	return n
}

// stepName names step i of the rows' lines, in a sentence.
func (d *data) stepName(i int) string {
	at := d.lineStep(i)
	if d.lineHourly {
		return fmt.Sprintf(tr("%s %d 时", "%s %d:00"), at.Format(tr("1 月 2 日", "Jan 2")), at.Hour())
	}
	return at.Format(tr("1 月 2 日", "Jan 2"))
}

// stepsApart is how many steps apart the labels under the lines are, for
// them to be at least room apart: round numbers of hours or days.
func stepsApart(hourly bool, step, room float32) int {
	strides := []int{1, 2, 7, 14, 31}
	if hourly {
		strides = []int{1, 2, 3, 4, 6, 12, 24}
	}
	for _, s := range strides {
		if float32(s)*step >= room {
			return s
		}
	}
	return strides[len(strides)-1]
}

// trendTogether is the card of the lines together. It returns the names it
// showed and those of them whose lines are yet to be read, the layer the
// pointer is over in its legend, or -1, and the name clicked there.
func (a *app) trendTogether(c *ui.Context, li *listing, canOpen bool) (seen, missing []string, over int, opened string) {
	l := lookOf(c.Theme())
	d := &a.data
	over = -1
	first := li.found[:min(len(li.found), trendHues)]
	if len(first) < 2 {
		// One name alone is its own line, below.
		a.hued, a.huedColors = nil, nil
		return
	}
	names := make([]string, len(first))
	totals := map[string]int64{}
	rows := map[string]store.Row{}
	for i, r := range first {
		names[i], totals[r.Name], rows[r.Name] = r.Name, r.Bytes(), r
	}
	a.hued = hueSlots(a.hued, names)
	// Nodes are drawn in their own colors, as everywhere: those of them
	// without one in shades of the gray of the other proxies, to be told
	// apart here. Other names are told apart by the hues, in their places.
	a.huedColors = a.huedColors[:0]
	grays := 0
	for i, name := range a.hued {
		color := l.hues[i]
		if d.by == store.DimNode {
			color = a.rowColor(l, rows[name])
			if a.colorless(name, proxiedMostly(rows[name])) {
				color = grayShade(l, grays)
				grays++
			}
		}
		a.huedColors = append(a.huedColors, color)
	}

	steps := len(d.lineAll)
	layers := make([]trendLayer, 0, trendHues+1)
	ready := true
	for i, name := range a.hued {
		line, ok := d.spark[name]
		seen = append(seen, name)
		if !ok {
			missing, ready = append(missing, name), false
		}
		layers = append(layers, trendLayer{name: name, show: displayName(d.by, name), icon: groupIcon(d.by, name), color: a.huedColors[i], line: line, total: totals[name]})
	}
	at := func(line []int64, i int) int64 {
		if i < len(line) {
			return line[i]
		}
		return 0
	}
	// What the names without a color carried, as one: all of a step, less
	// the first names' of it. Of a search there is no such whole.
	if ready && li.query == "" && len(d.rows) > len(first) {
		rest := trendLayer{show: fmt.Sprintf(tr("其他 %d 个", "%d others"), len(d.rows)-len(first)), color: l.other, line: make([]int64, steps)}
		if d.cut {
			rest.show = tr("其他", "Other")
		}
		for i := range rest.line {
			v := d.lineAll[i]
			for _, ly := range layers {
				v -= at(ly.line, i)
			}
			rest.line[i] = max(v, 0)
			rest.total += rest.line[i]
		}
		if rest.total > 0 {
			layers = append(layers, rest)
		}
	}
	// What each step carried in all, and the step that carried the most.
	sums := make([]int64, steps)
	peak := 0
	for i := range sums {
		for _, ly := range layers {
			sums[i] += at(ly.line, i)
		}
		if sums[i] > sums[peak] {
			peak = i
		}
	}
	var top int64
	if steps > 0 {
		top = sums[peak]
	}
	// One scale for all: the most any of them carried in a step.
	var high int64
	for _, ly := range layers {
		for _, v := range ly.line {
			high = max(high, v)
		}
	}
	scale := niceTop(high)

	hover := a.hotGet("trend")
	if hover >= steps {
		hover = -1
	}
	lit := a.hotGet("trendLayer")
	if lit >= len(layers) {
		lit = -1
	}
	per := tr("每天的流量", "Traffic per day")
	if d.lineHourly {
		per = tr("每小时的流量", "Traffic per hour")
	}
	// The order they are drawn in: the rest of the names behind, then the
	// busiest first, so that the others lie over it and none is hidden; the
	// one that stands out over them all.
	order := make([]int, len(layers))
	for k := range order {
		order[k] = k
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := layers[order[i]], layers[order[j]]
		switch {
		case (order[i] == lit) != (order[j] == lit):
			return order[j] == lit
		case (a.name == "") != (b.name == ""):
			return a.name == ""
		}
		return a.total > b.total
	})

	card(c).Label(tr("合在一起的走势", "Stacked trend")).Children(func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
				kicker(c, tr("合在一起 · 同一刻度", "Stacked · one scale"))
				ui.Spacer(c)
				note(c, per).FontSize(11).NoWrap()
			})
			// The most of a step, and whose most of it was.
			most := func(i int) string {
				best := -1
				for k, ly := range layers {
					if ly.name != "" && (best < 0 || at(ly.line, i) > at(layers[best].line, i)) {
						best = k
					}
				}
				if best < 0 || sums[i] == 0 {
					return ""
				}
				return fmt.Sprintf(tr("，其中 %s 占 %s", ", of which %s took %s"), layers[best].show, formatShare(at(layers[best].line, i), sums[i]))
			}
			switch {
			case !ready:
				headline(c, tr("正在读取…", "Loading…"))
			case top == 0:
				headline(c, tr("这段时间没有流量", "No traffic in this period"))
			case hover >= 0:
				headline(c, fmt.Sprintf(tr("%s：共 %s%s", "%s: %s in all%s"), d.stepName(hover), formatBytes(sums[hover]), most(hover)))
			default:
				headline(c, fmt.Sprintf(tr("%s最多：共 %s%s", "%s was the most: %s in all%s"), d.stepName(peak), formatBytes(sums[peak]), most(peak)))
			}
		})

		// The legend, which reads the step under the pointer.
		ui.Row(c).GapX(2).GapY(2).Margin(0, -8).AlignItems(ui.Center).Wrap().Children(func() {
			for k, ly := range layers {
				value := ly.total
				if hover >= 0 {
					value = at(ly.line, hover)
				}
				e := ui.ButtonBase(c.Key("hue:"+ly.name)).Height(26).Padding(0, 8).Gap(6).Radius(8).AlignItems(ui.Center).
					Label(ly.show + " " + formatBytes(value))
				if e.Hovered() {
					e.Background(l.hover)
					over = k
				}
				if lit >= 0 && lit != k {
					e.Opacity(0.45)
				}
				if e.Clicked() && canOpen && ly.name != "" {
					opened = ly.name
				}
				e.Children(func() {
					ui.Box(c).Size(10, 10).Radius(3).Shrink(0).Background(ly.color)
					if ly.icon != nil {
						ui.Icon(c, ly.icon).Size(13, 13).Shrink(0).TextColor(l.mute)
					}
					ui.Text(c, ly.show).FontSize(12).SingleLine().MaxWidth(150)
					num(c, formatBytes(value)).FontSize(12).FontWeight(600)
				})
			}
		})

		chart := ui.Box(c).Height(156).Label(tr("前几个合在一起的走势", "The top few, stacked"))
		// The labels of the scale stand left of the plot.
		const gutter = 56
		pointed := -1
		if x, _, in := chart.PointerPosition(); in && steps > 1 && ready && top > 0 {
			if b := chart.Bounds(); b.W > gutter {
				pointed = min(max(int((x-gutter)/(b.W-gutter)*float32(steps-1)+0.5), 0), steps-1)
			}
		}
		a.hotSet(c, "trend", pointed)
		t := a.drawn
		chart.Draw(func(p *ui.Painter, r ui.Rect) {
			plot := ui.Rect{X: r.X + gutter, Y: r.Y + 8, W: r.W - gutter, H: r.H - 32}
			base := plot.Y + plot.H
			text := func(s string) ui.Span { return ui.Span{Text: s, Size: 10, Color: l.mute, Features: "tnum"} }
			// The scale: half of it, and all.
			for _, part := range []float32{0.5, 1} {
				y := base - plot.H*part
				p.Line(plot.X, y, plot.X+plot.W, y, 1, l.line)
				span := text(formatBytes(int64(float64(scale) * float64(part))))
				w, _ := p.MeasureText(0, span)
				p.RichText(plot.X-8-w, y-6, 0, span)
			}
			if steps < 2 || !ready || top == 0 {
				p.Line(plot.X, base, plot.X+plot.W, base, 1, l.line)
				return
			}
			x := func(i int) float32 { return plot.X + plot.W*float32(i)/float32(steps-1) }
			lines := make([][]ui.Point, len(layers))
			for k, ly := range layers {
				pts := make([]ui.Point, steps)
				for i := range pts {
					pts[i] = ui.Point{X: x(i), Y: base - plot.H*float32(float64(at(ly.line, i))/float64(scale))}
				}
				lines[k] = pts
			}
			// Each is a curve of its own from the axis, over an area that
			// lets the others through, light as tinted glass, so that where
			// they lie over one another each still shows. They are cut off
			// just over the axis:
			// where they carry nothing they would lie on one another along
			// it, and the axis have the color of the last.
			p.Clip(ui.Rect{X: plot.X - 2, Y: plot.Y - 8, W: plot.W + 4, H: plot.H + 7}, 0, func() {
				for n, k := range order {
					ly := layers[k]
					area, width, ink := float32(0.17), float32(1.8), float32(1)
					if l.dark {
						area = 0.21
					}
					switch {
					case lit == k:
						area, width = 0.28, 2.4
					case lit >= 0:
						area, ink = 0, 0.22
					}
					tk := stagger(t, n, len(order), 0.3)
					path := curve(lines[k]).Trim(0, tk)
					if ly.name == "" {
						// The rest are no name: a line of dashes, and no area.
						dashed(p, path, 1.4, ly.color.Alpha(ink))
						continue
					}
					if area > 0 {
						traceArea(p, lines[k], base, ly.color, area, tk)
					}
					p.StrokePath(path, width, ly.color.Alpha(ink))
				}
			})
			p.Line(plot.X, base, plot.X+plot.W, base, 1, l.line)

			// Under the axis, the steps: round hours, or days.
			stride := stepsApart(d.lineHourly, plot.W/float32(steps-1), 64)
			for i := 0; i < steps; i++ {
				when := d.lineStep(i)
				s := when.Format("1/2")
				if d.lineHourly {
					if when.Hour()%stride != 0 {
						continue
					}
					if s = when.Format("15:00"); when.Hour() == 0 && i > 0 {
						s = when.Format("1/2")
					}
				} else if i%stride != 0 {
					continue
				}
				span := text(s)
				w, _ := p.MeasureText(0, span)
				p.RichText(min(max(x(i)-w/2, plot.X), plot.X+plot.W-w), base+7, 0, span)
			}
			// The step under the pointer, marked on every curve that
			// carried something then.
			if hover >= 0 && hover < steps {
				hx := x(hover)
				p.Line(hx, plot.Y, hx, base, 1, l.ink.Alpha(0.35))
				for _, k := range order {
					if at(layers[k].line, hover) == 0 || lit >= 0 && lit != k {
						continue
					}
					y := lines[k][hover].Y
					fillCircle(p, hx, y, 4.5, l.surface)
					fillCircle(p, hx, y, 3, layers[k].color)
				}
			}
		})
	})
	return seen, missing, over, opened
}

// hueOf is the place among the colors of a name the lines are drawn
// together of, or -1.
func (a *app) hueOf(name string) int {
	for i, n := range a.hued {
		if n == name {
			return i
		}
	}
	return -1
}
