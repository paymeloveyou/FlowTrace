package main

import (
	"strings"
	"time"

	"flowtrace/internal/collector"
	"flowtrace/internal/sysproxy"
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
	// The live flow's card has the window alone while it shows: a click on
	// a name of it, which opens the ranking, gives the window back.
	if a.solo && (a.page != pageFlow || a.form.FlowView != flowLive) {
		a.setSolo(false)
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
		// The page fills the area right of the flush docked sidebar, or the
		// window where a card has it alone.
		left := float32(sidebarWidth)
		if a.solo {
			left = 0
		}
		page := ui.Box(c).Absolute().Top(0).Bottom(0).Right(0).Left(left)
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
		if !a.solo {
			a.sidebar(c)
		}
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

func appearanceNames() []string {
	return []string{tr("跟随系统", "System"), tr("浅色", "Light"), tr("深色", "Dark")}
}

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
		a.settingsErr = tr("保存设置失败：", "Could not save the setting: ") + err.Error()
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

// sidebar is the navigation rail docked flush against the window's left,
// top and bottom edges, separated from the page by a crisp hairline. At its
// foot sits a slim status strip for connected kernels and live rates.
func (a *app) sidebar(c *ui.Context) {
	l := lookOf(c.Theme())
	tb := c.TitleBar()
	topPad := float32(12)
	if tb.Left > 0 && tb.Height > topPad {
		topPad = tb.Height
	}
	var bg ui.Color
	switch {
	case c.Preferences().ReduceTransparency:
		bg = specOf(glassKindSidebar, l.dark).solid
	case l.dark:
		bg = ui.RGBA(18, 21, 28, 0.72)
	default:
		bg = ui.RGBA(236, 234, 228, 0.72)
	}
	divider := l.line
	if c.Preferences().HighContrast {
		divider = specOf(glassKindSidebar, l.dark).solidEdge
	}
	side := ui.Column(c).Absolute().Top(0).Left(0).Bottom(0).Width(sidebarWidth).
		Padding(topPad, sidebarPad, sidebarPad, sidebarPad).Background(bg)
	if tb.Height > 0 {
		side.DragWindow()
	}
	side.Children(func() {
		// Crisp 1px right divider separating the flush rail from the page.
		ui.Box(c).Absolute().Top(0).Bottom(0).Right(0).Width(1).PassThrough().Background(divider)
		ui.Row(c).Height(rowHeight).Padding(0, 6).Gap(10).AlignItems(ui.Center).Children(func() {
			// The mark: a crystal in the colors of traffic, from a light indigo
			// through the indigo of the proxies to the sand of what goes direct,
			// light along its upper left and over its top, glowing a little.
			white := ui.RGB(255, 255, 255)
			ui.Box(c).Size(28, 28).Radius(sidebarItemRadius).Shrink(0).Center().
				LinearGradient(ui.LinearGradient{Angle: 135, Oklab: true, Stops: []ui.GradientStop{
					{Color: ui.Hex("#8397e8"), At: 0}, {Color: ui.Hex("#4b64cf"), At: 0.52}, {Color: ui.Hex("#c29b62"), At: 1},
				}}).
				Border(1, white).BorderLinearGradient(rimGradient(white.Alpha(0.85), white.Alpha(0.18), white.Alpha(0.42))).
				InsetShadow(0, 1, 1, 0, white.Alpha(0.55)).
				Shadow(0, 4, 12, -2, ui.RGBA(75, 100, 207, 0.40)).Shadow(0, 1, 2, 0, l.shadowNear).
				Draw(func(p *ui.Painter, r ui.Rect) {
					// The light over its top, within its border.
					p.FillGradient(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H * 0.5},
						ui.LinearGradient{Angle: 180, From: white.Alpha(0.38), To: white.Alpha(0)}, 6)
				}).Children(func() {
				ui.Icon(c, iconLive).Size(16, 16).TextColor(white)
			})
			ui.Text(c, "FlowTrace").FontSize(15).FontWeight(600).NoWrap()
		})
		ui.Column(c).Padding(gapRow, 0, 0, 0).Gap(2).Label(tr("页面", "Pages")).Children(func() {
			a.navItem(c, pageOverview, iconOverview, tr("总览", "Overview"))
			a.navItem(c, pageHistory, iconHistory, tr("历史", "History"))
			a.navItem(c, pageFlow, iconFlow, tr("流向", "Flow"))
			a.navItem(c, pageRank, iconRank, tr("排行", "Ranking"))
			a.navItem(c, pageSettings, iconSettings, tr("设置", "Settings"))
		})
		ui.Spacer(c)
		a.statusFoot(c)
	})
}

func (a *app) navItem(c *ui.Context, id string, icon *ui.SVG, label string) {
	l := lookOf(c.Theme())
	radius := float32(sidebarItemRadius)
	item := ui.RadioBase(c.Key(id), &a.page, id).Height(36).Padding(0, 10).Gap(10).Radius(radius).AlignItems(ui.Center)
	chosen := a.page == id
	switch {
	case chosen:
		// The page chosen is a raised lens of bright glass on the rail.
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
		mark := ui.Icon(c, icon).Size(17, 17)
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

// footPadX is the sidebar's foot's margin within its glass, each side, and
// footInner how wide what it says may be.
const (
	footPadX  = 10
	footInner = sidebarWidth - 2*sidebarPad - 2*footPadX
	// footDot is how far a kernel's name stands from the foot's edge: its
	// dot, and the gap after it.
	footDot = 8 + 6
)

// statusFoot shows a slim status panel at the foot of the sidebar, on the
// same liquid glass as the cards of the pages (card): the kernels connected,
// how this computer sends its traffic to them and the connections open, the
// rate now each way; and today's traffic and the share of it proxied, so
// that they are in sight on every page.
func (a *app) statusFoot(c *ui.Context) {
	l := lookOf(c.Theme())
	d := &a.data
	live := a.col.Live(a.now())
	panel := ui.Column(c).Padding(8, footPadX).Gap(6).Radius(cardRadius).
		Material(liquidGlass{Kind: glassKindSurface, HoverGlow: true})
	glassShadow(panel, l, glassKindSurface).Children(func() {
		connected, open, listed := 0, 0, false
		for _, s := range d.status {
			if !s.Connected {
				continue
			}
			connected++
			// One that counts by outbound has no connections to count.
			if !s.Aggregate {
				open, listed = open+s.Open, true
			}
			// The kernel beside the client's name, or under it, after the
			// dot, where the two take more room than there is; a name longer
			// than the foot is cut.
			kernel := footKernel(s)
			nameW, _ := c.MeasureText(0, ui.Span{Text: s.Name, Size: 12, Weight: 600})
			kernelW, _ := c.MeasureText(0, ui.Span{Text: kernel, Size: 10.5})
			under := kernel != "" && footDot+nameW+6+kernelW > footInner
			ui.Column(c.Key(s.Key)).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					glowDot(c, l.good)
					ui.Text(c, s.Name).FontSize(12).FontWeight(600).SingleLine().Grow(1).Basis(0).MinWidth(0)
					if kernel != "" && !under {
						ui.Text(c, kernel).FontSize(10.5).TextColor(l.mute).NoWrap()
					}
				})
				if under {
					ui.Text(c, kernel).FontSize(10.5).TextColor(l.mute).SingleLine().Margin(0, 0, 0, footDot)
				}
			})
		}
		if connected == 0 {
			ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
				dot(c, l.mute)
				note(c, tr("等待内核运行…", "Waiting for a kernel…"))
			})
			return
		}
		ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
			note(c, proxyModeShort(d.proxy.Mode)).FontSize(10.5).SingleLine().Shrink(1).MinWidth(0)
			if listed {
				ui.Spacer(c)
				num(c, counted(open, "%d 个连接", "%d connection", "%d connections")).FontSize(10.5).TextColor(l.mute)
			}
		})
		down, up := rateNow(live)
		ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
			rate(c, iconDown, formatRate(down), tr("下载速度", "Download speed"))
			ui.Spacer(c)
			rate(c, iconUp, formatRate(up), tr("上传速度", "Upload speed"))
		})

		footRule(c)
		all := d.today.All().Bytes()
		ui.Row(c).Gap(gapItem).AlignItems(ui.Baseline).Label(tr("今天 ", "Today ") + formatBytes(all)).Children(func() {
			ui.Text(c, tr("今天", "Today")).FontSize(11).TextColor(l.mute).NoWrap()
			num(c, formatBytes(all)).FontSize(12).FontWeight(600)
			ui.Spacer(c)
			if all > 0 {
				num(c, tr("代理 ", "Proxy ")+percent(float64(d.today.Proxy.Bytes())/float64(all))).FontSize(10.5).TextColor(l.mute)
			}
		})
	})
}

