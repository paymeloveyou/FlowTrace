package main

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtally/internal/collector"
	"flowtally/internal/store"
	"flowtally/internal/tally"
)

// addHosts books an hour of traffic this morning to n hosts, of n domains
// or of one, each with unit more bytes up, and four times that down, than
// the one before.
func addHosts(t *testing.T, a *app, n int, oneDomain bool, unit int64) {
	t.Helper()
	l := tally.Ledger{}
	at := midnight(testNow).Add(10 * time.Hour)
	for i := range n {
		host := fmt.Sprintf("h%03d.example.com", i)
		if !oneDomain {
			host = fmt.Sprintf("www.site%03d.com", i)
		}
		k := tally.Key{Hour: at.Unix(), Dims: tally.Dims{Kind: tally.Proxy, Host: host, Domain: tally.DomainOf(host),
			Node: "香港 01", Group: "🚀 节点选择", Rule: "Match", Process: "chrome.exe"}}
		l[k] = tally.Count{Upload: int64(i+1) * unit, Download: int64(i+1) * unit * 4, Conns: 1}
	}
	if err := a.st.Write(`pipe:Sparkle\mihomo`, l); err != nil {
		t.Fatal(err)
	}
}

// restTile finds, in the treemap shown, the tile of the names of a kind too
// small to stand apart, by its label.
func restTile(tt *ui.Tester, m *mapData) (label string, ok bool) {
	for k := range m.kinds {
		items := m.kinds[k]
		sum, n := m.rest[k].Bytes, m.rest[k].Rest
		for i := len(items); i >= 0; i-- {
			if i < len(items) {
				sum += items[i].Bytes
				n++
			}
			label = fmt.Sprintf("其他 %d 个 %s", n, formatBytes(sum))
			if _, ok := tt.Find(label); n > 0 && ok {
				return label, true
			}
		}
	}
	return "", false
}

func TestRankingSearch(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	// Every host, without choosing a domain first.
	if err := tt.Click("主机名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.by() != store.DimHost || !tt.HasText("rr3---sn-abc.googlevideo.com") || !tt.HasText("d.pcs.baidu.com") || !tt.HasText("共 7 个主机名，前 3 个占 "+formatShare(a.list.found[0].Bytes()+a.list.found[1].Bytes()+a.list.found[2].Bytes(), a.list.total.Bytes())) {
		t.Errorf("by %v: %q", a.by(), tt.Texts())
	}
	snapshot(t, tt, "rank-host")

	// A search narrows them, whatever the case, and adds up what it finds.
	if err := tt.Click("搜索主机名"); err != nil {
		t.Fatal(err)
	}
	tt.Type("GOOGLE")
	tt.Frame()
	tt.Frame()
	li := a.listed()
	if len(li.found) != 1 || li.found[0].Name != "rr3---sn-abc.googlevideo.com" {
		t.Fatalf("found %+v", li.found)
	}
	if tt.HasText("d.pcs.baidu.com") || !tt.HasText("rr3---sn-abc.googlevideo.com") || !hasTextContaining(tt, "1 个主机名含“GOOGLE”，占这段时间的") {
		t.Errorf("searching: %q", tt.Texts())
	}
	if !tt.HasText(formatBytes(li.total.Bytes())) || li.proxied != li.total.Bytes() {
		t.Errorf("the sum of what was found, %s, is not shown: %q", formatBytes(li.total.Bytes()), tt.Texts())
	}
	snapshot(t, tt, "rank-search")

	// Nothing found says so.
	tt.Type("zzz")
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "没有名称里含“GOOGLEzzz”的主机名") || !tt.HasText("没有匹配的名称") {
		t.Errorf("nothing found: %q", tt.Texts())
	}

	// Escape clears the search, and Ctrl+F returns to it.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if a.query != "" || !tt.HasText("d.pcs.baidu.com") {
		t.Errorf("after Escape, searching %q: %q", a.query, tt.Texts())
	}
	tt.Move(10, 700)
	tt.ClickAt(10, 700)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Frame()
	tt.Type("bili")
	tt.Frame()
	if a.query != "bili" || len(a.listed().found) != 1 {
		t.Errorf("after Ctrl+F, searching %q", a.query)
	}

	// Looking into what was found starts without a search.
	if err := tt.Click("www.bilibili.com"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.steps) != 1 || a.steps[0] != (step{store.DimHost, "www.bilibili.com"}) || a.query != "" || !tt.HasText("🎯 全球直连") {
		t.Errorf("steps %+v, searching %q: %q", a.steps, a.query, tt.Texts())
	}
}

