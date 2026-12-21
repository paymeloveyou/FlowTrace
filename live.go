package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/store"
	"flowtrace/internal/tally"
)

// The flow, live, answers "where is it going now": what the connections
// open at this moment ask for on the left, the policy groups their rules
// chose in the middle, the nodes those leave by on the right, and between
// them bands as thick as the traffic of the last seconds, along which
// lights run while traffic does. Nothing of it is read from the store: it
// is the kernels' connections, as the collector last saw them.

const (
	flowLive  = iota // what moves now
	flowTotal        // what moved over a period
)

func flowViewNames() []string { return []string{tr("实时", "Live"), tr("累计", "Totals")} }

// liveCols are the stages a connection passes, left to right.
var liveCols = [3]store.Dim{store.DimDomain, store.DimGroup, store.DimNode}

const (
	// liveEvery is how often the collector is asked what moves.
	liveEvery = 500 * time.Millisecond
	// liveLinger is how long a name stays after its last connection
	// closed, so that a short one is seen.
	liveLinger = 3 * time.Second
	// liveRest is the name of the names of a stage that have no place of
	// their own, as one.
	liveRest = "\x00rest"

	liveCardH = 44
	livePitch = liveCardH + 8
	liveHead  = 30 // the stages' names, above their cards
	liveRows  = 4  // how many of the busiest connections are listed
	// liveMostPlaces is how many names a column shows apart at the most,
	// the rest one: a tall window shows that many.
	liveMostPlaces = 20
	// liveFill is how much of the height the fullest column fills at the
	// most: a column of cards from edge to edge reads as a wall.
	liveFill = 0.85
	// liveSnug is how many names a column shows apart, if it has the room,
	// before it leaves itself air.
	liveSnug = 7
	// liveNameH is how high a stage's name is, from which the room above the
	// cards is measured.
	liveNameH = 16
	// flowMaxWidth is how wide the flow's page is at the most: wider than
	// the other pages, as its columns read better far apart.
	flowMaxWidth = 1600

	// liveKnee and liveFull shape the logarithmic thickness of a live band
	// (liveBandHeight): below liveKnee a trickle stays near the minimum width,
	// above it each tenfold rise in rate adds an even step, reaching a card's
	// full room at liveFull (or at the busiest card's rate when higher).
	liveKnee = 8 << 10
	liveFull = 16 << 20
	// liveFrames is how many frames a second the cards glide at, and the
	// lights run at when one of them is fast; slow lights look as smooth
	// at liveFramesSlow, and in a window behind another the lights run at
	// liveFramesAside. In one that does not show at all, nothing moves.
	liveFrames      = 30
	liveFramesSlow  = 20
	liveFramesAside = 15
	// liveLight is how long a light is, in the length of its band.
	liveLight = 0.2
)

// liveBandKey names a band, for its lights' place: its stage and the names
// of its ends.
type liveBandKey struct {
	stage    int
	from, to string
}

// liveNode is a name of a stage, with what it carries now.
type liveNode struct {
	name     string
	up, down float64 // bytes a second
	proxied  float64 // of them, through a proxy
	open     int     // connections open
	openProx int     // of them, through a proxy
	names    int     // how many names it stands for, when it is the rest
	// score is its rate evened out over seconds: its place goes by it, so
	// that the cards do not change places with every burst.
	score float64
	seen  time.Time // when it last carried something or had a connection
	// y is where its card is, gliding to its place; placed, that it has
	// been somewhere yet.
	y      float32
	placed bool
	place  int // its place in its column, or -1 among the rest
	// order is where it stood among all the names of its stage: it keeps
	// that until another carries clearly more.
	order int
	// exits is what it sends by each node now; via is the node most of it
	// leaves by, proxied or not, which it keeps once its connections closed:
	// the node it shows in the color of. color and hi are that color and
	// its glow, in the look of the frame.
	exits      []liveExit
	via        string
	viaProxied bool
	color, hi  ui.Color
}

// liveExit is what a name sends by a node now, through a proxy or not.
type liveExit struct {
	node    string
	rate    float64
	open    int
	proxied bool
}

func (n *liveNode) rate() float64 { return n.up + n.down }

// exit counts traffic of it that leaves by a node.
func (n *liveNode) exit(e liveExit) {
	for i := range n.exits {
		if at := &n.exits[i]; at.node == e.node && at.proxied == e.proxied {
			at.rate += e.rate
			at.open += e.open
			return
		}
	}
	n.exits = append(n.exits, e)
}

// settle names the node most of it leaves by now: of the nodes of the kind
// most of it is, the one that carries the most, or with nothing moving, the
// one with the most connections open. With no connection left it keeps the
// node it had.
func (n *liveNode) settle() {
	proxied := n.proxy()
	best := -1
	for i, e := range n.exits {
		if e.proxied != proxied {
			continue
		}
		if best < 0 {
			best = i
			continue
		}
		b := n.exits[best]
		if e.rate > b.rate || e.rate == b.rate && (e.open > b.open || e.open == b.open && e.node < b.node) {
			best = i
		}
	}
	if best >= 0 {
		n.via, n.viaProxied = n.exits[best].node, proxied
	}
}

// proxy is whether most of it goes through a proxy: its color.
func (n *liveNode) proxy() bool {
	if r := n.rate(); r > 0 {
		return 2*n.proxied >= r
	}
	return 2*n.openProx >= n.open && n.openProx > 0
}

// liveLink is the traffic between a name of a stage and one of the next.
type liveLink struct {
	from, to      *liveNode
	rate, proxied float64
	open          int
	y0, y1, h     float32 // where its band leaves and arrives, and how thick
	lit           bool    // of what the pointer is over
}

