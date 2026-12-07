package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
	"flowtrace/internal/tally"
)

// The nodes that carry most have a color each, which they keep; the others
// are one gray, however many there are.
func TestNodeSlots(t *testing.T) {
	var none nodeSlots
	// One node, two, and five: each takes the next free color, in the order
	// of what they carry; what goes direct or is dropped takes none.
	if got := none.sync([]string{"zgo-xhttp"}); got != (nodeSlots{"zgo-xhttp"}) {
		t.Errorf("one node: %q", got)
	}
	two := none.sync([]string{"DIRECT", "zgo-xhttp", "REJECT", "rn-cdn", "", "zgo-xhttp"})
	if two != (nodeSlots{"zgo-xhttp", "rn-cdn"}) {
		t.Errorf("two nodes: %q", two)
	}
	five := two.sync([]string{"zgo-xhttp", "rn-cdn", "hk", "jp", "us"})
	if five != (nodeSlots{"zgo-xhttp", "rn-cdn", "hk", "jp", "us"}) {
		t.Errorf("five nodes: %q", five)
	}
	// They change ranks among themselves: no one changes color.
	if got := five.sync([]string{"us", "rn-cdn", "jp", "zgo-xhttp", "hk"}); got != five {
		t.Errorf("ranks changed: %q", got)
	}
	if got := two.sync([]string{"rn-cdn", "zgo-xhttp"}); got != two {
		t.Errorf("two changed ranks: %q", got)
	}
	// A provider's dozens: the first five have the colors, the others none,
	// and stay without while they are not among the first.
	var many []string
	for i := range 12 {
		many = append(many, fmt.Sprint("node-", i))
	}
	slots := none.sync(many)
	if slots != (nodeSlots{"node-0", "node-1", "node-2", "node-3", "node-4"}) {
		t.Errorf("of twelve: %q", slots)
	}
	for i, node := range many {
		if got := slots.index(node); (i < proxySlots) != (got == i) || i >= proxySlots && got != -1 {
			t.Errorf("%s has place %d", node, got)
		}
	}
	// One of them rises among the first: it takes the color of the one that
	// fell furthest, and the four that stayed keep theirs.
	risen := slots.sync([]string{"node-0", "node-9", "node-1", "node-2", "node-4", "node-5", "node-3"})
	if risen != (nodeSlots{"node-0", "node-1", "node-2", "node-9", "node-4"}) {
		t.Errorf("one rose: %q", risen)
	}
	// A node without traffic gives way before one that only fell behind.
	if got := slots.sync([]string{"node-0", "node-1", "node-2", "node-3", "new", "node-7"}); got != (nodeSlots{"node-0", "node-1", "node-2", "node-3", "new"}) {
		t.Errorf("one left: %q", got)
	}
	// A node that carries nothing lately keeps its color while no one needs
	// it, and has it when it is back; a new one takes a free color.
	quiet := two.sync([]string{"zgo-xhttp"})
	if quiet != two {
		t.Errorf("one went quiet: %q", quiet)
	}
	if got := quiet.sync([]string{"zgo-xhttp", "hk"}); got != (nodeSlots{"zgo-xhttp", "rn-cdn", "hk"}) {
		t.Errorf("a new one beside a quiet one: %q", got)
	}
	if got := none.sync(nil); got != none {
		t.Errorf("no nodes: %q", got)
	}

	// Kept as text and read again, they are the same; what is no list of
	// them is none, and a name is there once.
	odd := nodeSlots{"香港 01", `a,"b"`, "", "us"}
	if got := slotsOf(odd.String()); got != odd {
		t.Errorf("%q read as %q", odd.String(), got)
	}
	if got := slotsOf(""); got != none {
		t.Errorf("nothing kept: %q", got)
	}
	if got := slotsOf("zgo,rn"); got != none {
		t.Errorf("no list: %q", got)
	}
	if got := slotsOf(`["a","a","DIRECT","b","c","d","e","f"]`); got != (nodeSlots{"a", "", "", "b", "c"}) {
		t.Errorf("a list out of order: %q", got)
	}
}