func TestRankingForms(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("域名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// As a treemap: a tile for each domain, which a click looks into.
	if err := tt.Click("树图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	var video store.Row
	for _, r := range a.data.rows {
		if r.Name == "googlevideo.com" {
			video = r
		}
	}
	tile := "googlevideo.com " + formatBytes(video.Bytes())
	if _, ok := tt.Find(tile); a.form.Rank != rankMap || !ok {
		t.Fatalf("form %d, no tile %q: %q", a.form.Rank, tile, tt.Texts())
	}
	snapshot(t, tt, "rank-map")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "rank-map-dark")
	tt.SetDark(false)
	if err := tt.Click(tile); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if len(a.steps) != 1 || a.steps[0] != (step{store.DimDomain, "googlevideo.com"}) || a.by() != store.DimHost {
		t.Errorf("steps %+v, by %v", a.steps, a.by())
	}
	if err := tt.Click("返回排行"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("域名"); err != nil {
		t.Fatal(err)
	}

	// As a line each: when each was busy, read under the pointer.
	if err := tt.Click("走势"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.form.Rank != rankTrend || !hasTextContaining(tt, "最高 ") || !hasTextContaining(tt, "每一格按自己的最高点画") {
		t.Errorf("form %d: %q", a.form.Rank, tt.Texts())
	}
	snapshot(t, tt, "rank-trend")
	box, ok := tt.Find("googlevideo.com 的走势")
	if !ok {
		t.Fatal("no line of googlevideo.com")
	}
	// Three in the afternoon, of today's 24 hours.
	tt.Move(box.X+14+(box.W-28)*15/23, box.Y+60)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("12 月 7 日 15 时") || tt.HasText("12 月 7 日 05 时") {
		t.Errorf("no reading of the line: %q", tt.Texts())
	}
	snapshot(t, tt, "rank-trend-hover")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "rank-trend-dark")
	if err := tt.Click("googlevideo.com 的走势"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.steps) != 1 || a.steps[0] != (step{store.DimDomain, "googlevideo.com"}) {
		t.Errorf("steps %+v", a.steps)
	}

	// The forms chosen are kept for the next time.
	tt.Frame()
	b := newApp(a.st, a.col, a.path)
	if b.form.Rank != rankTrend {
		t.Errorf("kept %+v, chose %+v", b.form, a.form)
	}
	if got := formsOf("9,-1,1,3,2"); got != (forms{Domains: 1, Flow: 3, Spans: 2}) {
		t.Errorf("formsOf: %+v", got)
	}
}

func TestRankingManyRows(t *testing.T) {
	a, _ := newTestApp(t)
	addHosts(t, a, 150, true, 1<<10)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("主机名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// All of them are listed: the 7 of the ledger and the 150.
	if len(a.data.rows) != 157 || a.data.cut || !hasTextContaining(tt, "共 157 个主机名") {
		t.Fatalf("%d rows, cut %v: %q", len(a.data.rows), a.data.cut, tt.Texts())
	}
	// The lines of the first rows come with them; those of the last, the
	// least, once the order brings them into view.
	const least = "h000.example.com"
	if _, ok := a.data.spark[least]; ok || len(a.data.spark) != sparkRows {
		t.Fatalf("%d lines read with the rows", len(a.data.spark))
	}
	if err := tt.Click("名称"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		tt.Frame()
	}
	if line, ok := a.data.spark[least]; !ok || len(line) != 24 || line[10] == 0 {
		t.Errorf("no line of %s once in view: %v", least, line)
	}
	// And a refresh keeps them, as the rows are still in view.
	a.ask(true)
	tt.Frame()
	if _, ok := a.data.spark[least]; !ok {
		t.Errorf("the line of %s is gone after a refresh", least)
	}
	snapshot(t, tt, "rank-many")

	// Past the most that are read, the page says what is left out.
	defer func(n int) { rankLimit = n }(rankLimit)
	rankLimit = 100
	a.ask(true)
	tt.Frame()
	tt.Frame()
	if !a.data.cut || len(a.data.rows) != 100 || !hasTextContaining(tt, "流量最多的 100 个主机名") ||
		!hasTextContaining(tt, "这里只读出流量最多的 100 个主机名，其余的合计") {
		t.Errorf("cut %v, %d rows: %q", a.data.cut, len(a.data.rows), tt.Texts())
	}
	snapshot(t, tt, "rank-cut")

	// The treemap folds the names past the first into one, which lists them.
	rankLimit = 20000
	a.ask(true)
	if err := tt.Click("树图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	m := a.list.tiles
	if m == nil || m.sums[0]+m.sums[1] != a.list.total.Bytes() || len(m.kinds[0])+len(m.kinds[1]) < 157 {
		t.Fatalf("the tiles: %+v", m)
	}
	rest, ok := restTile(tt, m)
	if !ok {
		t.Fatalf("no tile of the rest: %q", tt.Texts())
	}
	// What was proxied and what was not are a block each: the two do not
	// mix, so the tiles of one are all left of, or all above, the other's
	// block.
	snapshot(t, tt, "rank-map-many")
	if err := tt.Click(rest); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.form.Rank != rankList {
		t.Errorf("form %d after a click on the rest", a.form.Rank)
	}
}

func TestOverviewForms(t *testing.T) {
	a, _ := newTestApp(t)
	// More domains than the overview shows apart.
	addHosts(t, a, 12, false, 4<<20)
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	tt.Scroll(600, 400, 0, 900)
	for range 30 {
		tt.Frame()
	}

	// The hours of the day as columns, read under the pointer.
	if err := tt.Click("柱状"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	clock, ok := tt.Find("每小时的流量")
	if a.form.Clock != clockColumns || !ok {
		t.Fatalf("form %d", a.form.Clock)
	}
	tt.Move(clock.X+clock.W*14.5/24, clock.Y+clock.H/2)
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "14 时：") {
		t.Errorf("no reading of the columns: %q", tt.Texts())
	}
	tt.Move(10, 10)
	tt.Frame()

	// The domains as a list, each with its share.
	if err := tt.Click("列表"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ov := &a.data.ov
	if a.form.Domains != domainsList || ov.domainCount != 19 || len(ov.domains) != 19 || !tt.HasText("其他 10 个") ||
		!tt.HasText(formatShare(ov.domains[0].Bytes(), a.data.ov.period.All().Bytes()-a.data.ov.period.Unattributed.Bytes())) {
		t.Errorf("form %d, %d domains: %q", a.form.Domains, ov.domainCount, tt.Texts())
	}
	snapshot(t, tt, "overview-forms")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "overview-forms-dark")
	tt.SetDark(false)

	// The rest, in the list or in the treemap, ranks all the domains; as
	// the card's button does.
	var listed int64
	for _, d := range ov.domains[listDomains:] {
		listed += d.Bytes()
	}
	for _, form := range []string{"列表", "树图"} {
		a.page = pageOverview
		tt.Frame()
		tt.Scroll(600, 400, 0, 900)
		for range 30 {
			tt.Frame()
		}
		if err := tt.Click(form); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
		rest := "其他 10 个 " + formatBytes(listed)
		if form == "树图" {
			ov := &a.data.ov
			var ok bool
			if rest, ok = restTile(tt, mapOf(store.DimDomain, ov.domains, ov.domainRest, ov.domainRestN)); !ok {
				t.Fatalf("no tile of the rest: %q", tt.Texts())
			}
		}
		if err := tt.Click(rest); err != nil {
			t.Fatalf("%s: %v", form, err)
		}
		tt.Frame()
		if a.page != pageRank || len(a.steps) != 0 || a.by() != store.DimDomain || len(a.data.rows) != 19 {
			t.Errorf("%s: page %q, steps %+v, by %v, %d rows", form, a.page, a.steps, a.by(), len(a.data.rows))
		}
	}
	a.page = pageOverview
	tt.Frame()
	tt.Scroll(600, 400, 0, 900)
	for range 30 {
		tt.Frame()
	}
	if err := tt.Click("域名：查看全部"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.page != pageRank || len(a.steps) != 0 || a.by() != store.DimDomain {
		t.Errorf("page %q, steps %+v, by %v", a.page, a.steps, a.by())
	}
}

func TestFlowPairs(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("累计"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	choose := func(pair string) {
		t.Helper()
		if err := tt.Click("流向的两端"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click(pair); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			tt.Frame()
		}
	}

	// How the rules sort traffic into groups.
	choose("规则 → 策略组")
	m := buildFlow(a.data.flow.links)
	if a.form.Flow != 1 || a.data.flow.from != store.DimRule || a.data.flow.to != store.DimGroup || len(m.left) != 5 || len(m.right) != 5 {
		t.Fatalf("flow %d, %v to %v: %d to %d", a.form.Flow, a.data.flow.from, a.data.flow.to, len(m.left), len(m.right))
	}
	if !hasTextContaining(tt, "最宽的一条：GeoSite(cn) → 🎯 全球直连") {
		t.Errorf("headline: %q", tt.Texts())
	}
	snapshot(t, tt, "flow-rules")
	box, ok := tt.Find("规则到策略组的流量")
	if !ok {
		t.Fatal("no flow")
	}
	// A rule, on the left, ranks its domains.
	x0, _, top, h := flowGeom(ui.Rect{W: box.W, H: box.H})
	layoutFlow(m.left, m.right, m.links, top, h, 18)
	tt.Move(box.X+x0+5, box.Y+m.left[0].Y+m.left[0].H/2)
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "GeoSite(cn)：") || !hasTextContaining(tt, "去往 1 个策略组") {
		t.Errorf("hover: %q", tt.Texts())
	}
	tt.ClickAt(box.X+x0+5, box.Y+m.left[0].Y+m.left[0].H/2)
	tt.Frame()
	if a.page != pageRank || len(a.steps) != 1 || a.steps[0] != (step{store.DimRule, "GeoSite(cn)"}) || a.by() != store.DimDomain {
		t.Errorf("page %q, steps %+v, by %v", a.page, a.steps, a.by())
	}

	// Which nodes the sites left by: a site ranks its hosts.
	a.page = pageFlow
	tt.Frame()
	choose("域名 → 节点")
	m = buildFlow(a.data.flow.links)
	if a.data.flow.from != store.DimDomain || len(m.left) != 7 || len(m.right) != 3 {
		t.Fatalf("%v to %v: %d to %d", a.data.flow.from, a.data.flow.to, len(m.left), len(m.right))
	}
	snapshot(t, tt, "flow-domains")
	box, _ = tt.Find("域名到节点的流量")
	x0, _, top, h = flowGeom(ui.Rect{W: box.W, H: box.H})
	layoutFlow(m.left, m.right, m.links, top, h, 18)
	tt.ClickAt(box.X+x0+5, box.Y+m.left[0].Y+m.left[0].H/2)
	tt.Frame()
	if a.page != pageRank || len(a.steps) != 1 || a.steps[0].Dim != store.DimDomain || a.by() != store.DimHost {
		t.Errorf("page %q, steps %+v, by %v", a.page, a.steps, a.by())
	}

	// By program, with a word on why programs may have no names.
	a.page = pageFlow
	tt.Frame()
	choose("进程 → 节点")
	if !hasTextContaining(tt, "按进程统计尚未开启") || !tt.HasText("进程 → 节点 · 今天") {
		t.Errorf("by program: %q", tt.Texts())
	}
	snapshot(t, tt, "flow-process")
}

func TestHistorySpans(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Scroll(600, 400, 0, 900)
	for range 30 {
		tt.Frame()
	}
	// Month by month: the ledger began in November.
	spans, _ := a.spans()
	if len(spans) != 6 || !spans[5].lit || spans[3].recorded || !spans[4].recorded || !hasTextContaining(tt, "本月 ") || !hasTextContaining(tt, "，上月 ") {
		t.Errorf("months %+v: %q", spans, tt.Texts())
	}

	// Week by week: this week, a Monday, and the two before it.
	if err := tt.Click("按周"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	spans, _ = a.spans()
	var days int64
	for _, d := range a.data.hist.days {
		days += d.All().Bytes()
	}
	var weeks int64
	for _, s := range spans {
		weeks += s.proxy + s.dir
	}
	if a.form.Spans != spansWeeks || len(spans) != spanWeeks || spans[11].label != "12/7" || spans[9].label != "11/23" ||
		spans[8].recorded || !spans[9].recorded || weeks != days || !hasTextContaining(tt, "本周 ") {
		t.Errorf("weeks %+v, %d of %d: %q", spans, weeks, days, tt.Texts())
	}
	snapshot(t, tt, "history-weeks")

	// An average day of the week: today, a Monday, is not over, and the
	// one Monday before it on record is the average.
	if err := tt.Click("星期几"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	spans, _ = a.spans()
	monday, err := a.st.Totals(store.Filter{From: midnight(testNow).AddDate(0, 0, -7), To: midnight(testNow).AddDate(0, 0, -6)})
	if err != nil {
		t.Fatal(err)
	}
	want := monday.All().Bytes()
	if len(spans) != 7 || spans[0].label != "周一" || !spans[0].lit || spans[6].label != "周日" ||
		abs(spans[0].proxy+spans[0].dir-want) > 2 || !hasTextContaining(tt, "最多，平均 ") {
		t.Errorf("weekdays %+v, an average Monday %d: %q", spans, want, tt.Texts())
	}
	snapshot(t, tt, "history-weekdays")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "history-weekdays-dark")
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// TestFlowPeers checks that a name of a flow knows how many names of the
// other side it has traffic with, the rest folded into one among them.
func TestFlowPeers(t *testing.T) {
	var links []store.Link
	for i := range 10 {
		links = append(links, store.Link{From: fmt.Sprintf("d%d", i), To: "A", Amount: store.Amount{Download: int64(100 - i)}})
	}
	links = append(links, store.Link{From: "d9", To: "B", Amount: store.Amount{Download: 1}})
	m := buildFlow(links)
	if len(m.left) != flowSide || len(m.right) != 2 {
		t.Fatalf("%d to %d", len(m.left), len(m.right))
	}
	rest := m.left[flowSide-1]
	if rest.Name != otherName || rest.Peers != 2 || m.left[0].Peers != 1 || m.right[0].Peers != 10 || m.right[1].Peers != 1 {
		t.Errorf("the rest %+v, the first %+v, the right %+v", rest, m.left[0], m.right)
	}
	if got := flowHeadline(m, flowPair{store.DimDomain, store.DimNode}, -1, -1, 0); got != "A：955 B，来自 10 个域名" {
		t.Errorf("headline %q", got)
	}
}

// The flow of this moment: what the open connections ask for, the groups
// their rules chose and the nodes those leave by, with what each carries.
func TestFlowLive(t *testing.T) {
	a, back := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.form.FlowView != flowLive || !tt.HasText("实时 · 域名 → 策略组 → 节点") {
		t.Fatalf("view %d: %q", a.form.FlowView, tt.Texts())
	}
	s := &a.live
	// Six domains, four groups and three nodes; what is booked to no one
	// is on no way.
	if len(s.nodes[0]) != 6 || len(s.nodes[1]) != 4 || len(s.nodes[2]) != 3 || len(s.flows) != 6 {
		t.Fatalf("%d domains, %d groups, %d nodes of %d flows", len(s.nodes[0]), len(s.nodes[1]), len(s.nodes[2]), len(s.flows))
	}
	if s.open != 14 || s.active != 10 || !tt.HasText("14 条连接，10 条在传输") {
		t.Errorf("%d open, %d active: %q", s.open, s.active, tt.Texts())
	}
	down, up := 1.1*(1<<20)+(240+180+60)*1024, float64((24+8+6+12)<<10)
	if !tt.HasText("此刻 ↓ " + formatRate(down) + "  ↑ " + formatRate(up)) {
		t.Errorf("the rate of the moment: %q", tt.Texts())
	}
	// The node both proxied groups leave by carries both.
	hk := s.nodes[2]["香港 01"]
	if hk == nil || hk.open != 7 || !hk.proxy() || math.Abs(hk.down-(1.1*(1<<20)+180<<10)) > 1 {
		t.Errorf("香港 01: %+v", hk)
	}
	// The busiest are first; one that idles says so.
	if s.nodes[0]["googlevideo.com"].place != 0 || s.nodes[0]["baidu.com"].place < 3 || !tt.HasText("2 条连接，空闲") {
		t.Errorf("places: googlevideo %d, baidu %d: %q", s.nodes[0]["googlevideo.com"].place, s.nodes[0]["baidu.com"].place, tt.Texts())
	}
	// And the connections that carry the most are listed, with their way.
	if !tt.HasText("rr3---sn-abc.googlevideo.com") || !tt.HasText("chrome.exe · 📺 流媒体 → 香港 01") || tt.HasText("d.pcs.baidu.com") {
		t.Errorf("the busiest connections: %q", tt.Texts())
	}
	snapshot(t, tt, "flow-live")
	// The lights have run on.
	if len(s.phase) == 0 {
		t.Error("no light ran along a band")
	}
	tt.Advance(700 * time.Millisecond)
	capture(t, tt, "flow-live-later")
	tt.SetDark(true)
	tt.Frame()
	capture(t, tt, "flow-live-dark")
	tt.SetDark(false)

	// Under the pointer, a name says what it carries, and the ways through
	// it stand out.
	box, ok := tt.Find("节点 香港 01")
	if !ok {
		t.Fatal("no card of 香港 01")
	}
	tt.Move(box.X+box.W/2, box.Y+box.H/2)
	tt.Frame()
	tt.Frame()
	if s.overCol != 2 || s.overName != "香港 01" || !hasTextContaining(tt, "香港 01：↓ ") {
		t.Errorf("over %d %q: %q", s.overCol, s.overName, tt.Texts())
	}
	capture(t, tt, "flow-live-hover")

	// A click ranks what went through it today.
	if err := tt.Click("节点 香港 01"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.page != pageRank || len(a.steps) != 1 || a.steps[0] != (step{store.DimNode, "香港 01"}) || a.rangeIndex() != rangeToday {
		t.Errorf("page %q, steps %+v, range %q", a.page, a.steps, a.rangeName)
	}

	// More names than there are places: the rest are one.
	for i := range 20 {
		host := fmt.Sprintf("www.site%02d.com", i)
		back.flows = append(back.flows, collector.Flow{Dims: tally.Dims{Kind: tally.Proxy, Host: host, Domain: host[4:],
			Node: "香港 01", Group: "🚀 节点选择", Rule: "Match"}, Down: float64(i+1) * 1024, Open: 1})
	}
	a.page = pageFlow
	tt.Advance(time.Second)
	tt.Frame()
	rest := 0
	for _, n := range s.nodes[0] {
		if n.place < 0 {
			rest++
		}
	}
	if len(s.nodes[0]) != 26 || rest == 0 || !tt.HasText(fmt.Sprintf("其他 %d 个", rest)) {
		t.Errorf("%d domains, %d without a place: %q", len(s.nodes[0]), rest, tt.Texts())
	}
	capture(t, tt, "flow-live-many")

	// When its connections close, a name stays a moment, then goes.
	back.flows = testFlows()[:1]
	tt.Advance(time.Second)
	if _, ok := s.nodes[2]["美国 02"]; !ok || !tt.HasText("刚结束") {
		t.Errorf("美国 02 is gone at once: %q", tt.Texts())
	}
	tt.Advance(liveLinger + time.Second)
	if _, ok := s.nodes[2]["美国 02"]; ok || len(s.nodes[0]) != 1 {
		t.Errorf("still %d domains after their connections closed", len(s.nodes[0]))
	}

	// Asked for less motion, nothing runs once the view is built again:
	// the bands alone tell.
	a.calm = true
	tt.Advance(time.Second)
	s.phase = map[liveBandKey]float32{}
	tt.Advance(2 * time.Second)
	if len(s.phase) != 0 {
		t.Error("lights ran with less motion asked")
	}
	capture(t, tt, "flow-live-calm")
	a.calm = false

	// With no kernel, it waits.
	back.status = nil
	a.ask(true)
	tt.Advance(liveLinger + 2*time.Second)
	if !tt.HasText("等待内核运行…") || !tt.HasText("没有内核在运行") {
		t.Errorf("without a kernel: %q", tt.Texts())
	}

	// The form chosen is kept.
	if err := tt.Click("累计"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if b := newApp(a.st, a.col, a.path); b.form.FlowView != flowTotal {
		t.Errorf("kept %+v", b.form)
	}
}

// The names of a stage keep their places while they carry alike: one takes
// the place before it only once it carries clearly more.
func TestLiveColumnKeepsPlaces(t *testing.T) {
	var s liveState
	s.nodes[0] = map[string]*liveNode{}
	add := func(name string, score float64) *liveNode {
		n := &liveNode{name: name, score: score, place: -1, order: math.MaxInt}
		s.nodes[0][name] = n
		return n
	}
	order := func() string {
		var names []string
		for _, n := range s.liveColumn(0, 6) {
			names = append(names, n.name)
		}
		return fmt.Sprint(names)
	}
	a, b := add("a", 3000), add("b", 2000)
	add("c", 10)
	for _, c := range []struct {
		do   func()
		want string
	}{
		{func() {}, "[a b c]"},
		{func() { b.score = 3500 }, "[a b c]"}, // a little more: it stays
		{func() { b.score = 5000 }, "[b a c]"}, // clearly more: it passes
		{func() { a.score = 5200 }, "[b a c]"}, // and is not passed back at once
		{func() { add("d", 1e5) }, "[d b a c]"},
	} {
		c.do()
		if got := order(); got != c.want {
			t.Errorf("%s, want %s", got, c.want)
		}
	}
}

// The lights run as they are painted, the view built for the collector's
// reads alone, twice a second: at 30 frames a second for fast lights, 20 for
// slow ones, 15 in a window behind another, none in one hidden or with less
// motion. The window of a test paints at each refresh, whatever the frames
// asked: what the lights asked for is told by s.fps.
func TestFlowLiveFrames(t *testing.T) {
	a, back := newTestApp(t)
	views := 0
	tt := ui.NewTester(func(c *ui.Context) { views++; a.view(c) }, 1060, 740)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	s := &a.live
	second := func() (built, painted int) {
		v, p := views, s.paints
		tt.Advance(time.Second)
		return views - v, s.paints - p
	}
	check := func(what string, fps float32) {
		t.Helper()
		s.fps = 0
		built, painted := second()
		if built > 3 || painted < 20 || s.fps != fps {
			t.Errorf("%s: %d views built, %d paints in a second, at %v frames a second, want %v",
				what, built, painted, s.fps, fps)
		}
	}
	// The frames follow how fast the lights run in pixels: in a wide window
	// fast ones cross far, ...
	tt.SetSize(1600, 900)
	tt.Advance(time.Second)
	check("fast lights, wide", liveFrames)
	tt.SetWindowActive(false)
	tt.Advance(100 * time.Millisecond)
	check("behind another window", liveFramesAside)
	tt.SetWindowActive(true)
	tt.Advance(100 * time.Millisecond)
	check("in front again", liveFrames)

	// ... in a narrow one not as far, and a trickle runs slower.
	tt.SetSize(1060, 740)
	tt.Advance(time.Second)
	check("fast lights, narrow", liveFramesSlow)
	back.flows = testFlows()[5:6]
	back.flows[0].Up, back.flows[0].Down = 100, 300
	tt.Advance(2 * time.Second)
	check("slow lights", liveFramesSlow)

	tt.SetWindowHidden(true)
	tt.Advance(100 * time.Millisecond)
	if built, painted := second(); built != 0 || painted != 0 {
		t.Errorf("hidden: %d views built, %d paints in a second", built, painted)
	}
	tt.SetWindowHidden(false)
	if built, painted := second(); built == 0 || painted < 20 {
		t.Errorf("shown again: %d views built, %d paints in a second", built, painted)
	}

	// With less motion the lights stop once the view is built again.
	a.calm = true
	tt.Advance(time.Second)
	phase := fmt.Sprint(s.phase)
	if built, painted := second(); built > 3 || painted > built+1 || fmt.Sprint(s.phase) != phase {
		t.Errorf("with less motion: %d views built, %d paints in a second, lights at %s from %s",
			built, painted, fmt.Sprint(s.phase), phase)
	}
}

// In the smallest window the live flow keeps its three stages, with fewer
// places and narrower cards.
func TestFlowLiveSmall(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 860, 600)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	for _, name := range []string{"域名 googlevideo.com", "策略组 📺 流媒体", "节点 香港 01"} {
		box, ok := tt.Find(name)
		if !ok || box.W < 120 || box.X+box.W > 860 {
			t.Errorf("%s: %+v, %v", name, box, ok)
		}
	}
	tt.Advance(900 * time.Millisecond)
	capture(t, tt, "flow-live-small")
}
