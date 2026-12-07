package main

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// Liquid glass is what the interface is made of: panes of thick glass that
// show what is behind them, blurred and richer in color, bent at their
// rims as through the edge of a lens, and lit from the upper left. From its
// edge in, a pane is four things: a hairline that keeps its outline; a
// line of light along the top and the left and a fainter one, its
// reflection, along the bottom and the right; a soft trough inside that,
// where the wall of the glass turns; and a pillow of light further in,
// where it is thick. Under the pointer, a glint runs along the rim near it.
//
// There are four of them, by how high a pane floats:
//
//   - a surface, which content lies on: frosted most, bent least;
//   - the sidebar, a pane of its own beside the pages;
//   - a control, which floats over the surfaces: clearest, bent most;
//   - a popover, a menu or a tip: nearly opaque, as it must read over
//     anything.
//
// Small things that there are many of, or that are painted many times a
// second, are not panes of it: they are drawn as glass with gradients (a
// tile, a drop, a well), which read nothing of what is behind them and
// cost what a background costs.

// glassKind is which pane of liquid glass.
type glassKind uint8

const (
	glassKindSurface glassKind = iota
	glassKindSidebar
	glassKindControl
	glassKindPopover
)

var glassKindNames = [...]string{"surface", "sidebar", "control", "popover"}

// liquidSpec is the optics of a kind of glass, in a light or a dark window.
type liquidSpec struct {
	blur       float32 // of what shows through, a standard deviation in DIPs
	bezel      float32 // how wide the rim curves, in DIPs
	refraction float32 // how far the rim bends what shows through, in DIPs
	dispersion float32 // how far apart it bends red and blue, in DIPs
	saturation float32 // of what shows through

	top, bottom ui.Color // the glass's own color, by its alpha, at its top and bottom
	edge        ui.Color // a hairline round the pane, which keeps its outline on a ground as light as it
	counter     ui.Color // the reflection along the bottom and the right, by its alpha
	rim         float32  // the light along the top and the left
	glow        float32  // the light inside the rim, where the glass is thick
	sheen       float32  // the light over the top of the pane, as on a dome

	trough ui.Color // the shade inside the rim, where the wall of the glass turns, by its alpha
	pillow float32  // the soft light further in, where the glass is thickest
	glint  ui.Color // the light the pointer brings to the rim near it, by its alpha

	solid, solidEdge ui.Color // with Reduce Transparency: an opaque surface and its border
}

// The light under the pointer: what of the glint lies on the face of the
// pane rather than on its rim, and how far round the pointer it reaches
// on a large pane, in DIPs.
const (
	glintFace  = 0.025
	glintReach = 110
)

