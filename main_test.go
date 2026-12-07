package main

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/store"
	"flowtrace/internal/tally"
)

// fakeBackend is a collector that collects nothing.
type fakeBackend struct {
	status  []collector.Status
	manual  []collector.Manual
	process bool
	flows   []collector.Flow
}

// Flows is what the test says moves now, while a kernel runs.
func (f *fakeBackend) Flows(time.Time) []collector.Flow {
	if len(f.status) == 0 {
		return nil
	}
	return f.flows
}

// testFlows is a moment of the ledger's traffic: a video and a download
// carrying most, two that trickle, and two connections that idle.
func testFlows() []collector.Flow {
	flow := func(kind tally.Kind, host, node, group, rule, process string, up, down float64, open int) collector.Flow {
		return collector.Flow{Dims: tally.Dims{Kind: kind, Host: host, Domain: tally.DomainOf(host), Node: node, Group: group,
			Rule: rule, Process: process}, Up: up, Down: down, Open: open}
	}
	return []collector.Flow{
		flow(tally.Proxy, "rr3---sn-abc.googlevideo.com", "香港 01", "📺 流媒体", "RuleSet(youtube)", "chrome.exe", 24<<10, 1.1*(1<<20), 4),
		flow(tally.Direct, "www.bilibili.com", "DIRECT", "🎯 全球直连", "GeoSite(cn)", "chrome.exe", 8<<10, 240<<10, 3),
		flow(tally.Proxy, "github.com", "香港 01", "🚀 节点选择", "RuleSet(github)", "git.exe", 6<<10, 180<<10, 1),
		flow(tally.Proxy, "api.anthropic.com", "美国 02", "🤖 AI 服务", "RuleSet(anthropic)", "node.exe", 12<<10, 60<<10, 2),
		flow(tally.Proxy, "www.youtube.com", "香港 01", "📺 流媒体", "RuleSet(youtube)", "chrome.exe", 0, 0, 2),
		flow(tally.Direct, "d.pcs.baidu.com", "DIRECT", "🎯 全球直连", "GeoSite(cn)", "BaiduNetdisk.exe", 0, 0, 2),
		// What no one carried is no way through the kernel.
		{Dims: tally.Dims{Kind: tally.Unattributed}, Down: 900},
	}
}

func (f *fakeBackend) Flush() error               { return nil }
func (f *fakeBackend) Manual() []collector.Manual { return f.manual }

// Status is the sources the test says there are, then the controllers
// added by hand, each connected to a kernel of the kind it was added as.
func (f *fakeBackend) Status() []collector.Status {
	out := append([]collector.Status(nil), f.status...)
	for _, m := range f.manual {
		s := collector.Status{Key: collector.ManualKey(m), Kernel: collector.KernelMihomo, Version: "v1.19.34", Connected: true}
		if m.Kernel == collector.KernelSingBox {
			s.Kernel, s.Version = collector.KernelSingBox, "v1.14.8"
		}
		_, s.Name, _ = strings.Cut(s.Key, ":")
		out = append(out, s)
	}
	return out
}

// Live is five minutes of a download that swells and ebbs, and some
// uploads, a fifth of it direct.
func (f *fakeBackend) Live(now time.Time) []collector.Rate {
	out := make([]collector.Rate, 300)
	if len(f.status) == 0 {
		return out
	}
	for i := range out {
		x := float64(i)
		down := (0.5 + 0.3*math.Sin(x/23) + 0.15*math.Sin(x/5+1)) * (1 << 20)
		if i > 240 {
			down *= 1 + float64(i-240)/40
		}
		up := (0.12 + 0.06*math.Sin(x/9)) * (1 << 20)
		out[i] = collector.Rate{Down: down, Up: up, Proxy: 0.8 * (down + up), Direct: 0.2 * (down + up)}
	}
	return out
}
func (f *fakeBackend) SetManual(l []collector.Manual) { f.manual = l }
func (f *fakeBackend) ProcessTracking() bool          { return f.process }
func (f *fakeBackend) SetProcessTracking(on bool)     { f.process = on }

var testNow = time.Date(2026, 12, 7, 15, 30, 0, 0, time.Local)

