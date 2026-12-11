package main

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/quota"
	"flowtrace/internal/store"
)

// The overview answers, from the top: how fast is it now, how much today
// and this month against before, how much went through a proxy, at what
// hours, to where, and by which nodes and groups.
func (a *app) overview(c *ui.Context) {
	d := &a.data
	a.frame(c, true, func() {
		pageTitle(c, "总览")
		if d.hasFirst {
			note(c, "自 "+d.first.Format("2006 年 1 月 2 日")+" 起记录").NoWrap().Padding(4, 0, 0, 4)
		}
		ui.Spacer(c)
		glassSegmented(c, "period", &a.period, rowHeight, periodNames...).Label("下方卡片的统计范围")
	}, func() {
		a.liveCard(c)
		ui.Row(c).Gap(inset).AlignItems(ui.Stretch).Children(func() {
			a.todayCard(c)
			a.monthCard(c)
			a.ringCard(c)
		})
		a.quotaCards(c)
		ui.Row(c).Gap(inset).AlignItems(ui.Stretch).Children(func() {
			a.clockCard(c)
			a.domainsCard(c)
		})
		ui.Row(c).Gap(inset).AlignItems(ui.Stretch).Children(func() {
			a.barList(c, "节点", iconNode, store.DimNode, d.ov.nodes, d.ov.nodeSpark)
			a.barList(c, "策略组", iconGroup, store.DimGroup, d.ov.groups, d.ov.groupSpark)
		})
		a.errorLine(c)
	})
}

// rateNow is the rate of the last two whole seconds, each way.
func rateNow(live []collector.Rate) (down, up float64) {
	if len(live) < 2 {
		return 0, 0
	}
	for _, s := range live[len(live)-2:] {
		down += s.Down / 2
		up += s.Up / 2
	}
	return
}

// ---- Now ----

// liveCard is the rate now, large, beside the last five minutes of it.
func (a *app) liveCard(c *ui.Context) {
	l := lookOf(c.Theme())
	live := a.col.Live(a.now())
	down, up := rateNow(live)
	var open int
	var names []string
	// listed is whether a kernel connected lists its connections: one that
	// counts by outbound, as an Xray, has none to count.
	listed := false
	for _, s := range a.data.status {
		if s.Connected {
			open += s.Open
			names = append(names, s.Name)
			listed = listed || !s.Aggregate
		}
	}
	connections := fmt.Sprintf("%d 条连接", open)
	if !listed {
		connections = "按出站统计"
	}
	var proxy, direct float64
	for _, s := range live {
		proxy += s.Proxy
		direct += s.Direct
	}
	// cardPad in on every side as every card, its figures on the line the
	// cards under it start theirs on, and a hairline between them and the
	// chart.
	card(c).Height(252).Gap(0).Label("此刻").Children(func() {
		ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Width(212).Shrink(0).Padding(0, cardPad, 0, 0).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconLive).Size(16, 16).TextColor(l.mute)
					kicker(c, "此刻")
				})
				ui.Box(c).Height(10)
				v, u := splitRate(down)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Label("下载 " + v + " " + u).Children(func() {
					figure(c, v, u, 42)
					ui.Icon(c, iconDown).Size(18, 18)
				})
				v, u = splitRate(up)
				ui.Row(c).Gap(5).AlignItems(ui.Baseline).Label("上传 " + v + " " + u).Children(func() {
					num(c, v).FontSize(22).FontWeight(600)
					ui.Text(c, u+" 上传").FontSize(13).TextColor(l.mute).NoWrap()
				})
				ui.Box(c).Height(6)
				switch len(names) {
				case 0:
					note(c, "等待内核运行…")
				case 1:
					note(c, connections+"，来自 "+names[0]).SingleLine()
				default:
					note(c, fmt.Sprintf("%s，来自 %d 个内核", connections, len(names))).SingleLine()
				}
				ui.Spacer(c)
				// How the last five minutes left: proxied, or direct, each a
				// capsule of its color brightening toward its start, as the
				// bands of the flow are.
				if proxy+direct > 0 {
					share := proxy / (proxy + direct)
					capsule := func(key string, part float64, hi, color ui.Color) {
						ui.Box(c.Key(key)).Height(6).Grow(float32(part)).Basis(0).MinWidth(6).Radius(3).
							LinearGradient(ui.LinearGradient{Angle: 90, Oklab: true, From: hi.Mix(color, 0.4), To: color})
					}
					ui.Row(c).Height(6).Gap(3).Children(func() {
						if proxy > 0 {
							capsule("p", proxy, l.proxyHi, l.proxy)
						}
						if direct > 0 {
							capsule("d", direct, l.directHi, l.direct)
						}
					})
					ui.Row(c).Gap(gapRow).AlignItems(ui.Center).Padding(4, 0, 0, 0).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							dot(c, l.proxy)
							num(c, "代理 "+percent(share)).FontSize(12)
						})
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							dot(c, l.direct)
							num(c, "直连 "+percent(1-share)).FontSize(12)
						})
					})
					note(c, "近 5 分钟").FontSize(11)
				}
			})
			ui.Box(c).Width(1).Shrink(0).Margin(4, 0).Background(l.line)
			a.liveChart(c, live).Grow(1).Basis(0).MinWidth(0)
		})
	})
}

func percent(f float64) string {
	return fmt.Sprintf("%.0f%%", 100*f)
}