// liquidSpecs are the kinds' optics: light first, then dark. By day the
// glass is clear porcelain, its outline a warm gray; by night smoked
// obsidian, its outline a line of light. The colors part a little at the
// rim, no more than glass does.
var liquidSpecs = [2][4]liquidSpec{
	{
		glassKindSurface: {
			blur: 20, bezel: 14, refraction: 10, dispersion: 0.45, saturation: 1.16,
			top: ui.RGBA(255, 255, 255, 0.74), bottom: ui.RGBA(252, 251, 248, 0.56),
			edge: ui.RGBA(28, 26, 22, 0.095), counter: ui.RGBA(255, 255, 255, 0.62),
			rim: 1.45, glow: 0.30, sheen: 0.07,
			trough: ui.RGBA(60, 56, 48, 0.065), pillow: 0.10, glint: ui.RGBA(255, 255, 255, 0.62),
			solid: ui.Hex("#f8f7f4"), solidEdge: ui.Hex("#c8c4bb"),
		},
		glassKindSidebar: {
			blur: 24, bezel: 18, refraction: 14, dispersion: 0.7, saturation: 1.18,
			top: ui.RGBA(255, 255, 255, 0.70), bottom: ui.RGBA(252, 251, 248, 0.50),
			edge: ui.RGBA(28, 26, 22, 0.10), counter: ui.RGBA(255, 255, 255, 0.66),
			rim: 1.5, glow: 0.34, sheen: 0.08,
			trough: ui.RGBA(60, 56, 48, 0.07), pillow: 0.11, glint: ui.RGBA(255, 255, 255, 0.62),
			solid: ui.Hex("#f6f5f1"), solidEdge: ui.Hex("#c4c0b7"),
		},
		glassKindControl: {
			blur: 12, bezel: 14, refraction: 16, dispersion: 0.9, saturation: 1.22,
			top: ui.RGBA(255, 255, 255, 0.78), bottom: ui.RGBA(250, 249, 246, 0.54),
			edge: ui.RGBA(28, 26, 22, 0.11), counter: ui.RGBA(255, 252, 246, 0.78),
			rim: 1.6, glow: 0.40, sheen: 0.18,
			trough: ui.RGBA(60, 56, 48, 0.06), pillow: 0.12, glint: ui.RGBA(255, 255, 255, 0.70),
			solid: ui.Hex("#ffffff"), solidEdge: ui.Hex("#bdb9b0"),
		},
		glassKindPopover: {
			blur: 16, bezel: 14, refraction: 14, dispersion: 0.6, saturation: 1.16,
			top: ui.RGBA(255, 255, 255, 0.84), bottom: ui.RGBA(252, 251, 248, 0.70),
			edge: ui.RGBA(28, 26, 22, 0.11), counter: ui.RGBA(255, 255, 255, 0.64),
			rim: 1.5, glow: 0.28, sheen: 0.08,
			trough: ui.RGBA(60, 56, 48, 0.06), pillow: 0.10, glint: ui.RGBA(255, 255, 255, 0.60),
			solid: ui.Hex("#ffffff"), solidEdge: ui.Hex("#bfbbb2"),
		},
	},
	{
		glassKindSurface: {
			blur: 20, bezel: 14, refraction: 10, dispersion: 0.45, saturation: 1.22,
			top: ui.RGBA(34, 38, 48, 0.62), bottom: ui.RGBA(20, 23, 30, 0.54),
			edge: ui.RGBA(255, 255, 255, 0.10), counter: ui.RGBA(190, 212, 238, 0.18),
			rim: 0.46, glow: 0.09, sheen: 0.04,
			trough: ui.RGBA(0, 0, 0, 0.24), pillow: 0.035, glint: ui.RGBA(214, 236, 255, 0.42),
			solid: ui.Hex("#181b22"), solidEdge: ui.Hex("#3a3f4b"),
		},
		glassKindSidebar: {
			blur: 24, bezel: 18, refraction: 14, dispersion: 0.7, saturation: 1.26,
			top: ui.RGBA(36, 41, 52, 0.58), bottom: ui.RGBA(18, 21, 28, 0.50),
			edge: ui.RGBA(255, 255, 255, 0.12), counter: ui.RGBA(190, 212, 238, 0.22),
			rim: 0.54, glow: 0.11, sheen: 0.05,
			trough: ui.RGBA(0, 0, 0, 0.26), pillow: 0.04, glint: ui.RGBA(214, 236, 255, 0.42),
			solid: ui.Hex("#191c24"), solidEdge: ui.Hex("#3e4350"),
		},
		glassKindControl: {
			blur: 12, bezel: 14, refraction: 16, dispersion: 0.9, saturation: 1.30,
			top: ui.RGBA(46, 52, 66, 0.56), bottom: ui.RGBA(26, 30, 40, 0.46),
			edge: ui.RGBA(255, 255, 255, 0.15), counter: ui.RGBA(196, 220, 245, 0.30),
			rim: 0.68, glow: 0.14, sheen: 0.09,
			trough: ui.RGBA(0, 0, 0, 0.22), pillow: 0.05, glint: ui.RGBA(214, 236, 255, 0.48),
			solid: ui.Hex("#242934"), solidEdge: ui.Hex("#4a505e"),
		},
		glassKindPopover: {
			blur: 16, bezel: 14, refraction: 14, dispersion: 0.6, saturation: 1.22,
			top: ui.RGBA(34, 39, 50, 0.84), bottom: ui.RGBA(20, 24, 32, 0.78),
			edge: ui.RGBA(255, 255, 255, 0.14), counter: ui.RGBA(190, 212, 238, 0.22),
			rim: 0.54, glow: 0.09, sheen: 0.045,
			trough: ui.RGBA(0, 0, 0, 0.22), pillow: 0.035, glint: ui.RGBA(214, 236, 255, 0.42),
			solid: ui.Hex("#1c2029"), solidEdge: ui.Hex("#464c5a"),
		},
	},
}

// specOf is the optics of a kind in a dark window or a light one.
func specOf(kind glassKind, dark bool) *liquidSpec {
	i := 0
	if dark {
		i = 1
	}
	return &liquidSpecs[i][min(int(kind), len(liquidSpecs[i])-1)]
}

// liquidGlass is a pane of liquid glass, a ui.Material: Element.Material
// fills an element with it in place of a background, shaped by its Radius.
type liquidGlass struct {
	Kind glassKind
	// Tint colors the glass, by its alpha: what is chosen, or stands out.
	Tint ui.Color
	// Interactive lights the pane's rim while the pointer is over its
	// element, and swells the pane a little while it is pressed, as a drop
	// gives.
	Interactive bool
	// HoverGlow runs a glint along the rim near the pointer while it is
	// over the element, which fades in and out. The element follows the
	// pointer only while it is over it, or the glint fades: never give it
	// to an element that moves the window (DragWindow) or whose rows take
	// clicks, as a table.
	HoverGlow bool

	hover, press float32 // how far the pointer is over it, and presses it, from 0 to 1
	glint        float32 // how bright the glint under the pointer is, from 0 to 1
	px, py       float32 // where the pointer is, from the element's top left
}

