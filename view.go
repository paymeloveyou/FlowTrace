package main

import (
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

const unattributedHelp = "未归属：两次读取之间就已经结束的连接所产生的流量。" +
	"内核的总量里有它，但已无从得知它属于哪个域名和节点，所以单独列出，保证总数不丢。"

// unattributedMuch is the part of all traffic, one in so many, from which
// on what is booked to no one is said under the ranking too.
const unattributedMuch = 20

func (a *app) view(c *ui.Context) {
	// Asked here for less motion, nothing animates, as when Windows asks.
	if a.calm {
		c.DisableAnimations()
	}
	a.turn()
	a.ask(false)

	// The system's appearance, light or dark, or the one chosen here, in
	// FlowTrace's colors. The accent is ink, not a color: the colors are
	// the kinds of traffic, and mean nothing else.
	theme := a.themeOf(c.Theme())
	l := lookOf(&theme)
	theme.Background = l.base
	theme.SurfaceHover, theme.SurfacePressed = l.hover, l.press
	theme.Text, theme.TextMuted = l.ink, l.mute
	theme.Accent, theme.AccentHover, theme.AccentPressed, theme.AccentText = l.ink, l.ink.Mix(l.base, 0.12), l.ink.Mix(l.base, 0.2), l.base
	theme.Success = l.good
	theme.Border = l.line
	theme.Radius = 10
	c.SetTheme(&theme)

	backdrop(c, func() {
		// The window's top edge moves it, also beside the sidebar's pane.
		if tb := c.TitleBar(); tb.Height > 0 {
			ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(tb.Height).DragWindow()
		}
		// The page, right of the sidebar's pane; the pane floats over the
		// window, and is built after the page so that it is painted over
		// it.
		// The page's own inset then sets its cards as far from the pane as
		// from one another.
		page := ui.Box(c).Absolute().Top(0).Bottom(0).Right(0).Left(inset + sidebarWidth)
		a.drawn = a.drawIn(c, page)
		page.Children(func() {
			switch a.page {
			case pageOverview:
				a.overview(c)
			case pageHistory:
				a.history(c)
			case pageFlow:
				a.flow(c)
			case pageSettings:
				a.settings(c)
			default:
				a.ranking(c)
			}
		})
		a.sidebar(c)
		// The sidebar, or a click on a chart, may have chosen another page
		// just now: show it in the next frame.
		if a.page != a.shown {
			c.Invalidate()
		}
	})
	a.keepForms()
	a.keepAppearance(c)
}

// The window is light, dark, or as the system is.
const (
	appearanceSystem = iota
	appearanceLight
	appearanceDark
)

var appearanceNames = []string{"跟随系统", "浅色", "深色"}

// appearanceSetting is the store's setting of the appearance chosen:
// "light", "dark", or "system", which none kept is too.
const appearanceSetting = "appearance"

var appearanceValues = []string{"system", "light", "dark"}

// appearanceOf reads the appearance kept: the system's where none is, or
// what is kept is none.
func appearanceOf(s string) int {
	for i, v := range appearanceValues {
		if s == v {
			return i
		}
	}
	return appearanceSystem
}

// keepAppearance shows the window in the appearance chosen from now on,
// and keeps the choice, once it changed.
func (a *app) keepAppearance(c *ui.Context) {
	if a.appearance < 0 || a.appearance >= len(appearanceValues) {
		a.appearance = appearanceSystem
	}
	if a.appearance == a.appearanceKept {
		return
	}
	a.appearanceKept = a.appearance
	if a.applyAppearance != nil {
		a.applyAppearance(a.appearance)
	}
	if err := a.st.SetSetting(appearanceSetting, appearanceValues[a.appearance]); err != nil {
		a.settingsErr = "保存设置失败：" + err.Error()
	}
	// This frame was built in the appearance before.
	c.Invalidate()
}

// themeOf is the theme the window is built in: the system's, t, or the
// light or the dark one where one of them is chosen and the system's is
// the other. Where the system draws the app in the appearance chosen
// (applyAppearance), t is already that.
func (a *app) themeOf(t *ui.Theme) ui.Theme {
	switch {
	case a.appearance == appearanceLight && t.Dark:
		return *ui.LightTheme()
	case a.appearance == appearanceDark && !t.Dark:
		return *ui.DarkTheme()
	}
	return *t
}

// turn starts another page from its top, with nothing chosen, and reports
// whether the page changed.
func (a *app) turn() bool {
	if a.page == a.shown {
		return false
	}
	a.shown, a.selected = a.page, -1
	// The treemap's zoom is of the ranking as it was left: another page, or
	// the ranking opened anew, starts without one.
	a.mapZoom.clear()
	// So are the tiles expanded in place in it.
	a.mapExp.clear()
	// The ranking opened from a chart starts where the chart pointed.
	if !a.arrived {
		a.steps, a.byIndex, a.query = nil, 0, ""
	}
	a.arrived = false
	clear(a.hot)
	a.hotDay = time.Time{}
	return true
}

// ---- The sidebar ----

// sidebar is the pages and, under them, the kernels being read and the
// last minute of their traffic: a pane of liquid glass floating over the
// window, an island with a deep shadow under it, inset from the window's
// edges as the page's cards are, so that its top and bottom are level
// with theirs. What is in it is sidebarPad in, its corners concentric
// with the pane's.
func (a *app) sidebar(c *ui.Context) {
	l := lookOf(c.Theme())
	side := applyGlass(ui.Column(c).Absolute().Top(inset).Left(inset).Bottom(inset).Width(sidebarWidth).
		Padding(sidebarPad).Radius(paneRadius), l, glassKindSidebar)
	if c.TitleBar().Height > 0 {
		side.DragWindow()
	}
	side.Children(func() {
		ui.Row(c).Height(rowHeight+4).Padding(0, 8).Gap(10).AlignItems(ui.Center).Children(func() {
			// The mark: a crystal in the colors of traffic, from a light indigo
			// through the indigo of the proxies to the sand of what goes direct,
			// light along its upper left and over its top, glowing a little.
			white := ui.RGB(255, 255, 255)
			ui.Box(c).Size(30, 30).Radius(concentric(paneRadius, sidebarPad)-3).Shrink(0).Center().
				LinearGradient(ui.LinearGradient{Angle: 135, Oklab: true, Stops: []ui.GradientStop{
					{Color: ui.Hex("#8397e8"), At: 0}, {Color: ui.Hex("#4b64cf"), At: 0.52}, {Color: ui.Hex("#c29b62"), At: 1},
				}}).
				Border(1, white).BorderLinearGradient(rimGradient(white.Alpha(0.85), white.Alpha(0.18), white.Alpha(0.42))).
				InsetShadow(0, 1, 1, 0, white.Alpha(0.55)).
				Shadow(0, 4, 12, -2, ui.RGBA(75, 100, 207, 0.40)).Shadow(0, 1, 2, 0, l.shadowNear).
				Draw(func(p *ui.Painter, r ui.Rect) {
					// The light over its top, within its border.
					p.FillGradient(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H * 0.5},
						ui.LinearGradient{Angle: 180, From: white.Alpha(0.38), To: white.Alpha(0)}, 8)
				}).Children(func() {
				ui.Icon(c, iconLive).Size(18, 18).TextColor(white)
			})
			ui.Text(c, "FlowTrace").FontSize(15).FontWeight(600).NoWrap()
		})
		ui.Column(c).Padding(gapRow, 0, 0, 0).Gap(2).Label("页面").Children(func() {
			a.navItem(c, pageOverview, iconOverview, "总览")
			a.navItem(c, pageHistory, iconHistory, "历史")
			a.navItem(c, pageFlow, iconFlow, "流向")
			a.navItem(c, pageRank, iconRank, "排行")
			a.navItem(c, pageSettings, iconSettings, "来源与设置")
		})
		ui.Spacer(c)
		a.statusFoot(c)
	})
}