// A node's color is its place's; what went direct is sand, whatever it left
// by; what was dropped, graphite.
func TestNodeColor(t *testing.T) {
	a, _ := newTestApp(t)
	a.nodeSlots = nodeSlots{"zgo-xhttp", "rn-cdn"}
	for _, l := range []*look{&lightLook, &darkLook} {
		for _, tc := range []struct {
			node    string
			proxied bool
			want    ui.Color
			hi      ui.Color
		}{
			{"zgo-xhttp", true, l.proxyNodes[0], l.proxyNodesHi[0]},
			{"rn-cdn", true, l.proxyNodes[1], l.proxyNodesHi[1]},
			{"hk-07", true, l.proxyOther, l.proxyOther.Mix(ui.RGB(255, 255, 255), 0.4)},
			{"DIRECT", false, l.direct, l.directHi},
			{"direct", true, l.direct, l.directHi},
			{"zgo-xhttp", false, l.direct, l.directHi},
			{"", false, l.direct, l.directHi},
			{"", true, l.proxy, l.proxyHi},
			{"REJECT", false, l.other, l.other},
			{"REJECT-DROP", true, l.other, l.other},
		} {
			if got := a.nodeColor(l, tc.node, tc.proxied); got != tc.want {
				t.Errorf("dark %v: %q, proxied %v, is %v, want %v", l.dark, tc.node, tc.proxied, got, tc.want)
			}
			if got := a.nodeHighlight(l, tc.node, tc.proxied); got != tc.hi {
				t.Errorf("dark %v: the glow of %q, proxied %v, is %v, want %v", l.dark, tc.node, tc.proxied, got, tc.hi)
			}
		}
		if a.colorless("zgo-xhttp", true) || !a.colorless("hk-07", true) || a.colorless("DIRECT", true) || a.colorless("hk-07", false) {
			t.Error("which nodes have no color")
		}
	}
}

// What left by each node, as the parts of a ring: the nodes with a color
// each, the others as one, direct last; and as a legend of a few lines.
func TestExitParts(t *testing.T) {
	a, _ := newTestApp(t)
	l := &lightLook
	a.nodeSlots = nodeSlots{"zgo-xhttp", "rn-cdn"}
	names := func(parts []exitPart) (out []string) {
		for _, p := range parts {
			out = append(out, fmt.Sprint(p.name, "=", p.bytes))
		}
		return out
	}
	same := func(got []exitPart, want ...string) bool {
		have := names(got)
		if len(have) != len(want) {
			return false
		}
		for i := range want {
			if have[i] != want[i] {
				return false
			}
		}
		return true
	}
	two := a.exitParts(l, map[string]int64{"rn-cdn": 625, "zgo-xhttp": 1130}, 261)
	if !same(two, "zgo-xhttp=1130", "rn-cdn=625", "直连=261") {
		t.Errorf("two nodes and direct: %q", names(two))
	}
	if two[0].color != l.proxyNodes[0] || two[1].color != l.proxyNodes[1] || two[2].color != l.direct || !two[2].direct {
		t.Errorf("their colors: %+v", two)
	}
	// One node without a color is named, in the gray; several are one.
	if got := a.exitParts(l, map[string]int64{"zgo-xhttp": 10, "hk": 30}, 0); !same(got, "zgo-xhttp=10", "hk=30") || got[1].color != l.proxyOther {
		t.Errorf("one without a color: %+v", got)
	}
	if got := a.exitParts(l, map[string]int64{"zgo-xhttp": 10, "hk": 30, "jp": 5, "us": 0}, 4); !same(got, "zgo-xhttp=10", "其他 2 个代理=35", "直连=4") ||
		got[1].color != l.proxyOther {
		t.Errorf("two without a color: %+v", got)
	}
	// Proxied by a node that is not known is proxied, as a whole.
	if got := a.exitParts(l, map[string]int64{"": 9}, 1); !same(got, "代理=9", "直连=1") || got[0].color != l.proxy {
		t.Errorf("no node known: %+v", got)
	}
	if got := a.exitParts(l, nil, 0); len(got) != 0 {
		t.Errorf("nothing: %+v", got)
	}

	// A provider's dozens: five arcs in their colors, one gray, and sand.
	var many []string
	proxied := map[string]int64{}
	for i := range 12 {
		many = append(many, fmt.Sprint("node-", i))
		proxied[many[i]] = int64(1200 - 100*i)
	}
	a.nodeSlots = nodeSlots{}.sync(many)
	parts := a.exitParts(l, proxied, 50)
	if !same(parts, "node-0=1200", "node-1=1100", "node-2=1000", "node-3=900", "node-4=800", "其他 7 个代理=2800", "直连=50") {
		t.Errorf("twelve nodes: %q", names(parts))
	}
	for i, p := range parts[:proxySlots] {
		if p.color != l.proxyNodes[i] {
			t.Errorf("part %d is %v", i, p.color)
		}
	}
	// The legend never has more lines than it is given, and what went
	// direct is never left out of it.
	legend := exitLegend(l, parts, ringLegend)
	if !same(legend, "node-0=1200", "node-1=1100", "node-2=1000", "其他 9 个代理=4500", "直连=50") || legend[3].color != l.proxyOther {
		t.Errorf("their legend: %q", names(legend))
	}
	if got := exitLegend(l, two, ringLegend); !same(got, "zgo-xhttp=1130", "rn-cdn=625", "直连=261") {
		t.Errorf("a legend with room: %q", names(got))
	}
}