type (
	liquidHoverKey struct{}
	liquidPressKey struct{}
	liquidGlintKey struct{}
)

// glintFade is how long the glint takes to come and to go.
const glintFade = 150 * time.Millisecond

// BuildMaterial follows the pointer over an interactive pane's element,
// and over one with a glint.
func (g liquidGlass) BuildMaterial(e ui.Element) ui.Material {
	if !g.Interactive && !g.HoverGlow {
		return g
	}
	over := e.Hovered()
	if g.Interactive {
		hover, press := float32(0), float32(0)
		if over {
			hover = 1
		}
		if e.Pressed() {
			press = 1
		}
		g.hover = e.Animate(liquidHoverKey{}, hover, 120*time.Millisecond)
		g.press = e.Animate(liquidPressKey{}, press, 140*time.Millisecond)
	}
	if g.HoverGlow {
		target := float32(0)
		if over {
			target = 1
		}
		g.glint = e.Animate(liquidGlintKey{}, target, glintFade)
		// The pointer is followed only while there is a glint to move:
		// following it has every move over the element build the window.
		if over || g.glint > 0 {
			g.px, g.py, _ = e.PointerPosition()
		}
	}
	return g
}

// liquidMode is how a pane is painted.
type liquidMode uint8

const (
	liquidShader liquidMode = iota // by the shader, on a GPU
	liquidVector                   // with gradients, where the shader would run on the CPU
	liquidOpaque                   // as an opaque surface, as Reduce Transparency asks for
)

// liquidPainted is told of every pane painted, in tests; liquidForceShader
// has the shader paint where there is no GPU, for a test to see what it
// draws.
var (
	liquidPainted     func(g liquidGlass, mode liquidMode, box ui.Rect)
	liquidForceShader bool
)

// mode is how the pane is painted by p: opaque where the desktop asks for
// no transparency, by the shader on a GPU, and with gradients elsewhere,
// as the shader runs pixel by pixel there, seconds for a window.
func (g liquidGlass) mode(p *ui.Painter) liquidMode {
	switch {
	case p.Preferences().ReduceTransparency:
		return liquidOpaque
	case p.Accelerated() || liquidForceShader:
		return liquidShader
	}
	return liquidVector
}

// PaintMaterial paints the pane over box, rounded by radii.
func (g liquidGlass) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	// Pressed, it swells, more to its sides than up and down.
	if g.press > 0 {
		dx, dy := 1.0*g.press, 0.4*g.press
		box = ui.Rect{X: box.X - dx, Y: box.Y - dy, W: box.W + 2*dx, H: box.H + 2*dy}
		for i := range radii {
			if radii[i] > 0 {
				radii[i] += dy
			}
		}
	}
	s := specOf(g.Kind, p.Theme().Dark)
	mode := g.mode(p)
	if liquidPainted != nil {
		liquidPainted(g, mode, box)
	}
	switch mode {
	case liquidOpaque:
		g.paintOpaque(p, s, box, radii)
	case liquidVector:
		g.paintVector(p, s, box, radii)
	default:
		g.paintShader(p, s, box, radii)
	}
}

// String describes the pane, as the inspector shows it.
func (g liquidGlass) String() string {
	s := "liquid glass " + glassKindNames[min(int(g.Kind), len(glassKindNames)-1)]
	if g.Tint.A > 0 {
		s += fmt.Sprintf(" tint(#%02x%02x%02x%02x)", g.Tint.R, g.Tint.G, g.Tint.B, g.Tint.A)
	}
	if g.Interactive {
		s += " interactive"
	}
	if g.HoverGlow {
		s += " glint"
	}
	return s
}

// paintOpaque paints the pane as Reduce Transparency asks for: a surface
// nothing shows through, and a border that tells it from the window.
func (g liquidGlass) paintOpaque(p *ui.Painter, s *liquidSpec, box ui.Rect, radii [4]float32) {
	fill := s.solid
	if g.Tint.A > 0 {
		fill = fill.Mix(g.Tint, float32(g.Tint.A)/255)
		fill.A = 255
	}
	p.FillRadii(box, radii, fill)
	width := float32(1)
	if p.Preferences().HighContrast {
		width = 1.5
	}
	p.Stroke(box, s.solidEdge, max(radii[0], radii[1], radii[2], radii[3]), width)
}

