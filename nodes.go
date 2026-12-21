package main

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// Color says which node traffic left by, everywhere: what went direct is
// warm sand, and each of the proxy nodes that carry most has a cool color
// of its own, which it keeps. A profile may have one node, a handful, or
// the dozens of a provider's: only the first few have a color, as more
// could not be told apart, and all the others are one cool gray, so that a
// page of many nodes stays as quiet as a page of two.

const (
	// proxySlots is how many proxy nodes have a color of their own.
	proxySlots = 5
	// nodeSlotsSetting is the store's setting of the nodes that have one, by
	// their places among the colors.
	nodeSlotsSetting = "node_slots"
	// slotsEvery is how often the nodes that carry most are read, to give
	// the colors out: they change over days, not seconds.
	slotsEvery = 30 * time.Second
	// slotsDays is how many days back the nodes that carry most are those
	// of: long enough that a quiet day does not take a node's color from it.
	slotsDays = 30
)

// nodeSlots are the proxy nodes that have a color, by their places among
// the colors: "" where a color is free.
type nodeSlots [proxySlots]string

// index is the place of a node among the colors, or -1.
func (s nodeSlots) index(node string) int {
	if node == "" {
		return -1
	}
	for i, held := range s {
		if held == node {
			return i
		}
	}
	return -1
}

// sync gives the colors out to the proxy nodes that carry most: active is
// the proxy nodes with traffic, the most first. A node that has a color
// keeps it while it is among the first of them, however their ranks change
// among themselves, so that no node changes color because another carried a
// little more today. One new among the first takes a free color, and when
// none is free, that of the node that is furthest from being among them:
// one without traffic first. A node that left the first keeps its color
// until another needs it, and has it still when it comes back.
func (s nodeSlots) sync(active []string) nodeSlots {
	rank := map[string]int{}
	var first []string
	for _, node := range active {
		if node == "" || directNode(node) || rejectNode(node) {
			continue
		}
		if _, seen := rank[node]; seen {
			continue
		}
		rank[node] = len(rank)
		if len(first) < proxySlots {
			first = append(first, node)
		}
	}
	for _, node := range first {
		if s.index(node) >= 0 {
			continue
		}
		at, far := -1, -1
		for i, held := range s {
			if held == "" {
				at = i
				break
			}
			r, ok := rank[held]
			if !ok {
				r = math.MaxInt
			}
			// Never the color of one of the first.
			if r >= proxySlots && r > far {
				at, far = i, r
			}
		}
		if at >= 0 {
			s[at] = node
		}
	}
	return s
}

// String is the slots as the store keeps them: a JSON list, as a node's
// name may hold any character.
func (s nodeSlots) String() string {
	b, _ := json.Marshal(s[:])
	return string(b)
}

// slotsOf reads the slots kept: none where nothing is kept or what is kept
// is no list, each node once.
func slotsOf(kept string) nodeSlots {
	var s nodeSlots
	var names []string
	if json.Unmarshal([]byte(kept), &names) != nil {
		return s
	}
	for i, name := range names {
		if i < proxySlots && s.index(name) < 0 && !directNode(name) && !rejectNode(name) {
			s[i] = name
		}
	}
	return s
}

// syncNodeSlots gives the colors out anew to the proxy nodes that carry
// most, and keeps who has which once that changed.
func (a *app) syncNodeSlots(active []string) {
	a.nodeSlots = a.nodeSlots.sync(active)
	kept := a.nodeSlots.String()
	if kept == a.slotsKept {
		return
	}
	a.slotsKept = kept
	if err := a.st.SetSetting(nodeSlotsSetting, kept); err != nil {
		a.settingsErr = tr("保存设置失败：", "Could not save the setting: ") + err.Error()
	}
}

// slotsDue reports whether the nodes that carry most are to be read again.
func (a *app) slotsDue(now time.Time) bool {
	since := now.Sub(a.slotsRead)
	return a.slotsRead.IsZero() || since < 0 || since >= slotsEvery
}

// directNode is whether a node is the kernel's own way out without a proxy.
func directNode(node string) bool { return strings.EqualFold(node, "DIRECT") }

// rejectNode is whether a node is one of the kernel's that drop traffic.
func rejectNode(node string) bool {
	return strings.EqualFold(node, "REJECT") || strings.EqualFold(node, "REJECT-DROP")
}

// nodeHues is the color of traffic that left by a node, proxied or not,
// and its glow: sand for what went direct, whatever the node is called;
// graphite for what was dropped; for a proxy node its own color when it has
// one, else the gray of the other proxies; and for proxied traffic of no
// node that is known, the color of proxied traffic as a whole.
func (a *app) nodeHues(l *look, node string, proxied bool) (color, hi ui.Color) {
	switch {
	case rejectNode(node):
		return l.other, l.other
	case !proxied || directNode(node):
		return l.direct, l.directHi
	case node == "":
		return l.proxy, l.proxyHi
	}
	if i := a.nodeSlots.index(node); i >= 0 {
		return l.proxyNodes[i], l.proxyNodesHi[i]
	}
	return otherHues(l)
}