// liveState is the live flow from frame to frame.
type liveState struct {
	asked time.Time // when the collector was last asked
	frame time.Time // of the last frame, for what moves
	flows []collector.Flow
	nodes [3]map[string]*liveNode
	// phase is how far the lights of each band have run: kept, so that they
	// run on as the bands change. They run as they are painted, painted the
	// last time at painted, without the view being built for each step.
	phase   map[liveBandKey]float32
	painted time.Time
	stops   []ui.GradientStop // of a slab of a light, kept from one to the next
	trail   []liveTrailStop   // of a light, kept from one to the next
	// links are the bands of each stage by their ends, filled again at
	// each build: the view is built at every frame while cards glide.
	links [2]map[[2]*liveNode]*liveLink
	// curves are the curves of the bands lit in the last paint, by where
	// they run, and curvesNext those of the paint under way: a band that
	// stays where it is is measured once, not at every paint. spare are
	// curves of bands no longer painted, to be measured anew.
	curves, curvesNext map[[4]float32]*liveCurve
	spare              []*liveCurve
	// paints is how many times the lights were painted, and fps the frames
	// a second they asked for the last time: for tests, whose window paints
	// at each refresh.
	paints int
	fps    float32
	// What the pointer is over: a stage and a name of it, or -1.
	overCol  int
	overName string

	up, down     float64
	open, active int
}

// readLive asks the collector what moves, when it was last asked a while
// ago, and brings the names of the stages up to it.
func (a *app) readLive(now time.Time) {
	s := &a.live
	if s.phase == nil {
		s.phase = map[liveBandKey]float32{}
		s.overCol = -1
	}
	since := now.Sub(s.asked)
	if !s.asked.IsZero() && since >= 0 && since < liveEvery {
		return
	}
	s.asked = now
	s.flows = s.flows[:0]
	for _, f := range a.col.Flows(a.now()) {
		// What is booked to no one went no way that is known.
		if f.Kind != tally.Unattributed {
			s.flows = append(s.flows, f)
		}
	}
	for i := range s.nodes {
		if s.nodes[i] == nil {
			s.nodes[i] = map[string]*liveNode{}
		}
		for _, n := range s.nodes[i] {
			n.up, n.down, n.proxied, n.open, n.openProx = 0, 0, 0, 0, 0
			n.exits = n.exits[:0]
		}
	}
	s.up, s.down, s.open, s.active = 0, 0, 0, 0
	for _, f := range s.flows {
		proxied := f.Kind == tally.Proxy
		// What a kernel counts by outbound is of its node alone: it is no
		// domain's and no group's, and is not made one without a name.
		outbound := outboundFlow(f)
		for i, name := range [3]string{f.Domain, f.Group, f.Node} {
			if outbound && i < 2 {
				continue
			}
			n := s.nodes[i][name]
			if n == nil {
				n = &liveNode{name: name, place: -1, order: math.MaxInt}
				s.nodes[i][name] = n
			}
			n.up += f.Up
			n.down += f.Down
			n.open += f.Open
			if proxied {
				n.proxied += f.Up + f.Down
				n.openProx += f.Open
			}
			n.exit(liveExit{node: f.Node, rate: f.Up + f.Down, open: f.Open, proxied: proxied})
		}
		s.up += f.Up
		s.down += f.Down
		s.open += f.Open
		if f.Up+f.Down > 0 {
			s.active += max(f.Open, 1)
		}
	}
	// A rate counts for half as much every two seconds.
	keep := 0.0
	if since > 0 && since < time.Minute {
		keep = math.Pow(0.5, since.Seconds()/2)
	}
	for i := range s.nodes {
		for name, n := range s.nodes[i] {
			n.score = n.score*keep + n.rate()*(1-keep)
			n.settle()
			if n.rate() > 0 || n.open > 0 {
				n.seen = now
			} else if now.Sub(n.seen) > liveLinger {
				delete(s.nodes[i], name)
			}
		}
	}
	// Where the lights of a band have run is kept while its ends are: the
	// names gone, so is it, else every way that ever carried would stay.
	known := func(col int, name string) bool {
		_, ok := s.nodes[col][name]
		return ok || name == liveRest
	}
	for key := range s.phase {
		if !known(key.stage, key.from) || !known(key.stage+1, key.to) {
			delete(s.phase, key)
		}
	}
}

// outboundFlow reports whether a flow is what a kernel that counts by
// outbound says of one, as a v2ray or an Xray does: the traffic of a node,
// of no host and no group.
func outboundFlow(f collector.Flow) bool {
	return f.Host == "" && f.Group == "" && f.Node != ""
}

// liveColumn gives the names of a stage their places: the busiest first,
// in as many places as there are, the last of them for the rest as one
// when there are more names than places. It returns those with a place,
// in their order.
func (s *liveState) liveColumn(col, places int) []*liveNode {
	all := make([]*liveNode, 0, len(s.nodes[col]))
	for _, n := range s.nodes[col] {
		all = append(all, n)
	}
	// As they stood, the new ones after them by what they carry.
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		switch {
		case a.order != b.order:
			return a.order < b.order
		case a.score != b.score:
			return a.score > b.score
		case a.open != b.open:
			return a.open > b.open
		}
		return a.name < b.name
	})
	// A name takes the place of the one before it once it carries clearly
	// more, not at once: names of like rates would else change places with
	// every read.
	for i := 1; i < len(all); i++ {
		for j := i; j > 0 && livePasses(all[j], all[j-1]); j-- {
			all[j], all[j-1] = all[j-1], all[j]
		}
	}
	for i, n := range all {
		n.order = i
	}
	shown := all
	if len(all) > places {
		shown = all[:places-1]
	}
	for i, n := range all {
		n.place = -1
		if i < len(shown) {
			n.place = i
		}
	}
	if len(all) == len(shown) {
		return shown
	}
	rest := &liveNode{name: liveRest, place: len(shown), placed: true, names: len(all) - len(shown)}
	for _, n := range all[len(shown):] {
		rest.up += n.up
		rest.down += n.down
		rest.proxied += n.proxied
		rest.open += n.open
		rest.openProx += n.openProx
		for _, e := range n.exits {
			rest.exit(e)
		}
	}
	rest.settle()
	return append(shown[:len(shown):len(shown)], rest)
}