func (a *app) navItem(c *ui.Context, id string, icon *ui.SVG, label string) {
	l := lookOf(c.Theme())
	// The items' corners follow the pane's, sidebarPad in.
	radius := concentric(paneRadius, sidebarPad)
	item := ui.RadioBase(c.Key(id), &a.page, id).Height(38).Padding(0, 12).Gap(10).Radius(radius).AlignItems(ui.Center)
	chosen := a.page == id
	switch {
	case chosen:
		// The page chosen is a raised lens of bright glass on the pane.
		applyLiquidDrop(item, l, radius)
	case item.Hovered():
		// Under the pointer, a sheet of light.
		sheet := ui.RGBA(255, 255, 255, 0.46)
		if l.dark {
			sheet = ui.RGBA(255, 255, 255, 0.08)
		}
		item.Background(sheet)
	}
	item.Children(func() {
		mark := ui.Icon(c, icon).Size(18, 18)
		name := ui.Text(c, label).FontSize(13).SingleLine()
		if chosen {
			name.FontWeight(600)
			// Its mark is lit in the indigo of the proxies.
			mark.TextColor(l.proxy.Mix(l.proxyHi, 0.25))
		} else {
			mark.TextColor(l.mute)
			name.TextColor(l.mute)
		}
	})
}

// statusFoot shows, under the pages, the kernels read, a line of the last
// minute of traffic and the rates now.
func (a *app) statusFoot(c *ui.Context) {
	l := lookOf(c.Theme())
	live := a.col.Live(a.now())
	// A well sunk into the pane, its corners following the pane's.
	applyRecessedWell(ui.Column(c).Padding(12).Gap(10), l, concentric(paneRadius, sidebarPad)).Children(func() {
		connected := 0
		for _, s := range a.data.status {
			if !s.Connected {
				continue
			}
			connected++
			ui.Row(c.Key(s.Key)).Gap(gapItem).AlignItems(ui.Center).Children(func() {
				glowDot(c, l.good)
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					ui.Text(c, s.Name).FontSize(12).FontWeight(600).SingleLine()
					if s.Version != "" {
						ui.Text(c, kernelVersion(s)).FontSize(11).TextColor(l.mute).SingleLine()
					}
				})
			})
		}
		if connected == 0 {
			ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
				dot(c, l.mute)
				note(c, "等待内核运行…")
			})
			return
		}
		// The last minute, downloads, as a quiet line.
		minute := live[len(live)-60:]
		ui.Box(c).Height(26).Label("最近一分钟的下载速度").Draw(func(p *ui.Painter, r ui.Rect) {
			var top float64
			for _, s := range minute {
				top = max(top, s.Down)
			}
			pts := make([]ui.Point, len(minute))
			for i, s := range minute {
				v := float32(0)
				if top > 0 {
					v = float32(s.Down / top)
				}
				pts[i] = ui.Point{X: r.X + r.W*float32(i)/float32(len(minute)-1), Y: r.Y + r.H - 2 - (r.H-4)*v}
			}
			// In the indigo of the proxies, lighter towards now.
			fadeArea(p, pts, r.Y+r.H, l.proxy, 0.26)
			p.StrokePathGradient(curve(pts), 1.4, ui.LinearGradient{Angle: 90, From: l.proxy.Alpha(0.55), To: l.proxyHi, Oklab: true})
		})
		down, up := rateNow(live)
		ui.Row(c).Gap(gapRow).AlignItems(ui.Center).Children(func() {
			rate(c, iconDown, formatRate(down), "下载速度")
			rate(c, iconUp, formatRate(up), "上传速度")
		})
	})
}