// otherHues is the gray of the proxy nodes without a color of their own,
// and its glow.
func otherHues(l *look) (color, hi ui.Color) {
	return l.proxyOther, l.proxyOther.Mix(ui.RGB(255, 255, 255), 0.4)
}

// nodeColor is the color of traffic that left by a node, proxied or not.
func (a *app) nodeColor(l *look, node string, proxied bool) ui.Color {
	color, _ := a.nodeHues(l, node, proxied)
	return color
}

// nodeHighlight is the glow of the color of traffic that left by a node.
func (a *app) nodeHighlight(l *look, node string, proxied bool) ui.Color {
	_, hi := a.nodeHues(l, node, proxied)
	return hi
}

// restColor is the color of several names as one, proxied mostly or not:
// they left by more than one node, so the gray of the other proxies, or
// sand.
func restColor(l *look, proxied bool) ui.Color {
	if proxied {
		return l.proxyOther
	}
	return l.direct
}

// exitPart is the traffic that left one way: by a proxy node, by several
// proxy nodes as one, or direct.
type exitPart struct {
	name      string // as it shows
	bytes     int64
	color, hi ui.Color
	direct    bool
	nodes     int // how many nodes it is, when several as one
}

func directName() string { return tr("直连", "Direct") }

// otherProxies names several proxy nodes as one.
func otherProxies(n int) string {
	if n <= 0 {
		return tr("其他代理", "Other proxies")
	}
	return fmt.Sprintf(tr("其他 %d 个代理", "%d other proxies"), n)
}

// exitParts sorts traffic by the node it left by: proxied is the bytes each
// proxy node carried, and direct what went without one. Each node with a
// color is a part, the most first; the other proxy nodes are one part after
// them, named when it is a single node; what went direct is the last.
func (a *app) exitParts(l *look, proxied map[string]int64, direct int64) []exitPart {
	var parts []exitPart
	var rest exitPart
	var only string
	names := make([]string, 0, len(proxied))
	for node, n := range proxied {
		if n > 0 {
			names = append(names, node)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		if proxied[names[i]] != proxied[names[j]] {
			return proxied[names[i]] > proxied[names[j]]
		}
		return names[i] < names[j]
	})
	for _, node := range names {
		if node != "" && a.nodeSlots.index(node) >= 0 {
			color, hi := a.nodeHues(l, node, true)
			parts = append(parts, exitPart{name: node, bytes: proxied[node], color: color, hi: hi})
			continue
		}
		rest.bytes += proxied[node]
		rest.nodes++
		only = node
	}
	if rest.bytes > 0 {
		rest.color, rest.hi = otherHues(l)
		rest.name = otherProxies(rest.nodes)
		switch {
		case rest.nodes == 1 && only != "":
			rest.name, rest.nodes = only, 0
		case rest.nodes == 1:
			// Proxied, by a node that is not known.
			rest.name, rest.nodes = tr("代理", "Proxy"), 0
			rest.color, rest.hi = l.proxy, l.proxyHi
		}
		parts = append(parts, rest)
	}
	if direct > 0 {
		parts = append(parts, exitPart{name: directName(), bytes: direct, color: l.direct, hi: l.directHi, direct: true})
	}
	return parts
}

// exitLegend is the parts as a legend of most lines at the most: the first
// proxy nodes, the others as one, and what went direct, which is never
// left out.
func exitLegend(l *look, parts []exitPart, most int) []exitPart {
	if len(parts) <= most {
		return parts
	}
	var direct []exitPart
	if n := len(parts); n > 0 && parts[n-1].direct {
		direct, parts = parts[n-1:], parts[:n-1]
	}
	keep := max(most-len(direct)-1, 0)
	rest := exitPart{}
	rest.color, rest.hi = otherHues(l)
	for _, p := range parts[keep:] {
		rest.bytes += p.bytes
		rest.nodes += max(p.nodes, 1)
	}
	rest.name = otherProxies(rest.nodes)
	out := append(append([]exitPart(nil), parts[:keep]...), rest)
	return append(out, direct...)
}

// colorless is whether a proxy node has no color of its own: it shows in
// the gray of the other proxies.
func (a *app) colorless(node string, proxied bool) bool {
	return proxied && node != "" && !directNode(node) && !rejectNode(node) && a.nodeSlots.index(node) < 0
}

// grayShade is the gray of the other proxies in its nth shade, toward the
// ink and toward the card in turn: where several nodes without a color are
// lines of one chart, they are told apart by it, and are gray still.
func grayShade(l *look, n int) ui.Color {
	switch n {
	case 0:
		return l.proxyOther
	case 1:
		return l.proxyOther.Mix(l.ink, 0.5)
	case 2:
		return l.proxyOther.Mix(l.surface, 0.45)
	case 3:
		return l.proxyOther.Mix(l.ink, 0.75)
	}
	return l.proxyOther.Mix(l.surface, 0.65)
}
