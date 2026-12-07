package main

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The colors of data are told apart by everyone, and stand off the cards,
// as the comment on look says.

// srgbLinear is a channel of a color in linear light.
func srgbLinear(v uint8) float64 {
	c := float64(v) / 255
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// contrast is the WCAG contrast ratio of two opaque colors.
func contrast(a, b ui.Color) float64 {
	lum := func(c ui.Color) float64 {
		return 0.2126*srgbLinear(c.R) + 0.7152*srgbLinear(c.G) + 0.0722*srgbLinear(c.B)
	}
	x, y := lum(a), lum(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

// Machado, Oliveira and Fernandes (2009), at full severity, in linear RGB.
var (
	protan = [3][3]float64{{0.152286, 1.052583, -0.204868}, {0.114503, 0.786281, 0.099216}, {-0.003882, -0.048116, 1.051998}}
	deutan = [3][3]float64{{0.367322, 0.860646, -0.227968}, {0.280085, 0.672501, 0.047413}, {-0.011820, 0.042940, 0.968881}}
	tritan = [3][3]float64{{1.255528, -0.076749, -0.178779}, {-0.078411, 0.930809, 0.147602}, {0.004733, 0.691367, 0.303900}}
)

// oklabOf is a color in OKLab, as an eye that m stands for sees it (nil
// for one that sees all colors), times 100.
func oklabOf(c ui.Color, m *[3][3]float64) [3]float64 {
	rgb := [3]float64{srgbLinear(c.R), srgbLinear(c.G), srgbLinear(c.B)}
	if m != nil {
		var s [3]float64
		for i := range 3 {
			for j := range 3 {
				s[i] += m[i][j] * rgb[j]
			}
			s[i] = min(max(s[i], 0), 1)
		}
		rgb = s
	}
	r, g, b := rgb[0], rgb[1], rgb[2]
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	mm := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return [3]float64{
		100 * (0.2104542553*l + 0.7936177850*mm - 0.0040720468*s),
		100 * (1.9779984951*l - 2.4285922050*mm + 0.4505937099*s),
		100 * (0.0259040371*l + 0.7827717662*mm - 0.8086757660*s),
	}
}

// apart is how far apart a and b are in OKLab for the eye m stands for.
func apart(a, b ui.Color, m *[3][3]float64) float64 {
	x, y := oklabOf(a, m), oklabOf(b, m)
	return math.Sqrt((x[0]-y[0])*(x[0]-y[0]) + (x[1]-y[1])*(x[1]-y[1]) + (x[2]-y[2])*(x[2]-y[2]))
}

func TestDataColors(t *testing.T) {
	// Proxied and direct, cool against warm, are far apart for every eye.
	// The hues are in an order in which neighbors are well apart for every
	// eye too, keeping warm sand exclusively for direct; the chart names
	// every one.
	eyes := []struct {
		name       string
		m          *[3][3]float64
		pair, hues float64 // how far apart proxied and direct, and neighboring hues, are at the least
	}{{"common", nil, 20, 9}, {"protanopia", &protan, 17, 9}, {"deuteranopia", &deutan, 17, 9}, {"tritanopia", &tritan, 20, 9}}
	for _, look := range []*look{&lightLook, &darkLook} {
		name := map[bool]string{false: "light", true: "dark"}[look.dark]
		for _, e := range eyes {
			if d := apart(look.proxy, look.direct, e.m); d < e.pair {
				t.Errorf("%s, %s: proxied and direct %.1f apart", name, e.name, d)
			}
			// Neighbors among the hues, which a chart of names gives the
			// busiest in turn, are told apart by every eye.
			for i := range trendHues - 1 {
				if d := apart(look.hues[i], look.hues[i+1], e.m); d < e.hues {
					t.Errorf("%s, %s: hues %d and %d %.1f apart", name, e.name, i, i+1, d)
				}
			}
		}
		// Off the card: by night all of them 3:1; by day the indigo, and
		// the sand, a light, as the comment on look says.
		least := map[bool][2]float64{false: {3.3, 2.3}, true: {3, 3}}[look.dark]
		if r := contrast(look.proxy, look.surface); r < least[0] {
			t.Errorf("%s: proxied %.2f:1 on the card", name, r)
		}
		if r := contrast(look.direct, look.surface); r < least[1] {
			t.Errorf("%s: direct %.2f:1 on the card", name, r)
		}
		for i, h := range look.hues {
			if r := contrast(h, look.surface); r < 2.3 {
				t.Errorf("%s: hue %d %.2f:1 on the card", name, i, r)
			}
			// Warm sand belongs to DIRECT alone, never a multi-series hue.
			if d := apart(h, look.direct, nil); d < 15 {
				t.Errorf("%s: hue %d too close to direct (%.1f apart)", name, i, d)
			}
		}
		// The calendar's steps grow darker by day, lighter by night.
		for i := 2; i < len(look.heat); i++ {
			a, b := oklabOf(look.heat[i-1], nil)[0], oklabOf(look.heat[i], nil)[0]
			if look.dark != (b > a) {
				t.Errorf("%s: heat %d and %d out of order", name, i-1, i)
			}
		}
	}
}

// The colors of the nodes: every proxy node's is cool and far from the sand
// of what went direct, the first of them is the color of proxied traffic as
// a whole, and they are told apart from one another and from the gray of
// the other proxies, by eyes that see all colors. They are of one half of
// the spectrum, so some of them are close: glacier teal and steel, indigo
// and lavender; and eyes that confuse red and green tell some of them
// hardly apart, the pine of the third from the sand by night least of all
// (4:100 in OKLab under protanopia). No mark says its node by color alone:
// its name is beside it or in its tooltip.
func TestNodeColors(t *testing.T) {
	for _, look := range []*look{&lightLook, &darkLook} {
		name := map[bool]string{false: "light", true: "dark"}[look.dark]
		if look.proxyNodes[0] != look.proxy || look.proxyNodesHi[0] != look.proxyHi {
			t.Errorf("%s: the first node's color is not that of proxied traffic", name)
		}
		for i, c := range look.proxyNodes {
			if d := apart(c, look.direct, nil); d < 15 {
				t.Errorf("%s: node %d and direct %.1f apart", name, i, d)
			}
			if d := apart(c, look.proxyOther, nil); d < 8 {
				t.Errorf("%s: node %d and the other proxies %.1f apart", name, i, d)
			}
			for j := i + 1; j < proxySlots; j++ {
				if d := apart(c, look.proxyNodes[j], nil); d < 5.5 {
					t.Errorf("%s: nodes %d and %d %.1f apart", name, i, j, d)
				}
			}
			// Off the card, as marks: 3:1.
			if r := contrast(c, look.surface); r < 3 {
				t.Errorf("%s: node %d %.2f:1 on the card", name, i, r)
			}
			// Its glow is lighter than it.
			if oklabOf(look.proxyNodesHi[i], nil)[0] <= oklabOf(c, nil)[0] {
				t.Errorf("%s: the glow of node %d is not lighter than it", name, i)
			}
		}
		if d := apart(look.proxyOther, look.direct, nil); d < 12 {
			t.Errorf("%s: the other proxies and direct %.1f apart", name, d)
		}
		if r := contrast(look.proxyOther, look.surface); r < 2.5 {
			t.Errorf("%s: the other proxies %.2f:1 on the card", name, r)
		}
		// The shades of the gray, which nodes without a color are lines of
		// one chart in, are apart.
		for i := range 4 {
			if d := apart(grayShade(look, i), grayShade(look, i+1), nil); d < 8 {
				t.Errorf("%s: grays %d and %d %.1f apart", name, i, i+1, d)
			}
		}
	}
}
