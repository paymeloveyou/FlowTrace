package main

import (
	"image"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// The interface is graphite glass, in three layers:
//
//   - The window is graphite, lit from afar by the colors of traffic, with
//     a fine grain over it, so that it reads as a material rather than as
//     a gradient a computer drew.
//   - Content lies on cards of translucent graphite, a rim of light along
//     their top edge and a soft shadow under them.
//   - What floats is glass: the sidebar, and the controls at the top of a
//     page, which content scrolls under.
//
// Color is for data alone, as light: glacier cyan for what went through a
// proxy, which glows, and brass for what went direct, which does not.
// Lines are thin with a wide faint halo, areas fade to nothing, bars are
// tinted glass rather than paint. Text, controls and what is chosen are
// the ink of the theme at one strength or another.
//
// One scale of space holds everywhere: 8 between the controls of a row, 12
// between rows and between cards, 16 to 20 inside a card. A row of
// controls is 40 high over the window and 32 on a card.
const (
	gapItem      = 8
	gapRow       = 12
	inset        = 12 // between cards, and from the window's edge
	padding      = 16
	rowHeight    = 40
	compact      = 32
	cardRadius   = 20
	sidebarWidth = 208
	edge         = 8 // between the sidebar's pane and the window's edges
	paneRadius   = 22
)

// glow is a light far behind the window's graphite.
type glow struct {
	x, y, radius float32 // the center, in fractions of the window, and how far it reaches in DIPs
	color        ui.Color
}

// look is the colors of the interface in a light or a dark window. The
// pair of data colors was checked for people who see colors differently
// (ΔE 18 in OKLab under protanopia and deuteranopia, 21 for others) and
// against the cards (3:1 or more), in each appearance.
type look struct {
	dark  bool
	base  ui.Color // the graphite, under its glows
	glows []glow
	grain float32 // how strong the grain is

	ink, mute ui.Color // text, and secondary text
	good      ui.Color // a kernel that is connected

	proxy, proxyHi   ui.Color // proxied traffic, and its glow
	direct, directHi ui.Color // direct traffic, and its sheen
	other            ui.Color // what is booked to no one: graphite, as it is no kind of its own
	live, liveUp     ui.Color // the live rate: downloads in ink, uploads quieter

	card, cardEdge, cardHi ui.Color // a card, its rim, and the light along its top
	shadow                 ui.Color

	line   ui.Color // hairlines: a divider, a chart's grid
	faint  ui.Color // a track, an empty cell, a badge
	hover  ui.Color // under the pointer, on a card
	chosen ui.Color // the page chosen in the sidebar
	thumb  ui.Color // tints the glass of a segmented control's choice
	menu   ui.Color // tints the glass of a menu or a tooltip, so that what is on it reads over anything
	tint   float32  // how strongly a bar of data is tinted: glass, not paint
	halo   float32  // how strong a line of light's halo is: on a light card a strong one reads as a shadow

	heat [6]ui.Color // the calendar's steps: no traffic, then less to more
}

var (
	darkLook = look{
		dark: true,
		base: ui.Hex("#0b0d12"),
		glows: []glow{
			{0, 0, 760, ui.RGBA(26, 174, 208, 0.20)},
			{1, 1, 820, ui.RGBA(192, 149, 74, 0.14)},
			{0.95, 0, 560, ui.RGBA(98, 86, 226, 0.16)},
		},
		grain: 0.06,
		ink:   ui.Hex("#e9edf3"), mute: ui.Hex("#8b93a3"), good: ui.Hex("#3ecf8e"),
		proxy: ui.Hex("#1aaed0"), proxyHi: ui.Hex("#7fdcf2"),
		direct: ui.Hex("#c0954a"), directHi: ui.Hex("#e8c27f"),
		other: ui.Hex("#596172"),
		live:  ui.Hex("#e9edf3"), liveUp: ui.Hex("#8b93a3"),
		card: ui.RGBA(20, 24, 32, 0.74), cardEdge: ui.RGBA(255, 255, 255, 0.07), cardHi: ui.RGBA(255, 255, 255, 0.08),
		shadow: ui.RGBA(0, 0, 0, 0.45),
		line:   ui.RGBA(255, 255, 255, 0.06), faint: ui.RGBA(255, 255, 255, 0.06),
		hover: ui.RGBA(255, 255, 255, 0.05), chosen: ui.RGBA(255, 255, 255, 0.09),
		thumb: ui.RGBA(255, 255, 255, 0.16), menu: ui.RGBA(24, 28, 37, 0.82),
		tint: 0.20, halo: 0.14,
		heat: [6]ui.Color{ui.Hex("#161a22"), ui.Hex("#1e2b36"), ui.Hex("#1f4555"), ui.Hex("#1f6a80"), ui.Hex("#1aaed0"), ui.Hex("#8fe3f6")},
	}
	lightLook = look{
		base: ui.Hex("#e9ecf1"),
		glows: []glow{
			{0, 0, 760, ui.RGBA(10, 135, 168, 0.16)},
			{1, 1, 820, ui.RGBA(154, 106, 31, 0.12)},
			{0.95, 0, 560, ui.RGBA(98, 86, 226, 0.10)},
		},
		grain: 0.045,
		ink:   ui.Hex("#141821"), mute: ui.Hex("#5d6575"), good: ui.Hex("#14935d"),
		proxy: ui.Hex("#0a87a8"), proxyHi: ui.Hex("#3cb6d4"),
		direct: ui.Hex("#9a6a1f"), directHi: ui.Hex("#c99a4e"),
		other: ui.Hex("#9aa1ad"),
		live:  ui.Hex("#141821"), liveUp: ui.Hex("#7a8292"),
		card: ui.RGBA(255, 255, 255, 0.80), cardEdge: ui.RGBA(255, 255, 255, 0.95), cardHi: ui.RGBA(255, 255, 255, 0.9),
		shadow: ui.RGBA(30, 40, 60, 0.12),
		line:   ui.RGBA(20, 24, 33, 0.07), faint: ui.RGBA(20, 24, 33, 0.05),
		hover: ui.RGBA(20, 24, 33, 0.04), chosen: ui.RGBA(255, 255, 255, 0.75),
		thumb: ui.RGBA(255, 255, 255, 0.95), menu: ui.RGBA(255, 255, 255, 0.80),
		tint: 0.14, halo: 0.06,
		heat: [6]ui.Color{ui.Hex("#dde1e8"), ui.Hex("#c3dbe3"), ui.Hex("#94c6d6"), ui.Hex("#57a8c2"), ui.Hex("#0a87a8"), ui.Hex("#065a71")},
	}
)

// lookOf is the look of the theme's appearance.
func lookOf(t *ui.Theme) *look {
	if t.Dark {
		return &darkLook
	}
	return &lightLook
}

// kindColor is the color of how traffic left: proxied or not.
func (l *look) kindColor(proxied bool) ui.Color {
	if proxied {
		return l.proxy
	}
	return l.direct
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

// backdrop fills the window with its graphite, the glows and the grain
// over it, and builds the window over that.
func backdrop(c *ui.Context, content func()) {
	l := lookOf(c.Theme())
	ui.Box(c).Fill().Background(l.base).Draw(func(p *ui.Painter, r ui.Rect) {
		for _, g := range l.glows {
			// The zero Point is the middle of the box: a glow in a corner
			// is a hair inside it.
			at := ui.Point{X: max(g.x, 0.0001), Y: max(g.y, 0.0001)}
			p.FillRadialGradient(r, ui.RadialGradient{Center: at, Radius: g.radius, Oklab: true,
				Stops: []ui.GradientStop{{Color: g.color, At: 0}, {Color: g.color.Alpha(0.45), At: 0.45}, {Color: g.color.Alpha(0), At: 1}}}, 0)
		}
		// A pixel of the grain to a pixel of the screen, whatever its scale.
		tile := grainTile()
		size := 192 / p.Scale()
		tint := ui.RGBA(255, 255, 255, l.grain)
		for y := r.Y; y < r.Y+r.H; y += size {
			for x := r.X; x < r.X+r.W; x += size {
				p.ImageRegion(tile, ui.Rect{}, ui.Rect{X: x, Y: y, W: size, H: size}, ui.ImageOptions{Tint: tint})
			}
		}
	}).Children(content)
}

// card is what content lies on: translucent graphite, a rim of light along
// its top and a soft shadow lifting it off the window.
func card(c *ui.Context) ui.Element {
	l := lookOf(c.Theme())
	return ui.Column(c).Padding(padding+2, padding+4).Gap(gapRow).Radius(cardRadius).Background(l.card).
		Border(1, l.cardEdge).InsetShadow(0, 1, 0, 0, l.cardHi).Shadow(0, 12, 32, -8, l.shadow)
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

// figure is a large number and its unit after it, smaller and quieter:
// the number is what is read.
func figure(c *ui.Context, value, unit string, size float32) ui.Element {
	l := lookOf(c.Theme())
	row := ui.Row(c).Gap(size * 0.14).AlignItems(ui.Baseline).Label(value + " " + unit)
	row.Children(func() {
		num(c, value).FontSize(size).FontWeight(650).LetterSpacing(-size * 0.025)
		if unit != "" {
			ui.Text(c, unit).FontSize(max(12, size*0.38)).TextColor(l.mute).NoWrap()
		}
	})
	return row
}

// badge is a short fact in a pill, beside a figure.
func badge(c *ui.Context, s string) ui.Element {
	l := lookOf(c.Theme())
	return ui.Row(c).Height(24).Padding(0, 10).Radius(12).Background(l.faint).AlignItems(ui.Center).Shrink(0).Children(func() {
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

// primaryButton is the one action a card is for, in ink.
func primaryButton(c *ui.Context, label string, h float32) ui.Element {
	l := lookOf(c.Theme())
	b := ui.ButtonBase(c).Height(h).Padding(0, h*0.5).Radius(h / 2).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).Background(l.ink)
	if b.Hovered() {
		b.Background(l.ink.Mix(l.base, 0.12))
	}
	b.Children(func() { ui.Text(c, label).FontSize(13).FontWeight(600).TextColor(l.base).NoWrap() })
	return b
}

// segmented is a choice among a few on a card, h high: a faint track in
// which the choice is a lighter tile. It is how a card shows the same
// traffic in another form.
func segmented(c *ui.Context, key any, selected *int, h float32, names ...string) ui.Element {
	l := lookOf(c.Theme())
	// One width for every segment, the widest label's at its heaviest, so
	// that choosing another moves nothing.
	var w float32
	for _, name := range names {
		tw, _ := c.MeasureText(0, ui.Span{Text: name, Size: 12, Weight: 600})
		w = max(w, tw+20)
	}
	const pad = 2
	seg := ui.SegmentedBase(c.Key(key), selected, len(names))
	seg.Track.Height(h).Padding(pad).Radius(h / 2).Shrink(0).AlignItems(ui.Stretch).Background(l.faint).Children(func() {
		for i, name := range names {
			s := seg.Segment(i).Width(w).Radius((h - 2*pad) / 2).AlignItems(ui.Center).Justify(ui.Center)
			chosen := i == *selected
			if chosen {
				s.Background(l.thumb).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.10))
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
	row := ui.Row(c.Key(key)).Height(h).Padding(0, 4, 0, 12).Gap(gapItem).Radius(h / 2).Shrink(0).AlignItems(ui.Center).
		Material(glass.Glass{}).Role(ui.RoleSearch)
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
	b := ui.ButtonBase(c).Size(h, h).Radius(h / 2).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		Material(glass.Glass{Interactive: true}).Label(label).Tooltip(label)
	b.Children(func() { ui.Icon(c, icon).Size(16, 16) })
	return b
}

// glassButton is a button of glass with a label.
func glassButton(c *ui.Context, label string, icon *ui.SVG, h float32) ui.Element {
	b := ui.ButtonBase(c).Height(h).Padding(0, 16).Gap(6).Radius(h / 2).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		Material(glass.Glass{Interactive: true})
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
// segment, with a little give, as liquid does.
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
	seg := ui.SegmentedBase(c.Key(key), selected, len(names))
	x := seg.Track.Spring("drop", float32(*selected)*w, ui.SpringOptions{Duration: 380 * time.Millisecond, Bounce: 0.18})
	seg.Track.Height(h).Padding(pad).Radius(h / 2).Shrink(0).AlignItems(ui.Stretch).Material(glass.Glass{}).Children(func() {
		ui.Box(c).Absolute().Top(pad).Left(pad+x).Size(w, h-2*pad).Radius((h-2*pad)/2).PassThrough().ZIndex(-1).
			Material(glass.Glass{Tint: l.thumb}).Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.12))
		for i, name := range names {
			s := seg.Segment(i).Width(w).Radius((h - 2*pad) / 2).AlignItems(ui.Center).Justify(ui.Center)
			chosen := i == *selected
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
	sel.Trigger.Height(h).Padding(0, 12, 0, 16).Gap(8).Radius(h / 2).Shrink(0).AlignItems(ui.Center).
		Material(glass.Glass{Interactive: true}).Children(func() {
		ui.Text(c, *value).FontSize(13).SingleLine().Grow(1).Basis(0).MinWidth(0)
		ui.Icon(c, iconChevronDown).Size(14, 14).TextColor(l.mute)
	})
	sel.Popup(func(menu ui.Element) {
		// The items' corners follow the menu's: 16 less the 6 around them.
		menu.Margin(6, 0, 0, 0).Padding(6).Gap(2).Radius(16).MinWidth(148).
			Material(glass.Glass{Tint: l.menu}).Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22))
		for _, name := range options {
			item := sel.Item(name).Height(compact).Padding(0, 10).Gap(8).Radius(10).AlignItems(ui.Center)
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
	return ui.Column(c).Padding(10, 12).Gap(6).Radius(14).PassThrough().
		Material(glass.Glass{Tint: l.menu}).Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.2)).Children(lines)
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
