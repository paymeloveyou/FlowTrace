package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/kernel"
	"flowtrace/internal/quota"
	"flowtrace/internal/sysproxy"
	"flowtrace/internal/tally"
)

// quotaWindow is a window on a plan's app, with what its tests do to it:
// find what must be there, click, and open a page.
type quotaWindow struct {
	t  *testing.T
	a  *app
	tt *ui.Tester
}

func newQuotaWindow(t *testing.T, a *app) *quotaWindow {
	t.Helper()
	// High enough for the settings to show whole: a click is on what is in
	// the window.
	w := &quotaWindow{t: t, a: a, tt: ui.NewTester(a.view, 1060, 1900)}
	w.tt.Frame()
	w.tt.Frame()
	return w
}

func (w *quotaWindow) present(when string, want ...string) {
	w.t.Helper()
	for _, s := range want {
		if _, ok := w.tt.Find(s); !ok {
			w.t.Errorf("%s: no %q among %q", when, s, w.tt.Texts())
		}
	}
}

func (w *quotaWindow) absent(when string, wrong ...string) {
	w.t.Helper()
	for _, s := range wrong {
		if hasTextContaining(w.tt, s) {
			w.t.Errorf("%s: %q among %q", when, s, w.tt.Texts())
		}
	}
}

func (w *quotaWindow) click(s string) {
	w.t.Helper()
	if err := w.tt.Click(s); err != nil {
		w.t.Fatal(err)
	}
	w.tt.Frame()
	w.tt.Frame()
}

func (w *quotaWindow) page(p string) {
	w.t.Helper()
	w.a.page = p
	w.tt.Frame()
	w.tt.Frame()
}

// again asks for what the page shows anew: the ledger, or the time, is
// another.
func (w *quotaWindow) again() {
	w.t.Helper()
	w.a.ask(true)
	w.tt.Frame()
	w.tt.Frame()
}

// carry books traffic a proxy node carried at an hour of today that the
// ledger has nothing in yet.
func (w *quotaWindow) carry(hour int, node string, bytes int64) {
	w.t.Helper()
	at := midnight(testNow).Add(time.Duration(hour) * time.Hour)
	l := tally.Ledger{tally.Key{Hour: at.Unix(), Dims: tally.Dims{Kind: tally.Proxy, Host: "example.com", Domain: "example.com",
		Node: node, Group: "🚀 节点选择", Rule: "Match", Process: "chrome.exe"}}: tally.Count{Download: bytes, Conns: 1}}
	if err := w.a.st.Write(`pipe:Sparkle\mihomo`, l); err != nil {
		w.t.Fatal(err)
	}
}

// near reports whether two places in the window are one, to the pixel.
func near(a, b float32) bool { return a-b < 1 && b-a < 1 }

