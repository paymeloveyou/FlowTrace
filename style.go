package main

import (
	"image"
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// The interface is liquid glass over light, in four layers (liquid.go
// draws the glass):
//
//   - The window is a canvas of quiet light: warm porcelain by day,
//     architectural obsidian by night, lit softly from its corners as a
//     room is by daylight, with a faint band of light across it and a fine
//     grain over it, so that the glass over it has something to show
//     through and to bend, and nothing that competes with the data.
//   - Content lies on surfaces of thick glass: the canvas shows through
//     them, blurred, light runs along their rims, and inside the rims the
//     glass's thickness shows as a soft trough and a pillow of light.
//   - What floats is clearer glass, which bends more: the sidebar, and the
//     controls at the top of a page, which content scrolls under.
//   - Menus and tips are glass nearly opaque, as they read over anything.
//
// Color is for data alone, as light, and it says one thing: the node
// traffic left by. What went through a proxy is of the cool half of the
// spectrum, a color for each of the nodes that carry most (nodes.go), from
// indigo through glacier teal and pine to lavender and steel, and what went
// direct is warm sand, alone on its side: cool against warm tells proxied
// from direct at a glance, and the cool colors tell the nodes apart on a
// closer look. Clear and soft as daylight on stone, never murky or neon.
// Lines are thin with a wide faint halo, areas fade to nothing, bars are
// tinted glass rather than paint. Text, controls and what is chosen are
// the ink of the theme at one strength or another.
//
// One scale of space holds everywhere: 8 between the controls of a row, 12
// between rows and between cards, 16 from the page's outer edges and inside
// a card on every side. The sidebar docks flush against the window's left,
// top and bottom edges so its silhouette never fights Windows 11's 8px
// window corners or 0px maximized corners, while a dedicated title strip
// above the page header keeps header controls aligned with the cards below
// and clear of window caption buttons. On wide and fullscreen displays the
// page header and body share a centered contentMaxWidth column.
//
// Corners stay restrained and concentric with the 8px Windows 11 window
// frame: cards, tables and menus are 10 round (items inside a menu 4 in at
// 6), nav items and the slim sidebar status strip are 8 round, tiles inside
// a card are 6 round at most, tooltips are 8 round, and pills are round at
// half their height.
const (
	gapItem           = 8
	gapRow            = 12
	inset             = 12   // between cards, and vertical gaps
	pagePad           = 16   // left, right, and bottom breathing room around page content
	contentMaxWidth   = 1160 // centered readable measure in wide and fullscreen windows
	padding           = 16
	cardPad           = 16 // inside a card, on every side
	rowHeight         = 36
	compact           = 32
	sidebarWidth      = 200
	sidebarPad        = 10 // inside the docked sidebar
	sidebarItemRadius = 8  // nav items and compact status strip inside the sidebar

	cardRadius  = 10 // a card, a table, a menu
	innerRadius = 6  // what is set inside a card, at the most
	tipRadius   = 8  // a tip or a hint over the page
	menuPad     = 4  // round the items of a menu
)

// concentric is the radius of what lies pad inside a thing rounded by
// outer: its corners run alongside the outer ones. Never less than 4, so
// that it still reads as rounded.
func concentric(outer, pad float32) float32 {
	return max(outer-pad, 4)
}

// glow is a light far behind the window's glass.
type glow struct {
	x, y, radius float32 // the center, in fractions of the window, and how far it reaches in DIPs
	color        ui.Color
}

// look is the colors of the interface in a light or a dark window. The
// colors of data were checked for people who see colors differently and
// against the cards (palette_test.go): proxied and direct are far apart for
// every eye, and stand off the cards 3:1 or more, but for the sand by day,
// a light, at 2.4:1. The nodes' colors are closer to one another, some of
// them much closer for eyes that confuse red and green: every mark in one
// of them has the node's name beside it, or in its tooltip.
type look struct {
	dark bool
	// The window: base is its color, the middle of canvas, which runs from
	// its upper left corner to its lower right; glows are the lights behind
	// it, one in each corner, and ribbon the colors of a band of light
	// across it, which the glass over it has something to bend.
	base   ui.Color
	canvas [3]ui.Color
	glows  []glow
	ribbon [3]ui.Color
	grain  float32 // how strong the grain is

	ink, mute ui.Color // text, and secondary text
	good      ui.Color // a kernel that is connected

	// proxy is proxied traffic as a whole, where no node is told apart:
	// the color of the first of the nodes; proxyHi is its glow.
	proxy, proxyHi   ui.Color
	direct, directHi ui.Color // direct traffic, and its sheen
	// proxyNodes are the colors of the proxy nodes that carry most, by the
	// places the nodes keep (nodes.go), and proxyNodesHi their glows;
	// proxyOther is every other proxy node, as one: a cool gray.
	proxyNodes, proxyNodesHi [proxySlots]ui.Color
	proxyOther               ui.Color
	other                    ui.Color // what is booked to no one, or was dropped: graphite, as it is no kind of its own
	live, liveUp             ui.Color // the live rate: downloads in ink, uploads quieter

	// What a pane of glass casts: a wide shadow far under it, and a close
	// one where it would touch.
	shadow, shadowNear ui.Color

	line  ui.Color // hairlines: a divider, a chart's grid
	faint ui.Color // a track, an empty cell, a badge
	hover ui.Color // under the pointer, on a card
	press ui.Color // what is chosen without the focus, on a card
	tint  float32  // how strongly a bar of data is tinted: glass, not paint
	halo  float32  // how strong a line of light's halo is: on a light card a strong one reads as a shadow

	heat [6]ui.Color // the calendar's steps: no traffic, then less to more

	// hues tell names apart where several are drawn in one chart, when
	// they are not nodes, which have colors of their own: four of the
	// cool proxy hues plus muted rose (keeping warm sand exclusively for
	// DIRECT), ordered so that neighbors are further apart. Not any two of
	// them are told apart by every eye: the chart names them beside their
	// colors, and lets one stand out. They say which name there, never
	// which node.
	hues [trendHues]ui.Color
	// surface is a card as a color with nothing behind it: what parts the
	// fills of a chart.
	surface ui.Color
}

var (
	// By night, architectural obsidian: deep slate lit faintly from its
	// corners, cool steel at the top and warm graphite under, never neon.
	darkLook = look{
		dark:   true,
		base:   ui.Hex("#0e1015"),
		canvas: [3]ui.Color{ui.Hex("#14171e"), ui.Hex("#0e1015"), ui.Hex("#090b0f")},
		glows: []glow{
			{0.08, 0.06, 580, ui.RGBA(76, 98, 128, 0.22)},
			{0.92, 0.08, 520, ui.RGBA(62, 82, 112, 0.18)},
			{0.88, 0.94, 560, ui.RGBA(104, 86, 62, 0.14)},
			{0.16, 0.90, 460, ui.RGBA(38, 108, 134, 0.14)},
		},
		ribbon: [3]ui.Color{ui.RGBA(120, 150, 190, 0.07), ui.RGBA(90, 120, 160, 0.06), ui.RGBA(150, 128, 96, 0.06)},
		grain:  0.036,
		ink:    ui.Hex("#f0f2f6"), mute: ui.Hex("#8f96a3"), good: ui.Hex("#4cc894"),
		proxy: ui.Hex("#7a92ff"), proxyHi: ui.Hex("#b0bfff"),
		direct: ui.Hex("#dfb97e"), directHi: ui.Hex("#f2d7a8"),
		proxyNodes:   [proxySlots]ui.Color{ui.Hex("#7a92ff"), ui.Hex("#4dc4d8"), ui.Hex("#52c49a"), ui.Hex("#ae94f4"), ui.Hex("#7faad0")},
		proxyNodesHi: [proxySlots]ui.Color{ui.Hex("#b0bfff"), ui.Hex("#8adceb"), ui.Hex("#8fe0c1"), ui.Hex("#d0c0fa"), ui.Hex("#aecde8")},
		proxyOther:   ui.Hex("#6d7686"),
		other:        ui.Hex("#6e7584"),
		live:         ui.Hex("#f0f2f6"), liveUp: ui.Hex("#8f96a3"),
		shadow: ui.RGBA(0, 0, 0, 0.50), shadowNear: ui.RGBA(0, 0, 0, 0.28),
		line: ui.RGBA(255, 255, 255, 0.075), faint: ui.RGBA(255, 255, 255, 0.065),
		hover: ui.RGBA(255, 255, 255, 0.055), press: ui.RGBA(255, 255, 255, 0.10),
		tint: 0.20, halo: 0.14,
		heat:    [6]ui.Color{ui.RGBA(255, 255, 255, 0.06), ui.Hex("#1a2036"), ui.Hex("#263256"), ui.Hex("#37497d"), ui.Hex("#536bb4"), ui.Hex("#7a92ff")},
		hues:    [trendHues]ui.Color{ui.Hex("#7a92ff"), ui.Hex("#4dc4d8"), ui.Hex("#e57690"), ui.Hex("#ae94f4"), ui.Hex("#52c49a")},
		surface: ui.Hex("#171a21"),
	}
	// By day, warm porcelain in daylight: a stone white, the sun soft in
	// its upper left, a breath of cool air at its upper right and of warm
	// stone at its lower right; shadows of a neutral warm gray.
	lightLook = look{
		base:   ui.Hex("#eceae4"),
		canvas: [3]ui.Color{ui.Hex("#f4f2ed"), ui.Hex("#eeece6"), ui.Hex("#e7e5df")},
		glows: []glow{
			{0.08, 0.06, 620, ui.RGBA(255, 253, 248, 0.85)},
			{0.92, 0.08, 540, ui.RGBA(204, 218, 234, 0.36)},
			{0.88, 0.94, 580, ui.RGBA(232, 220, 200, 0.38)},
			{0.14, 0.90, 480, ui.RGBA(206, 226, 236, 0.24)},
		},
		ribbon: [3]ui.Color{ui.RGBA(255, 255, 255, 0.22), ui.RGBA(210, 224, 238, 0.12), ui.RGBA(236, 224, 204, 0.14)},
		grain:  0.024,
		ink:    ui.Hex("#17191d"), mute: ui.Hex("#61656e"), good: ui.Hex("#2e9e6e"),
		proxy: ui.Hex("#4b64cf"), proxyHi: ui.Hex("#8397e8"),
		direct: ui.Hex("#c29b62"), directHi: ui.Hex("#dfc191"),
		proxyNodes:   [proxySlots]ui.Color{ui.Hex("#4b64cf"), ui.Hex("#2494a6"), ui.Hex("#2d8f6b"), ui.Hex("#8468cc"), ui.Hex("#5482a8")},
		proxyNodesHi: [proxySlots]ui.Color{ui.Hex("#8397e8"), ui.Hex("#66bccb"), ui.Hex("#69ba9b"), ui.Hex("#b29ce4"), ui.Hex("#89afcb")},
		proxyOther:   ui.Hex("#8a93a2"),
		other:        ui.Hex("#9499a3"),
		live:         ui.Hex("#17191d"), liveUp: ui.Hex("#72767e"),
		shadow: ui.RGBA(28, 25, 20, 0.10), shadowNear: ui.RGBA(28, 25, 20, 0.055),
		line: ui.RGBA(24, 22, 18, 0.075), faint: ui.RGBA(24, 22, 18, 0.045),
		hover: ui.RGBA(24, 22, 18, 0.038), press: ui.RGBA(24, 22, 18, 0.07),
		tint: 0.14, halo: 0.06,
		heat:    [6]ui.Color{ui.RGBA(28, 26, 22, 0.06), ui.Hex("#bcc9f3"), ui.Hex("#92a4e7"), ui.Hex("#697eda"), ui.Hex("#485ac0"), ui.Hex("#2f3b97")},
		hues:    [trendHues]ui.Color{ui.Hex("#4b64cf"), ui.Hex("#2494a6"), ui.Hex("#c4566c"), ui.Hex("#8468cc"), ui.Hex("#2d8f6b")},
		surface: ui.Hex("#f6f5f1"),
	}
)

// lookOf is the look of the theme's appearance.
func lookOf(t *ui.Theme) *look {
	if t.Dark {
		return &darkLook
	}
	return &lightLook
}

// ---- The window ----

// grainTile is the grain: noise of white and black specks, a tile of it
// repeated over the window, drawn once.
var grainTile = sync.OnceValue(func() *ui.Bitmap {
	const size = 192
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	r := rand.New(rand.NewPCG(7, 11))
	for i := 0; i < len(img.Pix); i += 4 {
		v := r.Float64()
		c := uint8(0)
		if v > 0.5 {
			c = 255
		}
		a := v - 0.5
		if a < 0 {
			a = -a
		}
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c, c, c, uint8(510*a)
	}
	return ui.NewBitmap(img)
})

// canvasLight is a light of the window's canvas in a window w by h: a
// glow, round, or a part of the band of light, a round light stretched
// along the band and turned to it.
type canvasLight struct {
	x, y, radius float32 // its center and how far it reaches, in DIPs
	long, flat   float32 // how it is stretched along the band and across it: 1 and 1 for a glow
	turn         float32 // how the band is turned, in degrees clockwise
	color        ui.Color
	mid          float32 // how much of its color is left halfway out
}

// canvasLights are the lights of the canvas of a window w by h: the glows
// in its corners, which reach as far in a larger window as in the one they
// were set for, then the band of light from its lower left to its upper
// right, its color turning along it.
func (l *look) canvasLights(w, h float32) []canvasLight {
	reach := max(w/1060, h/740, 1)
	out := make([]canvasLight, 0, len(l.glows)+len(l.ribbon))
	for _, g := range l.glows {
		out = append(out, canvasLight{x: g.x * w, y: g.y * h, radius: g.radius * reach, long: 1, flat: 1, color: g.color, mid: 0.45})
	}
	dx, dy := 0.86*w, -0.58*h
	turn := float32(math.Atan2(float64(dy), float64(dx)) * 180 / math.Pi)
	size := float32(math.Hypot(float64(w), float64(h))) * 0.2
	for i, color := range l.ribbon {
		t := 0.16 + 0.34*float32(i)
		out = append(out, canvasLight{x: 0.07*w + dx*t, y: 0.80*h + dy*t, radius: size, long: 2.3, flat: 0.42, turn: turn, color: color, mid: 0.5})
	}
	return out
}

// canvasAngle is the way the canvas's colors run: from the window's upper
// left corner to its lower right.
const canvasAngle = 135

// backdrop fills the window with its canvas, the lights behind it and the
// grain over it, and builds the window over that. All of it is gradients
// the GPU draws: nothing of it is computed for a frame.
func backdrop(c *ui.Context, content func()) {
	l := lookOf(c.Theme())
	ui.Box(c).Fill().Background(l.base).Draw(func(p *ui.Painter, r ui.Rect) {
		if !p.Accelerated() {
			// Without a GPU every gradient is computed pixel by pixel, for
			// every frame: the canvas is drawn once, small, and shown
			// enlarged, which soft light loses nothing by.
			p.ImageRegion(canvasBitmap(l, r.W, r.H), ui.Rect{}, r, ui.ImageOptions{})
			return
		}
		p.FillGradient(r, ui.LinearGradient{Angle: canvasAngle, Oklab: true, Stops: []ui.GradientStop{
			{Color: l.canvas[0], At: 0}, {Color: l.canvas[1], At: 0.5}, {Color: l.canvas[2], At: 1},
		}}, 0)
		for _, g := range l.canvasLights(r.W, r.H) {
			stops := []ui.GradientStop{{Color: g.color, At: 0}, {Color: g.color.Alpha(g.mid), At: 0.5}, {Color: g.color.Alpha(0), At: 1}}
			if g.long == 1 && g.flat == 1 {
				// No further than it reaches: the window's corner of it.
				x0, y0 := max(r.X+g.x-g.radius, r.X), max(r.Y+g.y-g.radius, r.Y)
				x1, y1 := min(r.X+g.x+g.radius, r.X+r.W), min(r.Y+g.y+g.radius, r.Y+r.H)
				if x1 <= x0 || y1 <= y0 {
					continue
				}
				// The zero Point is the middle of the box: a glow in a
				// corner is a hair inside it.
				at := ui.Point{X: max((r.X+g.x-x0)/(x1-x0), 0.0001), Y: max((r.Y+g.y-y0)/(y1-y0), 0.0001)}
				p.FillRadialGradient(ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, ui.RadialGradient{Center: at, Radius: g.radius, Oklab: true, Stops: stops}, 0)
				continue
			}
			cx, cy := r.X+g.x, r.Y+g.y
			p.Transform(ui.Scaling(g.long, g.flat).Then(ui.Rotation(g.turn)), cx, cy, func() {
				p.FillRadialGradient(ui.Rect{X: cx - g.radius, Y: cy - g.radius, W: 2 * g.radius, H: 2 * g.radius},
					ui.RadialGradient{Radius: g.radius, Oklab: true, Stops: stops}, 0)
			})
		}
		// A pixel of the grain to a pixel of the screen, whatever its scale.
		tile := grainTile()
		grain := 192 / p.Scale()
		tint := ui.RGBA(255, 255, 255, l.grain)
		for y := r.Y; y < r.Y+r.H; y += grain {
			for x := r.X; x < r.X+r.W; x += grain {
				p.ImageRegion(tile, ui.Rect{}, ui.Rect{X: x, Y: y, W: grain, H: grain}, ui.ImageOptions{Tint: tint})
			}
		}
	}).Children(content)
}

// canvasDown is how many times smaller than the window the canvas is
// drawn where there is no GPU.
const canvasDown = 8

// canvasKept is the canvas drawn last without a GPU, and what it is of.
var canvasKept struct {
	dark   bool
	w, h   int
	bitmap *ui.Bitmap
}

// canvasBitmap is the canvas of a window w by h, a pixel of it for
// canvasDown DIPs each way, without its grain: as the GPU draws it, but
// for the colors' mixing, which is sRGB's here.
func canvasBitmap(l *look, w, h float32) *ui.Bitmap {
	iw, ih := max(int(w/canvasDown+0.5), 2), max(int(h/canvasDown+0.5), 2)
	if k := &canvasKept; k.bitmap != nil && k.dark == l.dark && k.w == iw && k.h == ih {
		return k.bitmap
	}
	img := image.NewNRGBA(image.Rect(0, 0, iw, ih))
	lights := l.canvasLights(w, h)
	rgb := func(c ui.Color) [3]float32 { return [3]float32{float32(c.R), float32(c.G), float32(c.B)} }
	stops := [3][3]float32{rgb(l.canvas[0]), rgb(l.canvas[1]), rgb(l.canvas[2])}
	sin, cos := math.Sincos(canvasAngle * math.Pi / 180)
	length := math.Abs(float64(w)*sin) + math.Abs(float64(h)*cos)
	for py := range ih {
		for px := range iw {
			x, y := (float32(px)+0.5)*w/float32(iw), (float32(py)+0.5)*h/float32(ih)
			// Along the canvas's colors.
			t := clamp01(float32((float64(x-w/2)*sin-float64(y-h/2)*cos)/length+0.5)) * 2
			from, to := stops[0], stops[1]
			if t > 1 {
				from, to, t = stops[1], stops[2], t-1
			}
			var c [3]float32
			for i := range c {
				c[i] = from[i] + (to[i]-from[i])*t
			}
			for _, g := range lights {
				dx, dy := x-g.x, y-g.y
				if g.turn != 0 {
					s, k := math.Sincos(float64(g.turn) * math.Pi / 180)
					dx, dy = dx*float32(k)+dy*float32(s), -dx*float32(s)+dy*float32(k)
				}
				d := float32(math.Hypot(float64(dx/g.long), float64(dy/g.flat))) / g.radius
				if d >= 1 {
					continue
				}
				// Its color at its middle, mid of it halfway out, none at
				// its edge.
				a := 1 + (g.mid-1)*d*2
				if d > 0.5 {
					a = g.mid * (1 - d) * 2
				}
				a *= float32(g.color.A) / 255
				for i, v := range rgb(g.color) {
					c[i] += (v - c[i]) * a
				}
			}
			at := img.PixOffset(px, py)
			img.Pix[at], img.Pix[at+1], img.Pix[at+2], img.Pix[at+3] = uint8(c[0]+0.5), uint8(c[1]+0.5), uint8(c[2]+0.5), 255
		}
	}
	canvasKept.dark, canvasKept.w, canvasKept.h, canvasKept.bitmap = l.dark, iw, ih, ui.NewBitmap(img)
	return canvasKept.bitmap
}

// card is what content lies on: a surface of liquid glass, which the
// window's lights show through, blurred, cardPad in on every side. Under
// the pointer a light runs along its rim near it.
func card(c *ui.Context) ui.Element {
	l := lookOf(c.Theme())
	return glassShadow(ui.Column(c).Padding(cardPad).Gap(gapRow).Radius(cardRadius).
		Material(liquidGlass{Kind: glassKindSurface, HoverGlow: true}), l, glassKindSurface)
}

// ---- Text ----

// kicker names a card, above what it says.
func kicker(c *ui.Context, s string) ui.Element {
	return ui.Text(c, s).FontSize(13).FontWeight(600).TextColor(lookOf(c.Theme()).mute).NoWrap()
}

// headline is what a card says, in a sentence: its conclusion.
func headline(c *ui.Context, s string) ui.Element {
	return ui.Text(c, s).FontSize(15).FontWeight(600).SingleLine()
}

// heading names a group of settings.
func heading(c *ui.Context, s string) ui.Element {
	return ui.Text(c, s).FontSize(13).FontWeight(600).NoWrap()
}

// note is secondary text.
func note(c *ui.Context, s string) ui.Element {
	return ui.Text(c, s).FontSize(12).TextColor(lookOf(c.Theme()).mute)
}

// num is a number: its digits are of one width, so that numbers in a
// column line up and one that changes does not shift what follows it.
func num(c *ui.Context, s string) ui.Element {
	return ui.Text(c, s).FontFeatures("tnum").NoWrap()
}

// figureWeight is how heavy a large figure is: light enough to breathe,
// heavy enough to stay crisp on a screen of ordinary density.
const figureWeight = 520

// figure is a large number and its unit after it, smaller and quieter:
// the number is what is read.
func figure(c *ui.Context, value, unit string, size float32) ui.Element {
	l := lookOf(c.Theme())
	row := ui.Row(c).Gap(size * 0.14).AlignItems(ui.Baseline).Label(value + " " + unit)
	row.Children(func() {
		num(c, value).FontSize(size).FontWeight(figureWeight).LetterSpacing(-size * 0.02)
		if unit != "" {
			ui.Text(c, unit).FontSize(max(12, size*0.38)).TextColor(l.mute).NoWrap()
		}
	})
	return row
}

// badge is a short fact in a pill, beside a figure: a small pill of glass
// with a glint along its rim, standing a hair off the card.
func badge(c *ui.Context, s string) ui.Element {
	const h = 24
	return applyGlassPill(ui.Row(c).Height(h).Padding(0, 10), lookOf(c.Theme()), h/2).AlignItems(ui.Center).Shrink(0).Children(func() {
		num(c, s).FontSize(12).FontWeight(600)
	})
}

// dot marks a kind of traffic, or a state, by its color.
func dot(c *ui.Context, color ui.Color) {
	ui.Box(c).Size(8, 8).Radius(4).Shrink(0).Background(color)
}

// ---- Controls on a card: plain, as glass never lies on a card ----

// button is a quiet button on a card, h high, its icon after its label.
func button(c *ui.Context, label string, icon *ui.SVG, h float32) ui.Element {
	l := lookOf(c.Theme())
	b := ui.ButtonBase(c).Height(h).Padding(0, h*0.4).Gap(4).Radius(h / 2).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center)
	switch {
	case b.Pressed():
		b.Background(l.faint).Opacity(0.7)
	case b.Hovered():
		b.Background(l.faint)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(l.mute).NoWrap()
		if icon != nil {
			ui.Icon(c, icon).Size(12, 12).TextColor(l.mute)
		}
	})
	return b
}

