package main

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/kernel"
	"flowtrace/internal/quota"
	"flowtrace/internal/store"
	"flowtrace/internal/sysproxy"
	"flowtrace/internal/tally"
)

// fakeBackend is a collector that collects nothing.
type fakeBackend struct {
	status  []collector.Status
	manual  []collector.Manual
	process bool
	flows   []collector.Flow
	proxy   sysproxy.State
	subs    []kernel.SubscriptionInfo
}

// Subscriptions is the quotas the test says the kernels' proxy providers
// report.
func (f *fakeBackend) Subscriptions() []kernel.SubscriptionInfo { return f.subs }

// Proxy is how the test says this computer sends its traffic to a proxy.
func (f *fakeBackend) Proxy() sysproxy.State { return f.proxy }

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
		switch m.Kernel {
		case collector.KernelSingBox:
			s.Kernel, s.Version = collector.KernelSingBox, "v1.14.8"
		case collector.KernelV2Ray, collector.KernelXray:
			// What answers there is an Xray, which counts by outbound.
			s.Kernel, s.Version, s.Aggregate = collector.KernelXray, "gRPC", true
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

	// At the window's least size, the two fields and the button still stand
	// in one row, the fields wide enough to type an address in, and the
	// three kernels in a row of their own above it.
	tt.SetSize(860, 600)
	tt.Frame()
	row, _ := tt.Find("控制器地址")
	for name, least := range map[string]float32{"控制器地址": 150, "密钥": 150, "添加": 1} {
		r, ok := tt.Find(name)
		if !ok || r.W < least || r.X < 0 || r.X+r.W > 860 || r.Y < row.Y || r.Y+r.H > row.Y+row.H {
			t.Errorf("%s at %+v in a window 860 wide, the row at %+v", name, r, row)
		}
	}
	if r, ok := tt.Find("内核类型"); !ok || r.W < 150 || r.X < 0 || r.X+r.W > 860 || r.Y+r.H > row.Y {
		t.Errorf("the kernels at %+v in a window 860 wide, the fields at %+v", r, row)
	}
	for _, name := range manualKernelNames {
		if !tt.HasText(name) {
			t.Errorf("no kernel %q to choose: %q", name, tt.Texts())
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

// TestProxyModeAndCountingKernel is the settings saying how this computer
// sends its traffic to a proxy, and an Xray among the sources: a kernel
// that counts by outbound has no connections to count.
func TestProxyModeAndCountingKernel(t *testing.T) {
	a, back := newTestApp(t)
	back.status[0].Kernel = collector.KernelMihomo
	back.proxy = sysproxy.State{Mode: sysproxy.ModeSystemProxy, ProxyEnabled: true, ProxyServer: "127.0.0.1:7890",
		Loopback: true, Port: 7890, OwnerPID: 4242, OwnerProcess: "mihomo.exe"}
	a.page = pageSettings
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	const hint = "检测到系统代理但尚未连上内核"
	shows := func(when string, want ...string) {
		t.Helper()
		a.ask(true)
		tt.Frame()
		tt.Frame()
		for _, s := range want {
			if _, ok := tt.Find(s); !ok {
				t.Errorf("%s: no %q among %q", when, s, tt.Texts())
			}
		}
	}
	// The system proxy, and the program it points to. Its kernel is read:
	// there is nothing to do about it.
	shows("a system proxy", "本机代理模式", "系统代理 · 127.0.0.1:7890 (mihomo.exe)")
	if hasTextContaining(tt, hint) {
		t.Errorf("a hint with a kernel connected: %q", tt.Texts())
	}
	if !hasTextContaining(tt, "mihomo、sing-box 与 v2ray/xray") {
		t.Errorf("the kernels that are found: %q", tt.Texts())
	}
	snapshot(t, tt, "settings-proxy")

	// No kernel is read, though a program serves the system proxy.
	back.status[0].Connected = false
	shows("a system proxy and no kernel", "系统代理 · 127.0.0.1:7890 (mihomo.exe)")
	if !hasTextContaining(tt, hint) {
		t.Errorf("no hint with a system proxy and no kernel: %q", tt.Texts())
	}
	snapshot(t, tt, "settings-proxy-hint")
	// The hint is whole in the window at its least size.
	tt.SetSize(860, 600)
	tt.Frame()
	for _, s := range tt.Texts() {
		if !strings.Contains(s, hint) {
			continue
		}
		if r, _ := tt.Find(s); r.X < 0 || r.X+r.W > 860 || r.W < 200 {
			t.Errorf("the hint at %+v in a window 860 wide", r)
		}
	}
	capture(t, tt, "settings-proxy-hint-narrow")
	tt.SetSize(1060, 740)
	tt.Frame()
	// On another computer there is no program to look into.
	back.proxy = sysproxy.State{Mode: sysproxy.ModeSystemProxy, ProxyEnabled: true, ProxyServer: "10.0.0.2:8080", Port: 8080}
	shows("a proxy elsewhere", "系统代理 · 10.0.0.2:8080")
	if hasTextContaining(tt, hint) {
		t.Errorf("a hint for a proxy on another computer: %q", tt.Texts())
	}

	// A virtual adapter, both, and neither.
	back.status[0].Connected = true
	back.proxy = sysproxy.State{Mode: sysproxy.ModeTUN, TUNs: []string{"mihomo"}}
	shows("a virtual adapter", "虚拟网卡 (TUN) · mihomo")
	snapshot(t, tt, "settings-tun")
	back.proxy = sysproxy.State{Mode: sysproxy.ModeBoth, ProxyEnabled: true, ProxyServer: "127.0.0.1:7890",
		OwnerProcess: "mihomo.exe", TUNs: []string{"mihomo"}}
	shows("both", "系统代理 (127.0.0.1:7890) + 虚拟网卡 (mihomo)")
	back.proxy = sysproxy.State{}
	shows("neither", "本机代理模式", "未检测到系统代理或虚拟网卡")
	if hasTextContaining(tt, hint) || hasTextContaining(tt, "系统代理 ·") || hasTextContaining(tt, "虚拟网卡 (") {
		t.Errorf("with neither: %q", tt.Texts())
	}

	// An Xray found here, beside the mihomo.
	back.proxy = sysproxy.State{Mode: sysproxy.ModeSystemProxy, ProxyEnabled: true, ProxyServer: "127.0.0.1:10809",
		Loopback: true, Port: 10809, OwnerPID: 77, OwnerProcess: "xray.exe"}
	back.status = append(back.status, collector.Status{
		Key: "v2ray:127.0.0.1:10085", Name: "127.0.0.1:10085", Kernel: collector.KernelXray, Local: true,
		Version: "gRPC", Connected: true, Aggregate: true,
	})
	shows("an Xray", "系统代理 · 127.0.0.1:10809 (xray.exe)", "127.0.0.1:10085", "xray gRPC",
		"本机自动发现，已连接，按出站统计", "mihomo v1.19.34", "本机自动发现，已连接，44 条连接，find-process-mode: strict")
	for _, wrong := range []string{"0 条连接", "v2ray gRPC", "xray v1", "mihomo gRPC"} {
		if hasTextContaining(tt, wrong) {
			t.Errorf("%q among %q", wrong, tt.Texts())
		}
	}
	if hasTextContaining(tt, "移除 ") || hasTextContaining(tt, hint) {
		t.Errorf("a source found here can be removed, or a hint with kernels connected: %q", tt.Texts())
	}
	snapshot(t, tt, "settings-xray")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "settings-xray-dark")

	// Before it has answered it is the kernel it was added as, and when it
	// is gone it is not running: neither is counted by outbound.
	back.status[1] = collector.Status{Key: "v2ray:127.0.0.1:10085", Name: "127.0.0.1:10085", Kernel: collector.KernelXray,
		Local: true, Version: "gRPC", Aggregate: true}
	shows("an Xray that stopped", "xray gRPC", "本机自动发现，未运行")
	if hasTextContaining(tt, "按出站统计") {
		t.Errorf("a kernel that is gone is counted: %q", tt.Texts())
	}
}

// The overview counts the connections of the kernels that list theirs, and
// says of a kernel that counts by outbound alone that it does.
func TestOverviewOfACountingKernel(t *testing.T) {
	a, back := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	if _, ok := tt.Find("44 条连接，来自 Sparkle"); !ok {
		t.Errorf("the connections of a mihomo: %q", tt.Texts())
	}
	xray := collector.Status{Key: "v2ray:127.0.0.1:10085", Name: "127.0.0.1:10085", Kernel: collector.KernelXray,
		Local: true, Version: "gRPC", Connected: true, Aggregate: true}
	back.status = append(back.status, xray)
	a.ask(true)
	tt.Frame()
	if _, ok := tt.Find("44 条连接，来自 2 个内核"); !ok {
		t.Errorf("the connections of a mihomo beside an Xray: %q", tt.Texts())
	}
	back.status = []collector.Status{xray}
	a.ask(true)
	tt.Frame()
	if _, ok := tt.Find("按出站统计，来自 127.0.0.1:10085"); !ok || hasTextContaining(tt, "0 条连接") {
		t.Errorf("an Xray alone: %q", tt.Texts())
	}
}

// TestAddingAV2Ray adds the API of a v2ray or an Xray by hand: one choice
// for both, at an address without a secret, told from the other kernels
// at that address, and removed.
func TestAddingAV2Ray(t *testing.T) {
	a, back := newTestApp(t)
	a.page = pageSettings
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatal(err)
		}
	}
	// A secret typed for another kernel.
	click("密钥")
	tt.Type("left-over")
	if a.newSecret != "left-over" {
		t.Fatalf("the secret typed: %q", a.newSecret)
	}
	click("v2ray / xray")
	tt.Frame()
	if a.newKernel != 2 || a.manualKernel() != collector.KernelV2Ray {
		t.Fatalf("the kernel chosen: %d, %s", a.newKernel, a.manualKernel())
	}
	// The field for a secret takes none, and the one typed before is
	// neither shown nor lost.
	tt.Click("密钥")
	tt.Type("typed-into-nothing")
	tt.Frame()
	if a.noSecret != "" || a.newSecret != "left-over" || a.newAddr != "" {
		t.Errorf("after typing a secret a v2ray takes none of: %q, %q, address %q", a.noSecret, a.newSecret, a.newAddr)
	}
	snapshot(t, tt, "settings-v2ray-form")
	// Nothing to add without an address.
	tt.Click("添加")
	tt.Frame()
	if len(back.manual) != 0 {
		t.Fatalf("added without an address: %+v", back.manual)
	}

	add := func(kernel, addr string) {
		t.Helper()
		click(kernel)
		click("控制器地址")
		tt.Type(addr)
		click("添加")
		tt.Frame()
	}
	want := collector.Manual{Kernel: collector.KernelV2Ray, Addr: "127.0.0.1:10085"}
	add("v2ray / xray", want.Addr)
	if len(back.manual) != 1 || back.manual[0] != want {
		t.Fatalf("manual %+v, want %+v", back.manual, want)
	}
	if got := collector.ManualKey(back.manual[0]); got != "v2ray:127.0.0.1:10085" {
		t.Errorf("added as %q", got)
	}
	// The fields are empty for the next, of the same kernel.
	if a.newAddr != "" || a.newSecret != "" || a.noSecret != "" || a.newKernel != 2 || a.settingsErr != "" {
		t.Errorf("after adding: address %q, secrets %q %q, kernel %d, error %q", a.newAddr, a.newSecret, a.noSecret, a.newKernel, a.settingsErr)
	}
	// What answers there is an Xray, which counts by outbound.
	for _, s := range []string{"移除 v2ray 127.0.0.1:10085", "xray gRPC", "已连接，按出站统计"} {
		if _, ok := tt.Find(s); !ok {
			t.Errorf("no %q among %q", s, tt.Texts())
		}
	}
	snapshot(t, tt, "settings-v2ray-added")

	// The same API, however its address is written, is the same source.
	add("v2ray / xray", "grpc://127.0.0.1:10085/")
	if len(back.manual) != 1 || !tt.HasText("这个地址已经添加过了。") {
		t.Errorf("added twice: %+v, %q", back.manual, tt.Texts())
	}
	a.newAddr = ""
	// A mihomo and a sing-box at that address are others.
	mihomo := collector.Manual{Kernel: collector.KernelMihomo, Addr: want.Addr}
	add("mihomo", mihomo.Addr)
	singbox := collector.Manual{Kernel: collector.KernelSingBox, Addr: want.Addr}
	add("sing-box", singbox.Addr)
	if len(back.manual) != 3 || back.manual[1] != mihomo || back.manual[2] != singbox || a.settingsErr != "" {
		t.Fatalf("manual %+v, error %q", back.manual, a.settingsErr)
	}

	// Each row of that address has a button of its own.
	for _, step := range []struct {
		click string
		left  []collector.Manual
	}{
		{"移除 v2ray 127.0.0.1:10085", []collector.Manual{mihomo, singbox}},
		{"移除 sing-box 127.0.0.1:10085", []collector.Manual{mihomo}},
		{"移除 127.0.0.1:10085", nil},
	} {
		click(step.click)
		tt.Frame()
		tt.Frame()
		if len(back.manual) != len(step.left) {
			t.Fatalf("after %s: manual %+v, want %+v", step.click, back.manual, step.left)
		}
		for i, m := range step.left {
			if back.manual[i] != m {
				t.Fatalf("after %s: manual %+v, want %+v", step.click, back.manual, step.left)
			}
		}
	}
	if hasTextContaining(tt, "移除 ") || tt.HasText("127.0.0.1:10085") || tt.HasText("xray gRPC") || tt.HasText("按出站统计") {
		t.Errorf("the sources removed still show: %q", tt.Texts())
	}
}

