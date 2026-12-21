package main

import (
	"bytes"
	"embed"
	"image"
	"image/color"
	"image/png"

	"github.com/egoist/mygo/ui"
)

// The icons are Kubai Icons (https://github.com/kubai087/kubai-icons),
// under the MIT license in assets/kubai/LICENSE: the duotone ones, a body
// at 40% under solid details, where an icon stands alone, as in the
// sidebar, and the line ones inside controls.
//
//go:embed assets/kubai
var kubai embed.FS

func kubaiIcon(style, name string) *ui.SVG {
	b, err := kubai.ReadFile("assets/kubai/" + style + "/" + name + ".svg")
	if err != nil {
		panic(err)
	}
	return ui.MustParseSVG(b)
}

var (
	// The pages.
	iconOverview = kubaiIcon("duotone", "gauge")
	iconHistory  = kubaiIcon("duotone", "calendar-days")
	iconFlow     = kubaiIcon("duotone", "route")
	iconRank     = kubaiIcon("duotone", "list")
	iconSettings = kubaiIcon("duotone", "settings")

	// What traffic is counted by, and the live rate.
	iconNode    = kubaiIcon("duotone", "server-rack")
	iconDomain  = kubaiIcon("duotone", "globe")
	iconProcess = kubaiIcon("duotone", "app-window")
	iconGroup   = kubaiIcon("duotone", "layers")
	iconRule    = kubaiIcon("duotone", "route")
	iconLive    = kubaiIcon("duotone", "activity")
	iconClock   = kubaiIcon("duotone", "clock")

	// Inside controls.
	iconUp           = kubaiIcon("line", "arrow-up")
	iconDown         = kubaiIcon("line", "arrow-down")
	iconChevronLeft  = kubaiIcon("line", "chevron-left")
	iconChevronRight = kubaiIcon("line", "chevron-right")
	iconChevronDown  = kubaiIcon("line", "chevron-down")
	iconCheck        = kubaiIcon("line", "check")
	iconFolder       = kubaiIcon("line", "folder-open")
	iconTrash        = kubaiIcon("line", "trash")
	iconClose        = kubaiIcon("line", "x")
	iconSearch       = kubaiIcon("line", "search")

	// Drawn here in the line icons' manner, which has none such: a card
	// given the whole window, given it back, and the window kept on top.
	iconExpand = lineIcon("M4 9V4h5M15 4h5v5M20 15v5h-5M9 20H4v-5")
	iconShrink = lineIcon("M9 4v5H4M15 4v5h5M15 20v-5h5M9 20v-5H4")
	iconPin    = lineIcon("M9 4h6M10 4v5l-3 4h10l-3-4V4M12 13v7")
)

// lineIcon is a line icon of one path, as the Kubai line icons are drawn:
// 24 square, stroked 2 wide with round ends.
func lineIcon(d string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" fill="none">` +
		`<path d="` + d + `" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
}

// trayIcon draws the notification area's icon: three bars of a chart, in
// the indigo of proxied traffic, between its shade by day and by night, to
// show on light and dark taskbars alike.
func trayIcon() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	ink := color.NRGBA{R: 0x5f, G: 0x78, B: 0xe2, A: 0xff}
	bars := []struct{ x, top int }{{4, 18}, {13, 9}, {22, 3}}
	for _, b := range bars {
		for y := b.top; y < 29; y++ {
			for x := b.x; x < b.x+6; x++ {
				// Round the top corners by a pixel.
				if y == b.top && (x == b.x || x == b.x+5) {
					continue
				}
				img.SetNRGBA(x, y, ink)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