// footKernel is the kernel beside the name of a source in the sidebar's
// foot, and its version: the client is named, the kernel it runs is not
// otherwise. A source named after its kernel has the version alone.
func footKernel(s collector.Status) string {
	kernel := kernelVersion(s)
	if s.Version != "" {
		if name := strings.TrimSuffix(kernel, " "+s.Version); strings.HasPrefix(strings.ToLower(s.Name), strings.ToLower(name)) {
			return s.Version
		}
	}
	return kernel
}

// footRule is a hairline between the parts of the sidebar's foot.
func footRule(c *ui.Context) {
	ui.Box(c).Height(1).Background(lookOf(c.Theme()).line)
}

// proxyModeShort is how this computer sends its traffic to a proxy, in a
// few words.
func proxyModeShort(m sysproxy.Mode) string {
	switch m {
	case sysproxy.ModeSystemProxy:
		return tr("系统代理", "System proxy")
	case sysproxy.ModePAC:
		return tr("PAC 脚本", "PAC")
	case sysproxy.ModeTUN:
		return tr("虚拟网卡 (TUN)", "TUN")
	case sysproxy.ModeBoth:
		return tr("系统代理 + TUN", "Proxy + TUN")
	}
	return tr("未设系统代理", "No proxy set")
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

// frame is a page: a dedicated top window drag strip clear of caption
// buttons, a page header row aligned 100% left-to-right with the content
// column below it, and a centered body bounded to contentMaxWidth on wide
// and fullscreen displays. Scrollable pages scroll cleanly beneath the
// header with a soft progressive blur.
func (a *app) frame(c *ui.Context, scrolls bool, bar, body func()) {
	a.frameOf(c, scrolls, contentMaxWidth, bar, body)
}

// frameOf is a frame whose header and body are most wide at the most.
func (a *app) frameOf(c *ui.Context, scrolls bool, most float32, bar, body func()) {
	tb := c.TitleBar()
	top := float32(pagePad)
	if tb.Height > 0 {
		top = tb.Height + 4
	}
	under := top + rowHeight + gapRow
	if scrolls {
		ui.Scroll(c.Key(a.page)).Fill().Padding(under, pagePad, pagePad, pagePad).ScrollbarInsets(under, 0, 0).Children(func() {
			ui.Row(c).Justify(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MaxWidth(most).MinWidth(0).Gap(inset).Children(body)
			})
		})
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(top + rowHeight + 10).PassThrough().
			Material(glass.Blur{Radius: 10, Mask: &ui.LinearGradient{
				From: ui.RGB(0, 0, 0), To: ui.Transparent, Angle: 180, Start: 0.4, End: 1,
			}})
	} else {
		ui.Row(c).Fill().Padding(under, pagePad, pagePad, pagePad).Justify(ui.Center).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MaxWidth(most).MinWidth(0).MinHeight(0).Gap(inset).Children(body)
		})
	}
	// The band above the body moves the window, as a title bar does: it takes
	// the press wherever no control of the header row does.
	if tb.Height > 0 {
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(under).DragWindow()
	}
	barWrap := ui.Row(c).Absolute().Top(top).Left(0).Right(0).Padding(0, pagePad).Height(rowHeight).Justify(ui.Center).PassThrough()
	if tb.Height > 0 {
		barWrap.DragWindow()
	}
	barWrap.Children(func() {
		row := ui.Row(c).Grow(1).Basis(0).MaxWidth(most).MinWidth(0).Height(rowHeight).Gap(gapItem).AlignItems(ui.Center).PassThrough()
		if tb.Height > 0 {
			row.DragWindow()
		}
		row.Children(bar)
	})
}