// paintVector paints the pane with gradients: its color, denser than the
// shader's as nothing behind it is blurred, the hairline round it, and
// inside that the light, bright at the upper left and fainter at the lower
// right.
func (g liquidGlass) paintVector(p *ui.Painter, s *liquidSpec, box ui.Rect, radii [4]float32) {
	radius := max(radii[0], radii[1], radii[2], radii[3])
	radius = min(radius, box.W/2, box.H/2)
	dense := func(c ui.Color) ui.Color {
		return opacity(c, 1-(1-float32(c.A)/255)*0.42)
	}
	p.FillGradient(box, ui.LinearGradient{Angle: 180, From: dense(s.top), To: dense(s.bottom)}, radius)
	if g.Tint.A > 0 {
		p.Fill(box, g.Tint, radius)
	}
	lit := min(s.rim*0.6+0.2*g.hover, 1)
	p.Stroke(box, s.edge, radius, 1)
	in := ui.Rect{X: box.X + 1, Y: box.Y + 1, W: box.W - 2, H: box.H - 2}
	if in.W <= 2 || in.H <= 2 {
		return
	}
	white := ui.RGB(255, 255, 255)
	p.StrokePathGradient(roundedPath(in, max(radius-1, 0)), 1, ui.LinearGradient{Angle: 135, Stops: []ui.GradientStop{
		{Color: white.Alpha(lit), At: 0},
		{Color: white.Alpha(lit * 0.5), At: 0.3},
		{Color: s.counter.Alpha(0.12), At: 0.55},
		{Color: s.counter.Alpha(0.7), At: 1},
	}})
	// The trough inside the rim, where the wall of the glass turns.
	trough := ui.Rect{X: box.X + 3.5, Y: box.Y + 3.5, W: box.W - 7, H: box.H - 7}
	if s.trough.A > 0 && trough.W > 8 && trough.H > 8 {
		p.Stroke(trough, opacity(s.trough, float32(s.trough.A)/255*0.6), max(radius-3.5, 0), 1.5)
	}
}

// opacity is c with an alpha of a, from 0 to 1.
func opacity(c ui.Color, a float32) ui.Color {
	c.A = uint8(min(max(a, 0), 1)*255 + 0.5)
	return c
}

// roundedPath is the outline of r rounded by radius.
func roundedPath(r ui.Rect, radius float32) *ui.Path {
	radius = min(radius, r.W/2, r.H/2)
	// How far a cubic's handles reach to draw a quarter of a circle.
	const kappa = 0.5522847
	k := radius * (1 - kappa)
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	var path ui.Path
	path.MoveTo(x0+radius, y0)
	path.LineTo(x1-radius, y0)
	path.CubeTo(x1-k, y0, x1, y0+k, x1, y0+radius)
	path.LineTo(x1, y1-radius)
	path.CubeTo(x1, y1-k, x1-k, y1, x1-radius, y1)
	path.LineTo(x0+radius, y1)
	path.CubeTo(x0+k, y1, x0, y1-k, x0, y1-radius)
	path.LineTo(x0, y0+radius)
	path.CubeTo(x0, y0+k, x0+k, y0, x0+radius, y0)
	path.Close()
	return &path
}

// The shader's variables, looked up once, and their values, which every
// pane sets before it draws: drawing copies them, and panes are painted
// one after the other on the main thread.
var (
	liquidValues = liquidGlassShader.NewValues()

	liquidRadii      = liquidGlassShader.Uniform("Radii")
	liquidLens       = liquidGlassShader.Uniform("Lens")
	liquidTop        = liquidGlassShader.Uniform("TopTint")
	liquidBottom     = liquidGlassShader.Uniform("BottomTint")
	liquidTint       = liquidGlassShader.Uniform("Tint")
	liquidEdge       = liquidGlassShader.Uniform("Edge")
	liquidCounter    = liquidGlassShader.Uniform("Counter")
	liquidLight      = liquidGlassShader.Uniform("Light")
	liquidShape      = liquidGlassShader.Uniform("Shape")
	liquidSaturation = liquidGlassShader.Uniform("Saturation")
	liquidBevel      = liquidGlassShader.Uniform("Bevel")
	liquidTrough     = liquidGlassShader.Uniform("Trough")
	liquidPointer    = liquidGlassShader.Uniform("Pointer")
	liquidGlint      = liquidGlassShader.Uniform("Glint")
)

// bevelOf is where, t DIPs in from the edge of a pane whose shorter side
// is half m, its trough lies and how wide it is, and where its pillow of
// light lies and how wide that is: in a small control, closer in.
func bevelOf(m float32) (troughAt, troughWide, pillowAt, pillowWide float32) {
	k := min(max(m/20, 0.55), 1)
	return 4.3 * k, 1.25 * k, 12 * k, 5.5 * k
}

// glintReachOf is how far round the pointer its glint reaches on a pane w
// by h: on a small control no further than its size.
func glintReachOf(w, h float32) float32 {
	return min(glintReach, max(40, max(w, h)*0.45))
}