// TestQuotaCalibration is a plan counted from the middle of its cycle: the
// user says what is used of it now, and from there on what is used is that
// and what this computer counts since, to the byte, until the plan starts
// over.
func TestQuotaCalibration(t *testing.T) {
	const gb = 1 << 30
	a, back := newQuotaApp(t)
	w := newQuotaWindow(t, a)
	tt := w.tt
	const about = "套餐不是从今天开始，或订阅不报告已用量时，可以在这里填一次当前已用的 GB 数，作为校准起点。"

	w.page(pageSettings)
	w.click("启用套餐配额与倍率折算")
	w.click("套餐总量")
	tt.Type("200")
	w.click("保存")
	w.present("the settings", "当前已用校准 (GB)", "校准", about, "当前：总量 200 GB，每月 1 日重置")
	w.absent("the settings", "清除", "已校准", "校准为")

	// Nothing to say without a number, and what is no number is said.
	tt.Click("校准")
	tt.Frame()
	if a.quotaCfg.Baseline != (quota.Baseline{}) || a.quotaSyncErr != "" {
		t.Fatalf("calibrated with nothing typed: %+v, %q", a.quotaCfg.Baseline, a.quotaSyncErr)
	}
	for _, bad := range []string{"abc", "0", "-3", "NaN"} {
		a.quotaUsedGB = bad
		tt.Frame()
		w.click("校准")
		if keptQuota(t, a).Baseline != (quota.Baseline{}) || !hasTextContaining(tt, "当前已用要填大于 0 的数字") {
			t.Errorf("calibrating %q: kept %+v, %q", bad, keptQuota(t, a).Baseline, tt.Texts())
		}
	}

	// 120.5 GB used, where this computer has counted 10 × 2 + 8 × 0.5 + 6 =
	// 30 GB of the cycle.
	a.quotaUsedGB = ""
	tt.Frame()
	w.click("当前已用校准")
	tt.Type("120.5")
	w.click("校准")
	used := int64(120.5 * gb)
	said := quota.Baseline{UsedBytes: used, LocalAtBaseline: 30 * gb, RecordedAt: testNow}
	if b := keptQuota(t, a).Baseline; b.UsedBytes != said.UsedBytes || b.LocalAtBaseline != said.LocalAtBaseline ||
		!b.RecordedAt.Equal(said.RecordedAt) || a.quotaUsedGB != "" || a.quotaSyncErr != "" || a.quotaCalibrating {
		t.Fatalf("calibrated: kept %+v, field %q, error %q", b, a.quotaUsedGB, a.quotaSyncErr)
	}
	w.present("calibrated", "已于 12/7 15:30 校准为 120.5 GB（跨过下个重置日自动清零）", "清除")
	w.absent("calibrated", about, "当前已用要填")
	snapshot(t, tt, "settings-quota-calibrated")

	// The overview: what was said, and nothing counted since.
	w.page(pageOverview)
	q := a.data.ov.quota
	if !q.Calibrated || q.EffectiveUsed != used || q.BilledBytes != 30*gb || q.Remaining != 200*gb-used || !q.BaselineAt.Equal(testNow) ||
		q.ProjectedBytes == 0 || len(a.data.ov.quotas) != 1 {
		t.Fatalf("the plan, calibrated: %+v", q)
	}
	w.present("the overview", "套餐配额", "已校准 "+formatBytes(used)+" / 200 GB",
		"剩余 "+formatBytes(200*gb-used)+" · 校准于 12/7 15:30 · 本机增量 "+formatBytes(0))
	w.absent("the overview", "已折算", "本机已用", "服务端已用", "才有记录")
	snapshot(t, tt, "overview-quota-calibrated")

	// What is carried from here on counts, each node at its rate: 2 GB at
	// one, and 1 GB at twice.
	w.carry(11, "日本 03", 2*gb)
	w.again()
	if q := a.data.ov.quota; !q.Calibrated || q.EffectiveUsed != used+2*gb || q.BilledBytes != 32*gb {
		t.Fatalf("2 GB later: %+v", q)
	}
	w.present("2 GB later", "剩余 "+formatBytes(200*gb-used-2*gb)+" · 校准于 12/7 15:30 · 本机增量 2.00 GB")
	w.carry(12, "香港 01 [2x]", gb)
	w.again()
	if q := a.data.ov.quota; q.EffectiveUsed != used+4*gb || q.BilledBytes != 34*gb {
		t.Fatalf("4 GB later: %+v", q)
	}

	// Another rate for a node changes what this computer has counted, of
	// before the calibration too, and not what was used since it: 日本 at
	// 3 counts 8 × 3 instead of 8, of which 6 × 2 more were of before.
	w.page(pageSettings)
	a.quotaRulePat, a.quotaRuleMult = "日本", "3"
	tt.Frame()
	w.click("添加规则")
	if b := keptQuota(t, a).Baseline; b.UsedBytes != used || b.LocalAtBaseline != 46*gb || !b.RecordedAt.Equal(testNow) {
		// Counted now 34 + 16 = 50 GB, and then 30 + 16 = 46: used since is
		// 4 GB still.
		t.Fatalf("the baseline with another rate: %+v", b)
	}
	w.page(pageOverview)
	if q := a.data.ov.quota; !q.Calibrated || q.BilledBytes != 50*gb || q.EffectiveUsed != used+4*gb {
		t.Fatalf("with another rate: %+v", q)
	}
	// From here on the node counts at its new rate.
	w.carry(13, "日本 03", gb)
	w.again()
	if q := a.data.ov.quota; q.EffectiveUsed != used+7*gb {
		t.Fatalf("1 GB at the new rate: %+v", q)
	}
	w.page(pageSettings)
	w.click("移除倍率规则 日本")
	w.page(pageOverview)
	if q := a.data.ov.quota; q.BilledBytes != 35*gb || q.EffectiveUsed != used+7*gb {
		t.Fatalf("the rate removed: %+v", q)
	}

	// Another day to start over on is another count of this computer's,
	// and what was used stays what it was.
	w.page(pageSettings)
	a.quotaResetDay = "6"
	tt.Frame()
	w.click("保存")
	w.page(pageOverview)
	if q := a.data.ov.quota; !q.Calibrated || q.DaysLeft != 30 || q.EffectiveUsed != used+7*gb {
		t.Fatalf("a cycle from the 6th: %+v", q)
	}
	w.page(pageSettings)
	a.quotaResetDay = "1"
	tt.Frame()
	w.click("保存")
	w.page(pageOverview)
	if q := a.data.ov.quota; !q.Calibrated || q.BilledBytes != 35*gb || q.EffectiveUsed != used+7*gb {
		t.Fatalf("a cycle from the 1st again: %+v", q)
	}

	// What a subscription reports counts every device, and goes before
	// what was said once; without it, that holds again.
	back.subs = []kernel.SubscriptionInfo{{Provider: "机场A", Upload: 5 * gb, Download: 55 * gb, Total: 500 * gb}}
	w.again()
	if q := a.data.ov.quota; q.Calibrated || q.EffectiveUsed != 60*gb {
		t.Fatalf("with a provider: %+v", q)
	}
	w.present("with a provider", "服务端已用 60.0 GB / 200 GB")
	w.absent("with a provider", "已校准", "校准于")
	w.page(pageSettings)
	w.present("the settings with a provider", "已于 12/7 15:30 校准为 120.5 GB；订阅报告了已用流量，现在以订阅的为准。")
	back.subs = nil
	w.page(pageOverview)
	w.again()

	// Once the plan starts over, what was said of the cycle before says
	// nothing: the count is this computer's again.
	a.now = func() time.Time { return testNow.AddDate(0, 1, 0) }
	w.again()
	if q := a.data.ov.quota; q.Calibrated || q.EffectiveUsed != q.BilledBytes || q.BilledBytes != 0 {
		t.Fatalf("a cycle later: %+v", q)
	}
	w.absent("a cycle later", "已校准", "校准于")
	w.page(pageSettings)
	w.present("the settings a cycle later", about)
	w.absent("the settings a cycle later", "清除", "校准为")
	a.now = func() time.Time { return testNow }
	w.again()

	// Forgotten by its button.
	w.present("back in the cycle", "已于 12/7 15:30 校准为 120.5 GB（跨过下个重置日自动清零）")
	w.click("清除")
	if cfg := keptQuota(t, a); cfg.Baseline != (quota.Baseline{}) || cfg.TotalBytes != 200*gb {
		t.Fatalf("cleared: %+v", cfg)
	}
	w.present("cleared", about)
	w.absent("cleared", "清除", "校准为")
	w.page(pageOverview)
	if q := a.data.ov.quota; q.Calibrated || q.EffectiveUsed != 35*gb {
		t.Fatalf("cleared: %+v", q)
	}
	w.present("cleared", "已折算 35.0 GB / 200 GB")

	// A plan bought once keeps what was said for good.
	w.page(pageSettings)
	a.quotaResetDay, a.quotaUsedGB = "0", "80"
	tt.Frame()
	w.click("校准")
	if cfg := keptQuota(t, a); !cfg.NoReset || cfg.Baseline.UsedBytes != 80*gb {
		t.Fatalf("a plan bought once, calibrated: %+v", cfg)
	}
	w.present("a plan bought once", "已于 12/7 15:30 校准为 80 GB（一次性套餐，一直有效）")
	a.now = func() time.Time { return testNow.AddDate(1, 0, 0) }
	w.page(pageOverview)
	w.again()
	if q := a.data.ov.quota; !q.Calibrated || q.EffectiveUsed != 80*gb {
		t.Fatalf("a plan bought once, a year later: %+v", q)
	}
}