// iconButton is a round button on a card showing an icon alone, named by
// its label.
func iconButton(c *ui.Context, icon *ui.SVG, label string, h float32) ui.Element {
	l := lookOf(c.Theme())
	b := ui.ButtonBase(c).Size(h, h).Radius(h / 2).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		Label(label).Tooltip(label)
	if b.Hovered() {
		b.Background(l.faint)
	}
	b.Children(func() { ui.Icon(c, icon).Size(15, 15).TextColor(l.mute) })
	return b
}

// primaryButton is the one action a card is for, in ink, with a little of
// the light the glass around it has: along its top, and a shadow under it.
func primaryButton(c *ui.Context, label string, h float32) ui.Element {
	l := lookOf(c.Theme())
	b := ui.ButtonBase(c).Height(h).Padding(0, h*0.5).Radius(h/2).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).Background(l.ink).
		InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.22)).Shadow(0, 3, 8, -2, l.shadow.Alpha(1.4))
	if b.Hovered() {
		b.Background(l.ink.Mix(l.base, 0.12))
	}
	b.Children(func() { ui.Text(c, label).FontSize(13).FontWeight(600).TextColor(l.base).NoWrap() })
	return b
}

// segmented is a choice among a few on a card, h high: a well sunk into
// the card, in which the choice is a drop of bright glass. It is how a
// card shows the same traffic in another form.
func segmented(c *ui.Context, key any, selected *int, h float32, names ...string) ui.Element {
	l := lookOf(c.Theme())
	// One width for every segment, the widest label's at its heaviest, so
	// that choosing another moves nothing.
	var w float32
	for _, name := range names {
		tw, _ := c.MeasureText(0, ui.Span{Text: name, Size: 12, Weight: 600})
		w = max(w, tw+20)
	}
	// Around the segments: the well's border, and a pixel inside it.
	const pad = 2
	seg := ui.SegmentedBase(c.Key(key), selected, len(names))
	applyRecessedWell(seg.Track.Height(h).Padding(pad-1).Shrink(0).AlignItems(ui.Stretch), l, h/2).Children(func() {
		for i, name := range names {
			s := seg.Segment(i).Width(w).Radius(concentric(h/2, pad)).AlignItems(ui.Center).Justify(ui.Center)
			chosen := i == *selected
			if chosen {
				applyLiquidDrop(s, l, concentric(h/2, pad))
			}
			s.Children(func() {
				text := ui.Text(c, name).FontSize(12).NoWrap()
				if chosen {
					text.FontWeight(600)
				} else {
					text.TextColor(l.mute)
				}
			})
		}
	})
	return seg.Track
}