// liveChart is the last five minutes, downloads above the line and
// uploads under it, at one scale, the line of downloads glowing toward
// now. The pointer reads the rates of a moment.
func (a *app) liveChart(c *ui.Context, live []collector.Rate) ui.Element {
	l := lookOf(c.Theme())
	// Two seconds to a point, then a running mean of three, so that the
	// line moves calmly.
	n := len(live) / 2
	down, up := make([]float64, n), make([]float64, n)
	for i := range n {
		down[i] = (live[2*i].Down + live[2*i+1].Down) / 2
		up[i] = (live[2*i].Up + live[2*i+1].Up) / 2
	}
	down, up = calm(down), calm(up)
	var topDown, topUp float64
	for i := range n {
		topDown, topUp = max(topDown, down[i]), max(topUp, up[i])
	}
	// The plot, inside the box.
	plot := func(r ui.Rect) (area ui.Rect, mid float32) {
		area = ui.Rect{X: r.X + cardPad, Y: r.Y + 26, W: r.W - cardPad - 10, H: r.H - 26 - 26}
		return area, area.Y + area.H*0.62
	}
	scale := func(area ui.Rect, mid float32) float32 { // bytes a second to a DIP
		s := max(float32(topDown)/(mid-area.Y), float32(topUp)/(area.Y+area.H-mid))
		if s <= 0 {
			return 1
		}
		return s * 1.08
	}
	box := ui.Box(c).Label("最近 5 分钟的速度")
	hover := -1
	if x, _, over := box.PointerPosition(); over && n > 1 {
		b := box.Bounds()
		area, _ := plot(ui.Rect{W: b.W, H: b.H})
		if area.W > 0 {
			hover = min(max(int((x-area.X)/area.W*float32(n-1)+0.5), 0), n-1)
		}
	}
	t := a.drawn
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		area, mid := plot(r)
		s := scale(area, mid)
		xAt := func(i int) float32 { return area.X + area.W*float32(i)/float32(max(n-1, 1)) }
		dp, upPts := make([]ui.Point, n), make([]ui.Point, n)
		for i := range n {
			dp[i] = ui.Point{X: xAt(i), Y: mid - float32(down[i])/s}
			upPts[i] = ui.Point{X: xAt(i), Y: mid + float32(up[i])/s}
		}
		// Its marks change at every second, so none is a path, whose mask
		// would be rasterized anew each time (see fillCircle): the lines go
		// through points along their curves, and the areas and the halo
		// are filled in columns under and around them. Drawing in, all of
		// it goes as far as the line has reached.
		var downs, ups []ui.Point
		until := area.X + area.W + 1
		if n > 1 && t > 0 {
			if t < 1 {
				until = reach(dp, t)
			}
			downs, ups = splinePoints(nil, dp, until, 1.5), splinePoints(nil, upPts, until, 1.5)
			fadeColumns(p, downs, mid, l.live, 0.26)
			fadeColumns(p, ups, mid, l.liveUp, 0.24)
		}
		p.Line(area.X, mid, area.X+area.W, mid, 1, l.line)
		if len(downs) > 0 {
			haloColumns(p, downs, 1.8*5, l.live.Alpha(l.halo))
			polyline(p, splinePoints(downs, dp, until, 4), 1.8, l.live)
			polyline(p, splinePoints(ups, upPts, until, 4), 1.4, l.liveUp)
			if k := tail(t); k > 0 {
				end := dp[n-1]
				fillCircle(p, end.X, end.Y, 9*k, l.live.Alpha(l.halo))
				fillCircle(p, end.X, end.Y, 3.5*k, l.live)
			}
		}
		if hover >= 0 {
			x := xAt(hover)
			p.Line(x, area.Y-8, x, area.Y+area.H, 1, l.mute.Alpha(0.5))
			fillCircle(p, x, dp[hover].Y, 3.5, l.live)
			fillCircle(p, x, upPts[hover].Y, 3, l.liveUp)
		}
		label := func(x, y float32, s string, end bool) {
			span := ui.Span{Text: s, Size: 11, Color: l.mute}
			if end {
				w, _ := p.MeasureText(0, span)
				x -= w
			}
			p.RichText(x, y, 0, span)
		}
		label(area.X, area.Y+area.H+10, "5 分钟前", false)
		label(area.X+area.W, area.Y+area.H+10, "现在", true)
		label(area.X+area.W, area.Y-22, "下载", true)
		x, y := uploadLabelAt(p, upPts, area, mid)
		label(x, y, "上传", true)
	})
	box.Children(func() {
		if hover < 0 {
			return
		}
		b := box.Bounds()
		area, _ := plot(ui.Rect{W: b.W, H: b.H})
		x := area.X + area.W*float32(hover)/float32(max(n-1, 1))
		const w = 168
		left := x + 14
		if x > b.W/2 {
			left = x - 14 - w
		}
		at := a.now().Truncate(time.Second).Add(-time.Duration(2*(n-1-hover)+1) * time.Second)
		ui.Box(c).Absolute().Top(6).Left(left).Width(w).PassThrough().Children(func() {
			tip(c, func() {
				num(c, at.Format("15:04:05")).FontSize(12).FontWeight(600)
				tipLine(c, ui.Color{}, "下载", formatRate(down[hover]))
				tipLine(c, ui.Color{}, "上传", formatRate(up[hover]))
			})
		})
	})
	return box
}

// uploadLabelAt is where the label of the uploads goes under the line of
// the live chart, its right end at x: under the axis at the right, or under
// the uploads where they reach down there, never on them nor on the labels
// under the chart; else as far right as that can be.
func uploadLabelAt(p *ui.Painter, up []ui.Point, area ui.Rect, mid float32) (x, y float32) {
	w, h := p.MeasureText(0, ui.Span{Text: "上传", Size: 11})
	lowest := area.Y + area.H + 6 // the labels under the chart start 10 under it
	for x = area.X + area.W; x-w >= area.X; x -= 8 {
		y = mid + 5
		for _, pt := range up {
			if pt.X >= x-w-3 && pt.X <= x+3 {
				y = max(y, pt.Y+4)
			}
		}
		if y+h <= lowest {
			return x, y
		}
	}
	return area.X + area.W, mid + 5
}