// paintShader paints the pane by the shader, over what was painted
// behind it.
func (g liquidGlass) paintShader(p *ui.Painter, s *liquidSpec, box ui.Rect, radii [4]float32) {
	half := min(box.W, box.H) / 2
	edge, rim, glow := s.edge, s.rim, s.glow
	if p.Preferences().HighContrast {
		edge = opacity(edge, float32(edge.A)/255+0.3)
		rim *= 1.25
	}
	// Under the pointer the rim lights and the pane lifts a little.
	rim += 0.22 * g.hover * max(s.rim, 0.6)
	glow += 0.10 * g.hover
	lift := 0.05 * g.hover
	if p.Theme().Dark {
		lift = 0.035 * g.hover
	}
	// The light over the top reaches a little more than a quarter down a
	// control, and no further down a large pane than down a tall control.
	sheenHeight := min(box.H*0.28, 30)
	if box.H <= 64 {
		sheenHeight = box.H * 0.46
	}
	troughAt, troughWide, pillowAt, pillowWide := bevelOf(half)
	glint := s.glint
	if g.glint <= 0 {
		glint.A = 0
	}
	v := liquidValues
	v.Vec4(liquidRadii, radii[0], radii[1], radii[2], radii[3]).
		Vec4(liquidLens, min(s.bezel, half), s.refraction, s.dispersion, 0).
		Float(liquidSaturation, s.saturation).
		Color(liquidTop, s.top).Color(liquidBottom, s.bottom).Color(liquidTint, g.Tint).
		Color(liquidEdge, edge).Color(liquidCounter, s.counter).
		Vec4(liquidLight, rim, glow, s.sheen*(1+0.5*g.hover), lift).
		Vec4(liquidShape, sheenHeight, max(s.bezel*0.5, 5), s.pillow, glintFace).
		Vec4(liquidBevel, troughAt, troughWide, pillowAt, pillowWide).
		Color(liquidTrough, s.trough).
		Vec4(liquidPointer, g.px, g.py, g.glint, glintReachOf(box.W, box.H)).
		Color(liquidGlint, glint)
	liquidGlassShader.Draw(p, box, shader.Options{Values: v, BackdropBlur: s.blur})
}