// ---- Glass: what floats over the window ----

// searchField is a field of glass to type a search in, h high: a
// magnifier, the text, and a button that clears it while it holds any, as
// Escape does. ref is the field's handle, for a shortcut to focus it.
func searchField(c *ui.Context, key any, query *string, ref *ui.Handle, placeholder string, h float32) ui.Element {
	l := lookOf(c.Theme())
	row := applyGlass(ui.Row(c.Key(key)).Height(h).Padding(0, 4, 0, 12).Gap(gapItem).Radius(h/2).Shrink(0).AlignItems(ui.Center),
		l, glassKindControl).Role(ui.RoleSearch)
	row.Children(func() {
		ui.Icon(c, iconSearch).Size(14, 14).TextColor(l.mute)
		in := ui.TextInputBase(c.Key("text"), query).Placeholder(placeholder).Label(placeholder).FontSize(13).
			Grow(1).Basis(0).MinWidth(0).Search().Bind(ref)
		clear := in.Shortcut(0, ui.KeyEscape) && *query != ""
		if *query != "" {
			b := ui.ButtonBase(c.Key("clear")).Size(h-8, h-8).Radius((h - 8) / 2).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
				Label("清除搜索").Tooltip("清除搜索")
			if b.Hovered() {
				b.Background(l.hover)
			}
			b.Children(func() { ui.Icon(c, iconClose).Size(12, 12).TextColor(l.mute) })
			clear = clear || b.Clicked()
		}
		if clear {
			*query = ""
			ref.Focus()
			c.Invalidate()
		}
	})
	return row
}