// livePasses reports whether a name is to stand before the one that stood
// before it: when it carries half as much again and a little, or, of two
// that carry nothing, when it has more connections open.
func livePasses(n, before *liveNode) bool {
	if n.score < 1 && before.score < 1 {
		return n.open > before.open
	}
	return n.score > before.score*1.5+32
}

// liveName is how a name of a stage shows.
func liveName(col int, n *liveNode) string {
	if n.name == liveRest {
		return fmt.Sprintf(tr("其他 %d 个", "%d others"), n.names)
	}
	return displayName(liveCols[col], n.name)
}

// liveKey is the name of a stage as the kernel has it, or "" for the
// rest of them.
func liveKey(n *liveNode) string {
	if n.name == liveRest {
		return ""
	}
	return n.name
}

// liveRate says what a name carries now, or that its connections idle.
func liveRate(up, down float64, open int) string {
	switch {
	case up+down >= 1:
		return "↓ " + formatRate(down) + "  ↑ " + formatRate(up)
	case open > 0:
		return counted(open, "%d 条连接，空闲", "%d connection, idle", "%d connections, idle")
	}
	return tr("刚结束", "Just closed")
}

// flowBar is the controls of the flow's page: what it shows, and of a
// period, between which two dimensions.
func (a *app) flowBar(c *ui.Context) {
	pageTitle(c, tr("流向", "Flow"))
	ui.Spacer(c)
	if a.form.FlowView == flowTotal {
		names := make([]string, len(flowPairs))
		for i, p := range flowPairs {
			names[i] = p.name()
		}
		name := names[a.form.Flow]
		glassSelect(c, "pair", &name, names, rowHeight).Width(164).Label(tr("流向的两端", "Ends of the flow"))
		for i := range names {
			if names[i] == name && i != a.form.Flow {
				a.form.Flow = i
				c.Invalidate()
			}
		}
		glassSegmented(c, "flowPeriod", &a.flowPeriod, rowHeight, periodNames()...).Label(tr("统计范围", "Range"))
	}
	glassSegmented(c, "flowView", &a.form.FlowView, rowHeight, flowViewNames()...).Label(tr("流向：此刻还是累计", "Flow: live or totals"))
	if a.form.FlowView == flowLive && glassIconButton(c.Key("solo"), iconExpand, tr("单独显示实时流向", "Show the live flow alone"), rowHeight).Clicked() {
		a.setSolo(true)
	}
}