func TestHistory(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// The last 30 days are chosen, those before the first record with them.
	if !hasTextContaining(tt, "已选 11 月 8 日至 12 月 7 日，30 天") {
		t.Errorf("the days chosen: %q", tt.Texts())
	}
	all := a.chosenTotals(a.selection())
	if v, _ := splitBytes(all.All().Bytes()); !tt.HasText(v) {
		t.Errorf("their total %s: %q", v, tt.Texts())
	}
	if !hasTextContaining(tt, "按有记录的 14 天") {
		t.Errorf("the days counted: %q", tt.Texts())
	}
	snapshot(t, tt, "history")
	year, ok := tt.Find("每天的流量日历")
	if !ok {
		t.Fatal("no calendar")
	}
	cell := min((year.W-calLabels)/historyWeeks, calMaxCell)
	at := func(col, row int) (float32, float32) {
		return year.X + calLabels + (float32(col)+0.4)*cell, year.Y + 20 + (float32(row)+0.4)*cell
	}

	// A quick choice chooses the last so many days, and the calendar stays
	// as it was: a day under the pointer is still the one drawn there.
	for _, p := range []struct{ name, chosen string }{
		{"三个月", "9 月 9 日至 12 月 7 日，90 天"},
		{"半年", "6 月 9 日至 12 月 7 日，182 天"},
		{"全年", "2025 年 12 月 8 日至 2026 年 12 月 7 日，365 天"},
	} {
		if err := tt.Click(p.name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !hasTextContaining(tt, "已选 "+p.chosen) {
			t.Errorf("%s: %q", p.name, tt.Texts())
		}
		if grid, _ := tt.Find("每天的流量日历"); grid != year {
			t.Errorf("%s: the calendar is at %+v, not %+v", p.name, grid, year)
		}
		// The last but one week's Thursday: the 3rd of December.
		tt.Move(at(historyWeeks-2, 3))
		tt.Frame()
		if !hasTextContaining(tt, "12 月 3 日 周四：") {
			t.Errorf("%s: under the pointer: %q", p.name, tt.Texts())
		}
		tt.Move(10, 10)
		tt.Frame()
		snapshot(t, tt, "history-"+map[string]string{"三个月": "quarter", "半年": "half", "全年": "year"}[p.name])
	}

	// A drag over the calendar chooses days: here, the 3rd to the 5th of
	// December, a Thursday to a Saturday of the last week but one.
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
	snapshot(t, tt, "history-dragged")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "history-dark")
	tt.SetDark(false)

	// Then the quick choice last made, though no longer lit, chooses its
	// days again.
	if err := tt.Click("全年"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.selFrom.IsZero() || !hasTextContaining(tt, "365 天") {
		t.Errorf("全年 after the drag: from %s, %q", a.selFrom, tt.Texts())
	}
	if err := tt.Click("一个月"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if err := tt.Click("在排行里查看这些日子"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.page != pageRank || a.rangeIndex() != rangeCustom || a.customFrom.Format("01-02") != "11-08" {
		t.Errorf("page %q, range %q from %s", a.page, a.rangeName, a.customFrom)
	}
}

// TestDaysEdge rings the days chosen: one ring round a week's days, the
// steps of several weeks, or two rings where two weeks only touch at a
// corner.
func TestDaysEdge(t *testing.T) {
	for _, c := range []struct {
		lo, hi int
		want   string
	}{
		{3, 5, "[[[0 3] [1 3] [1 6] [0 6]]]"},
		{0, 6, "[[[0 0] [1 0] [1 7] [0 7]]]"},
		{3, 20, "[[[0 3] [1 3] [1 0] [3 0] [3 7] [2 7] [2 7] [0 7]]]"},
		{0, 13, "[[[0 0] [1 0] [1 0] [2 0] [2 7] [1 7] [1 7] [0 7]]]"},
		{3, 11, "[[[0 3] [1 3] [1 0] [2 0] [2 5] [1 5] [1 7] [0 7]]]"},
		{4, 9, "[[[0 4] [1 4] [1 7] [0 7]] [[1 0] [2 0] [2 3] [1 3]]]"},
		{6, 7, "[[[0 6] [1 6] [1 7] [0 7]] [[1 0] [2 0] [2 1] [1 1]]]"},
		{5, 8, "[[[0 5] [1 5] [1 7] [0 7]] [[1 0] [2 0] [2 2] [1 2]]]"},
	} {
		if got := fmt.Sprint(edgeRings(c.lo, c.hi)); got != c.want {
			t.Errorf("days %d to %d: %s, want %s", c.lo, c.hi, got, c.want)
		}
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
		"v2ray:127.0.0.1:10085":   "v2ray 127.0.0.1:10085",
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
	if v2 := sourceLabel("v2ray:127.0.0.1:9090"); v2 == sourceLabel("tcp:127.0.0.1:9090") || v2 == sourceLabel("singbox:127.0.0.1:9090") {
		t.Error("a v2ray and another kernel at one address have one label")
	}
	for s, want := range map[collector.Status]string{
		{Version: "v1.19.34"}: "mihomo v1.19.34",
		{Kernel: collector.KernelMihomo, Version: "v1.19.34"}: "mihomo v1.19.34",
		{Kernel: collector.KernelSingBox, Version: "v1.14.8"}: "sing-box v1.14.8",
		// These tell no version: what is known is what they speak.
		{Kernel: collector.KernelXray, Version: "gRPC", Aggregate: true}:  "xray gRPC",
		{Kernel: collector.KernelV2Ray, Version: "gRPC", Aggregate: true}: "v2ray gRPC",
		{Kernel: collector.KernelV2Ray}:                                   "v2ray",
		// Before it has answered.
		{Kernel: collector.KernelSingBox}: "sing-box",
		{}:                                "",
	} {
		if got := kernelVersion(s); got != want {
			t.Errorf("kernelVersion(%+v) = %q, want %q", s, got, want)
		}
	}
	// The foot names the kernel a client runs, but not twice.
	for s, want := range map[collector.Status]string{
		{Name: "Sparkle", Version: "v1.19.34"}:                                  "mihomo v1.19.34",
		{Name: "v2rayN", Kernel: collector.KernelXray, Version: "gRPC"}:         "xray gRPC",
		{Name: "mihomo 127.0.0.1:9090", Version: "v1.19.34"}:                    "v1.19.34",
		{Name: "sing-box", Kernel: collector.KernelSingBox, Version: "v1.14.8"}: "v1.14.8",
		{Name: "Clash Party", Kernel: collector.KernelMihomo}:                   "mihomo",
	} {
		if got := footKernel(s); got != want {
			t.Errorf("footKernel(%+v) = %q, want %q", s, got, want)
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

// TestProcessHintKind is why the ranking by process may tell no processes,
// by the kernels that are connected: only a mihomo is mended by the switch
// in the settings.
func TestProcessHintKind(t *testing.T) {
	const (
		off     = "按进程统计尚未开启，内核不会报告连接属于哪个进程。"
		counted = "当前连接的 v2ray / xray 仅提供按出站统计，不报告连接所属进程。"
		singbox = "sing-box 需要在自身配置中开启 route.find_process 才会报告连接所属进程。"
	)
	mihomo := collector.Status{Key: `pipe:Sparkle\mihomo`, Kernel: collector.KernelMihomo, Connected: true}
	unnamed := collector.Status{Key: `pipe:Sparkle\mihomo`, Connected: true}
	sb := collector.Status{Key: "singbox:127.0.0.1:29091", Kernel: collector.KernelSingBox, Connected: true}
	xray := collector.Status{Key: "v2ray:127.0.0.1:10085", Kernel: collector.KernelXray, Connected: true, Aggregate: true}
	v2ray := collector.Status{Key: "v2ray:127.0.0.1:10086", Kernel: collector.KernelV2Ray, Connected: true, Aggregate: true}
	gone := func(s collector.Status) collector.Status {
		s.Connected = false
		return s
	}
	for _, c := range []struct {
		name              string
		status            []collector.Status
		tracking, hasRows bool
		msg               string
		canEnable         bool
	}{
		{"a mihomo that is not told to", []collector.Status{mihomo}, false, true, off, true},
		{"a source that names no kernel", []collector.Status{unnamed}, false, false, off, true},
		{"a mihomo that is told to", []collector.Status{mihomo}, true, false, "", false},
		{"no kernel", nil, false, false, off, true},
		{"no kernel, the switch on", nil, true, false, "", false},
		{"a kernel that is gone", []collector.Status{gone(xray)}, false, true, off, true},
		{"an Xray", []collector.Status{xray}, false, false, counted, false},
		{"an Xray, the switch on", []collector.Status{xray}, true, true, counted, false},
		{"a v2ray and an Xray", []collector.Status{v2ray, xray}, false, true, counted, false},
		{"a sing-box that tells none", []collector.Status{sb}, false, false, singbox, false},
		{"a sing-box that tells none, the switch on", []collector.Status{sb}, true, false, singbox, false},
		{"a sing-box that tells them", []collector.Status{sb}, false, true, "", false},
		{"a sing-box beside an Xray", []collector.Status{sb, xray}, false, false, singbox, false},
		{"a sing-box that tells them beside an Xray", []collector.Status{sb, xray}, false, true, "", false},
		{"a mihomo beside a sing-box", []collector.Status{mihomo, sb}, false, false, off, true},
		{"a mihomo beside a sing-box, told to", []collector.Status{mihomo, sb}, true, false, "", false},
		{"a mihomo beside an Xray, told to", []collector.Status{mihomo, xray}, true, false, "", false},
		{"a sing-box and a mihomo that is gone", []collector.Status{gone(mihomo), sb}, false, true, "", false},
	} {
		if msg, canEnable := processHintKind(c.status, c.tracking, c.hasRows); msg != c.msg || canEnable != c.canEnable {
			t.Errorf("%s: %q, %v; want %q, %v", c.name, msg, canEnable, c.msg, c.canEnable)
		}
	}
}

// TestProcessHintByKernel is the ranking by process with each kernel
// connected: the hint says what that kernel needs, and offers the switch
// only where the switch does something.
func TestProcessHintByKernel(t *testing.T) {
	const (
		off     = "按进程统计尚未开启"
		counted = "仅提供按出站统计"
		singbox = "route.find_process"
		button  = "去开启"
	)
	a, back := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	a.rank(store.DimProcess, rangeToday)
	shows := func(when, hint string, enable bool) {
		t.Helper()
		a.ask(true)
		tt.Frame()
		tt.Frame()
		for _, s := range []string{off, counted, singbox} {
			if hasTextContaining(tt, s) != (s == hint) {
				t.Errorf("%s: %q shows: %v, among %q", when, s, s != hint, tt.Texts())
			}
		}
		if _, ok := tt.Find(button); ok != enable {
			t.Errorf("%s: the button to the switch shows: %v", when, ok)
		}
	}
	// A mihomo is told to look processes up by the switch.
	shows("a mihomo", off, true)
	hint, _ := tt.Find("按进程统计尚未开启，内核不会报告连接属于哪个进程。")
	back.process = true
	shows("a mihomo that is told to", "", false)
	back.process = false

	// A sing-box that tells processes needs nothing; the ledger has some.
	back.status[0].Kernel = collector.KernelSingBox
	if !tt.HasText("chrome.exe") {
		t.Fatalf("no process among %q", tt.Texts())
	}
	shows("a sing-box that tells processes", "", false)

	// A v2ray or an Xray knows of none, whatever the switch says.
	xray := collector.Status{Key: "v2ray:127.0.0.1:10085", Name: "127.0.0.1:10085", Kernel: collector.KernelXray,
		Local: true, Version: "gRPC", Connected: true, Aggregate: true}
	back.status = []collector.Status{xray}
	shows("an Xray", counted, false)
	// The card is as high without the button as with it.
	if r, ok := tt.Find("当前连接的 v2ray / xray 仅提供按出站统计，不报告连接所属进程。"); !ok || r.Y != hint.Y || r.X != hint.X {
		t.Errorf("the hint without a button at %+v, with one at %+v", r, hint)
	}
	snapshot(t, tt, "process-xray")
	back.process = true
	shows("an Xray, the switch on", counted, false)
	back.process = false

	// The flow between processes and nodes says the same.
	a.page, a.form.FlowView = pageFlow, flowTotal
	for i, p := range flowPairs {
		if p.From == store.DimProcess || p.To == store.DimProcess {
			a.form.Flow = i
		}
	}
	shows("the flow of an Xray", counted, false)
	back.status = []collector.Status{{Key: `pipe:Sparkle\mihomo`, Name: "Sparkle", Local: true, Connected: true}}
	shows("the flow of a mihomo", off, true)

	// A sing-box that tells no process: nothing is listed by name.
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hour := midnight(testNow).Add(9 * time.Hour).Unix()
	if err := st.Write("singbox:127.0.0.1:29091", tally.Ledger{
		{Hour: hour, Dims: tally.Dims{Kind: tally.Proxy, Host: "github.com", Domain: "github.com", Node: "香港 01", Group: "proxy"}}: {Upload: 1 << 20, Download: 9 << 20, Conns: 3},
	}); err != nil {
		t.Fatal(err)
	}
	back = &fakeBackend{status: []collector.Status{{Key: "singbox:127.0.0.1:29091", Name: "127.0.0.1:29091",
		Kernel: collector.KernelSingBox, Local: true, Version: "v1.14.8", Connected: true, Open: 3}}}
	a = newApp(st, back, path)
	a.now = func() time.Time { return testNow }
	a.inline = true
	tt = ui.NewTester(a.view, 1060, 740)
	a.rank(store.DimProcess, rangeToday)
	shows("a sing-box that tells no process", singbox, false)
	if !tt.HasText("（未识别进程）") {
		t.Errorf("the traffic of no process: %q", tt.Texts())
	}
	snapshot(t, tt, "process-singbox")
	back.process = true
	shows("a sing-box that tells no process, the switch on", singbox, false)
}

// TestFlowLiveOfACountingKernel is the flow of this moment with a kernel
// that counts by outbound alone, as an Xray: it has outbounds, and neither
// connections to count nor domains and groups to name.
func TestFlowLiveOfACountingKernel(t *testing.T) {
	a, back := newTestApp(t)
	mihomo := back.status[0]
	xray := collector.Status{Key: "v2ray:127.0.0.1:10085", Name: "127.0.0.1:10085", Kernel: collector.KernelXray,
		Local: true, Version: "gRPC", Connected: true, Aggregate: true}
	outbound := func(kind tally.Kind, node string, up, down float64) collector.Flow {
		return collector.Flow{Dims: tally.Dims{Kind: kind, Node: node}, Up: up, Down: down}
	}
	outbounds := []collector.Flow{outbound(tally.Proxy, "proxy", 20<<10, 900<<10), outbound(tally.Direct, "direct", 4<<10, 60<<10)}
	back.status, back.flows = []collector.Status{xray}, outbounds
	a.page = pageFlow
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	tt.Frame()
	count := func(text string) (n int) {
		for _, s := range tt.Texts() {
			if s == text {
				n++
			}
		}
		return n
	}
	absent := func(when string, wrong ...string) {
		t.Helper()
		for _, s := range wrong {
			if hasTextContaining(tt, s) {
				t.Errorf("%s: %q among %q", when, s, tt.Texts())
			}
		}
	}
	present := func(when string, want ...string) {
		t.Helper()
		for _, s := range want {
			if _, ok := tt.Find(s); !ok {
				t.Errorf("%s: no %q among %q", when, s, tt.Texts())
			}
		}
	}
	s := &a.live
	if a.form.FlowView != flowLive || len(s.nodes[0]) != 0 || len(s.nodes[1]) != 0 || len(s.nodes[2]) != 2 || s.open != 0 || s.active != 2 {
		t.Fatalf("view %d: %d domains, %d groups, %d nodes, %d open, %d active", a.form.FlowView,
			len(s.nodes[0]), len(s.nodes[1]), len(s.nodes[2]), s.open, s.active)
	}
	present("an Xray", "实时 · 按出站统计", "按出站统计，2 个出站在传输", "此刻最忙的出站", "出站 · 2", "节点 proxy", "节点 direct",
		"proxy "+formatRate(920<<10), "direct "+formatRate(64<<10),
		"此刻 ↓ "+formatRate(960<<10)+"  ↑ "+formatRate(24<<10))
	absent("an Xray", "条连接", "（未知）", "（无域名）", "域名 → 策略组", "此刻最忙的连接", "空闲")
	// Each outbound listed says how it is counted, where a connection says
	// its way.
	if n := count("按出站统计"); n != 2 {
		t.Errorf("%d outbounds say that they are counted by outbound: %q", n, tt.Texts())
	}
	snapshot(t, tt, "flow-live-xray")

	// Under the pointer an outbound says what it carries, and a click ranks
	// what went through it today.
	box, _ := tt.Find("节点 proxy")
	tt.Move(box.X+box.W/2, box.Y+box.H/2)
	tt.Frame()
	tt.Frame()
	if s.overCol != 2 || s.overName != "proxy" || !hasTextContaining(tt, "proxy：↓ ") {
		t.Errorf("over %d %q: %q", s.overCol, s.overName, tt.Texts())
	}
	absent("an outbound under the pointer", "条连接", "（未知）")
	tt.Move(1, 1)
	tt.Frame()

	// Nothing moves: no outbounds, rather than no connections.
	back.flows = nil
	tt.Advance(liveLinger + 2*time.Second)
	tt.Frame()
	present("an Xray that idles", "实时 · 按出站统计", "按出站统计", "此刻没有流量在走", "此刻没有出站在传输", "没有正在传输的出站")
	absent("an Xray that idles", "条连接", "个出站在传输", "此刻没有连接", "没有正在传输的连接", "（未知）")
	capture(t, tt, "flow-live-xray-idle")

	// Beside a kernel that lists its connections the page is of connections,
	// and an outbound among the busiest is still named as one: it is no
	// domain's and no group's.
	// The busiest first, as the collector has them.
	mixed := append(testFlows(), outbounds...)
	sort.SliceStable(mixed, func(i, j int) bool { return mixed[i].Up+mixed[i].Down > mixed[j].Up+mixed[j].Down })
	back.status, back.flows = []collector.Status{mihomo, xray}, mixed
	a.ask(true)
	tt.Advance(time.Second)
	tt.Frame()
	if len(s.nodes[0]) != 6 || len(s.nodes[1]) != 4 || len(s.nodes[2]) != 5 || s.open != 14 || s.active != 12 {
		t.Errorf("beside a mihomo: %d domains, %d groups, %d nodes, %d open, %d active",
			len(s.nodes[0]), len(s.nodes[1]), len(s.nodes[2]), s.open, s.active)
	}
	present("beside a mihomo", "实时 · 域名 → 策略组 → 节点", "14 条连接，12 条在传输", "此刻最忙的连接", "节点 · 5",
		"节点 proxy", "proxy "+formatRate(920<<10), "rr3---sn-abc.googlevideo.com")
	absent("beside a mihomo", "（未知）", "此刻最忙的出站", "出站 ·", "实时 · 按出站统计")
	if n := count("按出站统计"); n != 1 {
		t.Errorf("%d rows are counted by outbound beside a mihomo: %q", n, tt.Texts())
	}
	capture(t, tt, "flow-live-mixed")

	// The kernel gone, the page waits as it does for any.
	back.status = []collector.Status{{Key: xray.Key, Name: xray.Name, Kernel: collector.KernelXray, Local: true, Aggregate: true}}
	back.flows = nil
	a.ask(true)
	tt.Advance(liveLinger + 2*time.Second)
	tt.Frame()
	present("an Xray that is gone", "实时 · 域名 → 策略组 → 节点", "没有内核在运行")
	absent("an Xray that is gone", "按出站统计", "条连接")
}

// TestControllerWithASecret is the settings with a system proxy whose
// program serves its API with a secret, which the search for sources could
// not open: the address is said, and a button writes it into the form for
// adding a controller by hand, with the kernel, and leaves the secret to
// type.
func TestControllerWithASecret(t *testing.T) {
	a, back := newTestApp(t)
	back.status[0].Kernel = collector.KernelMihomo
	back.proxy = sysproxy.State{Mode: sysproxy.ModeSystemProxy, ProxyEnabled: true, ProxyServer: "127.0.0.1:28191",
		Loopback: true, Port: 28191, OwnerPID: 4321, OwnerProcess: "sing-box.exe",
		AuthAddr: "127.0.0.1:28091", AuthKernel: collector.KernelSingBox}
	a.page = pageSettings
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	tt.Frame()
	const (
		found   = "发现设了密钥的本地控制接口 127.0.0.1:28091，填入地址并输入密钥即可接入。"
		general = "检测到系统代理但尚未连上内核"
		button  = "填入地址"
	)
	if _, ok := tt.Find(found); !ok {
		t.Fatalf("no word of the controller with a secret: %q", tt.Texts())
	}
	if _, ok := tt.Find("系统代理 · 127.0.0.1:28191 (sing-box.exe)"); !ok {
		t.Errorf("the system proxy: %q", tt.Texts())
	}
	snapshot(t, tt, "settings-secret")
	// At the window's least size the note is whole, with its button beside
	// it.
	tt.SetSize(860, 600)
	tt.Frame()
	note, _ := tt.Find(found)
	fill, ok := tt.Find(button)
	if !ok || note.X < 0 || note.W < 200 || note.X+note.W > fill.X || fill.X+fill.W > 860 {
		t.Errorf("in a window 860 wide: the note at %+v, the button at %+v", note, fill)
	}
	capture(t, tt, "settings-secret-narrow")
	tt.SetSize(1060, 740)
	tt.Frame()

	// The form holds what was typed for another controller, of a kernel
	// that takes no secret, and an error of before.
	a.newKernel, a.newAddr, a.newSecret, a.settingsErr = 2, "10.0.0.9:10085", "left-over", "这个地址已经添加过了。"
	tt.Frame()
	if err := tt.Click(button); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.newAddr != "127.0.0.1:28091" || a.manualKernel() != collector.KernelSingBox || a.settingsErr != "" {
		t.Fatalf("filled in: address %q, kernel %s, error %q", a.newAddr, a.manualKernel(), a.settingsErr)
	}
	if hasTextContaining(tt, "这个地址已经添加过了") {
		t.Errorf("the error of before still shows: %q", tt.Texts())
	}
	// The focus is in the field for the secret, what it held selected: what
	// is typed now is the secret, whole.
	tt.Type("flowtally-test")
	tt.Frame()
	if a.newSecret != "flowtally-test" || a.newAddr != "127.0.0.1:28091" {
		t.Fatalf("typed after filling in: secret %q, address %q", a.newSecret, a.newAddr)
	}
	snapshot(t, tt, "settings-secret-filled")
	if err := tt.Click("添加"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	want := collector.Manual{Kernel: collector.KernelSingBox, Addr: "127.0.0.1:28091", Secret: "flowtally-test"}
	if len(back.manual) != 1 || back.manual[0] != want {
		t.Fatalf("manual %+v, want %+v", back.manual, want)
	}
	// Added, it is no longer offered, though the collector has not looked
	// again yet.
	if _, ok := tt.Find(button); ok || hasTextContaining(tt, "发现设了密钥的本地控制接口") {
		t.Errorf("the controller added is still offered: %q", tt.Texts())
	}
	if _, ok := tt.Find("移除 sing-box 127.0.0.1:28091"); !ok {
		t.Errorf("the controller added does not show: %q", tt.Texts())
	}

	// A mihomo's is added as a mihomo. With no kernel read, the address
	// says more than that none is.
	back.manual = nil
	back.status[0].Connected = false
	back.proxy.OwnerProcess, back.proxy.AuthAddr, back.proxy.AuthKernel = "mihomo.exe", "127.0.0.1:9097", collector.KernelMihomo
	a.newKernel = 1
	a.ask(true)
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "发现设了密钥的本地控制接口 127.0.0.1:9097") || hasTextContaining(tt, general) {
		t.Errorf("a mihomo with a secret: %q", tt.Texts())
	}
	if err := tt.Click(button); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.newAddr != "127.0.0.1:9097" || a.manualKernel() != collector.KernelMihomo {
		t.Errorf("filled in: address %q, kernel %s", a.newAddr, a.manualKernel())
	}

	// Without such a controller there is no button, and the general hint
	// is back.
	back.proxy.AuthAddr, back.proxy.AuthKernel = "", ""
	a.ask(true)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find(button); ok || !hasTextContaining(tt, general) {
		t.Errorf("no controller with a secret: %q", tt.Texts())
	}
}

// newQuotaApp is a window over a ledger of a billing cycle: three proxy
// nodes, two of which say their rates in their names, and a download that
// went direct. Its first record is of before the cycle.
//
//	香港 01 [2x]    10 GB, which counts as 20
//	美国 02 [0.5x]   8 GB, which counts as 4
//	日本 03          6 GB, which counts as 6
func newQuotaApp(t *testing.T) (*app, *fakeBackend) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	const gb = 1 << 30
	at := func(day time.Time, kind tally.Kind, host, node string, bytes int64) (tally.Key, tally.Count) {
		return tally.Key{Hour: day.Add(9 * time.Hour).Unix(), Dims: tally.Dims{Kind: kind, Host: host, Domain: tally.DomainOf(host),
			Node: node, Group: "🚀 节点选择", Rule: "Match", Process: "chrome.exe"}}, tally.Count{Download: bytes, Conns: 4}
	}
	today := midnight(testNow)
	l := tally.Ledger{}
	for _, f := range []struct {
		day   time.Time
		kind  tally.Kind
		host  string
		node  string
		bytes int64
	}{
		{today, tally.Proxy, "www.youtube.com", "香港 01 [2x]", 6 * gb},
		{today.AddDate(0, 0, -3), tally.Proxy, "www.youtube.com", "香港 01 [2x]", 4 * gb},
		{today.AddDate(0, 0, -1), tally.Proxy, "api.anthropic.com", "美国 02 [0.5x]", 8 * gb},
		{today.AddDate(0, 0, -2), tally.Proxy, "github.com", "日本 03", 6 * gb},
		{today, tally.Direct, "d.pcs.baidu.com", "DIRECT", 50 * gb},
		// Of the cycle before: none of the plan's now.
		{today.AddDate(0, 0, -17), tally.Proxy, "github.com", "日本 03", 30 * gb},
	} {
		k, n := at(f.day, f.kind, f.host, f.node, f.bytes)
		l[k] = n
	}
	if err := st.Write(`pipe:Sparkle\mihomo`, l); err != nil {
		t.Fatal(err)
	}
	back := &fakeBackend{status: []collector.Status{{
		Key: `pipe:Sparkle\mihomo`, Name: "Sparkle", Local: true, Version: "v1.19.34", Connected: true, Open: 12, ProcessMode: "strict",
	}}}
	a := newApp(st, back, path)
	a.now = func() time.Time { return testNow }
	a.inline = true
	return a, back
}

// keptQuota is the plan as the store keeps it.
func keptQuota(t *testing.T, a *app) quota.Config {
	t.Helper()
	kept, err := a.st.Setting(quota.SettingKey)
	if err != nil {
		t.Fatal(err)
	}
	return quotaOf(kept)
}

// TestQuota is the plan: set up in the settings, with its quota, the day
// it starts over on and rates for nodes, and shown in the overview, where
// each proxy node's traffic counts at the node's rate.
func TestQuota(t *testing.T) {
	const gb = 1 << 30
	a, back := newQuotaApp(t)
	// High enough for the settings to show whole: a click is on what is in
	// the window.
	tt := ui.NewTester(a.view, 1060, 1500)
	tt.Frame()
	tt.Frame()
	present := func(when string, want ...string) {
		t.Helper()
		for _, s := range want {
			if _, ok := tt.Find(s); !ok {
				t.Errorf("%s: no %q among %q", when, s, tt.Texts())
			}
		}
	}
	absent := func(when string, wrong ...string) {
		t.Helper()
		for _, s := range wrong {
			if hasTextContaining(tt, s) {
				t.Errorf("%s: %q among %q", when, s, tt.Texts())
			}
		}
	}
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	page := func(p string) {
		t.Helper()
		a.page = p
		tt.Frame()
		tt.Frame()
	}

	// No plan is counted, and no kernel reports one: the overview has no
	// card of it.
	if a.data.ov.quota.Active || hasTextContaining(tt, "套餐配额") {
		t.Fatalf("a plan before any was set up: %+v, %q", a.data.ov.quota, tt.Texts())
	}

	// The settings: turned on, with a quota of 100 GB.
	page(pageSettings)
	present("the settings", "套餐与倍率", "启用套餐配额与倍率折算", "套餐总量 (GB)", "每月重置日 (1-31，0 为不重置)", "保存", "同步",
		"节点名中的 2x、0.5x、x3、2倍 会自动识别，此处仅用于覆盖未标注或特殊节点。", "当前：总量取订阅报告的，每月 1 日重置")
	if a.quotaResetDay != "1" || a.quotaTotalGB != "" {
		t.Errorf("the fields at first: quota %q, day %q", a.quotaTotalGB, a.quotaResetDay)
	}
	// The cards stand in their order.
	options, _ := tt.Find("选项")
	plan, _ := tt.Find("套餐与倍率")
	records, _ := tt.Find("数据")
	if !(options.Y < plan.Y && plan.Y < records.Y) {
		t.Errorf("the plan's card at %v, between the options at %v and the data at %v", plan.Y, options.Y, records.Y)
	}
	click("启用套餐配额与倍率折算")
	if !a.quotaCfg.Enabled || !keptQuota(t, a).Enabled {
		t.Fatalf("turned on: %+v, kept %+v", a.quotaCfg, keptQuota(t, a))
	}
	click("套餐总量")
	tt.Type("100")
	click("保存")
	if cfg := keptQuota(t, a); cfg.TotalBytes != 100*gb || cfg.ResetDay != 1 || cfg.NoReset || !cfg.Enabled || a.quotaSyncErr != "" {
		t.Fatalf("saved: %+v, error %q", cfg, a.quotaSyncErr)
	}
	present("a quota saved", "当前：总量 100 GB，每月 1 日重置")
	snapshot(t, tt, "settings-quota")

	// What a field cannot hold is said, and nothing is kept of it.
	for _, bad := range []struct{ total, day, address, says string }{
		{"abc", "1", "", "套餐总量要填大于 0 的数字"},
		{"-5", "1", "", "套餐总量要填大于 0 的数字"},
		{"100", "32", "", "每月重置日要填 1 到 31"},
		{"100", "first", "", "每月重置日要填 1 到 31"},
		{"100", "1", "ftp://example.com/sub", "订阅链接要以 http:// 或 https:// 开头"},
	} {
		a.quotaTotalGB, a.quotaResetDay, a.quotaSubURL = bad.total, bad.day, bad.address
		tt.Frame()
		click("保存")
		if cfg := keptQuota(t, a); cfg.TotalBytes != 100*gb || cfg.ResetDay != 1 || cfg.SubURL != "" || !hasTextContaining(tt, bad.says) {
			t.Errorf("saving %+v: kept %+v, %q", bad, cfg, tt.Texts())
		}
	}
	// A plan bought once never starts over; a fraction of a gigabyte is a
	// quota too.
	a.quotaTotalGB, a.quotaResetDay, a.quotaSubURL = "0.5", "0", ""
	tt.Frame()
	click("保存")
	if cfg := keptQuota(t, a); cfg.TotalBytes != gb/2 || !cfg.NoReset || a.quotaSyncErr != "" {
		t.Errorf("a plan bought once: %+v, error %q", cfg, a.quotaSyncErr)
	}
	present("a plan bought once", "当前：总量 512 MB，一次性套餐，不重置")
	absent("a plan bought once", "套餐总量要填", "每月重置日要填", "订阅链接要以")
	a.quotaTotalGB, a.quotaResetDay = "100", "1"
	tt.Frame()
	click("保存")

	// The overview: each node at its rate, 10 × 2 + 8 × 0.5 + 6 = 30 GB of
	// 100, a week into a month, which is heading past the quota.
	page(pageOverview)
	q := a.data.ov.quota
	if !q.Active || q.RawProxyBytes != 24*gb || q.BilledBytes != 30*gb || !q.HasMultipliers || q.TotalBytes != 100*gb ||
		q.Remaining != 70*gb || q.DaysLeft != 25 || !q.OverrunLikely || len(q.TopNodes) != 3 || q.TopNodes[0].Node != "香港 01 [2x]" {
		t.Fatalf("the plan: %+v", q)
	}
	present("the overview", "套餐配额", "已折算 30.0 GB / 100 GB", "已用 30%", "套餐已用 30%", "本周期剩 25 天 · 1/1 重置",
		"剩余 70.0 GB · 本机代理 24.0 GB → 折算 30.0 GB", "按目前速度，周期末约 "+formatBytes(q.ProjectedBytes)+"，超出 "+formatBytes(q.ProjectedBytes-q.TotalBytes))
	absent("the overview", "服务端已用", "本机占比", "才有记录")
	// Under the three cards of today, the month and the shares, as wide as
	// the page.
	card, _ := tt.Find("套餐配额")
	month, _ := tt.Find("本月")
	clock, _ := tt.Find("一天里的流量 · 今天")
	if !(month.Y+month.H <= card.Y && card.Y+card.H <= clock.Y) || card.W < 700 {
		t.Errorf("the plan's card at %+v, the month above at %+v, the hours under at %+v", card, month, clock)
	}
	snapshot(t, tt, "overview-quota")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "overview-quota-dark")
	tt.SetDark(false)
	// At the window's least size nothing of it is outside the window.
	tt.SetSize(860, 1500)
	tt.Frame()
	for _, s := range []string{"套餐配额", "已折算 30.0 GB / 100 GB", "已用 30%", "本周期剩 25 天 · 1/1 重置", "按目前速度，周期末约 " + formatBytes(q.ProjectedBytes) + "，超出 " + formatBytes(q.ProjectedBytes-q.TotalBytes)} {
		if r, ok := tt.Find(s); !ok || r.X < sidebarWidth || r.X+r.W > 860 || r.W <= 0 {
			t.Errorf("%q at %+v in a window 860 wide", s, r)
		}
	}
	capture(t, tt, "overview-quota-narrow")
	tt.SetSize(1060, 1500)
	tt.Frame()

	// The ranking by node says the rate of each node that has another
	// than one, and of no node that went direct.
	a.rank(store.DimNode, range30Days)
	tt.Frame()
	tt.Frame()
	present("the ranking", "香港 01 [2x]", "计费倍率 2x", "美国 02 [0.5x]", "计费倍率 0.5x", "日本 03", "DIRECT")
	rates := 0
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, "计费倍率 ") {
			rates++
		}
	}
	if rates != 2 {
		t.Errorf("%d nodes say a rate, want 2: %q", rates, tt.Texts())
	}
	snapshot(t, tt, "rank-node-rates")

	// A rate for the nodes whose names tell none.
	page(pageSettings)
	click("关键词")
	tt.Type("日本")
	click("倍率")
	tt.Type("abc")
	click("添加规则")
	if len(a.quotaCfg.Rules) != 0 || !hasTextContaining(tt, "倍率要填 0 到 100 之间的数字") {
		t.Errorf("a rate that is no number: %+v, %q", a.quotaCfg.Rules, tt.Texts())
	}
	a.quotaRuleMult = ""
	tt.Frame()
	click("倍率")
	tt.Type("3")
	click("添加规则")
	want := []quota.Rule{{Pattern: "日本", Multiplier: 3}}
	if cfg := keptQuota(t, a); len(cfg.Rules) != 1 || cfg.Rules[0] != want[0] || a.quotaRulePat != "" || a.quotaRuleMult != "" || a.quotaSyncErr != "" {
		t.Fatalf("a rule added: %+v, fields %q %q, error %q", cfg.Rules, a.quotaRulePat, a.quotaRuleMult, a.quotaSyncErr)
	}
	present("a rule added", "日本", "计费倍率 3x", "移除倍率规则 日本")
	absent("a rule added", "倍率要填")
	// The same word again changes its rate, where it stands.
	a.quotaRulePat, a.quotaRuleMult = " 日本 ", "1.5x"
	tt.Frame()
	click("添加规则")
	if cfg := keptQuota(t, a); len(cfg.Rules) != 1 || cfg.Rules[0] != (quota.Rule{Pattern: "日本", Multiplier: 1.5}) {
		t.Errorf("the rule given another rate: %+v", cfg.Rules)
	}
	a.quotaRulePat, a.quotaRuleMult = "美国", "0"
	tt.Frame()
	click("添加规则")
	a.quotaRulePat, a.quotaRuleMult = "日本", "3"
	tt.Frame()
	click("添加规则")
	if cfg := keptQuota(t, a); len(cfg.Rules) != 2 || cfg.Rules[0] != want[0] || cfg.Rules[1] != (quota.Rule{Pattern: "美国", Multiplier: 0}) {
		t.Fatalf("two rules: %+v", cfg.Rules)
	}
	present("two rules", "计费倍率 3x", "计费倍率 0x", "移除倍率规则 日本", "移除倍率规则 美国")
	snapshot(t, tt, "settings-quota-rules")
	// At the window's least size each row of fields stands in the window,
	// its fields wide enough to type in, and its button beside them.
	tt.SetSize(860, 1500)
	tt.Frame()
	for _, row := range [][]string{{"套餐总量", "每月重置日", "保存"}, {"订阅链接", "同步"}, {"关键词", "倍率", "添加规则"}} {
		first, _ := tt.Find(row[0])
		for i, name := range row {
			least := float32(120)
			if i == len(row)-1 {
				least = 1 // the button
			}
			r, ok := tt.Find(name)
			if !ok || r.W < least || r.X < sidebarWidth || r.X+r.W > 860 || r.Y < first.Y || r.Y+r.H > first.Y+first.H {
				t.Errorf("%s at %+v in a window 860 wide, the first of its row at %+v", name, r, first)
			}
		}
	}
	capture(t, tt, "settings-quota-narrow")
	tt.SetSize(1060, 1500)
	tt.Frame()

	// With the rules: 10 × 2 + 8 × 0 + 6 × 3 = 38 GB; the user's rate goes
	// before the one a name tells.
	page(pageOverview)
	if q := a.data.ov.quota; q.BilledBytes != 38*gb || q.RawProxyBytes != 24*gb {
		t.Errorf("with rules: %+v", q)
	}
	present("with rules", "已折算 38.0 GB / 100 GB", "已用 38%", "剩余 62.0 GB · 本机代理 24.0 GB → 折算 38.0 GB")
	a.rank(store.DimNode, range30Days)
	tt.Frame()
	tt.Frame()
	present("the ranking with rules", "计费倍率 2x", "计费倍率 0x", "计费倍率 3x")
	absent("the ranking with rules", "计费倍率 0.5x")

	// The rules removed, each by its own button.
	page(pageSettings)
	click("移除倍率规则 日本")
	if cfg := keptQuota(t, a); len(cfg.Rules) != 1 || cfg.Rules[0].Pattern != "美国" {
		t.Fatalf("a rule removed: %+v", cfg.Rules)
	}
	click("移除倍率规则 美国")
	if cfg := keptQuota(t, a); len(cfg.Rules) != 0 {
		t.Fatalf("both rules removed: %+v", cfg.Rules)
	}
	absent("no rules", "移除倍率规则", "计费倍率")
	page(pageOverview)
	present("without rules", "已折算 30.0 GB / 100 GB")

	// A plan of the 6th to the 6th: the cycle began yesterday, and only what
	// was carried since counts: 6 × 2 + 8 × 0.5 = 16 GB.
	a.quotaCfg.ResetDay = 6
	a.setQuota(a.quotaCfg)
	tt.Frame()
	tt.Frame()
	if q := a.data.ov.quota; q.BilledBytes != 16*gb || q.RawProxyBytes != 14*gb || q.DaysLeft != 30 {
		t.Errorf("a cycle from the 6th: %+v", q)
	}
	present("a cycle from the 6th", "已折算 16.0 GB / 100 GB", "本周期剩 30 天 · 1/6 重置")
	a.quotaCfg.ResetDay = 1
	a.setQuota(a.quotaCfg)

	// What a kernel's proxy provider reports is the plan as the server
	// counts it, on every device: it goes before what this computer counted,
	// and gives the quota where the user gave none.
	expire := time.Date(2027, 3, 1, 0, 0, 0, 0, time.Local)
	back.subs = []kernel.SubscriptionInfo{
		{Provider: "small", Upload: gb, Download: gb, Total: 50 * gb},
		{Provider: "机场A", Upload: 5 * gb, Download: 55 * gb, Total: 500 * gb, Expire: expire.Unix()},
	}
	a.quotaCfg.TotalBytes = 0
	a.setQuota(a.quotaCfg)
	tt.Frame()
	tt.Frame()
	q = a.data.ov.quota
	if q.Sub.Source != "机场A" || q.EffectiveUsed != 60*gb || q.TotalBytes != 500*gb || q.OverrunLikely || q.ProjectedBytes == 0 {
		t.Fatalf("a provider's plan: %+v", q)
	}
	present("a provider's plan", "服务端已用 60.0 GB / 500 GB", "已用 12%", "本周期剩 25 天 · 1/1 重置 · 2027/3/1 到期",
		"剩余 440 GB · 本机代理 24.0 GB → 折算 30.0 GB · 本机占比 50% · 来自订阅源 机场A",
		"按目前速度，周期末约 "+formatBytes(q.ProjectedBytes))
	absent("a provider's plan", "已折算 30.0 GB /", "，超出")
	snapshot(t, tt, "overview-quota-provider")
	// It shows though the user counts no plan, and not once no kernel
	// reports one either.
	page(pageSettings)
	present("the settings with a provider", "内核报告：已用 60.0 GB / 500 GB，2027/3/1 到期（来自订阅源 机场A）")
	// Turned off by its switch, where it was turned on by its name.
	sw, ok := tt.AccessByRole(ui.RoleSwitch, "启用套餐配额与倍率折算")
	if !ok || !sw.Checked {
		t.Fatalf("the plan's switch: %+v", sw)
	}
	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if sw, _ := tt.AccessByRole(ui.RoleSwitch, "启用套餐配额与倍率折算"); a.quotaCfg.Enabled || keptQuota(t, a).Enabled || sw.Checked {
		t.Fatalf("the plan is still counted: %+v, the switch on: %v", a.quotaCfg, sw.Checked)
	}
	page(pageOverview)
	present("a provider's plan that is not counted", "套餐配额", "服务端已用 60.0 GB / 500 GB")
	back.subs = nil
	a.ask(true)
	tt.Frame()
	tt.Frame()
	if a.data.ov.quota.Active || hasTextContaining(tt, "套餐配额") {
		t.Errorf("a plan that is neither counted nor reported: %+v", a.data.ov.quota)
	}

	// The subscription asked what is left of its plan. Its address holds
	// its token, which no error says.
	const address = "https://sub.example.com/api/v1/client/subscribe?token=s3cr3t-t0ken"
	var asked []string
	answer, failure := quota.SubInfo{Source: quota.SourceSubscription, Upload: gb, Download: 79 * gb, Total: 100 * gb,
		Expire: expire.Unix(), UpdatedAt: testNow}, error(nil)
	a.fetchUserinfo = func(_ context.Context, rawURL string) (quota.SubInfo, error) {
		asked = append(asked, rawURL)
		return answer, failure
	}
	page(pageSettings)
	click("启用套餐配额与倍率折算")
	// Nothing to ask without an address.
	tt.Click("同步")
	tt.Frame()
	if len(asked) != 0 {
		t.Fatalf("asked without an address: %q", asked)
	}
	click("订阅链接")
	tt.Type(address)
	failure = quota.ErrNoUserinfo
	click("同步")
	if len(asked) != 1 || asked[0] != address || a.quotaSyncing || a.quotaCfg.SubURL != address || a.quotaCfg.CachedSub.Valid() ||
		!hasTextContaining(tt, "同步失败：订阅没有返回流量信息") {
		t.Fatalf("a subscription that tells nothing: asked %q, %+v, %q", asked, a.quotaCfg, tt.Texts())
	}
	failure = errors.New("dial tcp: lookup sub.example.com: no such host")
	click("同步")
	if !hasTextContaining(tt, "同步失败：dial tcp: lookup sub.example.com: no such host") {
		t.Errorf("a subscription that cannot be reached: %q", tt.Texts())
	}
	for _, s := range tt.Texts() {
		if strings.Contains(s, "同步失败") && strings.Contains(s, "s3cr3t") {
			t.Errorf("the error says the token: %q", s)
		}
	}
	failure = nil
	click("同步")
	if cfg := keptQuota(t, a); len(asked) != 3 || cfg.SubURL != address || cfg.CachedSub != answer || a.quotaSyncErr != "" {
		t.Fatalf("synced: asked %d times, kept %+v, error %q", len(asked), cfg, a.quotaSyncErr)
	}
	present("synced", "订阅报告：已用 80.0 GB / 100 GB，2027/3/1 到期（订阅链接同步于 12/7 15:30）")
	absent("synced", "同步失败")
	snapshot(t, tt, "settings-quota-synced")
	page(pageOverview)
	present("a subscription's plan", "服务端已用 80.0 GB / 100 GB", "已用 80%",
		"剩余 20.0 GB · 本机代理 24.0 GB → 折算 30.0 GB · 本机占比 38% · 订阅链接同步于 12/7 15:30")
	snapshot(t, tt, "overview-quota-synced")

	// The plan is kept: a window opened again has it, in its fields too.
	b := newApp(a.st, back, a.path)
	if b.quotaCfg.SubURL != address || b.quotaCfg.CachedSub != answer || !b.quotaCfg.Enabled || b.quotaCfg.ResetDay != 1 ||
		b.quotaCfg.TotalBytes != 100*gb || b.quotaSubURL != address || b.quotaResetDay != "1" || b.quotaTotalGB != "100" {
		t.Errorf("opened again: %+v, fields %q %q %q", b.quotaCfg, b.quotaTotalGB, b.quotaResetDay, b.quotaSubURL)
	}

	// Another address is another subscription: what the last one answered
	// is not kept for it; and with none, none is asked.
	page(pageSettings)
	a.quotaSubURL = ""
	tt.Frame()
	click("保存")
	if cfg := keptQuota(t, a); cfg.SubURL != "" || cfg.CachedSub != (quota.SubInfo{}) {
		t.Errorf("the subscription removed: %+v", cfg)
	}
	absent("the subscription removed", "订阅报告：")

	// A client that runs holds the subscription, and keeps nothing of its
	// plan: it is offered, without its address, and asked with a click.
	reads := 0
	a.links = &clientLinks{read: func() []quota.ClientLink {
		reads++
		return []quota.ClientLink{{Client: "v2rayN", Name: "import_sub", URL: address}, {Client: "Throne", URL: "https://t.example.com/sub?token=s3cr3t-2"}}
	}}
	page(pageOverview)
	page(pageSettings)
	present("a client's subscriptions", "在 v2rayN 里找到订阅「import_sub」", "在 Throne 里找到一个订阅", "用它同步")
	for _, s := range tt.Texts() {
		if strings.Contains(s, "s3cr3t") {
			t.Errorf("a client's subscription shows its token: %q", s)
		}
	}
	snapshot(t, tt, "settings-quota-client-links")
	n := len(asked)
	click("用它同步")
	if cfg := keptQuota(t, a); len(asked) != n+1 || asked[n] != address || cfg.SubURL != address || cfg.CachedSub != answer {
		t.Fatalf("a client's subscription used: asked %q, kept %+v", asked, cfg)
	}
	present("a client's subscription used", "订阅报告：已用 80.0 GB / 100 GB，2027/3/1 到期（订阅链接同步于 12/7 15:30）")
	absent("a client's subscription used", "在 v2rayN 里找到订阅「import_sub」", "在 Throne 里找到一个订阅")
	if reads != 1 {
		t.Errorf("the clients were read %d times in a moment", reads)
	}
}

// TestQuotaOfAFirstCycle is the plan on a computer whose records began in
// the cycle: what was used before them is not known, which the card says
// instead of where the plan is heading.
func TestQuotaOfAFirstCycle(t *testing.T) {
	a, _ := newTestApp(t)
	// The ledger is of two weeks, the cycle of the last two days.
	a.setQuota(quota.Config{Enabled: true, TotalBytes: 200 << 30, ResetDay: 6, Rules: []quota.Rule{{Pattern: "香港", Multiplier: 2}}})
	a.data = data{}
	tt := ui.NewTester(a.view, 1060, 740)
	tt.Frame()
	tt.Frame()
	q := a.data.ov.quota
	if !q.Active || q.ProjectedBytes == 0 || !a.data.first.Before(q.From) {
		t.Fatalf("the plan: %+v, the first record %v", q, a.data.first)
	}
	if !hasTextContaining(tt, "按目前速度，周期末约") || hasTextContaining(tt, "才有记录") {
		t.Errorf("a cycle within the records: %q", tt.Texts())
	}
	// The rule's rate shows beside the nodes it fits.
	a.rank(store.DimNode, rangeToday)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("计费倍率 2x"); !ok || !tt.HasText("美国 02") || hasTextContaining(tt, "计费倍率 1x") {
		t.Errorf("the rate of a rule in the ranking: %q", tt.Texts())
	}

	// A cycle from the 1st of a month the records began in.
	a.now = func() time.Time { return testNow.AddDate(0, 0, -9) } // 28 November
	a.setQuota(quota.Config{Enabled: true, TotalBytes: 200 << 30, ResetDay: 1})
	a.page = pageOverview
	a.data = data{}
	tt.Frame()
	tt.Frame()
	q = a.data.ov.quota
	if !q.Active || q.ProjectedBytes == 0 || !a.data.first.After(q.From) {
		t.Fatalf("the plan: %+v, the first record %v", q, a.data.first)
	}
	if !hasTextContaining(tt, "本周期自 11/24 起才有记录") || hasTextContaining(tt, "预计") {
		t.Errorf("a cycle that began before the records: %q", tt.Texts())
	}
	// A quota that is not known shows no bar, and says where to give one.
	a.setQuota(quota.Config{Enabled: true})
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "还不知道套餐总量") || hasTextContaining(tt, "套餐已用") || !hasTextContaining(tt, "本机已用 ") {
		t.Errorf("a plan without a quota: %q", tt.Texts())
	}
}

// TestFootKernel: the sidebar's foot names the kernel beside the client,
// and under it where a long name leaves no room, each whole and within the
// sidebar.
func TestFootKernel(t *testing.T) {
	for _, name := range []string{"Sparkle", "Clash Verge Rev"} {
		a, back := newTestApp(t)
		back.status[0].Name, back.status[0].Kernel = name, collector.KernelMihomo
		tt := ui.NewTester(a.view, 1060, 740)
		a.ask(true)
		tt.Frame()
		tt.Frame()
		n, ok1 := tt.Find(name)
		k, ok2 := tt.Find("mihomo v1.19.34")
		if !ok1 || !ok2 {
			t.Fatalf("%s: the name or the kernel is missing: %q", name, tt.Texts())
		}
		right := float32(sidebarWidth - sidebarPad)
		wrapped := k.Y >= n.Y+n.H
		if n.X+n.W > right+0.5 || k.X+k.W > right+0.5 || (k.X < n.X+n.W && !wrapped) || wrapped != (name != "Sparkle") {
			t.Errorf("%s: the name at %+v and the kernel at %+v", name, n, k)
		}
		snapshot(t, tt, "foot-"+strings.ReplaceAll(strings.ToLower(name), " ", "-"))
	}
}