// newTestApp is a window over a ledger of two weeks: video and AI through
// two nodes, domestic sites direct, and a little booked to no one.
func newTestApp(t *testing.T) (*app, *fakeBackend) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	type flow struct {
		kind              tally.Kind
		host, node, group string
		rule, process     string
		up, down          int64
	}
	flows := []flow{
		{tally.Proxy, "rr3---sn-abc.googlevideo.com", "香港 01", "📺 流媒体", "RuleSet(youtube)", "chrome.exe", 2 << 20, 180 << 20},
		{tally.Proxy, "www.youtube.com", "香港 01", "📺 流媒体", "RuleSet(youtube)", "chrome.exe", 1 << 20, 6 << 20},
		{tally.Proxy, "api.anthropic.com", "美国 02", "🤖 AI 服务", "RuleSet(anthropic)", "node.exe", 9 << 20, 14 << 20},
		{tally.Proxy, "github.com", "香港 01", "🚀 节点选择", "RuleSet(github)", "git.exe", 3 << 20, 40 << 20},
		{tally.Direct, "d.pcs.baidu.com", "DIRECT", "🎯 全球直连", "GeoSite(cn)", "BaiduNetdisk.exe", 300 << 20, 2 << 20},
		{tally.Direct, "www.bilibili.com", "DIRECT", "🎯 全球直连", "GeoSite(cn)", "chrome.exe", 1 << 20, 90 << 20},
		{tally.Direct, "192.168.1.20", "DIRECT", "🏠 私有网络", "RuleSet(private-ip)", "", 4 << 10, 9 << 10},
	}
	l := tally.Ledger{}
	today := midnight(testNow)
	for day := 0; day < 14; day++ {
		for _, hour := range []int{9, 13, 14, 15, 21} {
			at := today.AddDate(0, 0, -day).Add(time.Duration(hour) * time.Hour)
			if at.After(testNow) {
				continue
			}
			scale := int64(1 + (day*7+hour)%4)
			for _, f := range flows {
				k := tally.Key{Hour: at.Unix(), Dims: tally.Dims{Kind: f.kind, Host: f.host, Domain: tally.DomainOf(f.host),
					Node: f.node, Group: f.group, Rule: f.rule, Process: f.process}}
				l[k] = tally.Count{Upload: f.up * scale / 4, Download: f.down * scale / 4, Conns: 3 * scale}
			}
			l[tally.Key{Hour: at.Unix(), Dims: tally.Dims{Kind: tally.Unattributed}}] = tally.Count{Upload: 40 << 10, Download: 300 << 10}
		}
	}
	if err := st.Write(`pipe:Sparkle\mihomo`, l); err != nil {
		t.Fatal(err)
	}

	back := &fakeBackend{status: []collector.Status{{
		Key: `pipe:Sparkle\mihomo`, Name: "Sparkle", Local: true, Version: "v1.19.34", Connected: true,
		Open: 44, UpRate: 31 << 10, DownRate: 1.4 * (1 << 20), ProcessMode: "strict",
	}}, flows: testFlows()}
	a := newApp(st, back, path)
	a.now = func() time.Time { return testNow }
	a.inline = true
	return a, back
}

// snapshot writes the window, once its charts have drawn themselves in,
// as a PNG when FLOWTRACE_SHOTS names a directory, to look at.
func snapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	tt.Advance(drawInTime + 100*time.Millisecond)
	capture(t, tt, name)
}