// flowLive is the flow of this moment.
func (a *app) flowLive(c *ui.Context) {
	l := lookOf(c.Theme())
	s := &a.live
	now := c.Now()
	a.readLive(now)
	// What glides goes a frame's step at most at once: the view is built
	// for each frame only while something glides, else at each read of the
	// collector, after which a glide starts from where it was.
	dt := float32(now.Sub(s.frame).Seconds())
	if s.frame.IsZero() || dt < 0 {
		dt = 0
	}
	dt = min(dt, 1.0/liveFrames)
	s.frame = now
	still := a.still(c)
	// listed is whether a kernel connected lists its connections, as the
	// overview has it: one that counts by outbound has none to count, and
	// with such kernels alone the page is of outbounds (byOutbound).
	connected, listed := false, false
	for _, st := range a.data.status {
		if st.Connected {
			connected = true
			listed = listed || !st.Aggregate
		}
	}
	byOutbound := connected && !listed

	flowCard := func() {
		card(c).Grow(1).Basis(0).MinHeight(0).Label(tr("此刻的流向", "Live flow")).Children(func() {
			ui.Column(c).Gap(8).Children(func() {
				ui.Row(c).Gap(gapItem).AlignItems(ui.Center).Children(func() {
					mark := l.good
					if !connected {
						mark = l.mute
					}
					dot(c, mark)
					if byOutbound {
						kicker(c, tr("实时 · 按出站统计", "Live · by outbound"))
					} else {
						kicker(c, tr("实时 · 域名 → 策略组 → 节点", "Live · Domain → Group → Node"))
					}
					ui.Spacer(c)
					switch {
					case byOutbound && s.active > 0:
						num(c, fmt.Sprintf(tr("按出站统计，%d 个出站在传输", "By outbound, %d active"), s.active)).FontSize(11).TextColor(l.mute)
					case byOutbound:
						num(c, tr("按出站统计", "By outbound")).FontSize(11).TextColor(l.mute)
					case connected:
						num(c, counted(s.open, "%d 条连接", "%d connection", "%d connections")+fmt.Sprintf(tr("，%d 条在传输", ", %d active"), s.active)).FontSize(11).TextColor(l.mute)
					}
					if a.solo {
						a.soloControls(c)
					}
				})
				headline(c, a.liveHeadline(connected, byOutbound))
			})
			area := ui.Box(c).Grow(1).Basis(0).MinHeight(liveHead + 2*livePitch)
			b := area.Bounds()
			w, h := b.W, b.H
			if w <= 0 || h <= 0 {
				// Laid out at its size, once it has one.
				w, h = 760, 360
				c.Invalidate()
			}
			// As many names as the height has room for while it is short;
			// once a column would hold more than liveSnug, only as many as fill
			// liveFill of it, so that the fullest column keeps some air around it.
			// Cards are as wide as a fifth or so of the width, a long name's room,
			// within bounds.
			fit := func(h float32) int { return int((h - liveHead + 8) / livePitch) }
			places := min(max(fit(h*liveFill), min(fit(h), liveSnug), 2), liveMostPlaces)
			cardW := min(max((w-120)/3, 120), min(max(200, w*0.17), 300))
			colX := [3]float32{0, (w - cardW) / 2, w - cardW}

			// In a window of which nothing shows nothing moves: the names
			// take their places at once and the lights stand, while the bands
			// and the numbers still follow each read, the view built for
			// those alone.
			run := !a.isUnseen()

			// The names with a place, gliding to it.
			var cols [3][]*liveNode
			var most float64
			glide := float32(1)
			if !still && run && dt > 0 {
				glide = 1 - float32(math.Exp(float64(-dt/0.14)))
			}
			moving := false
			// The fullest column stands in the middle between the stages' names
			// and the foot of the card, as much room above it as below, and the
			// others in the middle of it.
			fullest := 0
			for i := range cols {
				cols[i] = s.liveColumn(i, places)
				fullest = max(fullest, len(cols[i]))
			}
			head := max(liveNameH+(h+cardPad-liveNameH-float32(fullest)*livePitch+8)/2, liveHead)
			for i := range cols {
				top := head + float32(fullest-len(cols[i]))*livePitch/2
				for _, n := range cols[i] {
					n.color, n.hi = a.liveHues(l, i, n)
					to := top + float32(n.place)*livePitch
					if !n.placed || n.name == liveRest {
						n.y, n.placed = to, true
					} else if d := to - n.y; d > 0.5 || d < -0.5 {
						n.y += d * glide
						moving = moving || glide < 1
					} else {
						n.y = to
					}
					most = max(most, n.rate())
				}
			}
			at := func(col int, name string) *liveNode {
				if n := s.nodes[col][name]; n != nil && n.place >= 0 {
					return n
				}
				if last := len(cols[col]) - 1; last >= 0 && cols[col][last].name == liveRest {
					return cols[col][last]
				}
				return nil
			}

			// The bands between them, and which of them the pointer's name
			// is on the way of.
			for i := range s.links {
				if s.links[i] == nil {
					s.links[i] = map[[2]*liveNode]*liveLink{}
				}
				clear(s.links[i])
			}
			links := s.links
			over := at
			for _, f := range s.flows {
				// No way to its node is known of what is counted by outbound.
				if outboundFlow(f) {
					continue
				}
				ends := [3]*liveNode{at(0, f.Domain), at(1, f.Group), at(2, f.Node)}
				lit := s.overCol >= 0 && ends[s.overCol] != nil && ends[s.overCol] == over(s.overCol, s.overName)
				for i := range links {
					if ends[i] == nil || ends[i+1] == nil {
						continue
					}
					key := [2]*liveNode{ends[i], ends[i+1]}
					k := links[i][key]
					if k == nil {
						k = &liveLink{from: ends[i], to: ends[i+1]}
						links[i][key] = k
					}
					k.rate += f.Up + f.Down
					k.open += f.Open
					if f.Kind == tally.Proxy {
						k.proxied += f.Up + f.Down
					}
					k.lit = k.lit || lit
				}
			}
			focus := s.overCol >= 0
			var bands [2][]*liveLink
			// The lights run at a rate smooth enough for the fastest of them,
			// in pixels a second, and slower in a window behind another.
			fps := float32(liveFramesSlow)
			for i := range links {
				bands[i] = a.liveBands(links[i], max(most, liveFull))
				span := colX[i+1] - colX[i] - cardW
				for _, k := range bands[i] {
					if liveLit(k, focus) && span*(1+liveLight)/livePeriod(k.rate) > 6*liveFramesSlow {
						fps = liveFrames
					}
				}
			}
			if !c.WindowActive() {
				fps = liveFramesAside
			}

			area.Children(func() {
				// Under the cards, the bands. The lights run on as they are
				// painted, by the time since they last were, and ask for the
				// next paint: the view is not built for it.
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
					now := p.Now()
					dt := float32(now.Sub(s.painted).Seconds())
					if s.painted.IsZero() || dt < 0 || dt > 0.25 {
						dt = 0
					}
					s.painted = now
					s.paints++
					running := false
					for i := range bands {
						x0, x1 := r.X+colX[i]+cardW, r.X+colX[i+1]
						for _, k := range bands[i] {
							key := liveBandKey{i, k.from.name, k.to.name}
							lights := !still && liveLit(k, focus)
							if lights && run {
								s.phase[key] += dt / livePeriod(k.rate)
								running = true
							}
							a.liveBand(p, l, i, k, x0, x1, r.Y, focus, still, lights, s.phase[key])
						}
					}
					if running {
						p.AnimationFrameRate(fps)
						s.fps = fps
					}
					s.paintedCurves()
				})
				overCol, overName := -1, ""
				for i := range cols {
					title := dimName(liveCols[i])
					if byOutbound {
						// Outbounds alone: the stages before them are not told.
						if i < 2 {
							continue
						}
						title = tr("出站", "Outbound")
					}
					if n := len(s.nodes[i]); n > 0 {
						title = fmt.Sprintf("%s · %d", title, n)
					}
					ui.Text(c.Key(fmt.Sprint("head", i)), title).Absolute().Left(colX[i] + 2).Top(0).FontSize(11).TextColor(l.mute).NoWrap()
					for _, n := range cols[i] {
						lit := !focus || s.overCol == i && n == over(i, s.overName)
						if focus && !lit {
							for _, k := range bands[min(i, 1)] {
								lit = lit || k.lit && (k.from == n || k.to == n)
							}
							if i == 1 {
								for _, k := range bands[0] {
									lit = lit || k.lit && k.to == n
								}
							}
						}
						hovered, clicked := a.liveNodeCard(c, i, n, colX[i], cardW, lit)
						if hovered {
							overCol, overName = i, n.name
						}
						if clicked {
							a.liveOpen(i, n)
						}
					}
				}
				switch {
				case !connected || len(s.flows) == 0:
					text := tr("此刻没有连接", "No connections now")
					switch {
					case !connected:
						text = tr("等待内核运行…", "Waiting for a kernel…")
					case byOutbound:
						text = tr("此刻没有出站在传输", "No outbound is moving traffic now")
					}
					ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
						ui.Text(c, text).FontSize(13).TextColor(l.mute)
					})
				case byOutbound:
					// Beside the outbounds, where the domains and the groups
					// of other kernels stand: why there are none.
					ui.Box(c).Absolute().Top(0).Left(0).Width(max(colX[2]-gapRow, 0)).Bottom(0).Center().PassThrough().Children(func() {
						ui.Text(c, tr("v2ray / xray 只报告各出站的流量，没有域名和策略组", "v2ray / xray report only each outbound's traffic, with no domains or groups")).FontSize(12).TextColor(l.mute).TextAlign(ui.Center)
					})
				}
				if overCol != s.overCol || overName != s.overName {
					s.overCol, s.overName = overCol, overName
					c.Invalidate()
				}
			})
			if byOutbound {
				note(c, tr("按出站统计的内核不列出连接。点一个出站，到排行里看它今天的明细。", "Kernels that count by outbound list no connections. Click an outbound to see today's details in Ranking.")).FontSize(11)
			}

			// The view again: soon while cards glide, else when the collector
			// is next asked; not while nothing of the window shows, as it is
			// built again when it does.
			switch {
			case c.WindowHidden() || !run:
			case !still && moving:
				c.After(time.Second / liveFrames)
			default:
				c.After(liveEvery)
			}
		})
	}
	if a.solo {
		a.soloFrame(c, func() {
			flowCard()
			a.errorLine(c)
		})
		return
	}
	a.frameOf(c, false, flowMaxWidth, func() { a.flowBar(c) }, func() {
		flowCard()
		a.liveList(c, connected, byOutbound)
		a.errorLine(c)
	})
}