// calm is a running mean of three.
func calm(v []float64) []float64 {
	out := make([]float64, len(v))
	for i := range v {
		lo, hi := max(i-1, 0), min(i+1, len(v)-1)
		var s float64
		for j := lo; j <= hi; j++ {
			s += v[j]
		}
		out[i] = s / float64(hi-lo+1)
	}
	return out
}

// ---- Today, this month, the shares ----

// todayCard is today's traffic against yesterday's at the same time, and
// its hours against yesterday's.
func (a *app) todayCard(c *ui.Context) {
	l := lookOf(c.Theme())
	ov := &a.data.ov
	today := ov.today.All().Bytes()
	card(c).Grow(1).Basis(0).MinWidth(0).Label("今天").Children(func() {
		kicker(c, "今天")
		ui.Row(c).Gap(gapRow).AlignItems(ui.Center).Children(func() {
			v, u := splitBytes(today)
			figure(c, v, u, 34)
			ui.Spacer(c)
			if s, ok := formatChange(today, ov.yesterdaySoFar.All().Bytes()); ok {
				badge(c, s+" 比昨天此时")
			}
		})
		hour := a.now().Hour()
		t := a.drawn
		ui.Box(c).Height(76).Label("今天和昨天每小时的流量").Draw(func(p *ui.Painter, r ui.Rect) {
			if len(ov.todayHours) < 24 {
				return
			}
			var top int64
			for h := range 24 {
				top = max(top, ov.yesterdayHours[h])
				if h <= hour {
					top = max(top, ov.todayHours[h])
				}
			}
			at := func(h int, v int64) ui.Point {
				y := r.Y + r.H - 2
				if top > 0 {
					y -= (r.H - 6) * float32(v) / float32(top)
				}
				return ui.Point{X: r.X + r.W*float32(h)/23, Y: y}
			}
			yest := make([]ui.Point, 24)
			for h := range 24 {
				yest[h] = at(h, ov.yesterdayHours[h])
			}
			dashed(p, curve(yest).Trim(0, t), 1.2, l.mute.Alpha(0.8))
			pts := make([]ui.Point, hour+1)
			for h := range pts {
				pts[h] = at(h, ov.todayHours[h])
			}
			traceArea(p, pts, r.Y+r.H, l.ink, 0.2, t)
			glowStroke(p, curve(pts).Trim(0, t), 1.6, l.ink, l.halo)
			end := pts[len(pts)-1]
			fillCircle(p, end.X, end.Y, 3*tail(t), l.ink)
		})
		ui.Row(c).Children(func() {
			note(c, "0 时").FontSize(11)
			ui.Spacer(c)
			note(c, "虚线：昨天").FontSize(11)
		})
	})
}

// monthCard is this month so far, where it is heading, and its days added
// up against the last month's.
func (a *app) monthCard(c *ui.Context) {
	l := lookOf(c.Theme())
	ov := &a.data.ov
	month := ov.month.All().Bytes()
	now := a.now()
	end := ov.monthStart.AddDate(0, 1, 0)
	card(c).Grow(1).Basis(0).MinWidth(0).Label("本月").Children(func() {
		kicker(c, "本月")
		ui.Row(c).Gap(gapRow).AlignItems(ui.Center).Children(func() {
			v, u := splitBytes(month)
			figure(c, v, u, 34)
			ui.Spacer(c)
			if n := len(ov.monthDays); n > 0 && len(ov.lastMonthDays) > 0 {
				var last int64
				for i, b := range ov.lastMonthDays {
					if i < n {
						last += b
					}
				}
				if s, ok := formatChange(month, last); ok {
					badge(c, s+" 比上月同期")
				}
			}
		})
		t := a.drawn
		ui.Box(c).Height(76).Label("本月和上月逐日累计的流量").Draw(func(p *ui.Painter, r ui.Rect) {
			days := max(int(end.Sub(ov.monthStart).Hours()/24+0.5), len(ov.lastMonthDays), 2)
			cum := func(v []int64) []int64 {
				out := make([]int64, len(v))
				var s int64
				for i, b := range v {
					s += b
					out[i] = s
				}
				return out
			}
			this, last := cum(ov.monthDays), cum(ov.lastMonthDays)
			var top int64
			if n := len(this); n > 0 {
				top = this[n-1]
			}
			if n := len(last); n > 0 {
				top = max(top, last[n-1])
			}
			at := func(i int, v int64) ui.Point {
				y := r.Y + r.H - 2
				if top > 0 {
					y -= (r.H - 6) * float32(v) / float32(top)
				}
				return ui.Point{X: r.X + r.W*float32(i)/float32(days-1), Y: y}
			}
			if len(last) > 1 {
				pts := make([]ui.Point, len(last))
				for i, v := range last {
					pts[i] = at(i, v)
				}
				dashed(p, curve(pts).Trim(0, t), 1.2, l.mute.Alpha(0.8))
			}
			if len(this) > 0 {
				pts := make([]ui.Point, len(this))
				for i, v := range this {
					pts[i] = at(i, v)
				}
				if len(pts) > 1 {
					traceArea(p, pts, r.Y+r.H, l.ink, 0.16, t)
					glowStroke(p, curve(pts).Trim(0, t), 1.8, l.ink, l.halo)
				}
				e := pts[len(pts)-1]
				fillCircle(p, e.X, e.Y, 3*tail(t), l.ink)
			}
		})
		ui.Row(c).Gap(gapItem).Children(func() {
			// Where the month is heading, once a day of it shows the pace.
			if elapsed := now.Sub(ov.monthStart); elapsed >= 24*time.Hour && month > 0 {
				proj := float64(month) * end.Sub(ov.monthStart).Seconds() / elapsed.Seconds()
				note(c, "按目前速度，月底约 "+formatBytes(int64(proj))).FontSize(11).SingleLine()
			} else {
				note(c, "1 日").FontSize(11)
			}
			ui.Spacer(c)
			note(c, "虚线：上月").FontSize(11).NoWrap()
		})
	})
}