// liquidGlassShader draws a pane of liquid glass over its box, which the
// pane's corners are cut from: every pixel is what is behind it, read
// through the pane, then the pane's own color and the light on it.
var liquidGlassShader = shader.MustCompile(`package main

// The corners' radii, clockwise from the top left, in DIPs.
var Radii vec4
// The rim: how wide it curves, how far it bends what shows through, and
// how far apart it bends red and blue, in DIPs.
var Lens vec4
var Saturation float
// The glass's own color at its top and at its bottom, and a tint over
// them, each by its alpha.
var TopTint vec4
var BottomTint vec4
var Tint vec4
// The hairline round the pane, and the reflection along its bottom and
// right, each by its alpha.
var Edge vec4
var Counter vec4
// The light: along the top and left of the rim, inside the rim, over the
// top of the pane, and all over it.
var Light vec4
// How far down the light over the top reaches, and how deep the light
// inside the rim, in DIPs; how bright the pillow of light further in is,
// and how much of the glint lies on the face of the pane.
var Shape vec4
// Where the trough inside the rim lies and how wide it is, then where the
// pillow of light lies and how wide that is, in DIPs from the edge.
var Bevel vec4
// The trough's shade, by its alpha.
var Trough vec4
// Where the pointer is, how bright its glint is, from 0 to 1, and how far
// round it the glint reaches, in DIPs.
var Pointer vec4
// The glint's color, and how bright it is on the rim, by its alpha.
var Glint vec4

// radiusAt is the radius of the corner of the quarter p is in, p from the
// pane's middle.
func radiusAt(p vec2) float {
	if p.x < 0.0 {
		if p.y < 0.0 {
			return Radii.x
		}
		return Radii.w
	}
	if p.y < 0.0 {
		return Radii.y
	}
	return Radii.z
}

// sdBox is how far p is outside a box of half the size h rounded by r.
func sdBox(p vec2, h vec2, r float) float {
	q := abs(p) - h + vec2(r, r)
	return min(max(q.x, q.y), 0.0) + length(max(q, vec2(0, 0))) - r
}

// normalAt is which way is out of that box at p.
func normalAt(p vec2, h vec2, r float) vec2 {
	q := abs(p) - h + vec2(r, r)
	n := vec2(0, 1)
	if q.x > 0.0 && q.y > 0.0 {
		n = normalize(q)
	} else if q.x > q.y {
		n = vec2(1, 0)
	}
	sx := 1.0
	if p.x < 0.0 {
		sx = -1.0
	}
	sy := 1.0
	if p.y < 0.0 {
		sy = -1.0
	}
	return vec2(n.x*sx, n.y*sy)
}

// lens is how far light is bent t DIPs inside a rim bezel wide, from 1 at
// the edge to 0 where the pane is flat: the rim is a quarter of a
// squircle, and the glass bends light as glass does (Snell's law, 1.5).
func lens(t float, bezel float) float {
	if bezel <= 0.0 || t >= bezel {
		return 0.0
	}
	u := 1.0 - max(t, 0.0)/bezel
	v := 1.0 - u*u*u*u
	a := sqrt(v * sqrt(v))
	b := u * u * u
	n := sqrt(a*a + b*b)
	s := b / n
	c := a / n
	st := s / 1.5
	ct := sqrt(1.0 - st*st)
	return (s*ct - c*st) / (c*ct + s*st) / 1.118034
}

func Fragment(dst vec4, pos vec2) vec4 {
	size := rectSize()
	h := size / 2
	p := pos - h
	m := min(h.x, h.y)
	r := min(radiusAt(p), m)
	d := sdBox(p, h, r)
	a := clamp(0.5-d*pixelScale(), 0.0, 1.0)
	if a <= 0.0 {
		return vec4(0, 0, 0, 0)
	}
	t := max(-d, 0.0)
	bezel := min(Lens.x, m)
	// The rim turns the corner as smoothly as it is wide.
	n := normalAt(p, h, min(max(r, bezel), m))
	k := lens(t, bezel)

	// What is behind, through the rim: red and blue a little apart.
	q := pos - n*(Lens.y*k)
	c := backdropSample(q).rgb
	spread := bezel * 0.65
	if Lens.z > 0.0 && t < spread {
		off := n * (Lens.z * k * (1.0 - t/spread))
		c = vec3(backdropSample(q+off).r, c.g, backdropSample(q-off).b)
	}
	l := dot(c, vec3(0.2126, 0.7152, 0.0722))
	c = clamp(vec3(l, l, l)+(c-vec3(l, l, l))*Saturation, vec3(0, 0, 0), vec3(1, 1, 1))

	// The glass's own color, clearer towards its bottom.
	body := mix(TopTint, BottomTint, clamp(pos.y/size.y, 0.0, 1.0))
	c = mix(c, body.rgb, body.a)
	c = mix(c, Tint.rgb, Tint.a)
	white := vec3(1, 1, 1)
	c = c + (white-c)*Light.w

	// The light over the top, as on a dome.
	if Light.z > 0.0 && pos.y < Shape.x {
		u := 1.0 - pos.y/Shape.x
		x := p.x / h.x
		c = c + (white-c)*(Light.z*u*u*(1.0-0.4*x*x))
	}

	// The light comes from the upper left: it lights the rim there, its
	// reflection the rim across from it, and neither the two corners
	// between them.
	nl := dot(n, vec2(-0.7071068, -0.7071068))
	lit := pow(max(nl, 0.0), 1.6)
	back := pow(max(-nl, 0.0), 2.2)
	// Inside the rim, where the glass is thick.
	inner := exp(-t / Shape.y)
	c = c + (white-c)*clamp(Light.y*inner*lit, 0.0, 1.0)
	c = c + (Counter.rgb-c)*clamp(0.5*Light.y*inner*back*Counter.a, 0.0, 1.0)
	// Along the rim, a line just inside the hairline.
	w := (t - 1.5) / 0.8
	line := exp(-w * w)
	c = c + (white-c)*clamp(line*Light.x*lit, 0.0, 1.0)
	c = c + (Counter.rgb-c)*clamp(line*Counter.a*back*1.6, 0.0, 1.0)
	// Inside the line, a soft trough where the wall of the glass turns,
	// deepest under the light and across from it; then, further in, a
	// pillow of light where the glass is thickest.
	tw := (t - Bevel.x) / max(Bevel.y, 0.5)
	trough := exp(-tw * tw)
	c = mix(c, Trough.rgb, clamp(trough*Trough.a*(0.55+0.45*abs(nl)), 0.0, 1.0))
	pw := (t - Bevel.z) / max(Bevel.w, 0.5)
	pillow := exp(-pw * pw)
	c = c + (white-c)*clamp(Shape.z*pillow*(0.7+0.3*max(nl, 0.0)), 0.0, 1.0)
	// The glint under the pointer: along the rim near it, and a breath of
	// it on the face of the pane.
	if Pointer.z > 0.001 && Glint.a > 0.0 {
		dv := pos - Pointer.xy
		reach := max(Pointer.w, 1.0)
		near := exp(-dot(dv, dv) / (2.0 * reach * reach))
		rimMask := exp(-t / 2.2)
		c = c + (Glint.rgb-c)*clamp(Pointer.z*near*(rimMask*Glint.a+Shape.w), 0.0, 1.0)
	}
	// The hairline round the pane, strongest where no light falls.
	hair := 1.0 - smoothstep(0.55, 1.25, t)
	c = mix(c, Edge.rgb, hair*Edge.a*(0.62+0.38*(1.0-abs(nl))))

	return vec4(c.x*a, c.y*a, c.z*a, a)
}
`)