// soloControls are the buttons of the card given the whole window: to keep
// the window over the others, and to give the card back to its page, as
// Escape does.
func (a *app) soloControls(c *ui.Context) {
	l := lookOf(c.Theme())
	const h = 28
	label, mark := tr("窗口置顶", "Keep on top"), l.mute
	if a.pinned {
		// On, it stays lit, its mark in the indigo the chosen page's has.
		label, mark = tr("取消置顶", "Unpin from top"), l.proxy.Mix(l.proxyHi, 0.25)
	}
	pin := ui.ButtonBase(c.Key("solo-pin")).Size(h, h).Radius(h / 2).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		Label(label).Tooltip(label)
	if a.pinned || pin.Hovered() {
		pin.Background(l.faint)
	}
	pin.Children(func() { ui.Icon(c, iconPin).Size(15, 15).TextColor(mark) })
	if pin.Clicked() {
		a.setPinned(!a.pinned)
	}
	if iconButton(c.Key("solo-exit"), iconShrink, tr("退出单独显示 (Esc)", "Exit (Esc)"), 28).Clicked() {
		a.setSolo(false)
	}
}

// liveHeadline says what moves now, or what the pointer is over carries.
func (a *app) liveHeadline(connected, byOutbound bool) string {
	s := &a.live
	if !connected {
		return tr("没有内核在运行", "No kernel is running")
	}
	if s.overCol >= 0 {
		if n := s.nodes[s.overCol][s.overName]; n != nil {
			return liveName(s.overCol, n) + tr("：", ": ") + liveRate(n.up, n.down, n.open)
		}
	}
	switch {
	case s.up+s.down >= 1:
		return tr("此刻 ↓ ", "Now ↓ ") + formatRate(s.down) + "  ↑ " + formatRate(s.up)
	case s.open > 0:
		return tr("此刻没有流量在走，连接都空闲着", "No traffic is moving now; the connections are idle")
	case byOutbound:
		// A kernel that counts by outbound has no connections to have none of.
		return tr("此刻没有流量在走", "No traffic is moving now")
	}
	return tr("此刻没有连接", "No connections now")
}

// liveBandHeight is the thickness of a live band for rate, on a logarithmic
// scale that reaches a card's room at most (at least liveFull). An idle link
// is a hairline; any active one starts at 2 DIPs.
func liveBandHeight(rate, most float64) float32 {
	const (
		room = liveCardH - 14
		thin = 2
	)
	if rate < 1 {
		return 1
	}
	top := max(most, liveFull)
	t := clamp01(float32(math.Log1p(rate/liveKnee) / math.Log1p(top/liveKnee)))
	return thin + t*(room-thin)
}

// liveBands lays the bands of a stage out at their ends: logarithmically as
// thick as their traffic, reaching a card's room at most (at least liveFull);
// one that carries nothing now is a hair. At each card they are stacked
// about its middle in the order of the cards at their other ends, so that
// they cross as little as they can.
func (a *app) liveBands(links map[[2]*liveNode]*liveLink, most float64) []*liveLink {
	const room = liveCardH - 14
	out := make([]*liveLink, 0, len(links))
	for _, k := range links {
		k.h = liveBandHeight(k.rate, most)
		out = append(out, k)
	}
	stack := func(end func(*liveLink) *liveNode, other func(*liveLink) *liveNode, set func(*liveLink, float32)) {
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			if end(a) != end(b) {
				return end(a).y < end(b).y
			}
			if other(a).y != other(b).y {
				return other(a).y < other(b).y
			}
			return other(a).name < other(b).name
		})
		for i := 0; i < len(out); {
			j := i
			var sum float32
			for ; j < len(out) && end(out[j]) == end(out[i]); j++ {
				sum += out[j].h
			}
			// More than the card has room for is drawn closer, not wider.
			k := min(1, room/sum)
			y := end(out[i]).y + liveCardH/2 - sum*k/2
			for ; i < j; i++ {
				set(out[i], y)
				y += out[i].h * k
			}
		}
	}
	from := func(k *liveLink) *liveNode { return k.from }
	to := func(k *liveLink) *liveNode { return k.to }
	stack(from, to, func(k *liveLink, y float32) { k.y0 = y })
	stack(to, from, func(k *liveLink, y float32) { k.y1 = y })
	// Drawn the thin ones last, over the wide.
	sort.SliceStable(out, func(i, j int) bool { return out[i].h > out[j].h })
	return out
}