// quotaPairWidth is how wide the page must be for two plans to stand side
// by side: a card of a plan says its figure, its quota and its share on one
// line, which takes about so much twice.
const quotaPairWidth = 800

// quotaCards is the plans that are counted: the one plan as wide as the
// page, as are the pools of a plan where the page is narrow; else the pools
// two to a row, the last of an odd number as wide as the page.
func (a *app) quotaCards(c *ui.Context) {
	quotas := a.data.ov.quotas
	if len(quotas) == 1 {
		if quotas[0].Active {
			a.quotaCard(c, &quotas[0], false)
		}
		return
	}
	// The page is the window without the sidebar and the margins, up to the
	// width the pages are bounded to.
	w, _ := c.Size()
	paired := min(w-sidebarWidth-2*pagePad, contentMaxWidth) >= quotaPairWidth
	for i := 0; i < len(quotas); i++ {
		if !paired || i+1 == len(quotas) {
			a.quotaCard(c.Key(fmt.Sprint("quota", i)), &quotas[i], false)
			continue
		}
		ui.Row(c.Key(fmt.Sprint("quota-row", i))).Gap(inset).AlignItems(ui.Stretch).Children(func() {
			a.quotaCard(c.Key(fmt.Sprint("quota", i)), &quotas[i], true).Grow(1).Basis(0).MinWidth(0)
			a.quotaCard(c.Key(fmt.Sprint("quota", i+1)), &quotas[i+1], true).Grow(1).Basis(0).MinWidth(0)
		})
		i++
	}
}

// quotaCard is a plan: what is used of its quota, as the subscription
// counted it, as the user said it and this computer has counted since, or
// as this computer carried it at the nodes' rates, how much is left of it
// and for how long, and where it is heading at the pace so far. Its bar is
// in the color of proxied traffic while there is room, in the warning's
// past four fifths of the quota, and in the danger's once it is used up or
// heading past its end; the words beside it say the same. A pool says its
// name after the card's; one that stands beside another, half as wide as
// the page, says where it is heading on a line of its own.
func (a *app) quotaCard(c *ui.Context, q *quota.Report, half bool) ui.Element {
	l := lookOf(c.Theme())
	d := &a.data
	now := a.now()
	title := "套餐配额"
	if q.Name != "" {
		title += " · " + q.Name
	}
	color, hi := quotaColors(c, q)
	// What this computer carried is known only since its first record: of a
	// cycle that began before it, the count is of a part, and says nothing
	// of where the whole is heading. What the user said was used is of the
	// whole cycle.
	partial := !quotaServer(q) && !q.Calibrated && d.hasFirst && !q.From.IsZero() && d.first.After(q.From)
	return card(c).Label(title).Children(func() {
		ui.Row(c).Gap(gapRow).AlignItems(ui.Center).Children(func() {
			if name := kicker(c, title); q.Name != "" {
				// A name is as long as the user made it.
				name.SingleLine().Shrink(1).MinWidth(0)
			}
			ui.Spacer(c)
			note(c, quotaCycle(q, now)).SingleLine().Shrink(1).MinWidth(0)
		})
		ui.Row(c).Gap(gapRow).AlignItems(ui.Center).Label(quotaUsed(q)).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Baseline).Shrink(1).MinWidth(0).Children(func() {
				v, u := splitBytes(q.EffectiveUsed)
				figure(c, v, u, 34)
				if q.TotalBytes > 0 {
					num(c, "/ "+formatBytes(q.TotalBytes)).FontSize(13).TextColor(l.mute)
				}
				note(c, quotaUsedName(q)).NoWrap()
			})
			ui.Spacer(c)
			if q.TotalBytes > 0 {
				badge(c, "已用 "+percent(q.Ratio))
			}
		})
		if q.TotalBytes > 0 {
			share, t := float32(min(q.Ratio, 1)), a.drawn
			ui.Box(c).Height(8).Label("套餐已用 " + percent(q.Ratio)).Draw(func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, l.faint, 4)
				if share <= 0 {
					return
				}
				// A drop of it at the least, as round as the track.
				w := min(max(r.W*share*t, 8), r.W)
				p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H},
					ui.LinearGradient{Angle: 90, Oklab: true, From: hi.Mix(color, 0.4), To: color}, 4)
			})
		} else {
			note(c, "还不知道套餐总量。在“设置 → 套餐与倍率”里填写总量或同步订阅后，这里会显示进度。")
		}
		facts := quotaFacts(q, now)
		if partial {
			if facts != "" {
				facts += " · "
			}
			facts += fmt.Sprintf("本周期自 %d/%d 起才有记录", int(d.first.Month()), d.first.Day())
		}
		heading := func() {
			switch {
			case q.ProjectedBytes <= 0 || partial:
			case q.OverrunLikely && q.ProjectedBytes > q.TotalBytes:
				ui.Text(c, "按目前速度，周期末约 "+formatBytes(q.ProjectedBytes)+"，超出 "+formatBytes(q.ProjectedBytes-q.TotalBytes)).
					FontSize(12).FontWeight(600).TextColor(c.Theme().Danger)
			default:
				note(c, "按目前速度，周期末约 "+formatBytes(q.ProjectedBytes)).NoWrap()
			}
		}
		if half {
			ui.Column(c).Gap(4).Children(func() {
				note(c, facts)
				heading()
			})
			return
		}
		ui.Row(c).Gap(gapRow).AlignItems(ui.Start).Children(func() {
			note(c, facts).Grow(1).Basis(0).MinWidth(0)
			heading()
		})
	})
}

