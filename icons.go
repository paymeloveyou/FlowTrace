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
)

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