// liveLit reports whether lights run along a band: while it carries
// traffic, and the pointer is over none of the names, or one on its way.
func liveLit(k *liveLink, focus bool) bool {
	return k.rate >= 1 && (!focus || k.lit)
}

// livePeriod is how many seconds a light takes along a band of a rate:
// the more traffic, the faster, from a stroll at a kilobyte a second to a
// run at a megabyte.
func livePeriod(rate float64) float32 {
	t := clamp01(float32(math.Log10(max(rate, 1)/1024) / 3))
	return 2.8 - 1.6*t
}

// liveHues is the color a name of a stage shows in, and its glow: that of
// the node most of it leaves by. The nodes that have no place of their own
// are more than one: the gray of the other proxies, or sand.
func (a *app) liveHues(l *look, col int, n *liveNode) (color, hi ui.Color) {
	if n.name == liveRest && liveCols[col] == store.DimNode {
		if n.proxy() {
			return otherHues(l)
		}
		return l.direct, l.directHi
	}
	return a.nodeHues(l, n.via, n.viaProxied)
}

// liveBand draws a band of a stage from x0 to x1, top being the area's,
// and, with lights, those that run along it. A band to a node is of the
// node's color, its lights too: which way the traffic leaves. One between a
// domain and a group runs from the color of the node the one leaves by to
// that of the other's.
func (a *app) liveBand(p *ui.Painter, l *look, stage int, k *liveLink, x0, x1, top float32, focus, still, lights bool, phase float32) {
	from, to := k.from.color, k.to.color
	if liveCols[stage+1] == store.DimNode {
		from = to
	}
	alpha := float32(0.3)
	switch {
	case k.rate < 1:
		alpha = 0.16
	case still:
		alpha = 0.42
	}
	if focus {
		if k.lit {
			alpha = min(alpha*1.8, 0.7)
		} else {
			alpha *= 0.3
		}
	}
	shape := flowLink{Y0: top + k.y0, Y1: top + k.y1, H: k.h}
	// In slabs (fillBand), not as a path: a band's thickness follows its
	// rate, which changes at every read, and its ends follow the cards as
	// they glide, at every frame.
	fillBand(p, x0, x1, shape, from.Alpha(alpha), to.Alpha(alpha))
	if !lights {
		return
	}
	// The lights: the more traffic, the more of them on the way at once.
	n := 1 + int(clamp01(float32(math.Log10(max(k.rate, 1)/8192)/2.5))*3)
	const length = liveLight
	y0, y1 := shape.Y0+k.h/2, shape.Y1+k.h/2
	middle := bandCurve{x0, y0, x1, y1}
	hi := k.to.hi
	// A light runs within its band: where the band slopes it is thinner
	// across than it is high, and the light no higher than the band.
	width := max(k.h*0.6, min(k.h, 2), 1.5)
	high := max(k.h, width)
	curve := a.live.curve(x0, y0, x1, y1)
	for j := range n {
		at := phase + float32(j)/float32(n)
		at -= float32(math.Floor(float64(at)))
		// From before the band's start to past its end, so that a light
		// comes in and goes out rather than appearing.
		head := at * (1 + length)
		if head <= 0 || head-length >= 1 {
			continue
		}
		// Brightest in the middle of its way.
		glow := 0.45 + 0.55*float32(math.Sin(math.Pi*float64(clamp01(head-length/2))))
		// What shows of it on the band, from its tail to a little past its
		// head: a head with a tail that fades, along it from left to right,
		// as the band runs. Its brightness is told at its ends and at each
		// step of its trail, where they are along the curve in x.
		from, to := head-length, head+length*liveLead
		shown0, shown1 := max(from, 0), min(to, 1)
		if shown1-shown0 < 1e-3 {
			continue
		}
		trail := append(a.live.trail[:0], liveTrailStop{curve.xAt(shown0), glow * liveGlowAt((shown0-from)/(to-from))})
		for _, s := range liveTrail {
			if at := from + s.at*(to-from); at > shown0 && at < shown1 {
				trail = append(trail, liveTrailStop{curve.xAt(at), glow * s.alpha})
			}
		}
		trail = append(trail, liveTrailStop{curve.xAt(shown1), glow * liveGlowAt((shown1-from)/(to-from))})
		// Its tail, where it is on the band, comes in over a few DIPs: the
		// slabs it is drawn in end upright rather than across the band,
		// which a sharp tail would show where the band slopes.
		if shown0 > 0 && len(trail) > 1 {
			soft := min(liveTailSoft, (trail[len(trail)-1].x-trail[0].x)/4)
			if t0, t1 := trail[0], trail[1]; t0.x+soft < t1.x {
				x := t0.x + soft
				trail = slices.Insert(trail, 1, liveTrailStop{x, t0.alpha + (t1.alpha-t0.alpha)*(x-t0.x)/(t1.x-t0.x)})
			}
			trail[0].alpha = 0
		}
		a.live.trail = trail
		a.liveLight(p, middle, trail, width, high, hi)
	}
}

// liveTrailStop is how bright a light is at x, from 0 to 1.
type liveTrailStop struct{ x, alpha float32 }