// glassIconButton is a round button of glass showing an icon alone.
func glassIconButton(c *ui.Context, icon *ui.SVG, label string, h float32) ui.Element {
	b := applyGlassControl(ui.ButtonBase(c).Size(h, h).Radius(h/2).Shrink(0).AlignItems(ui.Center).Justify(ui.Center), lookOf(c.Theme())).
		Label(label).Tooltip(label)
	b.Children(func() { ui.Icon(c, icon).Size(16, 16) })
	return b
}

// glassButton is a button of glass with a label.
func glassButton(c *ui.Context, label string, icon *ui.SVG, h float32) ui.Element {
	b := applyGlassControl(ui.ButtonBase(c).Height(h).Padding(0, 16).Gap(6).Radius(h/2).Shrink(0).AlignItems(ui.Center).Justify(ui.Center),
		lookOf(c.Theme()))
	b.Children(func() {
		ui.Text(c, label).FontSize(13).NoWrap()
		if icon != nil {
			ui.Icon(c, icon).Size(14, 14)
		}
	})
	return b
}

// glassSegmented is a choice among a few, h high: a track of glass in which
// the choice is a drop of brighter glass that slides from segment to
// segment, with a little give, as liquid does. While *selected is -1 none
// is chosen and no drop shows, until a click chooses one.
func glassSegmented(c *ui.Context, key any, selected *int, h float32, names ...string) ui.Element {
	l := lookOf(c.Theme())
	// The segments are of one width, the widest label's, so that the drop
	// slides by steps of it.
	// A lower one, under a page's top row, is closer set.
	around := float32(28)
	if h < rowHeight {
		around = 22
	}
	var w float32
	for _, name := range names {
		tw, _ := c.MeasureText(0, ui.Span{Text: name, Size: 13, Weight: 600})
		w = max(w, tw+around)
	}
	const pad = 3
	// With none chosen, the segments are bound to a choice of their own,
	// thrown away: a click on one, seen as it is built, is what chooses.
	none, bound := *selected < 0, selected
	if none {
		bound = new(int)
	}
	seg := ui.SegmentedBase(c.Key(key), bound, len(names))
	pick := *bound
	applyGlass(seg.Track.Height(h).Padding(pad).Radius(h/2).Shrink(0).AlignItems(ui.Stretch), l, glassKindControl).Children(func() {
		if !none {
			x := seg.Track.Spring("drop", float32(pick)*w, ui.SpringOptions{Duration: 380 * time.Millisecond, Bounce: 0.18})
			applyLiquidDrop(ui.Box(c).Absolute().Top(pad).Left(pad+x).Size(w, h-2*pad).PassThrough().ZIndex(-1), l, concentric(h/2, pad))
		}
		for i, name := range names {
			s := seg.Segment(i).Width(w).Radius(concentric(h/2, pad)).AlignItems(ui.Center).Justify(ui.Center)
			if none && s.Clicked() {
				*selected = i
			}
			chosen := !none && i == pick
			s.Children(func() {
				text := ui.Text(c, name).FontSize(13).NoWrap()
				if chosen {
					text.FontWeight(600)
				} else {
					text.TextColor(l.mute)
				}
			})
		}
	})
	return seg.Track
}