// glowDot is a dot whose color glows: a kernel that is connected.
func glowDot(c *ui.Context, color ui.Color) {
	ui.Box(c).Size(8, 8).Radius(4).Shrink(0).Background(color).
		Shadow(0, 0, 7, 0.5, color.Alpha(0.6)).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.45))
}

// rate is a rate, after the arrow of its direction.
func rate(c *ui.Context, icon *ui.SVG, value, label string) {
	l := lookOf(c.Theme())
	ui.Row(c).Gap(3).AlignItems(ui.Center).Label(label + " " + value).Children(func() {
		ui.Icon(c, icon).Size(11, 11).TextColor(l.mute)
		num(c, value).FontSize(11).TextColor(l.mute)
	})
}

// ---- A page ----

// frame is a page: its body, and over the top of it a row with the page's
// title at one end and its controls of glass at the other. A body that
// scrolls goes under the row, blurring the more the nearer the top, and
// the controls bend it as it passes under them.
func (a *app) frame(c *ui.Context, scrolls bool, bar, body func()) {
	// The row stands in the title bar, clear of the window's buttons.
	tb := c.TitleBar()
	top, right := float32(inset), float32(inset)
	if tb.Height > 0 {
		right += tb.Right
	}
	under := top + rowHeight + gapRow
	if scrolls {
		ui.Scroll(c.Key(a.page)).Fill().Padding(under, inset, inset, inset).ScrollbarInsets(under, 0, 0).Gap(inset).Children(body)
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(top + rowHeight + 10).PassThrough().
			Material(glass.Blur{Radius: 10, Mask: &ui.LinearGradient{
				From: ui.RGB(0, 0, 0), To: ui.Transparent, Angle: 180, Start: 0.4, End: 1,
			}})
	} else {
		ui.Column(c).Fill().Padding(under, inset, inset, inset).Gap(inset).Children(body)
	}
	// The band the row stands in moves the window, as a title bar does: it
	// takes the press wherever no control of the row does. The row itself
	// lets the pointer through, so a handle of its own would take nothing.
	if tb.Height > 0 {
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(under).DragWindow()
	}
	row := ui.Row(c).Absolute().Top(top).Left(inset).Right(right).Height(rowHeight).Gap(gapItem).AlignItems(ui.Center).PassThrough()
	if tb.Height > 0 {
		row.DragWindow()
	}
	row.Children(bar)
}

func pageTitle(c *ui.Context, title string) ui.Element {
	return ui.Text(c, title).FontSize(22).FontWeight(700).LetterSpacing(-0.4).SingleLine()
}

func (a *app) errorLine(c *ui.Context) {
	if a.data.err != "" {
		ui.Text(c, "读取数据时出错："+a.data.err).FontSize(12).TextColor(c.Theme().Danger).Padding(0, 4)
	}
}

// liveTick is how often the window draws the live rate anew.
const liveTick = time.Second

// refreshEvery is how often the window reads the store again while it
// shows, at the most: a question that takes long is asked less often, so
// that reading stays a twentieth of the time at most.
const refreshEvery = 3 * time.Second

// refreshDue reports whether the store is to be read again.
func (a *app) refreshDue(now time.Time) bool {
	return now.Sub(a.answered) >= max(refreshEvery, 20*a.cost)
}
