package main

import (
	"fmt"
	"sort"

	"github.com/egoist/mygo/ui"

	"flowtally/internal/store"
)

// The flow answers "how did it go": the names of one dimension on the
// left, those of another on the right, and between them bands as thick as
// the traffic, from the color of how the traffic of a name on the left
// left to that of the one on the right. Which two is a choice: the policy
// groups and the nodes they chose, the rules and the groups they sort
// into, or the sites or programs and the nodes they left by.

// flowSide is how many names a side shows apart; the rest are one.
const flowSide = 7

const otherName = "其他"

// flowModel is the nodes and bands of a flow, from the links of the store.
type flowModel struct {
	left, right []flowNode
	links       []flowLink
	total       int64
	proxied     int64
}

func buildFlow(links []store.Link) flowModel {
	var m flowModel
	type side struct {
		bytes, proxied map[string]int64
		peers          map[string][]string // the names of the other side each has traffic with
	}
	ls := side{map[string]int64{}, map[string]int64{}, map[string][]string{}}
	rs := side{map[string]int64{}, map[string]int64{}, map[string][]string{}}
	for _, l := range links {
		ls.bytes[l.From] += l.Bytes()
		ls.proxied[l.From] += l.Proxied
		rs.bytes[l.To] += l.Bytes()
		rs.proxied[l.To] += l.Proxied
		if l.Bytes() > 0 {
			ls.peers[l.From] = append(ls.peers[l.From], l.To)
			rs.peers[l.To] = append(rs.peers[l.To], l.From)
		}
		m.total += l.Bytes()
		m.proxied += l.Proxied
	}
	// The names of a side, the most first, past flowSide folded into one.
	nodes := func(s side) ([]flowNode, map[string]int) {
		names := make([]string, 0, len(s.bytes))
		for n := range s.bytes {
			names = append(names, n)
		}
		sort.Slice(names, func(i, j int) bool {
			if s.bytes[names[i]] != s.bytes[names[j]] {
				return s.bytes[names[i]] > s.bytes[names[j]]
			}
			return names[i] < names[j]
		})
		var out []flowNode
		index := map[string]int{}
		var restBytes, restProxied int64
		// The names the rest have traffic with, each once.
		restPeers := map[string]bool{}
		for i, n := range names {
			if i >= flowSide-1 && len(names) > flowSide {
				restBytes += s.bytes[n]
				restProxied += s.proxied[n]
				for _, p := range s.peers[n] {
					restPeers[p] = true
				}
				index[n] = -1
				continue
			}
			index[n] = len(out)
			out = append(out, flowNode{Name: n, Bytes: s.bytes[n], Peers: len(s.peers[n]),
				Proxied: 2*s.proxied[n] >= s.bytes[n] && s.proxied[n] > 0})
		}
		if restBytes > 0 {
			for n, i := range index {
				if i < 0 {
					index[n] = len(out)
				}
			}
			out = append(out, flowNode{Name: otherName, Bytes: restBytes, Peers: len(restPeers),
				Proxied: 2*restProxied >= restBytes && restProxied > 0})
		}
		return out, index
	}
	var li, ri map[string]int
	m.left, li = nodes(ls)
	m.right, ri = nodes(rs)
	pairs := map[[2]int]int64{}
	for _, l := range links {
		pairs[[2]int{li[l.From], ri[l.To]}] += l.Bytes()
	}
	for k, b := range pairs {
		if b > 0 {
			m.links = append(m.links, flowLink{From: k[0], To: k[1], Bytes: b})
		}
	}
	sort.Slice(m.links, func(i, j int) bool {
		a, b := m.links[i], m.links[j]
		return a.From < b.From || a.From == b.From && a.To < b.To
	})
	return m
}

// flowGeom is where the two columns of nodes stand in a box.
func flowGeom(r ui.Rect) (x0, x1, top, h float32) {
	const label, width = 170, 10
	return r.X + label, r.X + r.W - label - width, r.Y + 30, r.H - 40
}