// The window gives the colors out from the ledger, keeps who has which, and
// has them again when it opens anew.
func TestNodeSlotsKept(t *testing.T) {
	a, back := newTestApp(t)
	if a.nodeSlots != (nodeSlots{}) {
		t.Fatalf("slots before anything was read: %q", a.nodeSlots)
	}
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	// The ledger's two proxy nodes, the one that carried more first.
	want := nodeSlots{"香港 01", "美国 02"}
	if a.nodeSlots != want {
		t.Fatalf("slots %q", a.nodeSlots)
	}
	if kept, _ := a.st.Setting(nodeSlotsSetting); kept != want.String() || slotsOf(kept) != want {
		t.Errorf("kept %q", kept)
	}
	// Another window on the same ledger has them as they were kept, before
	// it read anything: the order kept, not the ledger's.
	swapped := nodeSlots{"美国 02", "香港 01"}
	if err := a.st.SetSetting(nodeSlotsSetting, swapped.String()); err != nil {
		t.Fatal(err)
	}
	b := newApp(a.st, back, a.path)
	b.now, b.inline = a.now, true
	if b.nodeSlots != swapped {
		t.Fatalf("slots read %q", b.nodeSlots)
	}
	ui.NewTester(b.view, 1060, 740).Frame()
	if b.nodeSlots != swapped {
		t.Errorf("slots after an answer %q", b.nodeSlots)
	}
	l := &lightLook
	if b.nodeColor(l, "美国 02", true) != l.proxyNodes[0] || b.nodeColor(l, "香港 01", true) != l.proxyNodes[1] {
		t.Error("the nodes are not of the colors kept")
	}

	// A node new to the ledger takes the next free color once the nodes are
	// read again, which is not at every answer.
	at := midnight(testNow).Add(9 * time.Hour).Unix()
	if err := a.st.Write(`pipe:Sparkle\mihomo`, tally.Ledger{{Hour: at, Dims: tally.Dims{Kind: tally.Proxy, Host: "x.example.net",
		Domain: "example.net", Node: "rn-cdn", Group: "🚀 节点选择", Rule: "Match"}}: {Upload: 1 << 20, Download: 1 << 20}}); err != nil {
		t.Fatal(err)
	}
	a.ask(true)
	if a.nodeSlots != want {
		t.Errorf("slots read again at once: %q", a.nodeSlots)
	}
	a.slotsRead = time.Time{}
	a.ask(true)
	if a.nodeSlots != (nodeSlots{"香港 01", "美国 02", "rn-cdn"}) {
		t.Errorf("slots with a new node: %q", a.nodeSlots)
	}
	if kept, _ := a.st.Setting(nodeSlotsSetting); slotsOf(kept) != a.nodeSlots {
		t.Errorf("kept %q", kept)
	}
}