// glassSelect is one value among several: a button of glass that opens a
// menu of glass under it.
func glassSelect(c *ui.Context, key any, value *string, options []string, h float32) ui.Element {
	l := lookOf(c.Theme())
	sel := ui.SelectBase(c.Key(key), value)
	applyGlassControl(sel.Trigger.Height(h).Padding(0, 12, 0, 16).Gap(8).Radius(h/2).Shrink(0).AlignItems(ui.Center), l).Children(func() {
		ui.Text(c, *value).FontSize(13).SingleLine().Grow(1).Basis(0).MinWidth(0)
		ui.Icon(c, iconChevronDown).Size(14, 14).TextColor(l.mute)
	})
	sel.Popup(func(menu ui.Element) {
		// The items' corners follow the menu's, menuPad in.
		applyGlass(menu.Margin(6, 0, 0, 0).Padding(menuPad).Gap(2).Radius(cardRadius).MinWidth(148), l, glassKindPopover)
		for _, name := range options {
			item := sel.Item(name).Height(compact).Padding(0, 10).Gap(8).Radius(concentric(cardRadius, menuPad)).AlignItems(ui.Center)
			if item.Highlighted() {
				item.Background(l.hover)
			}
			item.Children(func() {
				ui.Text(c, name).FontSize(13).SingleLine().Grow(1).Basis(0).MinWidth(0)
				if name == *value {
					ui.Icon(c, iconCheck).Size(14, 14)
				}
			})
		}
	})
	return sel.Trigger
}