// ---- A pane on an element ----

// glassShadow lifts a pane off what it floats over: a wide soft shadow
// under it, and a close one where it would touch.
func glassShadow(e ui.Element, l *look, kind glassKind) ui.Element {
	far, near := l.shadow, l.shadowNear
	switch kind {
	case glassKindSidebar:
		return e.Shadow(0, 16, 36, -10, far).Shadow(0, 2, 8, -2, near)
	case glassKindControl:
		return e.Shadow(0, 8, 20, -6, far).Shadow(0, 1.5, 4, 0, near)
	case glassKindPopover:
		return e.Shadow(0, 14, 34, -6, far.Alpha(1.5)).Shadow(0, 3, 8, -2, near)
	}
	return e.Shadow(0, 12, 28, -8, far).Shadow(0, 2, 6, -1, near)
}

// applyGlass makes e a pane of a kind of liquid glass, with its shadows.
func applyGlass(e ui.Element, l *look, kind glassKind) ui.Element {
	return glassShadow(e.Material(liquidGlass{Kind: kind}), l, kind)
}

// applyGlassControl makes e a control of liquid glass that follows the
// pointer: its rim lights, a glint runs along it, and pressed it swells.
func applyGlassControl(e ui.Element, l *look) ui.Element {
	return glassShadow(e.Material(liquidGlass{Kind: glassKindControl, Interactive: true, HoverGlow: true}), l, glassKindControl)
}

// applyGlassCard makes e a surface of liquid glass, rounded by radius,
// with no glint: for a table, whose rows take clicks, and what is not a
// card of its own.
func applyGlassCard(e ui.Element, l *look, radius float32) ui.Element {
	return applyGlass(e.Radius(radius), l, glassKindSurface)
}

// ---- Glass drawn with gradients ----

// rimGradient is the light along a rim, from the upper left to the lower
// right: bright, then nearly nothing, then its reflection.
func rimGradient(lit, between, back ui.Color) ui.LinearGradient {
	return ui.LinearGradient{Angle: 135, Stops: []ui.GradientStop{
		{Color: lit, At: 0}, {Color: lit.Alpha(0.7), At: 0.28},
		{Color: between, At: 0.56}, {Color: back, At: 1},
	}}
}

// applyLiquidDrop makes e a raised lens of bright glass rounded by radius:
// what is chosen, in a track of glass or among the pages. By day it is
// porcelain white, by night a clear crystal of smoke.
func applyLiquidDrop(e ui.Element, l *look, radius float32) ui.Element {
	white := ui.RGB(255, 255, 255)
	e.Radius(radius).Border(1, white)
	if l.dark {
		return e.LinearGradient(ui.LinearGradient{Angle: 170, From: ui.RGBA(255, 255, 255, 0.20), To: ui.RGBA(200, 220, 245, 0.09)}).
			BorderLinearGradient(rimGradient(white.Alpha(0.50), white.Alpha(0.08), ui.RGBA(200, 225, 255, 0.22))).
			InsetShadow(0, 1, 1, 0, white.Alpha(0.18)).InsetShadow(0, -1, 2, 0, ui.RGBA(0, 0, 0, 0.18)).
			Shadow(0, 4, 12, -2, ui.RGBA(0, 0, 0, 0.42)).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.30))
	}
	return e.LinearGradient(ui.LinearGradient{Angle: 170, From: ui.RGB(255, 255, 255), To: ui.Hex("#f8f7f4")}).
		BorderLinearGradient(rimGradient(white, ui.RGBA(28, 26, 22, 0.07), ui.RGBA(28, 26, 22, 0.11))).
		InsetShadow(0, 1.5, 2, 0, white).InsetShadow(0, -1, 2, 0, ui.RGBA(60, 56, 48, 0.05)).
		Shadow(0, 4, 12, -3, ui.RGBA(28, 25, 20, 0.14)).Shadow(0, 1, 2, 0, ui.RGBA(28, 25, 20, 0.08))
}

// applyRecessedWell makes e a trough sunk into the glass it is on, rounded
// by radius: shaded under its upper edge, lit along its lower one, as a
// groove cut into porcelain or smoked glass.
func applyRecessedWell(e ui.Element, l *look, radius float32) ui.Element {
	e.Radius(radius)
	if l.dark {
		return e.Background(ui.RGBA(0, 0, 0, 0.24)).Border(1, ui.RGBA(255, 255, 255, 0.06)).
			InsetShadow(0, 1.5, 4, 0, ui.RGBA(0, 0, 0, 0.42)).InsetShadow(0, -1, 0, 0, ui.RGBA(255, 255, 255, 0.08))
	}
	return e.Background(ui.RGBA(28, 26, 22, 0.042)).Border(1, ui.RGBA(28, 26, 22, 0.05)).
		InsetShadow(0, 1.5, 3, 0, ui.RGBA(28, 25, 20, 0.10)).InsetShadow(0, -1, 0, 0, ui.RGBA(255, 255, 255, 0.85))
}