// soloFrame is the window given to one card: no sidebar and no page
// header, the card filling the window under the strip its buttons are in,
// which moves the window.
func (a *app) soloFrame(c *ui.Context, body func()) {
	top := float32(pagePad)
	if tb := c.TitleBar(); tb.Height > 0 {
		top = tb.Height
	}
	ui.Column(c).Fill().Padding(top, pagePad, pagePad, pagePad).MinHeight(0).Gap(inset).Children(body)
	if c.TitleBar().Height > 0 {
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(top).DragWindow()
	}
	c.OnWindowShortcut(0, ui.KeyEscape, func() { a.setSolo(false) })
}

// setSolo gives the live flow's card the whole window, or gives it back to
// its page: the window may be smaller while the card has it, and is let
// down from over the others when it gives it back.
func (a *app) setSolo(on bool) {
	if a.solo == on {
		return
	}
	a.solo = on
	if !on && a.pinned {
		a.setPinned(false)
	}
	if a.soloWindow != nil {
		a.soloWindow(on)
	}
}

// setPinned keeps the window over the others, or lets it down.
func (a *app) setPinned(on bool) {
	a.pinned = on
	if a.pinWindow != nil {
		a.pinWindow(on)
	}
}

func pageTitle(c *ui.Context, title string) ui.Element {
	return ui.Text(c, title).FontSize(22).FontWeight(700).LetterSpacing(-0.4).SingleLine()
}

func (a *app) errorLine(c *ui.Context) {
	if a.data.err != "" {
		ui.Text(c, tr("读取数据时出错：", "Error reading data: ")+a.data.err).FontSize(12).TextColor(c.Theme().Danger).Padding(0, 4)
	}
}

// liveTick is how often the window draws the live rate anew.
const liveTick = time.Second

// unseenEvery is how often the window asks whether any of it shows.
const unseenEvery = 250 * time.Millisecond

// refreshEvery is how often the window reads the store again while it
// shows, at the most: a question that takes long is asked less often, so
// that reading stays a twentieth of the time at most.
const refreshEvery = 3 * time.Second

// refreshDue reports whether the store is to be read again.
func (a *app) refreshDue(now time.Time) bool {
	return now.Sub(a.answered) >= max(refreshEvery, 20*a.cost)
}
