package main

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// The marks the pages draw their data with: curves of light, areas that
// fade, rings, sectors, a treemap and the bands of a flow.

// smoothTo continues a path through points with a smooth curve that never
// swings past a point's neighbors (a clamped Catmull-Rom spline): a curve
// of traffic never dips below zero, nor peaks above its peak.
func smoothTo(p *ui.Path, pts []ui.Point) {
	const t = 0.18
	for i := 0; i+1 < len(pts); i++ {
		p0, p1, p2, p3 := pts[max(i-1, 0)], pts[i], pts[i+1], pts[min(i+2, len(pts)-1)]
		lo, hi := min(p1.Y, p2.Y), max(p1.Y, p2.Y)
		c1y := min(max(p1.Y+(p2.Y-p0.Y)*t, lo), hi)
		c2y := min(max(p2.Y-(p3.Y-p1.Y)*t, lo), hi)
		p.CubeTo(p1.X+(p2.X-p0.X)*t, c1y, p2.X-(p3.X-p1.X)*t, c2y, p2.X, p2.Y)
	}
}

// curve is a smooth path through points.
func curve(pts []ui.Point) *ui.Path {
	var p ui.Path
	if len(pts) == 0 {
		return &p
	}
	p.MoveTo(pts[0].X, pts[0].Y)
	smoothTo(&p, pts)
	return &p
}

// glowStroke strokes a path as a line of light: thin, in a wide faint halo
// as strong as halo.
func glowStroke(pt *ui.Painter, path *ui.Path, width float32, color ui.Color, halo float32) {
	pt.StrokePath(path, width*5, color.Alpha(halo))
	pt.StrokePath(path, width, color)
}

// dashed strokes a path in short dashes: what something is compared with.
func dashed(pt *ui.Painter, path *ui.Path, width float32, color ui.Color) {
	pt.StrokePath(path.Cap(ui.ButtCap).Dash(0, 3, 4), width, color)
}

// fadeArea fills between a curve through points and a base line, in a
// color that fades out toward the base: strongest at the curve. The curve
// may lie above the base or below it.
func fadeArea(pt *ui.Painter, pts []ui.Point, base float32, color ui.Color, alpha float32) {
	if len(pts) < 2 {
		return
	}
	var path ui.Path
	path.MoveTo(pts[0].X, base)
	path.LineTo(pts[0].X, pts[0].Y)
	smoothTo(&path, pts)
	path.LineTo(pts[len(pts)-1].X, base)
	path.Close()
	below := false
	for _, q := range pts {
		below = below || q.Y > base
	}
	g := ui.LinearGradient{Angle: 180, From: color.Alpha(alpha), To: color.Alpha(0)}
	if below {
		g.From, g.To = g.To, g.From
	}
	pt.FillPathGradient(&path, g)
}

// arc continues a path along a circle around (cx, cy), from angle a0 to
// a1, in radians clockwise from twelve o'clock: with a line from where the
// path is to the arc's start, or a move to it when move is set.
func arc(p *ui.Path, cx, cy, r float32, a0, a1 float64, move bool) {
	at := func(a float64) (float32, float32) {
		return cx + r*float32(math.Sin(a)), cy - r*float32(math.Cos(a))
	}
	x, y := at(a0)
	if move {
		p.MoveTo(x, y)
	} else {
		p.LineTo(x, y)
	}
	n := int(math.Ceil(math.Abs(a1-a0) / (math.Pi / 2)))
	if n == 0 {
		return
	}
	step := (a1 - a0) / float64(n)
	k := float32(4.0/3*math.Tan(step/4)) * r
	for i := 0; i < n; i++ {
		s, e := a0+float64(i)*step, a0+float64(i+1)*step
		sx, sy := at(s)
		ex, ey := at(e)
		p.CubeTo(sx+k*float32(math.Cos(s)), sy+k*float32(math.Sin(s)),
			ex-k*float32(math.Cos(e)), ey-k*float32(math.Sin(e)), ex, ey)
	}
}

// arcPath is an arc alone, to stroke.
func arcPath(cx, cy, r float32, a0, a1 float64) *ui.Path {
	var p ui.Path
	arc(&p, cx, cy, r, a0, a1, true)
	return &p
}

// sector is the part of a ring from radius r0 to r1 between two angles.
func sector(cx, cy, r0, r1 float32, a0, a1 float64) *ui.Path {
	var p ui.Path
	arc(&p, cx, cy, r1, a0, a1, true)
	arc(&p, cx, cy, r0, a1, a0, false)
	p.Close()
	return &p
}