func (a *app) flow(c *ui.Context) {
	l := lookOf(c.Theme())
	period := periodLabels[a.flowPeriod]
	// The flow chosen, drawn once the answer is of it.
	pair := a.form.pair()
	var m flowModel
	if a.data.flow.from == pair.From && a.data.flow.to == pair.To {
		m = buildFlow(a.data.flow.links)
	}
	// What a name of a side shows as.
	show := func(d store.Dim, name string) string {
		if name == otherName {
			return name
		}
		return displayName(d, name)
	}
	a.frame(c, false, func() {
		pageTitle(c, "流向")
		ui.Spacer(c)
		names := make([]string, len(flowPairs))
		for i, p := range flowPairs {
			names[i] = p.name()
		}
		name := names[a.form.Flow]
		glassSelect(c, "pair", &name, names, rowHeight).Width(164).Label("流向的两端")
		for i := range names {
			if names[i] == name && i != a.form.Flow {
				a.form.Flow = i
				c.Invalidate()
			}
		}
		glassSegmented(c, "flowPeriod", &a.flowPeriod, rowHeight, periodNames...).Label("统计范围")
	}, func() {
		if (pair.From == store.DimProcess || pair.To == store.DimProcess) && !a.col.ProcessTracking() {
			a.processHint(c)
		}
		card(c).Grow(1).Basis(0).Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				kicker(c, pair.name()+" · "+period)
				headline(c, flowHeadline(m, pair, a.hotGet("link"), a.hotGet("left"), a.hotGet("right")))
			})
			box := ui.Box(c).Grow(1).Basis(0).MinHeight(240).Label(dimNames[pair.From] + "到" + dimNames[pair.To] + "的流量")
			b := box.Bounds()
			local := ui.Rect{W: b.W, H: b.H}
			if b.W > 0 {
				_, _, top, h := flowGeom(local)
				layoutFlow(m.left, m.right, m.links, top, h, 18)
			}
			// What the pointer is over: a node of either side, else a band.
			hoverLink, hoverLeft, hoverRight := -1, -1, -1
			if x, y, over := box.PointerPosition(); over && b.W > 0 {
				x0, x1, _, _ := flowGeom(local)
				in := func(n flowNode, nx float32) bool {
					return x >= nx-6 && x <= nx+16 && y >= n.Y-3 && y <= n.Y+n.H+3
				}
				for i, n := range m.left {
					if in(n, x0) {
						hoverLeft = i
					}
				}
				for i, n := range m.right {
					if in(n, x1) {
						hoverRight = i
					}
				}
				if hoverLeft < 0 && hoverRight < 0 {
					for i := len(m.links) - 1; i >= 0; i-- {
						if band(x0+10, x1, m.links[i]).Contains(x, y) {
							hoverLink = i
							break
						}
					}
				}
			}
			if box.Clicked() {
				a.flowClick(m, pair, hoverLink, hoverLeft, hoverRight)
			}
			a.hotSet(c, "link", hoverLink)
			a.hotSet(c, "left", hoverLeft)
			a.hotSet(c, "right", hoverRight)
			t := a.drawn
			box.Draw(func(p *ui.Painter, r ui.Rect) {
				if m.total == 0 {
					span := ui.Span{Text: "这段时间没有流量", Size: 13, Color: l.mute}
					w, h := p.MeasureText(0, span)
					p.RichText(r.X+(r.W-w)/2, r.Y+(r.H-h)/2, 0, span)
					return
				}
				x0, x1, top, h := flowGeom(r)
				// Laid out again at this frame's size: the box may have
				// changed since the last.
				layoutFlow(m.left, m.right, m.links, top, h, 18)
				focus := hoverLink >= 0 || hoverLeft >= 0 || hoverRight >= 0
				strength := float32(0.42)
				if !l.dark {
					strength = 0.34
				}
				// Drawing in, the bands flow from the groups to the nodes, and
				// the nodes show as they arrive.
				reach, arrive := x1+10, float32(1)
				if t < 1 {
					reach, arrive = x0+10+(x1-x0-10)*t, clamp01((t-0.55)/0.45)
				}
				p.Clip(ui.Rect{X: r.X, Y: r.Y, W: reach - r.X, H: r.H}, 0, func() {
					for i, k := range m.links {
						alpha := strength
						if focus {
							lit := i == hoverLink || k.From == hoverLeft || k.To == hoverRight
							alpha = 0.1
							if lit {
								alpha = 0.72
							}
						}
						from, to := l.kindColor(m.left[k.From].Proxied), l.kindColor(m.right[k.To].Proxied)
						p.FillPathGradient(band(x0+10, x1, k), ui.LinearGradient{Angle: 90, From: from.Alpha(alpha), To: to.Alpha(alpha), Oklab: true})
					}
				})
				node := func(n flowNode, x float32, lit bool, fade float32) {
					color := l.kindColor(n.Proxied)
					if focus && !lit {
						color = color.Alpha(0.5)
					}
					if fade < 1 {
						color = color.Alpha(fade)
					}
					p.Fill(ui.Rect{X: x, Y: n.Y, W: 10, H: n.H}, color, 3)
				}
				label := func(n flowNode, d store.Dim, x float32, end bool, fade float32) {
					// A color without alpha is the theme's to text: not yet shown.
					if fade < 0.02 {
						return
					}
					name := ui.Span{Text: show(d, n.Name), Size: 13, Weight: 600, Color: l.ink.Alpha(fade)}
					value := ui.Span{Text: formatBytes(n.Bytes), Size: 11, Color: l.mute.Alpha(fade), Features: "tnum"}
					nw, nh := p.MeasureText(150, name)
					vw, vh := p.MeasureText(0, value)
					mid := n.Y + n.H/2
					place := func(w float32) float32 {
						if end {
							return x - w
						}
						return x
					}
					if n.H >= nh+vh {
						p.RichText(place(min(nw, 150)), mid-nh+1, 150, name)
						p.RichText(place(vw), mid+1, 0, value)
						return
					}
					value.Text = "  " + value.Text
					vw, _ = p.MeasureText(0, value)
					nw = min(nw, 150-vw)
					p.RichText(place(nw+vw), mid-nh/2, nw, name)
					p.RichText(place(vw)+boolf(!end, nw), mid-nh/2+1, 0, value)
				}
				for i, n := range m.left {
					node(n, x0, i == hoverLeft || hoverLink >= 0 && m.links[hoverLink].From == i, 1)
					label(n, pair.From, x0-12, true, 1)
				}
				for i, n := range m.right {
					node(n, x1, i == hoverRight || hoverLink >= 0 && m.links[hoverLink].To == i, arrive)
					label(n, pair.To, x1+22, false, arrive)
				}
				col := func(s string, x float32, end bool) {
					span := ui.Span{Text: s, Size: 11, Color: l.mute}
					if end {
						w, _ := p.MeasureText(0, span)
						x -= w
					}
					p.RichText(x, r.Y+4, 0, span)
				}
				col(dimNames[pair.From], x0+10, true)
				col(dimNames[pair.To], x1, false)
			})
			note(c, "带子越宽流量越多。点一条带子或一端的名称，到排行里看它的明细。").FontSize(11)
		})
		a.errorLine(c)
	})
}