// quotaColors is the color of a plan's bar and its light: of proxied
// traffic while there is room, the warning's past four fifths of the quota,
// the danger's once it is used up or heading past its end.
func quotaColors(c *ui.Context, q *quota.Report) (color, hi ui.Color) {
	l := lookOf(c.Theme())
	switch {
	case q.TotalBytes > 0 && (q.Ratio >= 1 || q.OverrunLikely):
		return c.Theme().Danger, c.Theme().Danger
	case q.Ratio > 0.8:
		return c.Theme().Warning, c.Theme().Warning
	}
	return l.proxy, l.proxyHi
}

// ringLegend is how many lines the ring's legend has at the most: more
// nodes than it has room for are one line, so that the card stays as high
// as those beside it.
const ringLegend = 5

// ringCard is how the period left, as the arcs of a ring: one for each
// proxy node that has a color, in it, one for the other proxy nodes, and
// one for what went direct, round the share of it all that was proxied.
// Under it, the nodes by name with what they carried.
func (a *app) ringCard(c *ui.Context) {
	l := lookOf(c.Theme())
	ov := &a.data.ov
	t := ov.period
	proxy, direct := t.Proxy.Bytes(), t.Direct.Bytes()+t.Reject.Bytes()
	share := 0.0
	if proxy+direct > 0 {
		share = float64(proxy) / float64(proxy+direct)
	}
	// What each proxy node carried, and what of the proxied no node is
	// known of, so that the arcs add up to the whole.
	exits, known := map[string]int64{}, int64(0)
	for node, n := range ov.exits {
		exits[node] = n
		known += n
	}
	if proxy > known {
		exits[""] += proxy - known
	}
	parts := a.exitParts(l, exits, direct)
	var whole int64
	for _, part := range parts {
		whole += part.bytes
	}
	card(c).Grow(1).Basis(0).MinWidth(0).Label("代理与直连").Children(func() {
		kicker(c, "代理与直连 · "+periodLabels[a.period]).SingleLine()
		t := float64(a.drawn)
		ui.Box(c).Height(116).Label("各出口节点的份额").Draw(func(p *ui.Painter, r ui.Rect) {
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			rr := min(r.H/2-8, r.W/2-10)
			const width = 10
			p.StrokePath(arcPath(cx, cy, rr, 0, 2*math.Pi), width, l.faint)
			// Drawing in, the ring sweeps round from twelve o'clock.
			lim := 2 * math.Pi * t
			switch {
			case whole <= 0 || lim <= 0:
			case len(parts) == 1:
				p.StrokePath(arcPath(cx, cy, rr, 0, lim), width, parts[0].color)
			default:
				// Apart by the width of the round ends, and a little: less
				// where there are many, which would else be mostly gaps.
				gap := float64(width+5) / float64(rr)
				if len(parts) > 3 {
					gap = float64(width+2.5) / float64(rr)
				}
				free := 2*math.Pi - gap*float64(len(parts))
				at := gap / 2
				for _, part := range parts {
					a0 := at
					a1 := a0 + free*float64(part.bytes)/float64(whole)
					at = a1 + gap
					// The smallest is a dot of its color, never nothing.
					a1 = min(max(a1, a0+0.001), lim)
					if a1 <= a0 {
						continue
					}
					// What was proxied glows, each node in its own light.
					if !part.direct {
						p.StrokePath(arcPath(cx, cy, rr, a0, a1), width+12, part.hi.Alpha(l.halo+0.02))
					}
					p.StrokePath(arcPath(cx, cy, rr, a0, a1), width, part.color)
				}
			}
			value := ui.Span{Text: percent(share), Size: 24, Weight: figureWeight, Color: l.ink, Features: "tnum"}
			w, h := p.MeasureText(0, value)
			p.RichText(cx-w/2, cy-h/2-7, 0, value)
			name := ui.Span{Text: "代理", Size: 11, Color: l.mute}
			w2, _ := p.MeasureText(0, name)
			p.RichText(cx-w2/2, cy+h/2-5, 0, name)
		})
		ui.Column(c).Gap(2).Children(func() {
			if len(parts) == 0 {
				note(c, "这段时间没有流量").FontSize(11)
				return
			}
			for i, part := range exitLegend(l, parts, ringLegend) {
				value := formatBytes(part.bytes)
				ui.Row(c.Key(i)).Gap(6).AlignItems(ui.Center).Label("出口 " + part.name + " " + value).Children(func() {
					dot(c, part.color)
					name := ui.Text(c, part.name).FontSize(11).SingleLine().TruncateMiddle().Grow(1).Basis(0).MinWidth(0)
					// A node is named in ink; the kinds, as before, quieter.
					if part.direct || part.nodes > 0 {
						name.TextColor(l.mute)
					}
					num(c, value).FontSize(11).TextColor(l.mute)
				})
			}
		})
	})
}

// ---- The hours of the day ----

// cardTop is the first line of a card that shows in more than one form:
// its name, and after it the choice of form and what else the card offers.
func cardTop(c *ui.Context, name string, controls func()) {
	ui.Row(c).Height(26).Gap(gapItem).AlignItems(ui.Center).Children(func() {
		kicker(c, name).SingleLine().Shrink(1).MinWidth(0)
		ui.Spacer(c)
		controls()
	})
}