// liveLight draws a light along the middle of a band, as bright along it as
// its trail tells, in hi: in slabs (slab), short enough to follow the
// curve, each as high as the light is thick across where it slopes, but
// never higher than high. Their colors change as the trail's between its
// stops, which a slab's gradient takes as its own where they fall in it.
func (a *app) liveLight(p *ui.Painter, middle bandCurve, trail []liveTrailStop, width, high float32, hi ui.Color) {
	first, last := trail[0].x, trail[len(trail)-1].x
	brightness := func(x float32) float32 {
		if x <= first {
			return trail[0].alpha
		}
		for i := 1; i < len(trail); i++ {
			if a, b := trail[i-1], trail[i]; x <= b.x {
				return a.alpha + (b.alpha-a.alpha)*clamp01((x-a.x)/max(b.x-a.x, 1e-6))
			}
		}
		return trail[len(trail)-1].alpha
	}
	// A slab, a few pixels wide, is as thick as the light is at its middle,
	// and lies as far over the light's middle line as under it: where the
	// light grows thicker or thinner across it, each of its edges is off
	// by a quarter of that at most.
	thick := func(x float32) (middleY, h float32) {
		y, slope := middle.yAt(x)
		return y, min(width*float32(math.Sqrt(float64(1+slope*slope))), high)
	}
	n := min(max(int(math.Ceil(float64((last-first)*p.Scale()/3))), 1), 32)
	xa := pixelX(p, first)
	ca, ha := thick(xa)
	for i := 1; i <= n; i++ {
		xb := pixelX(p, first+(last-first)*float32(i)/float32(n))
		if xb <= xa {
			continue
		}
		cb, hb := thick(xb)
		w, h := xb-xa, (ha+hb)/2
		stops := append(a.live.stops[:0], ui.GradientStop{Color: hi.Alpha(brightness(xa)), At: 0})
		for _, s := range trail {
			if s.x > xa && s.x < xb {
				stops = append(stops, ui.GradientStop{Color: hi.Alpha(s.alpha), At: (s.x - xa) / w})
			}
		}
		stops = append(stops, ui.GradientStop{Color: hi.Alpha(brightness(xb)), At: 1})
		a.live.stops = stops
		slab(p, xa, xb, ca-h/2, cb-h/2, h, ui.LinearGradient{Angle: 90, Stops: stops})
		xa, ca, ha = xb, cb, hb
	}
}

// liveLead is how far past its head a light reaches, in its length.
const liveLead = 0.1

// liveTailSoft is how many DIPs the tail of a light comes in over, where it
// is on its band.
const liveTailSoft = 3

// liveTrail is how bright a light is along it, from its tail (0) to as far
// past its head as it reaches (1): as five strokes of a tail that fades
// laid over each other, each a fifth as bright.
var liveTrail = [...]struct{ at, alpha float32 }{
	{0, 0.12}, {0.29, 0.28}, {0.53, 0.42}, {0.71, 0.54}, {0.83, 0.63}, {0.91, 0.67}, {0.95, 0.4}, {1, 0},
}

// liveCurve is where in x a band's curve is at each fraction of its
// length, as a Path trims it.
type liveCurve struct{ x, at [liveCurveN + 1]float32 }

const liveCurveN = 24

func newLiveCurve(x0, y0, x1, y1 float32) liveCurve {
	var c liveCurve
	mid := (x0 + x1) / 2
	px, py, length := x0, y0, float32(0)
	for i := range c.x {
		t := float32(i) / liveCurveN
		u := 1 - t
		x := u*u*u*x0 + 3*u*t*mid + t*t*t*x1
		y := u*u*(u+3*t)*y0 + t*t*(3*u+t)*y1
		length += float32(math.Hypot(float64(x-px), float64(y-py)))
		c.x[i], c.at[i] = x, length
		px, py = x, y
	}
	for i := range c.at {
		c.at[i] /= max(length, 1e-6)
	}
	return c
}

// liveCurvesMax is how many curves of bands a paint keeps for the next.
const liveCurvesMax = 256

// curve is the curve of a band from (x0, y0) to (x1, y1), for the paint
// under way: the one of the last paint while the band stays there, else
// measured anew. It is the paint's to read until the paint ends.
func (s *liveState) curve(x0, y0, x1, y1 float32) *liveCurve {
	key := [4]float32{x0, y0, x1, y1}
	if c := s.curvesNext[key]; c != nil {
		return c
	}
	c := s.curves[key]
	if c == nil {
		if n := len(s.spare); n > 0 {
			c, s.spare = s.spare[n-1], s.spare[:n-1]
		} else {
			c = new(liveCurve)
		}
		*c = newLiveCurve(x0, y0, x1, y1)
	}
	if s.curvesNext == nil {
		s.curvesNext = make(map[[4]float32]*liveCurve, 32)
	}
	if len(s.curvesNext) < liveCurvesMax {
		s.curvesNext[key] = c
	}
	return c
}

// paintedCurves ends a paint: the curves of its bands are kept for the
// next, and those of the bands it did not paint are spare.
func (s *liveState) paintedCurves() {
	for key, c := range s.curves {
		if s.curvesNext[key] != c {
			s.spare = append(s.spare, c)
		}
	}
	clear(s.curves)
	s.curves, s.curvesNext = s.curvesNext, s.curves
}

// xAt is the x of the curve at a fraction of its length.
func (c *liveCurve) xAt(at float32) float32 {
	for i := 1; i < len(c.at); i++ {
		if at <= c.at[i] {
			return c.x[i-1] + (c.x[i]-c.x[i-1])*clamp01((at-c.at[i-1])/max(c.at[i]-c.at[i-1], 1e-6))
		}
	}
	return c.x[liveCurveN]
}

// liveGlowAt is how bright a light is at a place along it, from 0 to 1.
func liveGlowAt(at float32) float32 {
	for i := 1; i < len(liveTrail); i++ {
		a, b := liveTrail[i-1], liveTrail[i]
		if at <= b.at {
			return a.alpha + (b.alpha-a.alpha)*clamp01((at-a.at)/(b.at-a.at))
		}
	}
	return liveTrail[len(liveTrail)-1].alpha
}