// squarify lays values out as a treemap in a box: rectangles of areas in
// proportion to them, as near to squares as rows of them allow, the
// largest first (Bruls, Huizing and van Wijk's squarified treemaps). The
// values must be positive and sorted, the largest first.
func squarify(vals []float64, box ui.Rect) []ui.Rect {
	var total float64
	for _, v := range vals {
		total += v
	}
	if total <= 0 || box.W <= 0 || box.H <= 0 {
		return nil
	}
	areas := make([]float64, len(vals))
	for i, v := range vals {
		areas[i] = v / total * float64(box.W) * float64(box.H)
	}
	x, y, w, h := float64(box.X), float64(box.Y), float64(box.W), float64(box.H)
	out := make([]ui.Rect, 0, len(vals))
	worst := func(row []float64, side float64) float64 {
		var s, hi float64
		lo := math.Inf(1)
		for _, a := range row {
			s += a
			hi, lo = math.Max(hi, a), math.Min(lo, a)
		}
		return math.Max(side*side*hi/(s*s), s*s/(side*side*lo))
	}
	lay := func(row []float64) {
		var s float64
		for _, a := range row {
			s += a
		}
		if w >= h {
			cw := s / h
			cy := y
			for _, a := range row {
				out = append(out, ui.Rect{X: float32(x), Y: float32(cy), W: float32(cw), H: float32(a / cw)})
				cy += a / cw
			}
			x, w = x+cw, w-cw
		} else {
			ch := s / w
			cx := x
			for _, a := range row {
				out = append(out, ui.Rect{X: float32(cx), Y: float32(y), W: float32(a / ch), H: float32(ch)})
				cx += a / ch
			}
			y, h = y+ch, h-ch
		}
	}
	var row []float64
	for i := 0; i < len(areas); {
		side := math.Min(w, h)
		if len(row) == 0 || worst(append(row[:len(row):len(row)], areas[i]), side) <= worst(row, side) {
			row = append(row, areas[i])
			i++
			continue
		}
		lay(row)
		row = nil
	}
	if len(row) > 0 {
		lay(row)
	}
	return out
}

// squarifyWide is squarify for tiles that hold lines of text: as near as
// rows allow to wide times as wide as they are high, not to squares, as a
// tall strip has no room for a name.
func squarifyWide(vals []float64, box ui.Rect, wide float32) []ui.Rect {
	out := squarify(vals, ui.Rect{X: box.X / wide, Y: box.Y, W: box.W / wide, H: box.H})
	for i := range out {
		out[i].X *= wide
		out[i].W *= wide
	}
	return out
}

// ---- A flow ----

// flowNode is a name on one side of a flow: a policy group on the left, a
// node on the right.
type flowNode struct {
	Name    string
	Bytes   int64
	Proxied bool    // most of it went through a proxy
	Node    string  // the node most of it left by: its color
	Peers   int     // how many names of the other side it has traffic with
	Y, H    float32 // where it is drawn, from layoutFlow
}

// flowLink is the traffic between a name on the left and one on the right.
type flowLink struct {
	From, To int // the nodes, by their places on their sides
	Bytes    int64
	Y0, Y1   float32 // where its band leaves the left node and reaches the right one
	H        float32
}

// layoutFlow places the nodes of a flow in a box of height h from its top,
// each side stacked from the top with gap between nodes and centered, at
// one scale for both sides so that a band is as thick at both ends; and
// the bands at each node in the order of the nodes at their other ends,
// so that they cross as little as they can.
func layoutFlow(left, right []flowNode, links []flowLink, top, h, gap float32) {
	var total int64
	for _, n := range left {
		total += n.Bytes
	}
	if total <= 0 {
		return
	}
	most := max(len(left), len(right))
	k := (h - gap*float32(most-1)) / float32(total)
	stack := func(nodes []flowNode) {
		var used float32
		for i := range nodes {
			nodes[i].H = max(2, float32(nodes[i].Bytes)*k)
			used += nodes[i].H
		}
		used += gap * float32(len(nodes)-1)
		y := top + (h-used)/2
		for i := range nodes {
			nodes[i].Y = y
			y += nodes[i].H + gap
		}
	}
	stack(left)
	stack(right)
	order := make([]int, len(links))
	for i := range order {
		order[i] = i
	}
	sortBy := func(less func(a, b *flowLink) bool) {
		for i := 1; i < len(order); i++ {
			for j := i; j > 0 && less(&links[order[j]], &links[order[j-1]]); j-- {
				order[j], order[j-1] = order[j-1], order[j]
			}
		}
	}
	// Out of the left nodes, the bands in the order of the right nodes.
	sortBy(func(a, b *flowLink) bool { return a.From < b.From || a.From == b.From && a.To < b.To })
	offL := make([]float32, len(left))
	for _, i := range order {
		l := &links[i]
		l.H = float32(l.Bytes) * k
		l.Y0 = left[l.From].Y + offL[l.From]
		offL[l.From] += l.H
	}
	// Into the right nodes, in the order of the left ones.
	sortBy(func(a, b *flowLink) bool { return a.To < b.To || a.To == b.To && a.From < b.From })
	offR := make([]float32, len(right))
	for _, i := range order {
		l := &links[i]
		l.Y1 = right[l.To].Y + offR[l.To]
		offR[l.To] += l.H
	}
}

// band is the shape of a link between x0 and x1: a ribbon that leaves and
// arrives level.
func band(x0, x1 float32, l flowLink) *ui.Path {
	m := (x0 + x1) / 2
	h := max(l.H, 1)
	var p ui.Path
	p.MoveTo(x0, l.Y0)
	p.CubeTo(m, l.Y0, m, l.Y1, x1, l.Y1)
	p.LineTo(x1, l.Y1+h)
	p.CubeTo(m, l.Y1+h, m, l.Y0+h, x0, l.Y0+h)
	p.Close()
	return &p
}

// shareBar is a share of the largest as a thin bar on a faint track, in
// the color of how the traffic left, deepening toward its end.
func shareBar(c *ui.Context, share float32, color ui.Color) ui.Element {
	l := lookOf(c.Theme())
	return ui.Box(c).Height(4).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, l.faint, 2)
		w := max(r.W*min(share, 1), 4)
		p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{Angle: 90, From: color.Alpha(0.5), To: color}, 2)
	})
}