// clockCard is the 24 hours of the day, proxied and direct, with in dashes
// what an hour usually carries: as a dial, a bar for each hour from the
// center, which shows the rhythm of the day; or as columns on one line,
// which shows the hours against each other. The pointer reads an hour.
func (a *app) clockCard(c *ui.Context) {
	l := lookOf(c.Theme())
	ov := &a.data.ov
	var top, all int64
	busiest := -1
	for h, v := range ov.clock {
		t := v[0] + v[1]
		all += t
		if t > top {
			top, busiest = t, h
		}
		if ov.hasAverage {
			top = max(top, ov.average[h])
		}
	}
	geom := func(r ui.Rect) (cx, cy, r0, r1 float32) {
		r1 = min(r.H/2-20, r.W/2-24)
		return r.X + r.W/2, r.Y + r.H/2, r1 * 0.36, r1
	}
	radius := func(v int64, r0, r1 float32) float32 {
		if top <= 0 {
			return r0
		}
		return r0 + (r1-r0)*float32(math.Sqrt(float64(v)/float64(top)))
	}
	hover := a.hotGet("clock")
	day := "今天"
	if a.period > 0 {
		day = "平均每天"
	}
	// 4/12 of the grid: matches todayCard's width so the vertical seam aligns
	// cleanly down the overview page.
	card(c).Grow(1).Basis(0).MinWidth(0).Label("一天里的流量").Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			cardTop(c, "一天里的流量 · "+periodLabels[a.period], func() {
				segmented(c, "clockForm", &a.form.Clock, 26, clockFormNames...).Label("一天里的流量：显示方式")
			})
			switch {
			case hover >= 0:
				v := ov.clock[hover]
				s := fmt.Sprintf("%d 时：%s", hover, formatBytes(v[0]+v[1]))
				if v[0]+v[1] > 0 {
					s += "，代理占 " + formatShare(v[0], v[0]+v[1])
				}
				headline(c, s)
			case busiest >= 0 && all > 0:
				headline(c, fmt.Sprintf("%s %d 时最忙，%s", day, busiest, formatBytes(ov.clock[busiest][0]+ov.clock[busiest][1])))
			default:
				headline(c, "这段时间没有流量")
			}
		})
		if a.form.Clock == clockColumns {
			a.clockColumns(c, top, all, day)
			return
		}
		box := ui.Box(c).Height(232).Label("每小时的流量")
		hover := -1
		if x, y, over := box.PointerPosition(); over {
			b := box.Bounds()
			cx, cy, r0, r1 := geom(ui.Rect{W: b.W, H: b.H})
			dx, dy := float64(x-cx), float64(y-cy)
			if d := float32(math.Hypot(dx, dy)); d >= r0-8 && d <= r1+16 {
				a := math.Atan2(dx, -dy)
				if a < 0 {
					a += 2 * math.Pi
				}
				hover = int(a/(2*math.Pi)*24) % 24
			}
		}
		a.hotSet(c, "clock", hover)
		t := a.drawn
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			cx, cy, r0, r1 := geom(r)
			for k := range 4 {
				rr := r0 + (r1-r0)*float32(k)/3
				p.StrokePath((&ui.Path{}).Circle(cx, cy, rr), 1, l.line)
			}
			for h, v := range ov.clock {
				if v[0]+v[1] == 0 {
					continue
				}
				a0, a1 := float64(h)/24*2*math.Pi+0.035, float64(h+1)/24*2*math.Pi-0.035
				rp, rt := radius(v[0], r0, r1), radius(v[0]+v[1], r0, r1)
				// Drawing in, the hours grow out from the center, round the dial.
				if k := stagger(t, h, 24, 0.5); k < 1 {
					rp, rt = r0+(rp-r0)*k, r0+(rt-r0)*k
				}
				// Clear glass of the colors, as the tiles and the bands are;
				// the hour under the pointer whole, the others faint.
				dim := float32(0.86)
				switch {
				case h == hover:
					dim = 1
				case hover >= 0:
					dim = 0.4
				}
				if v[0] > 0 {
					p.FillPath(sector(cx, cy, r0, rp, a0, a1), l.proxy.Alpha(dim))
				}
				if v[1] > 0 {
					p.FillPath(sector(cx, cy, min(rp+1, rt), rt, a0, a1), l.direct.Alpha(dim))
				}
			}
			if ov.hasAverage {
				var ring ui.Path
				for h, v := range ov.average {
					ang := (float64(h) + 0.5) / 24 * 2 * math.Pi
					rr := radius(v, r0, r1)
					x, y := cx+rr*float32(math.Sin(ang)), cy-rr*float32(math.Cos(ang))
					if h == 0 {
						ring.MoveTo(x, y)
					} else {
						ring.LineTo(x, y)
					}
				}
				ring.Close()
				p.StrokePath(ring.Dash(0, 2, 3).Trim(0, t), 1.2, l.mute.Alpha(0.7))
			}
			for _, h := range []int{0, 6, 12, 18} {
				ang := float64(h) / 24 * 2 * math.Pi
				span := ui.Span{Text: fmt.Sprint(h), Size: 11, Color: l.mute, Features: "tnum"}
				w, th := p.MeasureText(0, span)
				x, y := cx+(r1+13)*float32(math.Sin(ang)), cy-(r1+13)*float32(math.Cos(ang))
				p.RichText(x-w/2, y-th/2, 0, span)
			}
			v, u := splitBytes(all)
			value := ui.Span{Text: v, Size: 17, Weight: 600, Color: l.ink, Features: "tnum"}
			w, h := p.MeasureText(0, value)
			p.RichText(cx-w/2, cy-h+2, 0, value)
			sub := ui.Span{Text: u + " " + day, Size: 10, Color: l.mute}
			w2, _ := p.MeasureText(0, sub)
			p.RichText(cx-w2/2, cy+2, 0, sub)
		})
		if ov.hasAverage {
			note(c, "虚线：之前 7 天每小时的平均").FontSize(11)
		}
	})
}