// TestQuotaCalibrationOfAFirstCycle is a plan on a computer whose records
// began in the cycle: what was used before them is not known, until the
// user says what is used, which is of the whole cycle.
func TestQuotaCalibrationOfAFirstCycle(t *testing.T) {
	const gb = 1 << 30
	a, _ := newTestApp(t)
	a.now = func() time.Time { return testNow.AddDate(0, 0, -9) } // 28 November
	a.setQuota(quota.Config{Enabled: true, TotalBytes: 200 * gb, ResetDay: 1})
	a.quotaForm()
	w := newQuotaWindow(t, a)
	if !hasTextContaining(w.tt, "本周期自 11/24 起才有记录") || hasTextContaining(w.tt, "预计") {
		t.Fatalf("a cycle that began before the records: %q", w.tt.Texts())
	}
	w.page(pageSettings)
	a.quotaUsedGB = "190"
	w.tt.Frame()
	w.click("校准")
	counted := a.quotaCfg.Baseline.LocalAtBaseline
	if counted <= 0 || a.quotaCfg.Baseline.UsedBytes != 190*gb || a.quotaCfg.TotalBytes != 200*gb {
		t.Fatalf("calibrated: %+v, %q", a.quotaCfg.Baseline, a.quotaSyncErr)
	}
	w.page(pageOverview)
	q := a.data.ov.quota
	if !q.Calibrated || q.EffectiveUsed != 190*gb || q.BilledBytes != counted || q.ProjectedBytes == 0 || !q.OverrunLikely {
		t.Fatalf("the plan: %+v", q)
	}
	w.present("calibrated", "已校准 190 GB / 200 GB", "按目前速度，周期末约 "+formatBytes(q.ProjectedBytes)+"，超出 "+formatBytes(q.ProjectedBytes-q.TotalBytes))
	w.absent("calibrated", "才有记录")
}