// tip is a few lines on a drop of glass, floating over a chart.
func tip(c *ui.Context, lines func()) ui.Element {
	l := lookOf(c.Theme())
	return applyGlass(ui.Column(c).Padding(10, 12).Gap(6).Radius(tipRadius).PassThrough(), l, glassKindPopover).Children(lines)
}

// tipLine is a line of a tip: a mark of color, a name, and its value.
func tipLine(c *ui.Context, color ui.Color, name, value string) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		if color.A > 0 {
			dot(c, color)
		}
		ui.Text(c, name).FontSize(12).NoWrap()
		ui.Spacer(c).MinWidth(gapRow)
		num(c, value).FontSize(12).FontWeight(600)
	})
}

// ---- What a word means ----

// helpMark marks a word that says what it means once the pointer rests on
// it: an explanation that need not stand on the page all the time.
func helpMark(c *ui.Context) {
	l := lookOf(c.Theme())
	ui.Box(c).Size(13, 13).Radius(6.5).Shrink(0).Center().Border(1, l.mute.Alpha(0.55)).Children(func() {
		ui.Text(c, "?").FontSize(9).FontWeight(600).TextColor(l.mute).NoWrap()
	})
}

// hint says more about anchor in a tip by it, a paragraph for each of
// lines: what a word on it means. The tip is of the glass of menus, its
// text the ink's.
func hint(c *ui.Context, anchor ui.Element, lines ...string) {
	l := lookOf(c.Theme())
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		applyGlass(tip.Width(296).Padding(10, 12).Gap(6).Radius(tipRadius), l, glassKindPopover)
		tip.Children(func() {
			for i, s := range lines {
				ui.Text(c.Key(i), s).FontSize(12).LineHeight(1.5).TextColor(l.ink)
			}
		})
	})
}
