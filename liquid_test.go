package main

import (
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// paintedPane is a pane of liquid glass as it was painted.
type paintedPane struct {
	glass liquidGlass
	mode  liquidMode
	box   ui.Rect
}

// watchPanes collects the panes painted until the test ends.
func watchPanes(t *testing.T) *[]paintedPane {
	t.Helper()
	var panes []paintedPane
	liquidPainted = func(g liquidGlass, mode liquidMode, box ui.Rect) {
		panes = append(panes, paintedPane{g, mode, box})
	}
	t.Cleanup(func() { liquidPainted = nil })
	return &panes
}

// last is the pane of a kind painted last.
func lastPane(panes []paintedPane, kind glassKind) (paintedPane, bool) {
	for i := len(panes) - 1; i >= 0; i-- {
		if panes[i].glass.Kind == kind {
			return panes[i], true
		}
	}
	return paintedPane{}, false
}

// luma is how light a pixel is, from 0 to 255.
func luma(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	return (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 257
}

// paneView is a window of one flat color with a pane of each kind of
// glass on it, 160 by 80, side by side from (20, 20), 20 apart.
func paneView(ground ui.Color) func(c *ui.Context) {
	return func(c *ui.Context) {
		l := lookOf(c.Theme())
		ui.Box(c).Fill().Background(ground).Children(func() {
			for kind := glassKindSurface; kind <= glassKindPopover; kind++ {
				applyGlass(ui.Box(c.Key(int(kind))).Absolute().Left(20+180*float32(kind)).Top(20).Size(160, 80).Radius(20), l, kind)
			}
		})
	}
}

// TestLiquidGlassWithoutGPU is the glass where the shader would run on the
// CPU, as in a test: every kind is drawn with gradients, translucent, lit
// along its upper left; and where the desktop asks for no transparency, as
// a surface nothing shows through, with a border.
func TestLiquidGlassWithoutGPU(t *testing.T) {
	panes := watchPanes(t)
	ground := ui.Hex("#3a7bd5")
	tt := ui.NewTester(paneView(ground), 760, 120)
	tt.Frame()
	img := tt.Image()
	for kind := glassKindSurface; kind <= glassKindPopover; kind++ {
		p, ok := lastPane(*panes, kind)
		if !ok {
			t.Fatalf("kind %d was not painted", kind)
		}
		if p.mode != liquidVector {
			t.Errorf("kind %d painted in mode %d without a GPU, want with gradients", kind, p.mode)
		}
		// Its middle is lighter than the ground, which shows through it.
		x := 20 + 180*int(kind)
		mid := img.At(x+80, 60)
		solid := specOf(kind, false).solid
		if luma(mid) <= luma(color.RGBA{ground.R, ground.G, ground.B, 255})+20 {
			t.Errorf("kind %d: its middle %v is no lighter than the ground", kind, mid)
		}
		if r, g, b, _ := mid.RGBA(); uint8(r>>8) == solid.R && uint8(g>>8) == solid.G && uint8(b>>8) == solid.B {
			t.Errorf("kind %d: its middle %v is the opaque surface's", kind, mid)
		}
		// The light along its top is brighter than its reflection along
		// its bottom.
		if top, bottom := luma(img.At(x+80, 21)), luma(img.At(x+80, 98)); top <= bottom {
			t.Errorf("kind %d: its top edge (%.0f) is no brighter than its bottom edge (%.0f)", kind, top, bottom)
		}
		// Outside its rounded corner the ground is as it was.
		if c := img.At(x+1, 21); luma(c) > luma(color.RGBA{ground.R, ground.G, ground.B, 255})+12 {
			t.Errorf("kind %d: painted outside its corner: %v", kind, c)
		}
	}

	// With Reduce Transparency: opaque, the same over any ground.
	*panes = (*panes)[:0]
	tt.SetPreferences(ui.Preferences{ReduceTransparency: true})
	tt.Frame()
	img = tt.Image()
	for kind := glassKindSurface; kind <= glassKindPopover; kind++ {
		p, _ := lastPane(*panes, kind)
		if p.mode != liquidOpaque {
			t.Errorf("kind %d painted in mode %d with Reduce Transparency, want opaque", kind, p.mode)
		}
		x := 20 + 180*int(kind)
		solid := specOf(kind, false).solid
		r, g, b, a := img.At(x+80, 60).RGBA()
		if got := (color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}); got != (color.RGBA{solid.R, solid.G, solid.B, 255}) {
			t.Errorf("kind %d with Reduce Transparency: its middle is %v, want %v", kind, got, solid)
		}
		// Its border tells it from what is around it.
		edge := specOf(kind, false).solidEdge
		r, g, b, _ = img.At(x+80, 20).RGBA()
		if d := gap(int(r>>8)-int(edge.R)) + gap(int(g>>8)-int(edge.G)) + gap(int(b>>8)-int(edge.B)); d > 24 {
			t.Errorf("kind %d with Reduce Transparency: its edge is %v, want its border %v", kind, img.At(x+80, 20), edge)
		}
	}

	// In a dark window the glass is dark.
	tt.SetPreferences(ui.Preferences{})
	tt.SetDark(true)
	tt.Frame()
	img = tt.Image()
	if mid := img.At(100, 60); luma(mid) >= luma(color.RGBA{ground.R, ground.G, ground.B, 255}) {
		t.Errorf("a dark surface %v is no darker than the ground", mid)
	}
}

func gap(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// TestLiquidGlassShader runs the shader itself, pixel by pixel as it runs
// without a GPU, on a small pane over a ground of two colors: the pane is
// cut to its corners, shows the ground lighter, and is lit from its upper
// left.
func TestLiquidGlassShader(t *testing.T) {
	panes := watchPanes(t)
	liquidForceShader = true
	t.Cleanup(func() { liquidForceShader = false })
	left, right := ui.Hex("#1f5fbf"), ui.Hex("#bf3f1f")
	view := func(c *ui.Context) {
		ui.Box(c).Fill().Background(left).Children(func() {
			ui.Box(c).Absolute().Left(60).Top(0).Right(0).Bottom(0).Background(right)
			ui.Box(c).Absolute().Left(20).Top(12).Size(80, 36).Radius(18).Material(liquidGlass{Kind: glassKindControl})
		})
	}
	tt := ui.NewTester(view, 120, 60)
	tt.Frame()
	p, ok := lastPane(*panes, glassKindControl)
	if !ok || p.mode != liquidShader {
		t.Fatalf("the pane was painted in mode %d (painted %v), want by the shader", p.mode, ok)
	}
	img := tt.Image()
	at := func(x, y int) (r, g, b int) {
		cr, cg, cb, _ := img.At(x, y).RGBA()
		return int(cr >> 8), int(cg >> 8), int(cb >> 8)
	}
	// The corner of its box is outside the pane: the ground as it was.
	if r, g, b := at(20, 12); gap(r-int(left.R))+gap(g-int(left.G))+gap(b-int(left.B)) > 6 {
		t.Errorf("the shader painted the corner of its box: %d %d %d", r, g, b)
	}
	// Its middle shows the ground through it, lighter, each side its own.
	lr, lg, lb := at(40, 34)
	rr, rg, rb := at(82, 34)
	if lb <= lr || rr <= rb {
		t.Errorf("the ground does not show through: left %d %d %d, right %d %d %d", lr, lg, lb, rr, rg, rb)
	}
	if luma(img.At(40, 34)) <= luma(color.RGBA{left.R, left.G, left.B, 255})+20 {
		t.Errorf("the glass does not lighten the ground: %d %d %d", lr, lg, lb)
	}
	// Lit from the upper left: the line of light along its top is brighter
	// than its reflection along its bottom, both far brighter than the
	// ground.
	top, bottom := luma(img.At(50, 13)), luma(img.At(50, 46))
	if top <= bottom+8 {
		t.Errorf("its top rim (%.0f) is not brighter than its bottom rim (%.0f)", top, bottom)
	}
	if top < 200 {
		t.Errorf("its top rim (%.0f) is no line of light", top)
	}

	// With Reduce Transparency the shader does not run, wherever.
	tt.SetPreferences(ui.Preferences{ReduceTransparency: true})
	tt.Frame()
	if p, _ := lastPane(*panes, glassKindControl); p.mode != liquidOpaque {
		t.Errorf("painted in mode %d with Reduce Transparency, want opaque", p.mode)
	}
}

// TestLiquidGlassInteractive is a control of glass under the pointer: its
// rim lights within a moment, and pressed it swells, more to its sides
// than up and down; glass that is not interactive does neither.
func TestLiquidGlassInteractive(t *testing.T) {
	panes := watchPanes(t)
	view := func(c *ui.Context) {
		l := lookOf(c.Theme())
		ui.Box(c).Fill().Background(l.base).Children(func() {
			applyGlassControl(ui.ButtonBase(c.Key("button")).Absolute().Left(20).Top(20).Size(120, 40).Radius(20).Label("按钮"), l)
			applyGlass(ui.Box(c.Key("pane")).Absolute().Left(160).Top(20).Size(120, 40).Radius(20), l, glassKindSurface)
		})
	}
	tt := ui.NewTester(view, 300, 80)
	tt.Frame()
	button := func() paintedPane {
		p, ok := lastPane(*panes, glassKindControl)
		if !ok {
			t.Fatal("the button was not painted")
		}
		return p
	}
	if p := button(); !p.glass.Interactive || p.glass.hover != 0 || p.glass.press != 0 || p.box.W != 120 {
		t.Fatalf("at rest: %+v in %v", p.glass, p.box)
	}

	tt.Move(80, 40)
	tt.Advance(300 * time.Millisecond)
	if p := button(); p.glass.hover != 1 || p.glass.press != 0 {
		t.Errorf("under the pointer: hover %.2f, press %.2f", p.glass.hover, p.glass.press)
	}
	tt.Press(80, 40)
	tt.Advance(300 * time.Millisecond)
	p := button()
	if p.glass.press != 1 {
		t.Errorf("pressed: press %.2f", p.glass.press)
	}
	if dw, dh := p.box.W-120, p.box.H-40; dw < 1.9 || dw > 2.1 || dh < 0.7 || dh > 0.9 {
		t.Errorf("pressed, it swelled by %.2f and %.2f, want 2 and 0.8", dw, dh)
	}
	tt.Release(80, 40)
	tt.Move(290, 70)
	tt.Advance(300 * time.Millisecond)
	if p := button(); p.glass.hover != 0 || p.glass.press != 0 || p.box.W != 120 {
		t.Errorf("left alone again: %+v in %v", p.glass, p.box)
	}

	// The surface beside it follows no pointer.
	tt.Move(220, 40)
	tt.Advance(300 * time.Millisecond)
	if p, _ := lastPane(*panes, glassKindSurface); p.glass.Interactive || p.glass.hover != 0 {
		t.Errorf("a surface under the pointer: %+v", p.glass)
	}
}

// TestLiquidGlassKinds is the optics of the kinds: what must hold of them
// in either appearance, whatever they are tuned to.
func TestLiquidGlassKinds(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for kind := glassKindSurface; kind <= glassKindPopover; kind++ {
			s := specOf(kind, dark)
			// Red and blue part as glass parts them, no more: a fringe
			// wider than a DIP reads as a rainbow.
			if s.dispersion < 0.4 || s.dispersion > 1.0 {
				t.Errorf("kind %d, dark %v: red and blue %.2f DIPs apart, want 0.4 to 1.0", kind, dark, s.dispersion)
			}
			// The trough inside the rim and the pillow of light further in
			// are there, and faint: thickness, not a second border.
			if s.trough.A == 0 || float32(s.trough.A)/255 > 0.3 || s.pillow <= 0 || s.pillow > 0.15 {
				t.Errorf("kind %d, dark %v: trough %v, pillow %.3f", kind, dark, s.trough, s.pillow)
			}
			if s.glint.A == 0 {
				t.Errorf("kind %d, dark %v: no glint under the pointer", kind, dark)
			}
			if s.blur <= 0 || s.bezel <= 0 || s.refraction <= 0 || s.saturation < 1 {
				t.Errorf("kind %d, dark %v: no glass: %+v", kind, dark, *s)
			}
			if s.solid.A != 255 || s.solidEdge.A != 255 {
				t.Errorf("kind %d, dark %v: its surface with Reduce Transparency is not opaque", kind, dark)
			}
			// Clearer towards its bottom.
			if s.top.A < s.bottom.A {
				t.Errorf("kind %d, dark %v: denser at its bottom than at its top", kind, dark)
			}
		}
		// A popover reads over anything; a control is the clearest.
		if pop, ctl := specOf(glassKindPopover, dark), specOf(glassKindControl, dark); pop.top.A <= ctl.top.A || pop.bottom.A <= ctl.bottom.A {
			t.Errorf("dark %v: a popover is no denser than a control", dark)
		}
	}
}

// TestAppearance is the setting of the window's appearance: as the
// system's until one is chosen, which shows at once, is kept in the store
// and holds the next time FlowTrace starts.
func TestAppearance(t *testing.T) {
	a, _ := newTestApp(t)
	var applied []int
	a.applyAppearance = func(v int) { applied = append(applied, v) }
	if a.appearance != appearanceSystem {
		t.Fatalf("appearance %d before any was chosen, want the system's", a.appearance)
	}
	a.page = pageSettings
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	for _, name := range append([]string{"外观"}, appearanceNames()...) {
		if !tt.HasText(name) {
			t.Fatalf("the settings have no %q: %q", name, tt.Texts())
		}
	}
	corner := func() float64 { return luma(tt.Image().At(1050, 730)) }
	if v := corner(); v < 150 {
		t.Errorf("the window is dark (%.0f) in a light system", v)
	}
	if v, _ := a.st.Setting(appearanceSetting); v != "" || len(applied) != 0 {
		t.Errorf("kept %q and applied %v before any was chosen", v, applied)
	}

	// Dark, in a light system.
	if err := tt.Click("深色"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v, _ := a.st.Setting(appearanceSetting); a.appearance != appearanceDark || v != "dark" {
		t.Errorf("after choosing dark: appearance %d, kept %q", a.appearance, v)
	}
	if len(applied) != 1 || applied[0] != appearanceDark {
		t.Errorf("the system was told %v, want dark once", applied)
	}
	if v := corner(); v > 80 {
		t.Errorf("the window is light (%.0f) after choosing dark", v)
	}
	snapshot(t, tt, "settings-appearance-dark")
	// It holds the next time FlowTrace starts.
	if b := newApp(a.st, &fakeBackend{}, a.path); b.appearance != appearanceDark {
		t.Errorf("not kept: appearance %d", b.appearance)
	}

	// Light, in a dark system.
	tt.SetDark(true)
	if err := tt.Click("浅色"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v, _ := a.st.Setting(appearanceSetting); a.appearance != appearanceLight || v != "light" {
		t.Errorf("after choosing light: appearance %d, kept %q", a.appearance, v)
	}
	if v := corner(); v < 150 {
		t.Errorf("the window is dark (%.0f) after choosing light", v)
	}

	// The system's again: dark, as the system is now.
	if err := tt.Click("跟随系统"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v, _ := a.st.Setting(appearanceSetting); a.appearance != appearanceSystem || v != "system" {
		t.Errorf("after choosing the system's: appearance %d, kept %q", a.appearance, v)
	}
	if v := corner(); v > 80 {
		t.Errorf("the window is light (%.0f) in a dark system", v)
	}
	if len(applied) != 3 || applied[2] != appearanceSystem {
		t.Errorf("the system was told %v", applied)
	}

	// What is kept and is no appearance is the system's.
	for kept, want := range map[string]int{"": appearanceSystem, "system": appearanceSystem, "light": appearanceLight, "dark": appearanceDark, "sepia": appearanceSystem} {
		if got := appearanceOf(kept); got != want {
			t.Errorf("appearanceOf(%q) = %d, want %d", kept, got, want)
		}
	}
}

// TestConcentric is the rule of the corners: what lies inside a rounded
// thing is rounded by its radius less how far in it lies, and never less
// than 4.
func TestConcentric(t *testing.T) {
	for _, tc := range []struct{ outer, pad, want float32 }{
		{cardRadius, menuPad, 6},
		{20, 3, 17},
		{13, 2, 11},
		{8, 8, 4},
		{6, 10, 4},
	} {
		if got := concentric(tc.outer, tc.pad); got != tc.want {
			t.Errorf("concentric(%v, %v) = %v, want %v", tc.outer, tc.pad, got, tc.want)
		}
	}
	if cardRadius != 10 || innerRadius != 6 || tipRadius != 8 || sidebarItemRadius != 8 || cardPad != 16 || inset != 12 || pagePad != 16 || contentMaxWidth != 1160 {
		t.Errorf("the tokens: card %v, inner %v, tip %v, sidebarItem %v, cardPad %v, inset %v, pagePad %v, maxW %v",
			cardRadius, innerRadius, tipRadius, sidebarItemRadius, cardPad, inset, pagePad, contentMaxWidth)
	}
}

// TestLiquidGlassGlint is the glint under the pointer: a card's comes as
// the pointer comes over it, follows it, and goes once it leaves, after
// which the card no longer follows the pointer; a control has one too, and
// a pane without HoverGlow none.
func TestLiquidGlassGlint(t *testing.T) {
	panes := watchPanes(t)
	view := func(c *ui.Context) {
		l := lookOf(c.Theme())
		ui.Box(c).Fill().Background(l.base).Children(func() {
			card(c.Key("card")).Absolute().Left(20).Top(20).Size(300, 160)
			applyGlassControl(ui.ButtonBase(c.Key("button")).Absolute().Left(340).Top(20).Size(120, 40).Radius(20).Label("按钮"), l)
			applyGlassCard(ui.Box(c.Key("plain")).Absolute().Left(340).Top(80).Size(120, 100), l, cardRadius)
		})
	}
	tt := ui.NewTester(view, 480, 200)
	tt.Frame()
	surfaces := func() (glinting, plain paintedPane) {
		for i := len(*panes) - 1; i >= 0; i-- {
			p := (*panes)[i]
			if p.glass.Kind != glassKindSurface {
				continue
			}
			if p.glass.HoverGlow && glinting.box.W == 0 {
				glinting = p
			}
			if !p.glass.HoverGlow && plain.box.W == 0 {
				plain = p
			}
		}
		return
	}
	card, plain := surfaces()
	if !card.glass.HoverGlow || card.glass.glint != 0 || plain.box.W == 0 {
		t.Fatalf("at rest: card %+v, plain %+v", card.glass, plain.glass)
	}

	tt.Move(100, 60)
	tt.Advance(40 * time.Millisecond)
	if card, _ = surfaces(); card.glass.glint <= 0 || card.glass.glint >= 1 {
		t.Errorf("the glint does not fade in: %.2f after 40ms", card.glass.glint)
	}
	tt.Advance(300 * time.Millisecond)
	card, _ = surfaces()
	if card.glass.glint != 1 || card.glass.px != 80 || card.glass.py != 40 {
		t.Errorf("under the pointer: glint %.2f at %.0f,%.0f, want 1 at 80,40", card.glass.glint, card.glass.px, card.glass.py)
	}
	// A move over the card alone builds it anew, the glint where the
	// pointer went.
	tt.Move(260, 150)
	if card, _ = surfaces(); card.glass.px != 240 || card.glass.py != 130 {
		t.Errorf("the glint does not follow the pointer: at %.0f,%.0f, want 240,130", card.glass.px, card.glass.py)
	}

	// The plain pane beside it has none under the pointer.
	tt.Move(400, 140)
	tt.Advance(300 * time.Millisecond)
	card, plain = surfaces()
	if plain.glass.glint != 0 {
		t.Errorf("a pane without HoverGlow glints: %.2f", plain.glass.glint)
	}
	if card.glass.glint != 0 {
		t.Errorf("the glint stays after the pointer left: %.2f", card.glass.glint)
	}
	// Faded, the card follows the pointer no more, which would have every
	// move over it build the window: it reads no position.
	tt.Advance(time.Second)
	tt.Move(410, 150)
	tt.Frame()
	if card, _ = surfaces(); card.glass.glint != 0 || card.glass.px != 0 || card.glass.py != 0 {
		t.Errorf("faded, the card still follows the pointer: %+v", card.glass)
	}

	// A control glints too.
	tt.Move(400, 40)
	tt.Advance(300 * time.Millisecond)
	if p, _ := lastPane(*panes, glassKindControl); !p.glass.HoverGlow || p.glass.glint != 1 || p.glass.hover != 1 {
		t.Errorf("a control under the pointer: %+v", p.glass)
	}
}

// TestLiquidGlassGlintShader runs the shader with a glint: the rim near
// the pointer is brighter than with none, and the rim far from it as it
// was.
func TestLiquidGlassGlintShader(t *testing.T) {
	liquidForceShader = true
	t.Cleanup(func() { liquidForceShader = false })
	ground := ui.Hex("#6a6862")
	var glint liquidGlass
	view := func(c *ui.Context) {
		ui.Box(c).Fill().Background(ground).Children(func() {
			ui.Box(c).Absolute().Left(10).Top(10).Size(200, 60).Radius(16).Material(glint)
		})
	}
	// In a dark window, where the rim is not white already.
	tt := ui.NewTester(view, 220, 80)
	tt.SetDark(true)
	glint = liquidGlass{Kind: glassKindSurface}
	tt.Frame()
	still := tt.Image()
	// As BuildMaterial leaves it under the pointer at (30, 0) of the pane.
	glint = liquidGlass{Kind: glassKindSurface, glint: 1, px: 30, py: 0}
	tt.Frame()
	lit := tt.Image()
	// On the top rim, under the pointer, the glint is bright; on the rim
	// across the pane, far from it, it has nearly faded.
	near := luma(lit.At(40, 11)) - luma(still.At(40, 11))
	far := luma(lit.At(205, 60)) - luma(still.At(205, 60))
	if near < 6 || far*3 > near {
		t.Errorf("the glint lights the rim under the pointer by %.0f and the rim far from it by %.0f", near, far)
	}
}

// TestBentoAlignment checks the Variant A flush-sidebar layout, header-to-card
// alignment under a hidden Windows title bar, unified 12-column overview grid
// seams, wide-window centering, and non-glinting ranking table surfaces.
func TestBentoAlignment(t *testing.T) {
	panes := watchPanes(t)
	a, _ := newTestApp(t)
	const w, h = 1060, 740
	tt := ui.NewTester(a.view, w, h)
	*panes = (*panes)[:0]
	tt.SetTitleBar(ui.TitleBar{Height: 32, Right: 138})

	// The flush docked sidebar no longer floats as a rounded liquidGlass slab,
	// avoiding corner clashes with Windows 11's 8px/0px window frame.
	if _, ok := lastPane(*panes, glassKindSidebar); ok {
		t.Error("expected flush docked sidebar, got floating glassKindSidebar pane")
	}
	// The nav column sits inside the flush sidebar (0..sidebarWidth).
	nav, ok := tt.Find("页面")
	if !ok || nav.X != sidebarPad || nav.X+nav.W != sidebarWidth-sidebarPad {
		t.Errorf("nav bounds = %v, want X=%d..%d", nav, sidebarPad, sidebarWidth-sidebarPad)
	}
	// The redundant 1-minute sparkline is removed from the slim status strip.
	if _, ok := tt.Find("最近一分钟的下载速度"); ok {
		t.Error("slim status strip should not render the redundant 1-minute sparkline")
	}

	// Overview cards: live (12/12), today/month/ring (4+4+4), clock/domains (4+8).
	var cards []ui.Rect
	for _, p := range *panes {
		if p.glass.Kind == glassKindSurface {
			cards = append(cards, p.box)
		}
	}
	if len(cards) < 6 {
		t.Fatalf("%d cards", len(cards))
	}
	left := float32(sidebarWidth + pagePad)
	right := float32(w - pagePad)
	wantTop := float32(32 + 4 + rowHeight + gapRow)
	if live := cards[0]; live.X != left || live.Y != wantTop || live.X+live.W != right {
		t.Errorf("the live card is at %v, want X=%v..%v Y=%v", live, left, right, wantTop)
	}

	// Header title and right-side period control sit below the 32px caption
	// strip and align flush with the cards' left and right edges (never shifted
	// left to dodge — □ ×).
	title, ok := tt.Find("总览")
	if !ok {
		t.Fatal("missing page title")
	}
	// Pick the page title (to the right of sidebar), not the sidebar nav item.
	if title.X < sidebarWidth {
		if seg, ok := tt.Find("下方卡片的统计范围"); !ok {
			t.Fatal("missing period control")
		} else {
			if seg.Y < 32 {
				t.Errorf("period control Y=%v overlaps 32px title bar", seg.Y)
			}
			if d := seg.X + seg.W - right; d < -1 || d > 1 {
				t.Errorf("period control right = %.1f, want %.1f (aligned with cards)", seg.X+seg.W, right)
			}
		}
	}

	// Row 2 (today, month, ring): 4+4+4 equal thirds, inset apart.
	row2 := cards[1:4]
	if row2[0].X != left || row2[2].X+row2[2].W != right {
		t.Errorf("row 2 spans %.1f..%.1f, want %.1f..%.1f", row2[0].X, row2[2].X+row2[2].W, left, right)
	}
	for i := 1; i < 3; i++ {
		if d := row2[i].X - (row2[i-1].X + row2[i-1].W); d < inset-0.5 || d > inset+0.5 {
			t.Errorf("row 2 cards %d and %d are %.1f apart, want %d", i-1, i, d, inset)
		}
	}
	if d := row2[0].W - row2[2].W; d < -1 || d > 1 {
		t.Errorf("row 2 unequal thirds: today=%.1f, ring=%.1f", row2[0].W, row2[2].W)
	}

	// Row 3 (clock 4/12, domains 8/12): left vertical seam aligns with row 2's
	// first vertical seam to within 0.5px.
	row3 := cards[4:6]
	if d := row3[0].W - row2[0].W; d < -0.5 || d > 0.5 {
		t.Errorf("row 3 clock width %.1f != row 2 today width %.1f (seam misaligned)", row3[0].W, row2[0].W)
	}
	if d := row3[1].X - row2[1].X; d < -0.5 || d > 0.5 {
		t.Errorf("row 3 domains X=%.1f != row 2 month X=%.1f (seam misaligned)", row3[1].X, row2[1].X)
	}
	if row3[1].X+row3[1].W != right {
		t.Errorf("row 3 right=%.1f, want %.1f", row3[1].X+row3[1].W, right)
	}

	// Wide / fullscreen display: content centers cleanly at contentMaxWidth,
	// and the header period control stays flush with the centered cards' right edge.
	*panes = (*panes)[:0]
	tt.SetSize(1920, 1080)
	tt.Frame()
	var wideLive ui.Rect
	for _, p := range *panes {
		if p.glass.Kind == glassKindSurface {
			wideLive = p.box
			break
		}
	}
	wantWideLeft := float32(sidebarWidth) + (1920-sidebarWidth-contentMaxWidth)/2
	if d := wideLive.W - contentMaxWidth; d < -1 || d > 1 {
		t.Errorf("fullscreen live card width = %.1f, want %d", wideLive.W, contentMaxWidth)
	}
	if d := wideLive.X - wantWideLeft; d < -1 || d > 1 {
		t.Errorf("fullscreen live card X = %.1f, want %.1f (centered)", wideLive.X, wantWideLeft)
	}
	if seg, ok := tt.Find("下方卡片的统计范围"); !ok {
		t.Fatal("missing period control in fullscreen")
	} else if d := seg.X + seg.W - (wideLive.X + wideLive.W); d < -1 || d > 1 {
		t.Errorf("fullscreen period control right = %.1f, want %.1f", seg.X+seg.W, wideLive.X+wideLive.W)
	}

	// The ranking's table has no glint; the cards round it do.
	tt.SetSize(w, h)
	*panes = (*panes)[:0]
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	var plain, glinting int
	for _, p := range *panes {
		if p.glass.Kind != glassKindSurface {
			continue
		}
		if p.glass.HoverGlow {
			glinting++
		} else {
			plain++
		}
	}
	if plain == 0 || glinting == 0 {
		t.Errorf("on the ranking, %d surfaces without a glint (the table) and %d with one", plain, glinting)
	}
}