// liveNodeCard is a name of a stage: its card, at its place. It reports
// whether the pointer is over it, and whether it was clicked.
func (a *app) liveNodeCard(c *ui.Context, col int, n *liveNode, x, w float32, lit bool) (hovered, clicked bool) {
	l := lookOf(c.Theme())
	name := liveName(col, n)
	rate := liveRate(n.up, n.down, n.open)
	color := n.color
	busy := n.rate() >= 1
	card := ui.ButtonBase(c.Key(fmt.Sprint("node", col, ":", n.name))).Absolute().Left(x).Top(n.y).Width(w).Height(liveCardH).
		Padding(0, 11).Gap(9).AlignItems(ui.Center).
		Label(dimName(liveCols[col]) + " " + name)
	hovered = card.Hovered()
	// A capsule of glass drawn with gradients, tinted in the color of the
	// node its traffic leaves by while it carries any: it reads nothing of what is
	// behind it, as the lights run under dozens of them many times a second.
	switch {
	case hovered:
		// Under the pointer, a ring of its color round it.
		applyGlassTile(card, l, innerRadius, color, true).Shadow(0, 0, 0, 1.5, color.Alpha(0.55))
	case busy:
		applyGlassTile(card, l, innerRadius, color, true)
	default:
		applyGlassTile(card, l, innerRadius, ui.Color{}, false)
	}
	if !lit {
		card.Opacity(0.45)
	}
	card.Children(func() {
		mark := color
		if !busy {
			mark = l.mute.Alpha(0.5)
		}
		// A group's own icon marks it in the dot's color: what it is for,
		// and whether it carries anything now.
		if icon := groupIcon(liveCols[col], liveKey(n)); icon != nil {
			if !busy {
				mark = l.mute.Alpha(0.85)
			}
			ui.Icon(c, icon).Size(14, 14).Shrink(0).Margin(0, -2, 0, -3).TextColor(mark)
		} else {
			dot(c, mark)
		}
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
			title := ui.Text(c, name).FontSize(12).FontWeight(600).SingleLine().TruncateMiddle()
			sub := num(c, rate).FontSize(10.5).TextColor(l.mute).SingleLine()
			if n.name == liveRest {
				title.TextColor(l.mute)
			}
			if busy {
				sub.TextColor(l.ink.Alpha(0.72))
			}
		})
	})
	return hovered, card.Clicked()
}

// liveOpen ranks, over today, what is in the name of a stage; or the
// names of the stage, for the rest of them.
func (a *app) liveOpen(col int, n *liveNode) {
	dim := liveCols[col]
	if n.name == liveRest {
		a.rank(dim, rangeToday)
		return
	}
	a.rank(drillAfter(dim), rangeToday, step{dim, n.name})
}

// liveList is the connections that carry the most now: what each asks
// for, whose it is, and the way the kernel sends it. Of a kernel that
// counts by outbound it lists the outbounds, which is all such a kernel
// tells; byOutbound is whether there are such kernels alone.
func (a *app) liveList(c *ui.Context, connected, byOutbound bool) {
	l := lookOf(c.Theme())
	s := &a.live
	var rows []collector.Flow
	for _, f := range s.flows {
		if f.Up+f.Down < 1 || len(rows) == liveRows {
			break
		}
		rows = append(rows, f)
	}
	title, none := tr("此刻最忙的连接", "Busiest connections now"), tr("没有正在传输的连接", "No connection is moving traffic")
	if byOutbound {
		title, none = tr("此刻最忙的出站", "Busiest outbounds now"), tr("没有正在传输的出站", "No outbound is moving traffic")
	}
	card(c).Gap(gapItem).Label(title).Children(func() {
		kicker(c, title)
		ui.Column(c).Height(liveRows * 30).Children(func() {
			if len(rows) == 0 {
				text := none
				if !connected {
					text = tr("等待内核运行…", "Waiting for a kernel…")
				}
				ui.Box(c).Fill().Center().Children(func() { note(c, text) })
				return
			}
			for i, f := range rows {
				// In the color of the node it leaves by, its group's icon too.
				color := a.nodeColor(l, f.Node, f.Kind == tally.Proxy)
				// An outbound is named by its node, and has no way to it.
				outbound := outboundFlow(f)
				host := displayName(store.DimHost, f.Host)
				if outbound {
					host = displayName(store.DimNode, f.Node)
				}
				ui.Row(c.Key(i)).Height(30).Padding(0, 4).Gap(gapRow).AlignItems(ui.Center).
					Label(host + " " + formatRate(f.Up+f.Down)).Children(func() {
					dot(c, color)
					ui.Text(c, host).FontSize(12).FontWeight(600).SingleLine().TruncateMiddle().Grow(5).Basis(0).MinWidth(0)
					way := displayName(store.DimGroup, f.Group) + " → " + displayName(store.DimNode, f.Node)
					if outbound {
						way = tr("按出站统计", "By outbound")
					}
					// The way: the process, its group's icon, then the names.
					ui.Row(c).Gap(5).AlignItems(ui.Center).Grow(6).Basis(0).MinWidth(0).Children(func() {
						if f.Process != "" {
							ui.Text(c, f.Process+" ·").FontSize(11).TextColor(l.mute).SingleLine().Shrink(2).MinWidth(0)
						}
						if icon := groupIcon(store.DimGroup, f.Group); icon != nil {
							ui.Icon(c, icon).Size(12, 12).Shrink(0).TextColor(color)
						}
						ui.Text(c, way).FontSize(11).TextColor(l.mute).SingleLine().Shrink(1).MinWidth(0)
					})
					num(c, "↓ "+formatRate(f.Down)).FontSize(12).FontWeight(600).Width(96).TextAlign(ui.End)
					num(c, "↑ "+formatRate(f.Up)).FontSize(11).TextColor(l.mute).Width(88).TextAlign(ui.End)
				})
			}
		})
	})
}