// clockColumns is the hours of the day as columns on one line, proxied at
// the foot and direct above it, at one scale from nothing to top: unlike
// the dial's bars, their heights compare. all is the day's traffic, and
// day what to call it.
func (a *app) clockColumns(c *ui.Context, top, all int64, day string) {
	l := lookOf(c.Theme())
	ov := &a.data.ov
	now := a.now().Hour()
	box := ui.Box(c).Height(232).Label("每小时的流量")
	plot := func(r ui.Rect) ui.Rect { return ui.Rect{X: r.X, Y: r.Y + 18, W: r.W, H: r.H - 40} }
	hover := -1
	if x, _, over := box.PointerPosition(); over {
		if b := box.Bounds(); b.W > 0 {
			hover = min(max(int(x/(b.W/24)), 0), 23)
		}
	}
	a.hotSet(c, "clock", hover)
	t := a.drawn
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		area := plot(r)
		base := area.Y + area.H
		slot := area.W / 24
		w := min(slot-3, 18)
		// The scale: nothing at the foot, the busiest hour at the top.
		p.Line(area.X, area.Y, area.X+area.W, area.Y, 1, l.line)
		p.Line(area.X, base, area.X+area.W, base, 1, l.line)
		if top > 0 {
			span := ui.Span{Text: formatBytes(top), Size: 10, Color: l.mute, Features: "tnum"}
			p.RichText(area.X, area.Y-15, 0, span)
		}
		total := ui.Span{Text: day + " " + formatBytes(all), Size: 10, Color: l.mute, Features: "tnum"}
		tw, _ := p.MeasureText(0, total)
		p.RichText(area.X+area.W-tw, area.Y-15, 0, total)
		height := func(v int64) float32 {
			if top <= 0 {
				return 0
			}
			return area.H * float32(v) / float32(top)
		}
		for h, v := range ov.clock {
			x := area.X + slot*float32(h) + (slot-w)/2
			if h == hover {
				p.Fill(ui.Rect{X: area.X + slot*float32(h), Y: area.Y, W: slot, H: area.H}, l.hover, 4)
			}
			if v[0]+v[1] == 0 {
				continue
			}
			hgt := max(height(v[0]+v[1]), 2)
			// Drawing in, the hours rise one after another.
			if k := stagger(t, h, 24, 0.5); k < 1 {
				hgt = max(hgt*k, 0.5)
			}
			ph := hgt * float32(v[0]) / float32(v[0]+v[1])
			alpha := float32(0.86)
			switch {
			case h == hover:
				alpha = 1
			case hover >= 0:
				alpha = 0.4
			}
			// One column, rounded at the top, its two parts inside.
			p.Clip(ui.Rect{X: x, Y: base - hgt, W: w, H: hgt + 6}, min(4, w/2), func() {
				p.Fill(ui.Rect{X: x, Y: base - ph, W: w, H: ph}, l.proxy.Alpha(alpha), 0)
				if hgt-ph > 1 {
					// Apart by a line of the card.
					p.Fill(ui.Rect{X: x, Y: base - hgt, W: w, H: hgt - ph - boolf(ph > 0, 1)}, l.direct.Alpha(alpha), 0)
				}
			})
		}
		// What each hour usually carries: a mark across its column, as an
		// hour's average says nothing of the hours beside it.
		if ov.hasAverage && top > 0 && t > 0 {
			for h, v := range ov.average {
				if v == 0 {
					continue
				}
				x, y := area.X+slot*float32(h)+(slot-w)/2, base-height(v)
				p.Line(x-2, y, x+w+2, y, 1.5, l.ink.Alpha(0.7*t))
			}
		}
		for _, h := range []int{0, 6, 12, 18, 23} {
			span := ui.Span{Text: fmt.Sprint(h), Size: 11, Color: l.mute, Features: "tnum"}
			if h == now && a.period == 0 {
				span.Color, span.Weight = l.ink, 600
			}
			sw, _ := p.MeasureText(0, span)
			p.RichText(area.X+slot*(float32(h)+0.5)-sw/2, base+6, 0, span)
		}
	})
	if ov.hasAverage {
		note(c, "横线：之前 7 天这个小时的平均").FontSize(11)
	}
}

// ---- Where it went ----