// TestQuotaPools is a plan of several pools: made of the one plan, each
// with a name, the words its nodes are known by, a quota, a day to start
// over on, a subscription and a calibration of its own, each a card of the
// overview; and removed again, down to the one plan.
func TestQuotaPools(t *testing.T) {
	const gb = 1 << 30
	a, back := newQuotaApp(t)
	w := newQuotaWindow(t, a)
	tt := w.tt
	pools := func() []quota.Pool { return keptQuota(t, a).Pools }

	// One plan at first, and nothing of pools but the way to them.
	w.page(pageSettings)
	w.present("one plan", "多流量池", "+ 新增流量池", "套餐总量 (GB)", "每月重置日 (1-31，0 为不重置)", "保存", "同步")
	w.absent("one plan", "池名称", "节点关键词", "移除流量池")
	w.click("启用套餐配额与倍率折算")
	w.click("套餐总量")
	tt.Type("100")
	w.click("保存")

	// A second pool: the one plan is the first of them, as it was, and the
	// fields are the new one's.
	w.click("+ 新增流量池")
	cfg := keptQuota(t, a)
	if len(cfg.Pools) != 2 || cfg.Pools[0] != (quota.Pool{ID: "p1", Name: "默认", TotalBytes: 100 * gb, ResetDay: 1}) ||
		cfg.Pools[1] != (quota.Pool{ID: "p2", Name: "池 2", ResetDay: 1}) || cfg.TotalBytes != 100*gb || !cfg.Enabled {
		t.Fatalf("a second pool: %+v", cfg)
	}
	if a.chosenPool() != "p2" || a.quotaPoolName != "池 2" || a.quotaPoolMatch != "" || a.quotaTotalGB != "" || a.quotaResetDay != "1" {
		t.Fatalf("the fields of the new pool: %q %q %q %q %q", a.chosenPool(), a.quotaPoolName, a.quotaPoolMatch, a.quotaTotalGB, a.quotaResetDay)
	}
	w.present("two pools", "流量池 默认", "流量池 池 2", "池名称（显示在总览的卡片上）", "节点关键词（逗号分隔，留空为全部节点）", "池名称", "节点关键词", "移除流量池 池 2",
		"当前：总量取订阅报告的，每月 1 日重置")
	for name, chosen := range map[string]bool{"流量池 默认": false, "流量池 池 2": true} {
		if tab, ok := tt.AccessByRole(ui.RoleTab, name); !ok || tab.Selected != chosen {
			t.Errorf("the pill %q: %+v, found %v", name, tab, ok)
		}
	}

	// Its name, its nodes, its quota and its day, kept by the one button.
	a.quotaPoolName, a.quotaPoolMatch, a.quotaTotalGB, a.quotaResetDay = "  日本线 ", "日本，JP;; jp", "50", "4"
	tt.Frame()
	w.click("保存")
	if p := pools()[1]; p != (quota.Pool{ID: "p2", Name: "日本线", Match: "日本, JP", TotalBytes: 50 * gb, ResetDay: 4}) || a.quotaSyncErr != "" {
		t.Fatalf("the second pool: %+v, error %q", p, a.quotaSyncErr)
	}
	if cfg := keptQuota(t, a); cfg.TotalBytes != 100*gb || cfg.ResetDay != 1 || a.quotaPoolName != "日本线" || a.quotaPoolMatch != "日本, JP" {
		t.Fatalf("the one plan is the first pool: %+v, fields %q %q", cfg, a.quotaPoolName, a.quotaPoolMatch)
	}
	w.present("the second pool", "流量池 日本线", "移除流量池 日本线", "当前：总量 50.0 GB，每月 4 日重置")

	// The first pool, chosen by its pill: the fields are its own.
	w.click("流量池 默认")
	if a.chosenPool() != "p1" || a.quotaPoolName != "默认" || a.quotaTotalGB != "100" || a.quotaResetDay != "1" {
		t.Fatalf("the first pool chosen: %q %q %q %q", a.chosenPool(), a.quotaPoolName, a.quotaTotalGB, a.quotaResetDay)
	}
	w.present("the first pool", "当前：总量 100 GB，每月 1 日重置", "移除流量池 默认")
	a.quotaPoolMatch = "香港, 美国"
	tt.Frame()
	w.click("保存")
	if p := pools()[0]; p.Match != "香港, 美国" || p.TotalBytes != 100*gb {
		t.Fatalf("the first pool: %+v", p)
	}
	snapshot(t, tt, "settings-quota-pools")
	// The sidebar's foot says each pool on every page, as its card does.
	w.present("the foot", "默认 已用 24.0 GB / 100 GB，24%", "日本线 已用 6.00 GB / 50.0 GB，12%")

	// The overview: a card for each, side by side, each counting the nodes
	// of its own over its own cycle. 香港 and 美国 since the 1st: 10 × 2 +
	// 8 × 0.5 = 24 GB; 日本 since the 4th: 6 GB.
	w.page(pageOverview)
	qs := a.data.ov.quotas
	if len(qs) != 2 || qs[0].Name != "默认" || qs[0].PoolID != "p1" || qs[0].BilledBytes != 24*gb || qs[0].RawProxyBytes != 18*gb ||
		qs[0].TotalBytes != 100*gb || qs[0].DaysLeft != 25 || qs[1].Name != "日本线" || qs[1].BilledBytes != 6*gb ||
		qs[1].TotalBytes != 50*gb || qs[1].DaysLeft != 28 || qs[1].HasMultipliers || !qs[0].Active || !qs[1].Active {
		t.Fatalf("the pools: %+v", qs)
	}
	if q := a.data.ov.quota; q.PoolID != "p1" || q.BilledBytes != 24*gb {
		t.Errorf("the first of the plans: %+v", q)
	}
	w.present("the overview", "套餐配额 · 默认", "套餐配额 · 日本线", "已折算 24.0 GB / 100 GB", "本机已用 6.00 GB / 50.0 GB",
		"本周期剩 25 天 · 1/1 重置", "本周期剩 28 天 · 1/4 重置", "剩余 44.0 GB")
	first, _ := tt.Find("套餐配额 · 默认")
	second, _ := tt.Find("套餐配额 · 日本线")
	month, _ := tt.Find("本月")
	clock, _ := tt.Find("一天里的流量 · 今天")
	if !near(first.Y, second.Y) || !near(first.H, second.H) || !near(first.W, second.W) || first.W < 380 || !near(first.X+first.W+inset, second.X) ||
		!(month.Y+month.H <= first.Y && first.Y+first.H <= clock.Y) {
		t.Errorf("the cards of the pools at %+v and %+v, between %+v and %+v", first, second, month, clock)
	}
	snapshot(t, tt, "overview-quota-pools")
	tt.SetDark(true)
	tt.Frame()
	snapshot(t, tt, "overview-quota-pools-dark")
	tt.SetDark(false)
	// In a narrow window one stands under the other, each as wide as the
	// page, with nothing of them outside the window.
	tt.SetSize(860, 1900)
	tt.Frame()
	first, _ = tt.Find("套餐配额 · 默认")
	second, _ = tt.Find("套餐配额 · 日本线")
	if !near(first.X, second.X) || !near(first.W, second.W) || first.W < 600 || first.Y+first.H > second.Y || first.X < sidebarWidth || first.X+first.W > 860 {
		t.Errorf("the cards of the pools in a window 860 wide at %+v and %+v", first, second)
	}
	for _, s := range []string{"已折算 24.0 GB / 100 GB", "本机已用 6.00 GB / 50.0 GB", "本周期剩 28 天 · 1/4 重置"} {
		if r, ok := tt.Find(s); !ok || r.X < sidebarWidth || r.X+r.W > 860 || r.W <= 0 {
			t.Errorf("%q at %+v in a window 860 wide", s, r)
		}
	}
	capture(t, tt, "overview-quota-pools-narrow")

	// The settings at that size: each row of fields stands in the window,
	// its fields wide enough to type in, and its button beside them.
	w.page(pageSettings)
	for _, row := range [][]string{{"池名称", "节点关键词", "移除流量池 默认"}, {"套餐总量", "每月重置日", "保存"}, {"当前已用校准", "校准"},
		{"订阅链接", "同步"}, {"关键词", "倍率", "添加规则"}} {
		head, _ := tt.Find(row[0])
		for i, name := range row {
			least := float32(120)
			if i == len(row)-1 {
				least = 1 // the button
			}
			r, ok := tt.Find(name)
			if !ok || r.W < least || r.X < sidebarWidth || r.X+r.W > 860 || r.Y < head.Y || r.Y+r.H > head.Y+head.H {
				t.Errorf("%s at %+v in a window 860 wide, the first of its row at %+v", name, r, head)
			}
		}
	}
	for _, s := range []string{"流量池 默认", "流量池 日本线", "+ 新增流量池", "多流量池"} {
		if r, ok := tt.Find(s); !ok || r.X < sidebarWidth || r.X+r.W > 860 {
			t.Errorf("%q at %+v in a window 860 wide", s, r)
		}
	}
	capture(t, tt, "settings-quota-pools-narrow")
	tt.SetSize(1060, 1900)
	tt.Frame()

	// A pool is calibrated by itself, against what its own nodes carried.
	w.click("流量池 日本线")
	w.click("当前已用校准")
	tt.Type("40")
	w.click("校准")
	if p := pools(); p[1].Baseline.UsedBytes != 40*gb || p[1].Baseline.LocalAtBaseline != 6*gb || !p[1].Baseline.RecordedAt.Equal(testNow) ||
		p[0].Baseline != (quota.Baseline{}) || keptQuota(t, a).Baseline != (quota.Baseline{}) {
		t.Fatalf("the second pool calibrated: %+v", p)
	}
	w.present("the second pool calibrated", "已于 12/7 15:30 校准为 40 GB（跨过下个重置日自动清零）", "清除")
	w.click("流量池 默认")
	w.absent("the first pool", "清除", "校准为")
	w.carry(11, "日本 03", gb)
	w.carry(12, "香港 01 [2x]", gb)
	w.page(pageOverview)
	w.again()
	if qs := a.data.ov.quotas; qs[0].Calibrated || qs[0].EffectiveUsed != 26*gb || !qs[1].Calibrated || qs[1].EffectiveUsed != 41*gb {
		t.Fatalf("the pools, one calibrated: %+v", qs)
	}
	w.present("one calibrated", "已折算 26.0 GB / 100 GB", "已校准 41.0 GB / 50.0 GB")
	// Other nodes for the pool, and what was used of it stays: 香港 counts
	// against it too from here on.
	w.page(pageSettings)
	w.click("流量池 日本线")
	a.quotaPoolMatch = "日本, 香港"
	tt.Frame()
	w.click("保存")
	w.page(pageOverview)
	if q := a.data.ov.quotas[1]; !q.Calibrated || q.EffectiveUsed != 41*gb || q.BilledBytes != 7*gb+22*gb {
		t.Fatalf("the pool with other nodes: %+v", q)
	}
	w.page(pageSettings)
	a.quotaPoolMatch = "日本, JP"
	tt.Frame()
	w.click("保存")

	// The subscription of a pool is asked through the proxy this computer
	// uses, and what it answers is that pool's.
	type asking struct{ address, proxy string }
	var asked []asking
	answer := quota.SubInfo{Source: quota.SourceSubscription, Upload: gb, Download: 9 * gb, Total: 60 * gb, UpdatedAt: testNow}
	a.fetchUserinfoVia = func(_ context.Context, rawURL, proxyServer string) (quota.SubInfo, error) {
		asked = append(asked, asking{rawURL, proxyServer})
		return answer, nil
	}
	const address = "https://jp.example.com/sub?token=s3cr3t"
	back.proxy = sysproxy.State{ProxyEnabled: true, ProxyServer: "127.0.0.1:7890"}
	w.click("订阅链接")
	tt.Type(address)
	w.click("同步")
	if p := pools(); len(asked) != 1 || asked[0] != (asking{address, "127.0.0.1:7890"}) || p[1].SubURL != address || p[1].CachedSub != answer ||
		p[0].SubURL != "" || p[0].CachedSub != (quota.SubInfo{}) || keptQuota(t, a).SubURL != "" || a.quotaSyncErr != "" {
		t.Fatalf("the second pool synced: asked %+v, pools %+v, error %q", asked, p, a.quotaSyncErr)
	}
	w.present("synced", "订阅报告：已用 10.0 GB / 60.0 GB（订阅链接同步于 12/7 15:30）",
		"已于 12/7 15:30 校准为 40 GB；订阅报告了已用流量，现在以订阅的为准。")
	// Without a proxy it is asked without one.
	back.proxy = sysproxy.State{ProxyServer: "127.0.0.1:7890"}
	w.click("同步")
	if len(asked) != 2 || asked[1] != (asking{address, ""}) {
		t.Fatalf("asked without a proxy: %+v", asked)
	}
	w.page(pageOverview)
	if q := a.data.ov.quotas[1]; q.Calibrated || q.EffectiveUsed != 10*gb || q.TotalBytes != 50*gb {
		t.Fatalf("the pool with a subscription: %+v", q)
	}
	w.present("a pool's subscription", "服务端已用 10.0 GB / 50.0 GB")

	// A third pool, and no more than there may be.
	w.page(pageSettings)
	w.click("+ 新增流量池")
	if p := pools(); len(p) != 3 || p[2].ID != "p3" || p[2].Name != "池 3" || a.chosenPool() != "p3" || a.quotaSubURL != "" {
		t.Fatalf("a third pool: %+v, chosen %q", p, a.chosenPool())
	}
	for len(a.quotaCfg.Pools) < quotaPoolsMost {
		a.addQuotaPool()
	}
	tt.Frame()
	w.absent("as many pools as there may be", "+ 新增流量池")
	a.addQuotaPool()
	if len(a.quotaCfg.Pools) != quotaPoolsMost || !strings.Contains(a.quotaSyncErr, "最多") {
		t.Fatalf("more pools than there may be: %d, %q", len(a.quotaCfg.Pools), a.quotaSyncErr)
	}
	for len(a.quotaCfg.Pools) > 3 {
		a.removeQuotaPool(a.quotaCfg.Pools[len(a.quotaCfg.Pools)-1].ID)
	}
	a.chooseQuotaPool("p3")
	tt.Frame()
	tt.Frame()

	// Removed by its button: the first of those left is chosen.
	w.click("移除流量池 池 3")
	if p := pools(); len(p) != 2 || p[1].ID != "p2" || a.chosenPool() != "p1" || a.quotaPoolName != "默认" {
		t.Fatalf("the third pool removed: %+v, chosen %q", p, a.chosenPool())
	}
	// The first removed: the one plan is the pool that is left, which
	// stays a pool, as it is of some nodes only, and cannot be removed.
	w.click("移除流量池 默认")
	cfg = keptQuota(t, a)
	if len(cfg.Pools) != 1 || cfg.Pools[0].ID != "p2" || cfg.TotalBytes != 50*gb || cfg.ResetDay != 4 || cfg.SubURL != address ||
		cfg.CachedSub != answer || cfg.Baseline.UsedBytes != 40*gb || a.chosenPool() != "p2" || a.quotaTotalGB != "50" {
		t.Fatalf("one pool left: %+v, chosen %q", cfg, a.chosenPool())
	}
	w.present("one pool left", "流量池 日本线", "池名称", "+ 新增流量池")
	w.absent("one pool left", "移除流量池")
	w.page(pageOverview)
	if qs := a.data.ov.quotas; len(qs) != 1 || qs[0].Name != "日本线" || qs[0].BilledBytes != 7*gb {
		t.Fatalf("one pool left: %+v", qs)
	}
	card, _ := tt.Find("套餐配额 · 日本线")
	if card.W < 700 {
		t.Errorf("the card of the one pool at %+v", card)
	}
	// Known by no words, every node counts against it; it stays a pool, by
	// its name.
	w.page(pageSettings)
	a.quotaPoolMatch = " , "
	tt.Frame()
	w.click("保存")
	cfg = keptQuota(t, a)
	if len(cfg.Pools) != 1 || cfg.Pools[0].Match != "" || cfg.Pools[0].Name != "日本线" || cfg.TotalBytes != 50*gb {
		t.Fatalf("a pool of every node: %+v", cfg)
	}
	w.page(pageOverview)
	if qs := a.data.ov.quotas; len(qs) != 1 || qs[0].Name != "日本线" || qs[0].RawProxyBytes != 26*gb {
		t.Fatalf("a pool of every node: %+v", qs)
	}
	// A pool added to it and removed again leaves the one plan, as it was
	// before there were pools.
	w.page(pageSettings)
	w.click("+ 新增流量池")
	if p := pools(); len(p) != 2 || p[1].ID != "p3" || p[1].Name != "池 2" {
		t.Fatalf("a pool added: %+v", p)
	}
	w.click("移除流量池 池 2")
	cfg = keptQuota(t, a)
	if len(cfg.Pools) != 0 || cfg.TotalBytes != 50*gb || cfg.ResetDay != 4 || cfg.SubURL != address || cfg.CachedSub != answer ||
		cfg.Baseline.UsedBytes != 40*gb || a.chosenPool() != "" || a.quotaTotalGB != "50" || a.quotaResetDay != "4" || a.quotaSubURL != address {
		t.Fatalf("the one plan again: %+v", cfg)
	}
	w.present("the one plan again", "+ 新增流量池", "当前：总量 50.0 GB，每月 4 日重置")
	w.absent("the one plan again", "池名称", "节点关键词", "流量池 日本线", "移除流量池")
	w.page(pageOverview)
	if qs := a.data.ov.quotas; len(qs) != 1 || qs[0].Name != "" || qs[0].PoolID != "" || qs[0].RawProxyBytes != 26*gb {
		t.Fatalf("the one plan again: %+v", qs)
	}
	w.present("the one plan again", "套餐配额")
	w.absent("the one plan again", "套餐配额 · ")

	// Pools that are not counted show nothing, and what a kernel reports
	// shows as the one plan.
	a.setQuota(quota.Config{Pools: []quota.Pool{{ID: "p1", Name: "甲", Match: "香港", TotalBytes: 10 * gb, ResetDay: 1}, {ID: "p2", Name: "乙", ResetDay: 1}}})
	w.again()
	if len(a.data.ov.quotas) != 0 || a.data.ov.quota.Active || hasTextContaining(tt, "套餐配额") {
		t.Fatalf("pools that are not counted: %+v", a.data.ov.quotas)
	}
	back.subs = []kernel.SubscriptionInfo{{Provider: "机场A", Upload: gb, Download: gb, Total: 500 * gb}}
	w.again()
	if qs := a.data.ov.quotas; len(qs) != 1 || qs[0].Name != "" || qs[0].Sub.Source != "机场A" {
		t.Fatalf("pools that are not counted, beside a provider: %+v", qs)
	}
}