// capture writes the window as it is, as snapshot does.
func capture(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("FLOWTRACE_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func hasTextContaining(tt *ui.Tester, part string) bool {
	for _, s := range tt.Texts() {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}

func TestOverview(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	for _, want := range []string{"总览", "此刻", "今天", "本月", "代理与直连 · 今天", "一天里的流量 · 今天", "流量去向 · 今天",
		"节点 · 今天", "策略组 · 今天", "Sparkle", "近 5 分钟"} {
		if !tt.HasText(want) {
			t.Errorf("no %q among %q", want, tt.Texts())
		}
	}
	// Today, at 15:30: the hours 9, 13, 14 and 15.
	today, err := a.st.Totals(store.Filter{From: midnight(testNow), To: midnight(testNow).AddDate(0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := splitBytes(today.All().Bytes()); !tt.HasText(v) {
		t.Errorf("today's total %s is not shown: %q", v, tt.Texts())
	}
	if !hasTextContaining(tt, "比昨天此时") || !hasTextContaining(tt, "最忙") || !hasTextContaining(tt, "一项占了今天的") {
		t.Errorf("the headlines: %q", tt.Texts())
	}
	snapshot(t, tt, "overview")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "overview-dark")
	tt.Scroll(600, 400, 0, 900)
	for range 30 {
		tt.Frame()
	}
	snapshot(t, tt, "overview-dark-bottom")
	tt.SetDark(false)
	tt.Frame()
	snapshot(t, tt, "overview-bottom")

	if err := tt.Click("30 天"); err != nil {
		t.Fatal(err)
	}
	if a.period != 2 || !tt.HasText("流量去向 · 近 30 天") || !hasTextContaining(tt, "平均每天") {
		t.Errorf("period %d: %q", a.period, tt.Texts())
	}

	// A cell of the treemap ranks the hosts of its domain.
	if err := tt.Click("googlevideo.com " + formatBytes(a.data.ov.domains[1].Bytes())); err != nil {
		if err := tt.Click("baidu.com " + formatBytes(a.data.ov.domains[0].Bytes())); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()
	if a.page != pageRank || len(a.steps) != 1 || a.steps[0].Dim != store.DimDomain || a.by() != store.DimHost || a.rangeName != "近 30 天" {
		t.Errorf("page %q, steps %+v, by %v, range %q", a.page, a.steps, a.by(), a.rangeName)
	}
}

func TestOverviewHovers(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	live, ok := tt.Find("最近 5 分钟的速度")
	if !ok {
		t.Fatal("no live chart")
	}
	tt.Move(live.X+live.W*0.4, live.Y+live.H/2)
	tt.Frame()
	if !tt.HasText("下载") || !hasTextContaining(tt, ":") {
		t.Errorf("no reading of the live chart: %q", tt.Texts())
	}
	snapshot(t, tt, "overview-live-hover")
	tt.Scroll(600, 400, 0, 300)
	for range 30 {
		tt.Frame()
	}
	clock, ok := tt.Find("每小时的流量")
	if !ok {
		t.Fatal("no clock")
	}
	// Two o'clock in the afternoon, at the left of the dial, low.
	cx, cy := clock.X+clock.W/2, clock.Y+clock.H/2
	ang := (14.5 / 24) * 2 * math.Pi
	tt.Move(cx+70*float32(math.Sin(ang)), cy-70*float32(math.Cos(ang)))
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "14 时：") {
		t.Errorf("no reading of the clock: %q", tt.Texts())
	}
	snapshot(t, tt, "overview-clock-hover")
}

func TestRankingAndLookingIn(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	// Groups show without the emoji they start with.
	for _, want := range []string{"策略组", "规则", "域名", "节点", "进程", "流媒体", "全球直连", "AI 服务"} {
		if !tt.HasText(want) {
			t.Errorf("no %q among %q", want, tt.Texts())
		}
	}
	snapshot(t, tt, "rank")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "rank-dark")
	tt.SetDark(false)

	// By rule, then by domain: the same traffic, sorted otherwise.
	if err := tt.Click("规则"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("RuleSet(youtube)") || tt.HasText("流媒体") {
		t.Errorf("by rule: %q", tt.Texts())
	}
	if err := tt.Click("域名"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("googlevideo.com") || !tt.HasText("baidu.com") {
		t.Errorf("by domain: %q", tt.Texts())
	}

	// Into a group: its domains, and the way back.
	if err := tt.Click("策略组"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("流媒体"); err != nil {
		t.Fatal(err)
	}
	// What is looked into is the group as the kernel names it.
	if len(a.steps) != 1 || a.steps[0] != (step{store.DimGroup, "📺 流媒体"}) {
		t.Fatalf("steps %+v", a.steps)
	}
	if !tt.HasText("googlevideo.com") || !tt.HasText("youtube.com") || tt.HasText("baidu.com") {
		t.Errorf("in the group: %q", tt.Texts())
	}
	snapshot(t, tt, "rank-group")
	if err := tt.Click("googlevideo.com"); err != nil {
		t.Fatal(err)
	}
	if len(a.steps) != 2 || !tt.HasText("rr3---sn-abc.googlevideo.com") {
		t.Errorf("in the domain: steps %+v, texts %q", a.steps, tt.Texts())
	}
	if err := tt.Click("返回排行"); err != nil {
		t.Fatal(err)
	}
	if len(a.steps) != 0 || !tt.HasText("全球直连") {
		t.Errorf("back: steps %+v, texts %q", a.steps, tt.Texts())
	}
}

func TestRangesChangeTheNumbers(t *testing.T) {
	a, _ := newTestApp(t)
	a.page = pageRank
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("节点"); err != nil {
		t.Fatal(err)
	}
	today := a.data.totals.All().Bytes()
	if today == 0 || len(a.data.bars) != 24 {
		t.Fatalf("today: %d bytes in %d bars", today, len(a.data.bars))
	}
	if !tt.HasText("香港 01") || !tt.HasText("DIRECT") {
		t.Errorf("nodes: %q", tt.Texts())
	}
	if len(a.data.spark["香港 01"]) != 24 {
		t.Errorf("the line of a row: %v", a.data.spark["香港 01"])
	}
	a.rangeName = rangeNames[range7Days]
	tt.Frame()
	if week := a.data.totals.All().Bytes(); week <= today || len(a.data.bars) != 7 {
		t.Errorf("7 days: %d bytes in %d bars; today had %d", week, len(a.data.bars), today)
	}
	a.rangeName = rangeNames[rangeAll]
	tt.Frame()
	if len(a.data.bars) != 14 {
		t.Errorf("all: %d bars, want the 14 days with traffic", len(a.data.bars))
	}
	snapshot(t, tt, "rank-node-all")
}

func TestProcessesAndSettings(t *testing.T) {
	a, back := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("排行"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("进程"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("chrome.exe") || !tt.HasText("（未识别进程）") || !hasTextContaining(tt, "按进程统计尚未开启") {
		t.Errorf("processes: %q", tt.Texts())
	}
	snapshot(t, tt, "process")
	if err := tt.Click("去开启"); err != nil {
		t.Fatal(err)
	}
	if a.page != pageSettings || !tt.HasText("按进程统计") {
		t.Fatalf("page %q, texts %q", a.page, tt.Texts())
	}
	snapshot(t, tt, "settings")
	if err := tt.Click("按进程统计"); err != nil {
		t.Fatal(err)
	}
	if !back.process {
		t.Error("the switch did not turn counting by process on")
	}

	// A controller added by hand.
	if err := tt.Click("控制器地址"); err != nil {
		t.Fatal(err)
	}
	tt.Type("192.168.1.1:9090")
	if err := tt.Click("添加"); err != nil {
		t.Fatal(err)
	}
	if len(back.manual) != 1 || back.manual[0].Addr != "192.168.1.1:9090" || a.newAddr != "" {
		t.Errorf("manual %+v, field %q", back.manual, a.newAddr)
	}
	// It is a mihomo unless said otherwise.
	if got := collector.ManualKey(back.manual[0]); got != "tcp:192.168.1.1:9090" {
		t.Errorf("added as %q", got)
	}
}

// TestSourcesOfBothKernels is the settings with a mihomo and a sing-box
// running: each says which it is, and a sing-box is added by hand, told
// from a mihomo at the same address, and removed.
func TestSourcesOfBothKernels(t *testing.T) {
	a, back := newTestApp(t)
	back.status[0].Kernel = collector.KernelMihomo
	back.status = append(back.status, collector.Status{
		Key: "singbox:127.0.0.1:29091", Name: "127.0.0.1:29091", Kernel: collector.KernelSingBox, Local: true,
		Version: "v1.14.8", Connected: true, Open: 3,
	})
	a.page = pageSettings
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	for _, want := range []string{"Sparkle", "mihomo v1.19.34", "127.0.0.1:29091", "sing-box v1.14.8", "内核类型",
		"本机自动发现，已连接，44 条连接，find-process-mode: strict", "本机自动发现，已连接，3 条连接"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("no %q among %q", want, tt.Texts())
		}
	}
	for _, wrong := range []string{"mihomo sing-box", "mihomo v1.14.8", "sing-box v1.19.34", "sing-box sing-box"} {
		if tt.HasText(wrong) {
			t.Errorf("%q among %q", wrong, tt.Texts())
		}
	}
	// What was found here is not the user's to remove.
	if hasTextContaining(tt, "移除 ") {
		t.Errorf("a source found here can be removed: %q", tt.Texts())
	}
	snapshot(t, tt, "settings-kernels")

	// At the window's least size, the kernels, the two fields and the button
	// still stand in one row, the fields wide enough to type an address in.
	tt.SetSize(860, 600)
	tt.Frame()
	row, _ := tt.Find("内核类型")
	for name, least := range map[string]float32{"内核类型": 100, "控制器地址": 150, "密钥": 150, "添加": 1} {
		r, ok := tt.Find(name)
		if !ok || r.W < least || r.X < 0 || r.X+r.W > 860 || r.Y < row.Y || r.Y+r.H > row.Y+row.H {
			t.Errorf("%s at %+v in a window 860 wide, the row at %+v", name, r, row)
		}
	}
	capture(t, tt, "settings-kernels-narrow")
	tt.SetSize(1060, 740)
	tt.Frame()

	add := func(kernel, addr, secret string) {
		t.Helper()
		for _, step := range []struct{ click, typed string }{{kernel, ""}, {"控制器地址", addr}, {"密钥", secret}, {"添加", ""}} {
			if err := tt.Click(step.click); err != nil {
				t.Fatal(err)
			}
			tt.Type(step.typed)
		}
		tt.Frame()
	}
	// A mihomo until the other kernel is chosen.
	if a.newKernel != 0 {
		t.Fatalf("the kernel chosen at first: %d", a.newKernel)
	}
	singbox := collector.Manual{Kernel: collector.KernelSingBox, Addr: "192.168.1.2:9090", Secret: "s3cret"}
	add("sing-box", singbox.Addr, singbox.Secret)
	if len(back.manual) != 1 || back.manual[0] != singbox {
		t.Fatalf("manual %+v, want %+v", back.manual, singbox)
	}
	// The fields are empty for the next, of the same kernel.
	if a.newAddr != "" || a.newSecret != "" || a.newKernel != 1 || a.settingsErr != "" {
		t.Errorf("after adding: address %q, secret %q, kernel %d, error %q", a.newAddr, a.newSecret, a.newKernel, a.settingsErr)
	}
	if _, ok := tt.Find("移除 sing-box 192.168.1.2:9090"); !ok {
		t.Errorf("the source added does not show: %q", tt.Texts())
	}
	snapshot(t, tt, "settings-kernels-added")

	// The same kernel at the same address, however written, is the same
	// source; so is one found here.
	add("sing-box", "http://192.168.1.2:9090/", "")
	if len(back.manual) != 1 || !tt.HasText("这个地址已经添加过了。") {
		t.Errorf("added twice: %+v, %q", back.manual, tt.Texts())
	}
	a.newAddr = ""
	add("sing-box", "127.0.0.1:29091", "")
	if len(back.manual) != 1 || !hasTextContaining(tt, "已经在本机自动发现") {
		t.Errorf("added what was found here: %+v, %q", back.manual, tt.Texts())
	}
	a.newAddr = ""
	// A mihomo there is another.
	mihomo := collector.Manual{Kernel: collector.KernelMihomo, Addr: singbox.Addr}
	add("mihomo", mihomo.Addr, "")
	if len(back.manual) != 2 || back.manual[1] != mihomo || a.settingsErr != "" {
		t.Fatalf("manual %+v, error %q", back.manual, a.settingsErr)
	}
	snapshot(t, tt, "settings-kernels-both")

	// The page left and come back to keeps the kernel chosen.
	a.newKernel = 1
	a.page = pageOverview
	tt.Frame()
	tt.Frame()
	a.page = pageSettings
	tt.Frame()
	tt.Frame()
	if a.newKernel != 1 {
		t.Errorf("the kernel chosen after coming back: %d", a.newKernel)
	}

	// Each of the two rows of that address has a button of its own:
	// removing the sing-box leaves the mihomo, and removing that leaves
	// none.
	for _, step := range []struct {
		click string
		left  []collector.Manual
	}{{"移除 sing-box 192.168.1.2:9090", []collector.Manual{mihomo}}, {"移除 192.168.1.2:9090", nil}} {
		if err := tt.Click(step.click); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
		if len(back.manual) != len(step.left) || (len(step.left) == 1 && back.manual[0] != step.left[0]) {
			t.Fatalf("after %s: manual %+v, want %+v", step.click, back.manual, step.left)
		}
	}
	if hasTextContaining(tt, "移除 ") || tt.HasText("192.168.1.2:9090") {
		t.Errorf("the sources removed still show: %q", tt.Texts())
	}
	if !tt.HasText("mihomo v1.19.34") || !tt.HasText("sing-box v1.14.8") {
		t.Errorf("the sources found here are gone: %q", tt.Texts())
	}
}

func TestHistory(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// The 14 days of the ledger, chosen as the days since the first.
	if !hasTextContaining(tt, "已选 11 月 24 日至 12 月 7 日，14 天") {
		t.Errorf("the days chosen: %q", tt.Texts())
	}
	all := a.chosenTotals(a.selection())
	if v, _ := splitBytes(all.All().Bytes()); !tt.HasText(v) {
		t.Errorf("their total %s: %q", v, tt.Texts())
	}
	snapshot(t, tt, "history")

	// A drag over the calendar chooses days: here, the 3rd to the 5th of
	// December, a Thursday to a Saturday of the last week but one.
	grid, ok := tt.Find("每天的流量日历")
	if !ok {
		t.Fatal("no calendar")
	}
	cell := min((grid.W-26)/historyWeeks, 30)
	at := func(col, row int) (float32, float32) {
		return grid.X + 26 + (float32(col)+0.4)*cell, grid.Y + 20 + (float32(row)+0.4)*cell
	}
	x0, y0 := at(historyWeeks-2, 3)
	x1, y1 := at(historyWeeks-2, 5)
	tt.Press(x0, y0)
	tt.Frame()
	tt.Move(x1, y1)
	tt.Frame()
	tt.Release(x1, y1)
	tt.Frame()
	tt.Move(10, 10)
	tt.Frame()
	from, to := a.selection()
	if from.Format("01-02") != "12-03" || to.Format("01-02") != "12-05" {
		t.Errorf("chose %s to %s", from, to)
	}
	if !hasTextContaining(tt, "已选 12 月 3 日至 12 月 5 日，3 天") {
		t.Errorf("after the drag: %q", tt.Texts())
	}
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "history-dark")

	if err := tt.Click("在排行里查看这些日子"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.page != pageRank || a.rangeIndex() != rangeCustom || a.customFrom.Format("01-02") != "12-03" {
		t.Errorf("page %q, range %q from %s", a.page, a.rangeName, a.customFrom)
	}
}

func TestFlow(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	// Over a period, not of this moment.
	if err := tt.Click("累计"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	m := buildFlow(a.data.flow.links)
	if len(m.left) != 5 || len(m.right) != 3 || m.total == 0 {
		t.Fatalf("flow: %+v", m)
	}
	if !hasTextContaining(tt, "直连；代理流量有") {
		t.Errorf("headline: %q", tt.Texts())
	}
	snapshot(t, tt, "flow")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "flow-dark")

	// The band from the streaming group to its node, under the pointer,
	// then clicked.
	box, ok := tt.Find("策略组到节点的流量")
	if !ok {
		t.Fatal("no flow")
	}
	local := ui.Rect{W: box.W, H: box.H}
	x0, x1, top, h := flowGeom(local)
	layoutFlow(m.left, m.right, m.links, top, h, 18)
	var k flowLink
	for _, l := range m.links {
		if m.left[l.From].Name == "📺 流媒体" {
			k = l
		}
	}
	mid := (x0 + 10 + x1) / 2
	y := (k.Y0+k.Y1)/2 + k.H/2
	tt.Move(box.X+mid, box.Y+y)
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "流媒体 → 香港 01") {
		t.Errorf("hover: %q", tt.Texts())
	}
	snapshot(t, tt, "flow-hover-dark")
	tt.ClickAt(box.X+mid, box.Y+y)
	tt.Frame()
	if a.page != pageRank || len(a.steps) != 2 || a.steps[1] != (step{store.DimNode, "香港 01"}) {
		t.Errorf("page %q, steps %+v", a.page, a.steps)
	}
}

func TestLiveBandHeight(t *testing.T) {
	const room = float32(liveCardH - 14)
	if h := liveBandHeight(0, 0); h != 1 {
		t.Errorf("idle height = %v, want 1", h)
	}
	if h := liveBandHeight(0.5, liveFull); h != 1 {
		t.Errorf("sub-byte height = %v, want 1", h)
	}
	// Strictly increasing across orders of magnitude under the default floor.
	rates := []float64{100, 1 << 10, 10 << 10, 128 << 10, 1 << 20, 10 << 20, liveFull}
	prev := float32(0)
	for _, r := range rates {
		h := liveBandHeight(r, 0)
		if h < 2 || h > room {
			t.Errorf("rate %.0f: height %v out of [2, %v]", r, h, room)
		}
		if h <= prev {
			t.Errorf("rate %.0f: height %v not greater than previous %v", r, h, prev)
		}
		prev = h
	}
	// Moderate 128 KB/s stays well below full room, while liveFull fills it.
	if h := liveBandHeight(128<<10, 0); h > room*0.5 {
		t.Errorf("128 KB/s height = %.1f, want <= %.1f", h, room*0.5)
	}
	if h := liveBandHeight(liveFull, 0); h != room {
		t.Errorf("liveFull height = %v, want %v", h, room)
	}
	// A burst above liveFull expands the top without collapsing medium traffic.
	big := float64(50 << 20)
	if h := liveBandHeight(big, big); h != room {
		t.Errorf("50 MB/s at 50 MB/s top = %v, want %v", h, room)
	}
	if h := liveBandHeight(1<<20, big); h < 12 || h >= room {
		t.Errorf("1 MB/s under 50 MB/s top = %.1f, want visible mid-band", h)
	}
}

func TestFormat(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.00 KB", 1536: "1.50 KB", 10 << 20: "10.0 MB",
		477 << 30: "477 GB", 1 << 40: "1.00 TB", 5000 << 40: "5000 TB",
	} {
		if got := formatBytes(n); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", n, got, want)
		}
	}
	for key, want := range map[string]string{
		`pipe:Sparkle\mihomo`:     "Sparkle",
		`pipe:verge-mihomo`:       "verge-mihomo",
		`pipe:Hiddify\sing-box`:   "Hiddify",
		`pipe:singbox/NekoBox`:    "NekoBox",
		"pipe:sing-box":           "sing-box",
		"tcp:192.168.1.1:9090":    "192.168.1.1:9090",
		"singbox:127.0.0.1:29091": "sing-box 127.0.0.1:29091",
		"elsewhere":               "elsewhere",
	} {
		if got := sourceLabel(key); got != want {
			t.Errorf("sourceLabel(%q) = %q, want %q", key, got, want)
		}
	}
	// A mihomo and a sing-box at one address are two sources, and two names
	// among the sources to choose from.
	if sourceLabel("tcp:127.0.0.1:9090") == sourceLabel("singbox:127.0.0.1:9090") {
		t.Error("the two kernels at one address have one label")
	}
	for s, want := range map[collector.Status]string{
		{Version: "v1.19.34"}: "mihomo v1.19.34",
		{Kernel: collector.KernelMihomo, Version: "v1.19.34"}: "mihomo v1.19.34",
		{Kernel: collector.KernelSingBox, Version: "v1.14.8"}: "sing-box v1.14.8",
		// Before it has answered.
		{Kernel: collector.KernelSingBox}: "sing-box",
		{}:                                "",
	} {
		if got := kernelVersion(s); got != want {
			t.Errorf("kernelVersion(%+v) = %q, want %q", s, got, want)
		}
	}
	from, to, hourly := spanOf(rangeLastMonth, testNow, time.Time{}, time.Time{}, time.Time{})
	if from.Format("2006-01-02") != "2026-11-01" || to.Format("2006-01-02") != "2026-12-01" || hourly {
		t.Errorf("last month: %s to %s", from, to)
	}
}

// TestGlassControls goes through the controls of glass: the menu of
// ranges, the dates of a range of the user's own, and a window whose
// title bar the view draws under.
func TestGlassControls(t *testing.T) {
	a, _ := newTestApp(t)
	a.page = pageRank
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("时间范围"); err != nil {
		t.Fatal(err)
	}
	for _, name := range rangeNames {
		if !tt.HasText(name) {
			t.Errorf("the menu has no %q: %q", name, tt.Texts())
		}
	}
	snapshot(t, tt, "range-menu")
	if err := tt.Click("近 7 天"); err != nil {
		t.Fatal(err)
	}
	if a.rangeName != "近 7 天" || len(a.data.bars) != 7 {
		t.Errorf("range %q with %d bars, want the 7 days", a.rangeName, len(a.data.bars))
	}

	a.rangeName = rangeNames[rangeCustom]
	tt.SetTitleBar(ui.TitleBar{Height: 32, Right: 138, Bottom: 32})
	tt.Frame()
	if !tt.HasText("至") {
		t.Errorf("no dates for a range of one's own: %q", tt.Texts())
	}
	snapshot(t, tt, "custom-range-titlebar")

	a.page = pageSettings
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "settings-dark")

	a.page = pageOverview
	tt.Frame()
	tt.Frame()
	snapshot(t, tt, "overview-titlebar-dark")
}

// TestWaitingForAKernel is the window before any kernel runs, and with
// nothing recorded.
func TestWaitingForAKernel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a := newApp(st, &fakeBackend{}, path)
	a.now = func() time.Time { return testNow }
	a.inline = true
	tt := ui.NewTester(a.view, 1060, 740)
	for _, page := range []string{pageOverview, pageHistory, pageFlow, pageRank} {
		a.page = page
		tt.Frame()
		tt.Frame()
		if !hasTextContaining(tt, "没有流量") && !hasTextContaining(tt, "等待内核运行") {
			t.Errorf("%s: %q", page, tt.Texts())
		}
		snapshot(t, tt, "empty-"+page)
	}
}

// TestFirstDayHasNoAverage is the dial on the first day recorded: with no
// day before it, there is no average to draw, rather than an average of 0.
func TestFirstDayHasNoAverage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	at := midnight(testNow).Add(10 * time.Hour)
	l := tally.Ledger{tally.Key{Hour: at.Unix(), Dims: tally.Dims{Kind: tally.Proxy, Host: "api.anthropic.com",
		Domain: "anthropic.com", Node: "美国 02", Group: "🤖 AI 服务"}}: {Upload: 1 << 20, Download: 2 << 20, Conns: 3}}
	if err := st.Write(`pipe:Sparkle\mihomo`, l); err != nil {
		t.Fatal(err)
	}
	a := newApp(st, &fakeBackend{}, path)
	a.now = func() time.Time { return testNow }
	a.inline = true
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	tt.Frame()
	if a.data.ov.hasAverage || hasTextContaining(tt, "每小时的平均") {
		t.Errorf("an average with no day before today: %v, %q", a.data.ov.average, tt.Texts())
	}
	if a.data.ov.clock[10][0] != 3<<20 {
		t.Errorf("10 o'clock: %v", a.data.ov.clock[10])
	}

	// With the two weeks of the usual ledger, the average is of the 7 days
	// before today.
	b, _ := newTestApp(t)
	tb := ui.NewTester(b.view, 1060, 740)
	tb.Frame()
	if !b.data.ov.hasAverage || b.data.ov.average[9] == 0 || b.data.ov.average[3] != 0 {
		t.Errorf("average %v", b.data.ov.average)
	}
}

// TestDrawIn is the charts drawing themselves in: when a page shows data it
// did not show yet, and not when the same question is answered again;
// and at once when Windows, or the settings, ask for less motion.
func TestDrawIn(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	if a.drawn > 0.01 {
		t.Fatalf("drawn %.2f on opening", a.drawn)
	}
	tt.Advance(drawInTime / 3)
	if a.drawn <= 0.1 || a.drawn >= 1 {
		t.Errorf("drawn %.2f a third of the way", a.drawn)
	}
	capture(t, tt, "overview-drawing")
	tt.Advance(drawInTime)
	if a.drawn != 1 {
		t.Errorf("drawn %.2f once done", a.drawn)
	}

	// The traffic since, read again: nothing draws in again.
	a.ask(true)
	tt.Frame()
	if a.drawn != 1 {
		t.Errorf("drawn %.2f after a refresh", a.drawn)
	}

	// Another range is other data: it draws in.
	if err := tt.Click("7 天"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.drawn >= 0.5 {
		t.Errorf("drawn %.2f just after choosing another range", a.drawn)
	}
	tt.Advance(drawInTime + 100*time.Millisecond)
	if a.drawn != 1 {
		t.Errorf("drawn %.2f once the range drew in", a.drawn)
	}

	// Asked here for less motion, another page shows at once.
	a.calm = true
	a.page = pageFlow
	tt.Frame()
	tt.Frame()
	if a.drawn != 1 {
		t.Errorf("drawn %.2f with less motion asked", a.drawn)
	}
	capture(t, tt, "flow-calm")
}

// TestReduceMotion is the setting for less motion: Windows's asking for it
// settles it, and otherwise the switch keeps the user's choice in the
// store.
func TestReduceMotion(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTesterWith(a.view, 1060, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if a.drawn != 1 {
		t.Errorf("drawn %.2f on opening, with Windows asking for less motion", a.drawn)
	}
	a.page = pageSettings
	tt.Frame()
	if !tt.HasText("减少动态效果") || !hasTextContaining(tt, "Windows 已关闭") {
		t.Fatalf("the setting, with Windows asking: %q", tt.Texts())
	}
	tt.Click("减少动态效果")
	tt.Frame()
	if a.calm {
		t.Errorf("the switch changed although Windows settles it")
	}

	tt.SetPreferences(ui.Preferences{})
	tt.Frame()
	if !hasTextContaining(tt, "Windows 关闭“动画效果”时也会这样") {
		t.Fatalf("the setting, with Windows not asking: %q", tt.Texts())
	}
	if err := tt.Click("减少动态效果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v, _ := a.st.Setting(calmSetting); !a.calm || v != "1" {
		t.Errorf("after turning it on: calm %v, kept %q", a.calm, v)
	}
	snapshot(t, tt, "settings-calm")
	// It holds the next time FlowTrace starts.
	if b := newApp(a.st, &fakeBackend{}, a.path); !b.calm {
		t.Errorf("not kept")
	}
	if err := tt.Click("减少动态效果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v, _ := a.st.Setting(calmSetting); a.calm || v != "0" {
		t.Errorf("after turning it off: calm %v, kept %q", a.calm, v)
	}
}