// boolf is v when b, else 0.
func boolf(b bool, v float32) float32 {
	if b {
		return v
	}
	return 0
}

// flowHeadline says what the flow between a pair of dimensions shows, or
// what is under the pointer.
func flowHeadline(m flowModel, pair flowPair, link, left, right int) string {
	show := func(d store.Dim, name string) string {
		if name == otherName {
			return name
		}
		return displayName(d, name)
	}
	// The ends a band may be at, by how many names its side holds apart.
	if link >= len(m.links) || left >= len(m.left) || right >= len(m.right) {
		link, left, right = -1, -1, -1
	}
	switch {
	case m.total == 0:
		return "这段时间没有流量"
	case link >= 0:
		k := m.links[link]
		return fmt.Sprintf("%s → %s：%s，占 %s", show(pair.From, m.left[k.From].Name), show(pair.To, m.right[k.To].Name),
			formatBytes(k.Bytes), formatShare(k.Bytes, m.total))
	case left >= 0:
		n := m.left[left]
		return fmt.Sprintf("%s：%s，去往 %d 个%s", show(pair.From, n.Name), formatBytes(n.Bytes), n.Peers, dimNames[pair.To])
	case right >= 0:
		n := m.right[right]
		return fmt.Sprintf("%s：%s，来自 %d 个%s", show(pair.To, n.Name), formatBytes(n.Bytes), n.Peers, dimNames[pair.From])
	}
	if pair.To != store.DimNode {
		// The widest band: where most of it went.
		var most flowLink
		for _, k := range m.links {
			if k.Bytes > most.Bytes && m.left[k.From].Name != otherName && m.right[k.To].Name != otherName {
				most = k
			}
		}
		if most.Bytes == 0 {
			return "合计 " + formatBytes(m.total)
		}
		return fmt.Sprintf("最宽的一条：%s → %s，占 %s", show(pair.From, m.left[most.From].Name),
			show(pair.To, m.right[most.To].Name), formatShare(most.Bytes, m.total))
	}
	direct := m.total - m.proxied
	s := formatShare(direct, m.total) + " 直连"
	// The node most of the proxied traffic took.
	var best flowNode
	for _, n := range m.right {
		if n.Proxied && n.Name != otherName && n.Bytes > best.Bytes {
			best = n
		}
	}
	if m.proxied > 0 && best.Bytes > 0 {
		s += fmt.Sprintf("；代理流量有 %s 走 %s", formatShare(min(best.Bytes, m.proxied), m.proxied), best.Name)
	}
	return s
}

// flowClick ranks what was clicked: a band's traffic, or that of a name at
// one of its ends, by domain, or by host where it is a domain's.
func (a *app) flowClick(m flowModel, pair flowPair, link, left, right int) {
	rng := periodRanges[a.flowPeriod]
	by := store.DimDomain
	if pair.From == by || pair.To == by {
		by = store.DimHost
	}
	switch {
	case link >= 0:
		k := m.links[link]
		g, n := m.left[k.From].Name, m.right[k.To].Name
		if g != otherName && n != otherName {
			a.rank(by, rng, step{pair.From, g}, step{pair.To, n})
		}
	case left >= 0 && m.left[left].Name != otherName:
		a.rank(by, rng, step{pair.From, m.left[left].Name})
	case right >= 0 && m.right[right].Name != otherName:
		a.rank(by, rng, step{pair.To, m.right[right].Name})
	}
}