// TestClientSubscriptions is what the clients on this computer keep of
// their subscriptions, found without the user setting anything up: a plan
// in the overview, and said in the settings, beside what a kernel reports.
func TestClientSubscriptions(t *testing.T) {
	const gb = 1 << 30
	a, back := newQuotaApp(t)
	expire := time.Date(2027, 3, 1, 0, 0, 0, 0, time.Local)
	back.subs = []kernel.SubscriptionInfo{
		{Provider: "Sparkle · 机场A", Upload: 5 * gb, Download: 55 * gb, Total: 500 * gb, Expire: expire.Unix()},
	}
	w := newQuotaWindow(t, a)
	tt := w.tt

	// Nothing is set up, and the plan shows.
	q := a.data.ov.quota
	if a.quotaCfg.Enabled || !q.Active || q.Sub.Source != "Sparkle · 机场A" || q.EffectiveUsed != 60*gb || q.TotalBytes != 500*gb {
		t.Fatalf("a client's plan: %+v", q)
	}
	w.present("a client's plan", "套餐配额", "服务端已用 60.0 GB / 500 GB", "已用 12%", "本周期剩 25 天 · 1/1 重置 · 2027/3/1 到期",
		"剩余 440 GB · 本机代理 24.0 GB → 折算 30.0 GB · 本机占比 50% · 来自客户端 Sparkle · 机场A")
	w.absent("a client's plan", "来自订阅源")
	snapshot(t, tt, "overview-quota-client")

	w.page(pageSettings)
	w.present("the settings", "自动发现订阅：已用 60.0 GB / 500 GB，2027/3/1 到期（来自客户端 Sparkle · 机场A）")
	w.absent("the settings", "内核报告：", "只读取订阅回应里的")
	snapshot(t, tt, "settings-quota-client")

	// Beside what a kernel's proxy provider reports: the largest first.
	back.subs = append(back.subs, kernel.SubscriptionInfo{Provider: "机场B", Upload: gb, Download: gb, Total: 800 * gb},
		kernel.SubscriptionInfo{Provider: "no quota", Download: gb})
	w.again()
	w.present("with a provider", "内核报告：已用 2.00 GB / 800 GB（来自订阅源 机场B）",
		"自动发现订阅：已用 60.0 GB / 500 GB，2027/3/1 到期（来自客户端 Sparkle · 机场A）")
	first, _ := tt.Find("内核报告：已用 2.00 GB / 800 GB（来自订阅源 机场B）")
	second, _ := tt.Find("自动发现订阅：已用 60.0 GB / 500 GB，2027/3/1 到期（来自客户端 Sparkle · 机场A）")
	if first.Y >= second.Y {
		t.Errorf("the larger quota at %+v, the smaller at %+v", first, second)
	}
	w.absent("with a provider", "no quota")

	// A pool takes the subscription whose name holds one of its words, and
	// says how many are none of its own.
	a.setQuota(quota.Config{Enabled: true, Pools: []quota.Pool{
		{ID: "p1", Name: "甲", Match: "机场A, 香港", ResetDay: 1},
		{ID: "p2", Name: "乙", Match: "日本", TotalBytes: 20 * gb, ResetDay: 1},
	}})
	a.chooseQuotaPool("p1")
	w.again()
	w.present("a pool of the client's subscription", "流量池 甲", "流量池 乙",
		"自动发现订阅：已用 60.0 GB / 500 GB，2027/3/1 到期（来自客户端 Sparkle · 机场A）",
		"另发现 1 个订阅，名称里没有这个流量池的节点关键词，不计入它。")
	w.absent("a pool of the client's subscription", "内核报告：")
	w.click("流量池 乙")
	w.present("a pool of no subscription", "另发现 2 个订阅，名称里没有这个流量池的节点关键词，不计入它。")
	w.absent("a pool of no subscription", "自动发现订阅：", "内核报告：")
	w.page(pageOverview)
	qs := a.data.ov.quotas
	if len(qs) != 2 || qs[0].Sub.Source != "Sparkle · 机场A" || qs[0].TotalBytes != 500*gb || qs[0].EffectiveUsed != 60*gb ||
		qs[1].Sub.Valid() || qs[1].TotalBytes != 20*gb || qs[1].EffectiveUsed != 6*gb {
		t.Fatalf("the pools: %+v", qs)
	}
	w.present("the pools", "套餐配额 · 甲", "套餐配额 · 乙", "服务端已用 60.0 GB / 500 GB", "本机已用 6.00 GB / 20.0 GB")
}