// Every page draws a name in the color of the node it left by: the names
// carry their nodes.
func TestNodesOnPages(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	ov := &a.data.ov
	// The overview: the ring's parts are the nodes, by name.
	if len(ov.exits) != 2 || ov.exits["香港 01"] <= ov.exits["美国 02"] || ov.exits["美国 02"] <= 0 {
		t.Fatalf("exits %v", ov.exits)
	}
	if sum := ov.exits["香港 01"] + ov.exits["美国 02"]; sum != ov.period.Proxy.Bytes() {
		t.Errorf("the nodes carried %d of %d proxied", sum, ov.period.Proxy.Bytes())
	}
	for _, label := range []string{
		"出口 香港 01 " + formatBytes(ov.exits["香港 01"]),
		"出口 美国 02 " + formatBytes(ov.exits["美国 02"]),
		"出口 直连 " + formatBytes(ov.period.Direct.Bytes()+ov.period.Reject.Bytes()),
	} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("no %q in the ring's legend", label)
		}
	}
	// Its lists: a node is its own, a group the node it chose.
	for _, r := range ov.nodes {
		if r.Node != r.Name {
			t.Errorf("node %+v", r)
		}
	}
	nodes := map[string]string{}
	for _, r := range ov.groups {
		nodes[r.Name] = r.Node
	}
	if nodes["📺 流媒体"] != "香港 01" || nodes["🤖 AI 服务"] != "美国 02" || nodes["🎯 全球直连"] != "DIRECT" {
		t.Errorf("the nodes of the groups: %v", nodes)
	}
	l := &lightLook
	for _, r := range ov.groups {
		want := l.direct
		switch r.Node {
		case "香港 01":
			want = l.proxyNodes[0]
		case "美国 02":
			want = l.proxyNodes[1]
		}
		if got := a.rowColor(l, r); got != want {
			t.Errorf("%s is %v, want %v", r.Name, got, want)
		}
	}
	for _, r := range ov.domains {
		if (r.Name == "googlevideo.com" && r.Node != "香港 01") || (r.Name == "anthropic.com" && r.Node != "美国 02") ||
			(r.Name == "baidu.com" && r.Node != "DIRECT") {
			t.Errorf("domain %+v", r)
		}
	}

	// The ranking's treemap: its tiles carry their nodes, and its legend
	// names them with their shares.
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("树图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	m := a.list.tiles
	if m == nil || a.data.by != store.DimGroup {
		t.Fatalf("no treemap of the groups: by %v", a.data.by)
	}
	tiles := map[string]string{}
	for k := range m.kinds {
		for _, it := range m.kinds[k] {
			tiles[it.Key] = it.Node
			if it.Proxied != (k == 0) {
				t.Errorf("tile %+v among the kind %d", it, k)
			}
		}
	}
	if tiles["📺 流媒体"] != "香港 01" || tiles["🚀 节点选择"] != "香港 01" || tiles["🤖 AI 服务"] != "美国 02" || tiles["🎯 全球直连"] != "DIRECT" {
		t.Errorf("the nodes of the tiles: %v", tiles)
	}
	exits := m.exits()
	whole := m.whole()
	for _, label := range []string{
		"香港 01占 " + formatShare(exits["香港 01"], whole),
		"美国 02占 " + formatShare(exits["美国 02"], whole),
		"直连占 " + formatShare(m.sums[1], whole),
	} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("no %q in the treemap's legend: %q", label, tt.Texts())
		}
	}
	// A large tile says the node after its traffic.
	if !tt.HasText("→ 香港 01") {
		t.Errorf("no tile names its node: %q", tt.Texts())
	}
	snapshot(t, tt, "nodes-rank-map")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "nodes-rank-map-dark")
	tt.SetDark(false)

	// By node, the lines together are in the nodes' own colors.
	if err := tt.Click("节点"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("走势"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		tt.Frame()
	}
	if a.data.by != store.DimNode || len(a.hued) != 3 || len(a.huedColors) != 3 {
		t.Fatalf("by %v, hued %q", a.data.by, a.hued)
	}
	for i, name := range a.hued {
		want := l.direct
		switch name {
		case "香港 01":
			want = l.proxyNodes[0]
		case "美国 02":
			want = l.proxyNodes[1]
		}
		if a.huedColors[i] != want {
			t.Errorf("the line of %s is %v, want %v", name, a.huedColors[i], want)
		}
	}
	snapshot(t, tt, "nodes-rank-trend")
	// Nodes without a color of their own are lines of different grays.
	a.nodeSlots = nodeSlots{}
	tt.Frame()
	if a.huedColors[a.hueOf("香港 01")] == a.huedColors[a.hueOf("美国 02")] || a.huedColors[a.hueOf("香港 01")] != grayShade(l, 0) &&
		a.huedColors[a.hueOf("美国 02")] != grayShade(l, 0) {
		t.Errorf("the lines of nodes without a color: %v", a.huedColors)
	}
	a.nodeSlots = nodeSlots{"香港 01", "美国 02"}
	// By group they are the hues, in their places.
	if err := tt.Click("策略组"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		tt.Frame()
	}
	for i := range a.hued {
		if a.huedColors[i] != l.hues[i] {
			t.Errorf("the line of %s is %v, want hue %d", a.hued[i], a.huedColors[i], i)
		}
	}

	// The flow over a period: each end has its node, a node its own.
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("累计"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		tt.Frame()
	}
	fm := buildFlow(a.data.flow.links)
	ends := map[string]string{}
	for _, n := range append(append([]flowNode(nil), fm.left...), fm.right...) {
		ends[n.Name] = n.Node
	}
	if a.data.flow.to != store.DimNode || ends["📺 流媒体"] != "香港 01" || ends["🤖 AI 服务"] != "美国 02" || ends["🎯 全球直连"] != "DIRECT" ||
		ends["香港 01"] != "香港 01" || ends["DIRECT"] != "DIRECT" {
		t.Errorf("the nodes of the flow's ends: %v", ends)
	}
	snapshot(t, tt, "nodes-flow-total")

	// The flow of this moment: each name leaves by a node, and shows in its
	// color; a band to a node is in the node's.
	if err := tt.Click("实时"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	s := &a.live
	for _, tc := range []struct {
		col        int
		name, node string
		color      ui.Color
	}{
		{0, "googlevideo.com", "香港 01", l.proxyNodes[0]},
		{0, "anthropic.com", "美国 02", l.proxyNodes[1]},
		{0, "bilibili.com", "DIRECT", l.direct},
		{1, "📺 流媒体", "香港 01", l.proxyNodes[0]},
		{1, "🤖 AI 服务", "美国 02", l.proxyNodes[1]},
		{1, "🎯 全球直连", "DIRECT", l.direct},
		{2, "香港 01", "香港 01", l.proxyNodes[0]},
		{2, "美国 02", "美国 02", l.proxyNodes[1]},
		{2, "DIRECT", "DIRECT", l.direct},
	} {
		n := s.nodes[tc.col][tc.name]
		if n == nil || n.via != tc.node || n.color != tc.color {
			t.Errorf("%s of stage %d: %+v, want the node %q in %v", tc.name, tc.col, n, tc.node, tc.color)
		}
	}
	snapshot(t, tt, "nodes-flow-live")
}

// A name that leaves by two nodes at once shows in the color of the one
// that carries more of it, and keeps it once its connections closed.
func TestLiveNodeVia(t *testing.T) {
	n := &liveNode{name: "x"}
	add := func(node string, rate float64, open int, proxied bool) {
		n.up += rate
		n.open += open
		if proxied {
			n.proxied += rate
			n.openProx += open
		}
		n.exit(liveExit{node: node, rate: rate, open: open, proxied: proxied})
	}
	add("rn-cdn", 100, 1, true)
	add("zgo-xhttp", 300, 1, true)
	add("rn-cdn", 150, 1, true)
	add("DIRECT", 400, 2, false)
	n.settle()
	// Most of it is proxied, 550 of 950: of the proxy nodes, the busier.
	if n.via != "zgo-xhttp" || !n.viaProxied || len(n.exits) != 3 {
		t.Errorf("via %q, proxied %v, exits %+v", n.via, n.viaProxied, n.exits)
	}
	add("DIRECT", 400, 0, false)
	n.settle()
	if n.via != "DIRECT" || n.viaProxied {
		t.Errorf("mostly direct: via %q, proxied %v", n.via, n.viaProxied)
	}
	// Nothing moves: by the connections open.
	idle := &liveNode{name: "y", open: 3, openProx: 3}
	idle.exit(liveExit{node: "a", open: 1, proxied: true})
	idle.exit(liveExit{node: "b", open: 2, proxied: true})
	idle.settle()
	if idle.via != "b" || !idle.viaProxied {
		t.Errorf("idle: via %q", idle.via)
	}
	// Its connections closed: the node it had.
	idle.open, idle.openProx, idle.exits = 0, 0, idle.exits[:0]
	idle.settle()
	if idle.via != "b" || !idle.viaProxied {
		t.Errorf("closed: via %q, proxied %v", idle.via, idle.viaProxied)
	}
}