// domainsCard is the domains of the period: as a treemap, each as large as
// its traffic in the color of the node it left by, which shows the shares;
// or as a list, where every name reads, however small its share. A click
// ranks a domain's hosts, and one on the rest ranks all the domains.
func (a *app) domainsCard(c *ui.Context) {
	l := lookOf(c.Theme())
	ov := &a.data.ov
	whole := ov.domainRest[0] + ov.domainRest[1]
	for _, d := range ov.domains {
		whole += d.Bytes()
	}
	all := func() { a.rank(store.DimDomain, periodRanges[a.period]) }
	// open ranks the hosts of a domain, or all the domains for the rest.
	open := func(name string, rest bool) {
		if rest {
			all()
			return
		}
		a.rank(store.DimHost, periodRanges[a.period], step{store.DimDomain, name})
	}
	// 8/12 of the grid: each card's zero flex basis floors to its horizontal
	// padding (2*cardPad), so giving the 2-track card a basis of 4*cardPad+inset
	// makes clockCard's width equal to todayCard's width at every window size.
	card(c).Grow(2).Basis(4*cardPad + inset).MinWidth(0).Label("流量去向").Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			cardTop(c, "流量去向 · "+periodLabels[a.period], func() {
				segmented(c, "domainsForm", &a.form.Domains, 26, domainsFormNames...).Label("流量去向：显示方式")
				if button(c, "查看全部", iconChevronRight, 26).Label("域名：查看全部").Clicked() {
					all()
				}
			})
			if len(ov.domains) > 0 {
				top := ov.domains[0]
				headline(c, fmt.Sprintf("%s 一项占了%s的 %s", displayName(store.DimDomain, top.Name), periodLabels[a.period], formatShare(top.Bytes(), whole)))
			} else {
				headline(c, "这段时间没有流量")
			}
		})
		if a.form.Domains == domainsList {
			// The first domains, and the rest as one.
			type line struct {
				name, key string
				bytes     int64
				color     ui.Color
				rest      bool
			}
			var lines []line
			other := whole
			for i, d := range ov.domains {
				if i == listDomains || d.Bytes() <= 0 {
					break
				}
				lines = append(lines, line{name: displayName(store.DimDomain, d.Name), key: d.Name, bytes: d.Bytes(), color: a.rowColor(l, d)})
				other -= d.Bytes()
			}
			if other > 0 {
				lines = append(lines, line{name: fmt.Sprintf("其他 %d 个", ov.domainCount-len(lines)), bytes: other, color: l.other, rest: true})
			}
			t := a.drawn
			ui.Column(c).Height(232).Children(func() {
				for i, it := range lines {
					row := ui.ButtonBase(c.Key(i)).Grow(1).Basis(0).MaxHeight(30).Padding(0, 8).Gap(gapRow).Radius(innerRadius).AlignItems(ui.Center).
						Label(it.name + " " + formatBytes(it.bytes))
					if row.Hovered() {
						row.Background(l.hover)
					}
					if row.Clicked() {
						open(it.key, it.rest)
					}
					row.Children(func() {
						name := ui.Text(c, it.name).FontSize(12).FontWeight(500).SingleLine().Grow(4).Basis(0).MinWidth(0)
						if it.rest {
							name.TextColor(l.mute)
						}
						share := float32(it.bytes) / float32(max(lines[0].bytes, 1))
						shareBar(c, share*stagger(t, i, len(lines), 0.3), it.color).Grow(3).Basis(0)
						num(c, formatBytes(it.bytes)).FontSize(12).FontWeight(600).Width(66).TextAlign(ui.End)
						num(c, formatShare(it.bytes, whole)).FontSize(11).TextColor(l.mute).Width(44).TextAlign(ui.End)
					})
				}
			})
			return
		}
		m := mapOf(store.DimDomain, ov.domains, ov.domainRest, ov.domainRestN)
		if it, _ := a.treemap(c, ui.Box(c).Height(232), m, ov.domainSpark, 430, 232); it != nil {
			open(it.Key, it.Rest > 0)
		}
	})
}

// ---- Who carried it ----

// barList ranks the names of a dimension over the period: each row tinted
// as far as its share of the first, in the color of the node most of it left by,
// with a line of its traffic over the period. A click ranks what is in
// it.
func (a *app) barList(c *ui.Context, title string, icon *ui.SVG, dim store.Dim, rows []store.Row, spark map[string][]int64) {
	l := lookOf(c.Theme())
	card(c).Grow(1).Basis(0).MinWidth(0).Label(title).Children(func() {
		ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon).Size(16, 16).TextColor(l.mute)
			kicker(c, title+" · "+periodLabels[a.period])
			ui.Spacer(c)
			if button(c, "查看全部", iconChevronRight, 26).Label(title + "：查看全部").Clicked() {
				a.rank(dim, periodRanges[a.period])
			}
		})
		if len(rows) == 0 {
			note(c, "这段时间没有流量").Padding(gapItem, 0)
			return
		}
		top := rows[0].Bytes()
		t := a.drawn
		ui.Column(c).Gap(2).Children(func() {
			for i, r := range rows {
				// In the color of the node most of it left by: a node in its
				// own, a group in that of the node it chose.
				color := a.rowColor(l, r)
				share := float32(0)
				if top > 0 {
					share = float32(r.Bytes()) / float32(top)
				}
				row := ui.ButtonBase(c.Key(i)).Height(46).Padding(0, 10).Gap(gapRow + 4).Radius(innerRadius).AlignItems(ui.Center).
					Label(displayName(dim, r.Name) + " " + formatBytes(r.Bytes()))
				if row.Hovered() {
					row.Background(l.hover)
				}
				if row.Clicked() {
					a.rank(drillAfter(dim), periodRanges[a.period], step{dim, r.Name})
				}
				row.Children(func() {
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(6).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							// A group's own icon, in the color of how it left.
							if icon := groupIcon(dim, r.Name); icon != nil {
								ui.Icon(c, icon).Size(14, 14).TextColor(color)
							}
							ui.Text(c, displayName(dim, r.Name)).FontSize(13).FontWeight(500).SingleLine().Shrink(1).MinWidth(0)
						})
						shareBar(c, share*stagger(t, i, len(rows), 0.3), color)
					})
					sparkline(c, spark[r.Name], color, t).Size(60, 22)
					num(c, formatBytes(r.Bytes())).FontSize(13).FontWeight(600).Width(72).TextAlign(ui.End)
				})
			}
		})
	})
}

// drillAfter is what to look at first inside a name of a dimension.
func drillAfter(d store.Dim) store.Dim {
	if d == store.DimDomain {
		return store.DimHost
	}
	return store.DimDomain
}

// sparkline is a small line of traffic over time, without axes, drawn in
// as far as t.
func sparkline(c *ui.Context, vals []int64, color ui.Color, t float32) ui.Element {
	l := lookOf(c.Theme())
	return ui.Box(c).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		if len(vals) < 2 {
			return
		}
		var top int64
		for _, v := range vals {
			top = max(top, v)
		}
		if top == 0 {
			p.Line(r.X, r.Y+r.H-1, r.X+r.W, r.Y+r.H-1, 1, l.line)
			return
		}
		pts := make([]ui.Point, len(vals))
		for i, v := range vals {
			pts[i] = ui.Point{X: r.X + r.W*float32(i)/float32(len(vals)-1), Y: r.Y + r.H - 1 - (r.H-3)*float32(v)/float32(top)}
		}
		traceArea(p, pts, r.Y+r.H, color, 0.22, t)
		p.StrokePath(curve(pts).Trim(0, t), 1.4, color)
	})
}