// TestSyncError is what is said of a subscription that did not tell what
// is left of its plan: why, and never its address.
func TestSyncError(t *testing.T) {
	const address = "https://sub.example.com/api/v1/client/subscribe?token=s3cr3t-t0ken"
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connectex: connection refused")}
	noProxy := &net.OpError{Op: "proxyconnect", Net: "tcp", Err: errors.New("connectex: connection refused")}
	lookup := &net.DNSError{Err: "no such host", Name: "sub.example.com", IsNotFound: true}
	for _, c := range []struct {
		err  error
		want string
	}{
		{quota.ErrBadURL, "订阅链接要以 http:// 或 https:// 开头。"},
		{quota.ErrNoUserinfo, "订阅没有返回流量信息（Subscription-Userinfo）：可以直接填写套餐总量，再用“当前已用校准”填一次已用的流量。"},
		{context.DeadlineExceeded, "订阅服务器没有在限定时间内回应。"},
		{&net.DNSError{Err: "i/o timeout", Name: "sub.example.com", IsTimeout: true}, "订阅服务器没有在限定时间内回应。"},
		{&quota.StatusError{Code: 403}, "订阅服务器拒绝了请求（HTTP 403）：链接可能已失效，或不接受这样的访问。"},
		{&quota.StatusError{Code: 404}, "订阅服务器上没有这个链接（HTTP 404）：检查链接是否完整。"},
		{&quota.StatusError{Code: 502}, "订阅服务器出错了（HTTP 502）：稍后再试。"},
		{&quota.StatusError{Code: 429}, "订阅服务器返回了 HTTP 429。"},
		{lookup, "找不到订阅服务器：检查链接里的域名，或网络是否通。"},
		{refused, "连不上订阅服务器：检查网络，或开启代理后再试。"},
		{noProxy, "连不上系统代理：检查代理客户端是否在运行。"},
		{&quota.ViaError{Proxy: noProxy, Direct: lookup}, "经系统代理：连不上系统代理：检查代理客户端是否在运行。直连：找不到订阅服务器：检查链接里的域名，或网络是否通。"},
		{&quota.ViaError{Proxy: &quota.StatusError{Code: 502}, Direct: &quota.StatusError{Code: 502}}, "订阅服务器出错了（HTTP 502）：稍后再试。经系统代理和直连都是这样。"},
		{errors.New("dial tcp: lookup sub.example.com: no such host"), "dial tcp: lookup sub.example.com: no such host"},
	} {
		if got := syncError(c.err); got != c.want {
			t.Errorf("syncError(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	// Should an error say the address, or what of it holds the token, that
	// is not shown.
	for _, said := range []string{
		"Get \"" + address + "\": EOF",
		"GET /api/v1/client/subscribe?token=s3cr3t-t0ken: EOF",
		"bad query token=s3cr3t-t0ken",
	} {
		if got := withoutAddress(said, address); strings.Contains(got, "s3cr3t") || strings.Contains(got, "subscribe") || !strings.Contains(got, "EOF") && !strings.Contains(got, "bad query") {
			t.Errorf("withoutAddress(%q) = %q", said, got)
		}
	}
	if got := withoutAddress("dial tcp: lookup sub.example.com: no such host", address); got != "dial tcp: lookup sub.example.com: no such host" {
		t.Errorf("an error that says the host alone: %q", got)
	}

	// In the window: a subscription that answers with an error of its own.
	a, _ := newQuotaApp(t)
	a.fetchUserinfoVia = func(context.Context, string, string) (quota.SubInfo, error) {
		return quota.SubInfo{}, &quota.ViaError{Proxy: noProxy, Direct: &quota.StatusError{Code: 403}}
	}
	w := newQuotaWindow(t, a)
	w.page(pageSettings)
	w.click("订阅链接")
	w.tt.Type(address)
	w.click("同步")
	if want := "同步失败：经系统代理：连不上系统代理：检查代理客户端是否在运行。直连：订阅服务器拒绝了请求（HTTP 403）：链接可能已失效，或不接受这样的访问。"; a.quotaSyncErr != want || !w.tt.HasText(want) {
		t.Errorf("the error of a subscription: %q", a.quotaSyncErr)
	}
	for _, s := range w.tt.Texts() {
		if strings.Contains(s, "同步失败") && strings.Contains(s, "s3cr3t") {
			t.Errorf("the error says the token: %q", s)
		}
	}
}

// TestPoolsOfAKeptPlan is a plan as an earlier build kept it, of one plan
// and no pools: it is read as it was, and kept as it was until pools are
// made of it.
func TestPoolsOfAKeptPlan(t *testing.T) {
	const gb = 1 << 30
	a, _ := newQuotaApp(t)
	const kept = `{"enabled":true,"totalBytes":107374182400,"resetDay":15,"subURL":"https://sub.example.com/s?token=t","rules":[{"pattern":"日本","multiplier":3}]}`
	if err := a.st.SetSetting(quota.SettingKey, kept); err != nil {
		t.Fatal(err)
	}
	b := newApp(a.st, a.col, a.path)
	if cfg := b.quotaCfg; !cfg.Enabled || cfg.TotalBytes != 100*gb || cfg.ResetDay != 15 || len(cfg.Pools) != 0 || len(cfg.Rules) != 1 ||
		b.chosenPool() != "" || b.quotaTotalGB != "100" || b.quotaResetDay != "15" || b.quotaPoolName != "" {
		t.Fatalf("a plan kept by an earlier build: %+v", cfg)
	}
	// Saved as it is, it is kept with nothing more.
	if !b.saveQuota() {
		t.Fatal(b.quotaSyncErr)
	}
	if again, _ := b.st.Setting(quota.SettingKey); again != kept {
		t.Errorf("kept again as %s, was %s", again, kept)
	}
	// Words a pool's nodes are known by, and names, as they are typed.
	for typed, want := range map[string]string{"": "", " , ；": "", "zgo": "zgo", "ZGO，zgo; 香港\nHK": "ZGO, 香港, HK", " a b ,c": "a b, c"} {
		if got := strings.Join(matchWords(typed), ", "); got != want {
			t.Errorf("matchWords(%q) = %q, want %q", typed, got, want)
		}
	}
	if got := poolName("  日本 \n 专线  "); got != "日本 专线" {
		t.Errorf("poolName = %q", got)
	}
	if got := poolName(strings.Repeat("长", 40)); len([]rune(got)) != quotaNameMost {
		t.Errorf("a long name is %d runes", len([]rune(got)))
	}
}

// TestCycleNodes is the store read once for each cycle the plans count
// over: pools that start over on one day are counted from one reading.
func TestCycleNodes(t *testing.T) {
	a, _ := newQuotaApp(t)
	var failed error
	nodes := cycleNodes(a.st, testNow, func(err error) {
		if err != nil {
			failed = err
		}
	})
	first, same, unset := nodes(1, false), nodes(1, false), nodes(0, false)
	sixth, whole, wholeToo := nodes(6, false), nodes(0, true), nodes(15, true)
	if failed != nil {
		t.Fatal(failed)
	}
	if len(first) != 3 || &first[0] != &same[0] || &first[0] != &unset[0] {
		t.Errorf("a cycle read again: %+v, %+v, %+v", first, same, unset)
	}
	if len(sixth) != 2 || &sixth[0] == &first[0] || len(whole) != 3 || &whole[0] != &wholeToo[0] || &whole[0] == &first[0] {
		t.Errorf("the other cycles: %+v, %+v, %+v", sixth, whole, wholeToo)
	}
	sum := func(nodes []quota.NodeUsage) (n int64) {
		for _, u := range nodes {
			n += u.Bytes
		}
		return n
	}
	// 24 GB since the 1st, 14 since the 6th, and 30 more of the cycle before.
	if sum(first) != 24<<30 || sum(sixth) != 14<<30 || sum(whole) != 54<<30 {
		t.Errorf("the cycles carried %d, %d and %d", sum(first), sum(sixth), sum(whole))
	}
	if cycleOf(0, false) != cycleOf(1, false) || cycleOf(40, false) != cycleOf(31, false) || cycleOf(3, true) != cycleOf(9, true) || cycleOf(3, false) == cycleOf(3, true) {
		t.Error("cycles that are one are told apart, or the other way")
	}
}

// TestAutoSyncQuota is the subscriptions of a plan's pools asked on their
// own once what they said is an hour old: through the proxy, one at a time,
// not again while the last answer is fresh, and after a failure not before
// quotaAutoRetry; a plan not counted, or a pool with no subscription, is
// never asked, and what is typed in the settings stays.
func TestAutoSyncQuota(t *testing.T) {
	const gb = 1 << 30
	a, back := newQuotaApp(t)
	back.proxy = sysproxy.State{ProxyEnabled: true, ProxyServer: "127.0.0.1:7890"}
	const zgo, rn = "https://zgo.example.com/q", "https://rn.example.com/q"
	fresh := quota.SubInfo{Source: quota.SourceSubscription, Upload: gb, Total: 500 * gb, UpdatedAt: testNow.Add(-10 * time.Minute)}
	cfg := quota.Config{Pools: []quota.Pool{
		{ID: "p1", Name: "ZGO", Match: "zgo", ResetDay: 2, SubURL: zgo, CachedSub: fresh},
		{ID: "p2", Name: "RN", Match: "rn-", ResetDay: 1, SubURL: rn},
		{ID: "p3", Name: "无订阅", ResetDay: 1},
	}}
	if !a.setQuota(cfg) {
		t.Fatal(a.quotaSyncErr)
	}
	type asking struct{ address, proxy string }
	var asked []asking
	var fail error
	clock := testNow // when an answer comes, as FetchUserinfo stamps it
	a.fetchUserinfoVia = func(_ context.Context, rawURL, proxyServer string) (quota.SubInfo, error) {
		asked = append(asked, asking{rawURL, proxyServer})
		if fail != nil {
			return quota.SubInfo{}, fail
		}
		return quota.SubInfo{Source: quota.SourceSubscription, Upload: 30 * gb, Download: 40 * gb, Total: 3000 * gb, UpdatedAt: clock}, nil
	}

	// Not counted: nothing is asked.
	a.autoSyncQuota(testNow)
	if len(asked) != 0 {
		t.Fatalf("a plan not counted was asked: %+v", asked)
	}
	cfg.Enabled = true
	a.setQuota(cfg)

	// What is typed in the settings is left as it is.
	a.chooseQuotaPool("p2")
	a.quotaTotalGB = "123"

	// RN has never answered: it alone is asked, through the proxy.
	a.autoSyncQuota(testNow)
	if len(asked) != 1 || asked[0] != (asking{rn, "127.0.0.1:7890"}) || a.quotaAutoSyncing {
		t.Fatalf("asked %+v", asked)
	}
	if p := keptQuota(t, a).Pools; p[1].CachedSub.Used() != 70*gb || p[0].CachedSub != fresh || a.quotaTotalGB != "123" {
		t.Fatalf("after the question: %+v, typed %q", p, a.quotaTotalGB)
	}
	// Both answers fresh: nothing more.
	a.autoSyncQuota(testNow.Add(30 * time.Minute))
	if len(asked) != 1 {
		t.Fatalf("a fresh answer was asked again: %+v", asked)
	}
	// An hour on, ZGO's answer is old and it is asked, then RN's.
	clock = testNow.Add(51 * time.Minute)
	a.autoSyncQuota(clock)
	clock = testNow.Add(61 * time.Minute)
	a.autoSyncQuota(clock)
	if len(asked) != 3 || asked[1].address != zgo || asked[2].address != rn {
		t.Fatalf("old answers asked again: %+v", asked)
	}

	// A failure is not said, and waits before it is asked again.
	fail = errors.New("unreachable")
	later := testNow.Add(3 * time.Hour)
	a.autoSyncQuota(later)
	a.autoSyncQuota(later.Add(time.Minute))
	if len(asked) != 5 || a.quotaSyncErr != "" {
		t.Fatalf("after failing: asked %+v, error %q", asked, a.quotaSyncErr)
	}
	a.autoSyncQuota(later.Add(5 * time.Minute))
	if len(asked) != 5 {
		t.Fatalf("asked again before the retry: %+v", asked)
	}
	a.autoSyncQuota(later.Add(quotaAutoRetry))
	if len(asked) != 6 {
		t.Fatalf("not asked again after the retry: %+v", asked)
	}

	// While the user's own question is on its way, none of its own.
	a.quotaSyncing = true
	a.autoSyncQuota(later.Add(time.Hour))
	if len(asked) != 6 {
		t.Fatalf("asked while the user asks: %+v", asked)
	}
}
