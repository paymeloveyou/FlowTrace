package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/store"
	"flowtrace/internal/tally"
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
	if len(a.steps) != 1 || a.steps[0] != (step{store.DimHost, "www.bilibili.com"}) || a.query != "" || !tt.HasText("全球直连") {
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
	// A click expands the domain in place into its hosts, keeping siblings around it.
	if err := tt.Click(tile); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(expandOpenSettle + 50*time.Millisecond)
	tt.Frame()
	if a.mapExp.depth() != 1 || len(a.steps) != 0 || !tt.HasText("rr3---sn-abc.googlevideo.com") {
		t.Errorf("expanded: depth=%d steps=%+v texts=%q", a.mapExp.depth(), a.steps, tt.Texts())
	}
	// The container has no button to the page of the domain: a click on its
	// bar collapses it, and the page stays the one it was.
	if _, ok := tt.Find("查看 googlevideo.com 的明细"); ok {
		t.Errorf("the container has a button to the page of its name: %q", tt.Texts())
	}
	if err := tt.Click("收起 googlevideo.com"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(expandCloseSettle + 50*time.Millisecond)
	tt.Frame()
	if a.mapExp.active() || len(a.steps) != 0 || a.by() != store.DimDomain {
		t.Errorf("collapsed: expanded %+v, steps %+v, by %v", a.mapExp.frames, a.steps, a.by())
	}

	// As a line each: when each was busy, read under the pointer.
	if err := tt.Click("走势"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.form.Rank != rankTrend || !hasTextContaining(tt, "最高 ") || !hasTextContaining(tt, "各按自己的最高点画") {
		t.Errorf("form %d: %q", a.form.Rank, tt.Texts())
	}
	snapshot(t, tt, "rank-trend")

	// Above them, the first five together in one chart at one scale, each
	// in a color of its own, and the other names as one.
	if !tt.HasText("合在一起 · 同一刻度") || !tt.HasText("12 月 7 日 15 时最多：共 648 MB，其中 baidu.com 占 47%") {
		t.Errorf("together: %q", tt.Texts())
	}
	if len(a.hued) != trendHues || a.hued[0] != "baidu.com" || a.hued[1] != "googlevideo.com" {
		t.Errorf("the names with a color: %q", a.hued)
	}
	for _, entry := range []string{"baidu.com 830 MB", "googlevideo.com 500 MB", "其他 2 个 19.3 MB"} {
		if _, ok := tt.Find(entry); !ok {
			t.Errorf("no %q in the legend: %q", entry, tt.Texts())
		}
	}
	// The pointer over it reads a step: in its legend, and in every line
	// under it.
	chart, ok := tt.Find("前几个合在一起的走势")
	if !ok {
		t.Fatal("no chart of them together")
	}
	tt.Move(chart.X+56+(chart.W-56)*9/23, chart.Y+chart.H/2)
	tt.Frame()
	tt.Frame()
	if a.hotGet("trend") != 9 || !hasTextContaining(tt, "12 月 7 日 9 时：共 ") || tt.HasText("baidu.com 830 MB") {
		t.Errorf("step %d: %q", a.hotGet("trend"), tt.Texts())
	}
	if n := countText(tt, "12 月 7 日 9 时"); n < 3 {
		t.Errorf("%d lines read the step: %q", n, tt.Texts())
	}
	capture(t, tt, "rank-trend-together")
	// Over a name in the legend, its layer stands out.
	entry, ok := tt.Find("googlevideo.com 500 MB")
	if ok {
		t.Errorf("the legend still says the whole range: %+v", entry)
	}
	tt.Move(chart.X+chart.W/2, chart.Y-60)
	tt.Frame()
	tt.Frame()
	if entry, ok = tt.Find("googlevideo.com 500 MB"); !ok {
		t.Fatalf("no googlevideo.com in the legend: %q", tt.Texts())
	}
	tt.Move(entry.X+entry.W/2, entry.Y+entry.H/2)
	tt.Frame()
	tt.Frame()
	if a.hotGet("trendLayer") != 1 || a.hotGet("trend") != -1 {
		t.Errorf("layer %d, step %d", a.hotGet("trendLayer"), a.hotGet("trend"))
	}
	capture(t, tt, "rank-trend-layer")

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
	if !hasTextContaining(tt, "最宽的一条：GeoSite(cn) → 全球直连") {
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
	if err := tt.Click("按天"); err != nil {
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
		t.Errorf("weekdays() %+v, an average Monday %d: %q", spans, want, tt.Texts())
	}
	snapshot(t, tt, "history-weekdays()")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "history-weekdays()-dark")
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
	if !tt.HasText("rr3---sn-abc.googlevideo.com") || !tt.HasText("chrome.exe ·") || !tt.HasText("流媒体 → 香港 01") || tt.HasText("d.pcs.baidu.com") {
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
	// And where the lights of its bands had run goes with it.
	for key := range s.phase {
		for col, name := range [2]string{key.from, key.to} {
			if _, ok := s.nodes[key.stage+col][name]; !ok && name != liveRest {
				t.Errorf("the lights of %+v are kept after %q went", key, name)
			}
		}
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
// slow ones, 15 in a window behind another, none in one of which nothing
// shows, hidden or with less motion. The window of a test paints at each
// refresh, whatever the frames asked: what the lights asked for is told by
// s.fps.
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
	// Behind another window, where it shows, they run on, slower; ...
	tt.SetWindowActive(false)
	tt.Advance(100 * time.Millisecond)
	check("behind another window", liveFramesAside)
	// ... where nothing of it shows nothing is built or painted once the
	// window is drawn again, as the window is when that changes; ...
	unseen := true
	a.unseen = func() bool { return unseen }
	tt.Frame()
	tt.Advance(time.Second)
	phase := fmt.Sprint(s.phase)
	if built, painted := second(); built != 0 || painted != 0 || fmt.Sprint(s.phase) != phase {
		t.Errorf("nothing of the window shows: %d views built, %d paints in a second, lights at %s from %s",
			built, painted, fmt.Sprint(s.phase), phase)
	}
	// ... and when some of it shows again, they run on from where they stood.
	unseen = false
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	check("showing again", liveFramesAside)
	for key, at := range s.phase {
		if !strings.Contains(phase, fmt.Sprint(key)) || at == 0 {
			t.Errorf("the lights of %+v start anew at %v", key, at)
		}
	}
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
	phase = fmt.Sprint(s.phase)
	if built, painted := second(); built > 3 || painted > built+1 || fmt.Sprint(s.phase) != phase {
		t.Errorf("with less motion: %d views built, %d paints in a second, lights at %s from %s",
			built, painted, fmt.Sprint(s.phase), phase)
	}
}

// A name that takes another's place glides to it over frames, though the
// view is built only twice a second until it does.
func TestFlowLiveGlides(t *testing.T) {
	a, back := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(3 * time.Second)
	s := &a.live
	top, n := s.nodes[0]["googlevideo.com"], s.nodes[0]["github.com"]
	to, from := top.y, n.y
	if n.place == 0 || to >= from {
		t.Fatalf("github.com at %d, %v; googlevideo.com at %v", n.place, from, to)
	}
	back.flows[2].Down = 40 << 20
	var ys []float32
	for range 4 * 60 {
		tt.Advance(time.Second / 60)
		if len(ys) == 0 || n.y != ys[len(ys)-1] {
			ys = append(ys, n.y)
		}
		if n.y == to {
			break
		}
	}
	if n.y != to {
		t.Fatalf("github.com at %d, %v, not at the top %v", n.place, n.y, to)
	}
	// From where it was to the top, through places between.
	if len(ys) < 5 || ys[1] < from-(from-to)/2 {
		t.Errorf("from %v to %v by %v", from, to, ys)
	}

	// Where nothing of the window shows, a name takes its place at once as
	// it falls back: it does not glide there.
	a.unseen = func() bool { return true }
	back.flows[2].Down, back.flows[0].Down = 0, 400<<20
	ys = ys[:0]
	for range 8 * 60 {
		tt.Advance(time.Second / 60)
		if len(ys) == 0 || n.y != ys[len(ys)-1] {
			ys = append(ys, n.y)
		}
	}
	if n.place == 0 || len(ys) < 2 {
		t.Fatalf("github.com stays at %d, %v", n.place, ys)
	}
	for i := 1; i < len(ys); i++ {
		if d := ys[i] - ys[i-1]; d < livePitch/2 && d > -livePitch/2 {
			t.Errorf("unseen, github.com glides by %v", ys)
			break
		}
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
	for _, name := range []string{"域名 googlevideo.com", "策略组 流媒体", "节点 香港 01"} {
		box, ok := tt.Find(name)
		if !ok || box.W < 120 || box.X+box.W > 860 {
			t.Errorf("%s: %+v, %v", name, box, ok)
		}
	}
	tt.Advance(900 * time.Millisecond)
	capture(t, tt, "flow-live-small")
}

// In a tall and wide window the live flow is wider than the other pages,
// its cards wider, and it shows as many names apart as the height has room
// for; the stages' names stand over the cards, not far above them.
func TestFlowLiveTall(t *testing.T) {
	a, back := newTestApp(t)
	back.flows = nil
	for i := range 30 {
		host := fmt.Sprintf("www.site%02d.com", i)
		back.flows = append(back.flows, collector.Flow{Dims: tally.Dims{Kind: tally.Proxy, Host: host, Domain: tally.DomainOf(host),
			Node: "香港 01", Group: "🚀 节点选择"}, Down: float64((40 - i) << 10), Open: 1})
	}
	tt := ui.NewTester(a.view, 2400, 1400)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if n := countText(tt, "域名 site"); n <= 10 || n >= 30 {
		t.Errorf("%d domains apart in a tall window: %q", n, tt.Texts())
	}
	if !hasTextContaining(tt, "其他 ") {
		t.Errorf("no rest of the domains: %q", tt.Texts())
	}
	kicker, _ := tt.Find("实时 · 域名 → 策略组 → 节点")
	node, ok := tt.Find("节点 香港 01")
	if !ok || node.X+node.W-kicker.X <= contentMaxWidth || node.W <= 200 {
		t.Errorf("the flow in a wide window: kicker %+v, node %+v", kicker, node)
	}
	// One group: its stage's name is over the cards, as the domains' is.
	head, _ := tt.Find("策略组 · 1")
	first, _ := tt.Find("域名 site00.com")
	card, _ := tt.Find("此刻的流向")
	last := first
	for i := range 30 {
		if at, ok := tt.Find(fmt.Sprintf("域名 site%02d.com", i)); ok && at.Y > last.Y {
			last = at
		}
	}
	// The rest is one more, under the last of them.
	above, below := first.Y-head.Y-head.H, card.Y+card.H-last.Y-last.H-livePitch
	if above < 8 || above-below > 2 || below-above > 2 {
		t.Errorf("%v above the cards and %v below them: name %+v, card %+v", above, below, head, card)
	}
	snapshot(t, tt, "flow-live-tall")
}

// The live flow's card can have the window alone: no sidebar, no header,
// no list under it, and two buttons on it, one that keeps the window over
// the others and one that gives the card back, as Escape does.
func TestFlowLiveSolo(t *testing.T) {
	a, _ := newTestApp(t)
	var solo, pinned []bool
	a.soloWindow = func(on bool) { solo = append(solo, on) }
	a.pinWindow = func(on bool) { pinned = append(pinned, on) }
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("单独显示实时流向"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	kicker, _ := tt.Find("实时 · 域名 → 策略组 → 节点")
	if !a.solo || fmt.Sprint(solo) != "[true]" || tt.HasText("总览") || tt.HasText("此刻最忙的连接") || kicker.X > 2*pagePad+cardPad {
		t.Fatalf("alone: %v, window %v, kicker %+v: %q", a.solo, solo, kicker, tt.Texts())
	}
	snapshot(t, tt, "flow-live-solo")

	if err := tt.Click("窗口置顶"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("取消置顶"); !a.pinned || fmt.Sprint(pinned) != "[true]" || !ok {
		t.Errorf("pinned: %v, window %v", a.pinned, pinned)
	}

	// Escape gives the card back, and lets the window down.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if a.solo || a.pinned || fmt.Sprint(solo) != "[true false]" || fmt.Sprint(pinned) != "[true false]" || !tt.HasText("总览") || !tt.HasText("此刻最忙的连接") {
		t.Fatalf("given back: %v %v, window %v %v: %q", a.solo, a.pinned, solo, pinned, tt.Texts())
	}

	// A name clicked while the card is alone opens the ranking, with the
	// sidebar.
	if err := tt.Click("单独显示实时流向"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("节点 香港 01"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.solo || a.page != pageRank || !tt.HasText("总览") || fmt.Sprint(solo) != "[true false true false]" {
		t.Errorf("a name opened: solo %v on %s, window %v", a.solo, a.page, solo)
	}
}

// countText is how many of the texts shown hold part.
func countText(tt *ui.Tester, part string) int {
	n := 0
	for _, s := range tt.Texts() {
		if strings.Contains(s, part) {
			n++
		}
	}
	return n
}

// A name keeps its place in the stack, and its color, while it is among
// the first: traffic still coming in changes their ranks.
func TestHueSlots(t *testing.T) {
	first := hueSlots(nil, []string{"a", "b", "c", "d", "e"})
	for _, tc := range []struct {
		prev, names []string
		want        string
	}{
		{nil, []string{"a", "b", "c", "d", "e"}, "a b c d e"},
		// Two change ranks: none changes its place.
		{first, []string{"a", "c", "b", "d", "e"}, "a b c d e"},
		// One comes among them: it takes the place of the one that left.
		{first, []string{"f", "a", "b", "c", "e"}, "a b c f e"},
		// Fewer: those whose places are gone take the ones left.
		{first, []string{"e", "a"}, "a e"},
		{first, nil, ""},
	} {
		if got := strings.Join(hueSlots(tc.prev, tc.names), " "); got != tc.want {
			t.Errorf("hueSlots(%q, %q) = %q, want %q", tc.prev, tc.names, got, tc.want)
		}
	}
}

func TestNiceTop(t *testing.T) {
	const mb = 1 << 20
	for _, tc := range []struct{ n, want int64 }{
		{0, 1}, {1, 1}, {648 * mb, 800 * mb}, {900 * mb, 1024 * mb}, {1740 * mb, 2048 * mb}, {31 * mb, 40 * mb}, {500, 500}, {501, 600},
	} {
		if got := niceTop(tc.n); got != tc.want {
			t.Errorf("niceTop(%d) = %d, want %d", tc.n, got, tc.want)
		}
	}
}

// What is booked to no one stands among the ranking's numbers, and says
// what it is once the pointer rests on it: not in a line under the rows all
// the time, unless it is much of the whole.
func TestUnattributedHint(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	fig, ok := tt.Find("未归属 1.33 MB")
	if !ok {
		t.Fatalf("no number of what is booked to no one: %q", tt.Texts())
	}
	if hasTextContaining(tt, "两次读取之间") || hasTextContaining(tt, "不在上面的名称里") {
		t.Errorf("it is explained all the time: %q", tt.Texts())
	}
	tt.Move(fig.X+fig.W/2, fig.Y+fig.H/2)
	tt.Advance(time.Second)
	tt.Frame()
	if !hasTextContaining(tt, "两次读取之间就已经结束的连接") || !hasTextContaining(tt, "占这段时间的 ") {
		t.Errorf("no explanation under the pointer: %q", tt.Texts())
	}
	capture(t, tt, "rank-hint")
	tt.SetDark(true)
	tt.Frame()
	capture(t, tt, "rank-hint-dark")
	tt.SetDark(false)
	tt.Move(4, 4)
	tt.Frame()
	tt.Frame()

	// Much of the whole, it is said under the rows too, in short.
	a.data.totals.Unattributed.Download = a.data.totals.All().Bytes()
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "不在上面的名称里：名称加起来比合计少这么多") {
		t.Errorf("much of it goes unsaid: %q", tt.Texts())
	}
}

// TestTreemapGaps is the treemap's tiles: mapGap apart everywhere, the
// tiles along its edges at its edges, nothing over another, and each
// rounded concentrically, by no more than innerRadius.
func TestTreemapGaps(t *testing.T) {
	items := func(proxied bool, sizes ...int64) []mapItem {
		out := make([]mapItem, len(sizes))
		for i, n := range sizes {
			out[i] = mapItem{Name: fmt.Sprint(i), Bytes: n, Proxied: proxied}
		}
		return out
	}
	const w, h = 430, 232
	for _, tc := range []struct {
		name         string
		major, minor []mapItem
	}{
		{"one kind", items(true, 50, 30, 20, 10, 6, 4), nil},
		{"a large minor", items(true, 60, 30, 10), items(false, 40, 20, 10)},
		{"a small minor", items(true, 80, 50, 40, 30, 20, 10), items(false, 8, 4)},
	} {
		a, b := mapPlaces(tc.major, tc.minor, w, h)
		var tiles []ui.Rect
		for _, r := range append(append([]ui.Rect{}, a...), b...) {
			// The tile, half of mapGap in from its place.
			tiles = append(tiles, ui.Rect{X: r.X + mapGap/2, Y: r.Y + mapGap/2, W: r.W - mapGap, H: r.H - mapGap})
		}
		near := func(x, y float32) bool { return x-y < 0.01 && y-x < 0.01 }
		var minX, minY, maxX, maxY float32 = w, h, 0, 0
		for i, r := range tiles {
			minX, minY = min(minX, r.X), min(minY, r.Y)
			maxX, maxY = max(maxX, r.X+r.W), max(maxY, r.Y+r.H)
			for j, o := range tiles {
				if i == j {
					continue
				}
				// Apart by mapGap where they face each other, at least.
				overlapY := min(r.Y+r.H, o.Y+o.H) - max(r.Y, o.Y)
				overlapX := min(r.X+r.W, o.X+o.W) - max(r.X, o.X)
				switch {
				case overlapY > 0 && overlapX > 0:
					t.Errorf("%s: tiles %v and %v overlap", tc.name, r, o)
				case overlapY > 0 && o.X >= r.X+r.W && o.X-(r.X+r.W) < mapGap-0.01:
					t.Errorf("%s: tiles %v and %v %.2f apart, want %d", tc.name, r, o, o.X-(r.X+r.W), mapGap)
				case overlapX > 0 && o.Y >= r.Y+r.H && o.Y-(r.Y+r.H) < mapGap-0.01:
					t.Errorf("%s: tiles %v and %v %.2f apart, want %d", tc.name, r, o, o.Y-(r.Y+r.H), mapGap)
				}
				// Side by side, they are exactly mapGap apart.
				if overlapY > 0 && o.X > r.X+r.W && o.X-(r.X+r.W) < 2*mapGap && !near(o.X-(r.X+r.W), mapGap) {
					t.Errorf("%s: tiles %v and %v %.2f apart side by side, want %d", tc.name, r, o, o.X-(r.X+r.W), mapGap)
				}
			}
		}
		if !near(minX, 0) || !near(minY, 0) || !near(maxX, w) || !near(maxY, h) {
			t.Errorf("%s: the tiles reach %.1f,%.1f to %.1f,%.1f, want the edges 0,0 to %d,%d", tc.name, minX, minY, maxX, maxY, w, h)
		}
	}
	for _, tc := range []struct{ tw, th, want float32 }{
		{200, 120, innerRadius}, {40, 20, 5}, {24, 60, 6}, {8, 8, 2},
	} {
		if got := mapTileRadius(tc.tw, tc.th); got != tc.want {
			t.Errorf("mapTileRadius(%v, %v) = %v, want %v", tc.tw, tc.th, got, tc.want)
		}
	}
	// A tile that stands apart has room for its name whole.
	if mapTileArea < tileNamedW*tileNamedH || tileNamedW < 72 || tileNamedH < 28 {
		t.Errorf("a tile of %d DIPs squared stands apart, but one %dx%d is needed to name it", mapTileArea, tileNamedW, tileNamedH)
	}
}

// TestTreemapNamesRead is when a tile shows its name: whole, or cut to
// no less than the share it asks for, never to a few letters.
func TestTreemapNamesRead(t *testing.T) {
	for _, tc := range []struct {
		w, room, least float32
		want           bool
	}{
		{80, 100, 0.8, true}, {100, 100, 0.85, true}, {120, 100, 0.8, true}, {130, 100, 0.8, false},
		{300, 100, 0, true}, {40, 0, 0, false},
	} {
		if got := nameReads(tc.w, tc.room, tc.least); got != tc.want {
			t.Errorf("nameReads(%v, %v, %v) = %v, want %v", tc.w, tc.room, tc.least, got, tc.want)
		}
	}
}

// TestTreemapNoSlivers is a treemap of names of every size, laid out in a
// card's treemap: no tile of a name is too small to name, a sliver or a
// scrap, as such a name joins the rest of its kind.
func TestTreemapNoSlivers(t *testing.T) {
	m := &mapData{}
	for i := range 80 {
		for k, n := range [2]int64{int64(4000 / (i + 1) / (i + 1)), int64(900 / (i + 1))} {
			if n <= 0 {
				continue
			}
			m.kinds[k] = append(m.kinds[k], mapItem{Name: fmt.Sprint(k, i), Key: fmt.Sprint(k, i), Bytes: n, Proxied: k == 0})
			m.sums[k] += n
		}
	}
	for k := range m.rest {
		m.rest[k] = mapItem{Proxied: k == 0}
	}
	for _, size := range [][2]float32{{430, 232}, {600, 232}, {900, 420}} {
		w, h := size[0], size[1]
		per := float64(w) * float64(h) / float64(m.whole())
		tiles, rects := mapFit(m, per, 0, w, h)
		for k := range tiles {
			if len(tiles[k]) != len(rects[k]) {
				t.Fatalf("%v: %d tiles of kind %d in %d places", size, len(tiles[k]), k, len(rects[k]))
			}
			for i, r := range rects[k] {
				tw, th := r.W-mapGap, r.H-mapGap
				if tiles[k][i].Rest > 0 {
					if min(tw, th) < mapThin {
						t.Errorf("%v: the rest of kind %d is %.1f by %.1f, a sliver", size, k, tw, th)
					}
					continue
				}
				if tw < tileNamedW || th < tileNamedH {
					t.Errorf("%v: tile %q is %.1f by %.1f, less than %d by %d", size, tiles[k][i].Name, tw, th, tileNamedW, tileNamedH)
				}
			}
		}
	}
}