// applyGlassPill makes e a small pill of glass rounded by radius, standing
// a hair off what it is on: a badge.
func applyGlassPill(e ui.Element, l *look, radius float32) ui.Element {
	white := ui.RGB(255, 255, 255)
	e.Radius(radius).Border(1, white)
	if l.dark {
		return e.LinearGradient(ui.LinearGradient{Angle: 170, From: ui.RGBA(255, 255, 255, 0.11), To: ui.RGBA(255, 255, 255, 0.05)}).
			BorderLinearGradient(rimGradient(white.Alpha(0.34), white.Alpha(0.06), ui.RGBA(200, 225, 255, 0.16))).
			Shadow(0, 2, 6, -1, ui.RGBA(0, 0, 0, 0.36))
	}
	return e.LinearGradient(ui.LinearGradient{Angle: 170, From: ui.RGBA(255, 255, 255, 0.96), To: ui.RGBA(250, 249, 246, 0.82)}).
		BorderLinearGradient(rimGradient(white, ui.RGBA(28, 26, 22, 0.06), ui.RGBA(28, 26, 22, 0.10))).
		InsetShadow(0, 1, 1, 0, white).
		Shadow(0, 2, 6, -1, ui.RGBA(28, 25, 20, 0.12)).Shadow(0, 0.5, 1, 0, ui.RGBA(28, 25, 20, 0.06))
}

// applyGlassTile makes e a tile of glass rounded by radius, drawn with
// gradients alone: one of many, or one painted many times a second, which
// a pane reading what is behind it would cost too much for. A tint colors
// it, and one that is active glows in its tint.
func applyGlassTile(e ui.Element, l *look, radius float32, tint ui.Color, active bool) ui.Element {
	white := ui.RGB(255, 255, 255)
	e.Radius(radius).Border(1, white)
	tinted := tint.A > 0
	if l.dark {
		from, to := ui.RGBA(255, 255, 255, 0.085), ui.RGBA(255, 255, 255, 0.03)
		lit, between, back := white.Alpha(0.24), white.Alpha(0.06), ui.RGBA(200, 222, 248, 0.13)
		if tinted {
			k := float32(0.5)
			if active {
				k = 1
			}
			from, to = tint.Mix(white, 0.25).Alpha(0.10+0.14*k), tint.Alpha(0.04+0.08*k)
			lit, between, back = tint.Mix(white, 0.55).Alpha(0.30+0.30*k), tint.Alpha(0.12+0.14*k), tint.Mix(white, 0.2).Alpha(0.20+0.22*k)
		}
		e.LinearGradient(ui.LinearGradient{Angle: 155, From: from, To: to}).
			BorderLinearGradient(rimGradient(lit, between, back)).
			InsetShadow(0, 1, 0, 0, white.Alpha(0.09)).InsetShadow(0, -1, 2, 0, ui.RGBA(0, 0, 0, 0.16))
		if tinted && active {
			return e.Shadow(0, 4, 14, -4, tint.Alpha(0.30))
		}
		return e.Shadow(0, 4, 12, -4, ui.RGBA(0, 0, 0, 0.34))
	}
	from, to := ui.RGBA(255, 255, 255, 0.76), ui.RGBA(252, 251, 248, 0.46)
	lit, between, back := white.Alpha(0.96), ui.RGBA(28, 26, 22, 0.07), ui.RGBA(28, 26, 22, 0.10)
	if tinted {
		k := float32(0.45)
		if active {
			k = 1
		}
		from, to = white.Mix(tint, 0.06+0.08*k).Alpha(0.80), white.Mix(tint, 0.14+0.14*k).Alpha(0.52+0.12*k)
		between, back = tint.Alpha(0.20+0.22*k), tint.Mix(white, 0.3).Alpha(0.36+0.28*k)
	}
	e.LinearGradient(ui.LinearGradient{Angle: 155, From: from, To: to}).
		BorderLinearGradient(rimGradient(lit, between, back)).
		InsetShadow(0, 1, 0, 0, white.Alpha(0.9)).InsetShadow(0, -1, 2, 0, ui.RGBA(60, 56, 48, 0.035))
	if tinted && active {
		return e.Shadow(0, 4, 14, -4, tint.Alpha(0.26))
	}
	return e.Shadow(0, 4, 12, -4, ui.RGBA(28, 25, 20, 0.10))
}
