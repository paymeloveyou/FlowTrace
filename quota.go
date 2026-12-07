package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"flowtrace/internal/kernel"
	"flowtrace/internal/quota"
	"flowtrace/internal/store"
	"flowtrace/internal/tally"
)

// The plan is what a subscription sells: a quota of traffic, which starts
// over on a day of the month, and which the proxy nodes use up at rates of
// their own (internal/quota). What is kept of it is one setting of the
// store; the overview shows how it stands, the settings edit it, and the
// ranking says the rate of each node beside its name.

// quotaGB is the bytes of a gigabyte, as the sizes are written here.
const quotaGB = 1 << 30

// quotaMostGB is the largest quota that can be given: far more than any
// plan has, and what in bytes is still a number.
const quotaMostGB = 1e7

// quotaOf is the plan the store keeps, as its setting says it; a setting
// that is not understood is no plan.
func quotaOf(kept string) quota.Config {
	var cfg quota.Config
	if kept == "" || json.Unmarshal([]byte(kept), &cfg) != nil {
		return quota.Config{}
	}
	return cfg
}

// quotaForm writes the plan as it is kept into the fields of the settings
// page. A plan without a day starts over on the 1st, and one that never
// starts over is written as the day 0.
func (a *app) quotaForm() {
	cfg := a.quotaCfg
	a.quotaTotalGB = ""
	if cfg.TotalBytes > 0 {
		a.quotaTotalGB = strconv.FormatFloat(math.Round(float64(cfg.TotalBytes)/quotaGB*1000)/1000, 'f', -1, 64)
	}
	a.quotaResetDay = strconv.Itoa(min(max(cfg.ResetDay, 1), 31))
	if cfg.NoReset {
		a.quotaResetDay = "0"
	}
	a.quotaSubURL = cfg.SubURL
}

// setQuota keeps the plan, in the store and here, and has the overview ask
// for it anew. It reports whether the store took it.
func (a *app) setQuota(cfg quota.Config) bool {
	kept, err := json.Marshal(cfg)
	if err == nil {
		err = a.st.SetSetting(quota.SettingKey, string(kept))
	}
	if err != nil {
		a.quotaSyncErr = "保存套餐设置失败：" + err.Error()
		return false
	}
	a.quotaCfg = cfg
	a.quotaRev++
	return true
}

// quotaFields reads the fields of the settings page into the plan as it is
// kept: its quota, the day it starts over on and the subscription's
// address. What else is kept of it stays, but what the subscription last
// answered when its address is another. ok is false, with what is wrong
// said, when a field holds what it cannot.
func (a *app) quotaFields() (cfg quota.Config, ok bool) {
	cfg = a.quotaCfg
	cfg.TotalBytes = 0
	if s := strings.TrimSpace(a.quotaTotalGB); s != "" {
		gb, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(gb) || gb <= 0 || gb > quotaMostGB {
			a.quotaSyncErr = "套餐总量要填大于 0 的数字，单位是 GB；留空则用订阅报告的总量。"
			return cfg, false
		}
		cfg.TotalBytes = int64(math.Round(gb * quotaGB))
	}
	day := 1
	if s := strings.TrimSpace(a.quotaResetDay); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 31 {
			a.quotaSyncErr = "每月重置日要填 1 到 31；一次性的套餐不重置，填 0。"
			return cfg, false
		}
		day = n
	}
	cfg.ResetDay, cfg.NoReset = day, day == 0
	address := strings.TrimSpace(a.quotaSubURL)
	if address != "" {
		if u, err := url.Parse(address); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			a.quotaSyncErr = "订阅链接要以 http:// 或 https:// 开头。"
			return cfg, false
		}
	}
	if address != cfg.SubURL {
		// Another subscription, or none: what the last one answered is not
		// of it.
		cfg.SubURL, cfg.CachedSub = address, quota.SubInfo{}
	}
	return cfg, true
}

// saveQuota keeps the plan as the fields of the settings page say it.
func (a *app) saveQuota() bool {
	cfg, ok := a.quotaFields()
	if !ok || !a.setQuota(cfg) {
		return false
	}
	a.quotaSyncErr = ""
	a.quotaForm()
	return true
}

// enableQuota turns the counting of the plan on or off.
func (a *app) enableQuota(on bool) {
	cfg := a.quotaCfg
	cfg.Enabled = on
	if a.setQuota(cfg) {
		a.quotaSyncErr = ""
	}
}

// syncTimeout is how long the subscription has to say what is left of its
// plan, asked both ways it may be.
const syncTimeout = 30 * time.Second

// syncQuota keeps the plan as the fields say it, and asks the subscription
// what is left of it: on a goroutine, which hands the answer over. Only the
// answer's Subscription-Userinfo header is read (quota.FetchUserinfo).
func (a *app) syncQuota() {
	if a.quotaSyncing || !a.saveQuota() {
		return
	}
	address := a.quotaCfg.SubURL
	if address == "" {
		a.quotaSyncErr = "先填订阅链接，再同步。"
		return
	}
	fetch := a.fetchUserinfo
	if fetch == nil {
		fetch = quota.FetchUserinfo
	}
	a.quotaSyncing = true
	answer := func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
		info, err := fetch(ctx, address)
		cancel()
		a.update(func() {
			a.quotaSyncing = false
			// The subscription was changed while it was asked: the answer is
			// of another.
			if a.quotaCfg.SubURL != address {
				return
			}
			if err != nil {
				a.quotaSyncErr = "同步失败：" + syncError(err)
				return
			}
			cfg := a.quotaCfg
			cfg.CachedSub = info
			if a.setQuota(cfg) {
				a.quotaSyncErr = ""
			}
		})
	}
	if a.inline {
		answer()
	} else {
		go answer()
	}
}

// syncError says why a subscription did not tell what is left of its plan.
// The address is never in it: it holds the subscription's token.
func syncError(err error) string {
	switch {
	case errors.Is(err, quota.ErrBadURL):
		return "订阅链接要以 http:// 或 https:// 开头。"
	case errors.Is(err, quota.ErrNoUserinfo):
		return "订阅没有返回流量信息（Subscription-Userinfo），可以直接填写套餐总量。"
	case errors.Is(err, context.DeadlineExceeded):
		return "订阅服务器没有在限定时间内回应。"
	}
	return err.Error()
}

// addQuotaRule adds the rate the fields give for the nodes whose names hold
// a word; a word that has a rate already is given the new one, at its place
// among the rules: the first rule that fits a node is the one that counts.
func (a *app) addQuotaRule() {
	word := strings.TrimSpace(a.quotaRulePat)
	if word == "" {
		a.quotaSyncErr = "要填节点名里的关键词。"
		return
	}
	// As it is said: 2, 0.5, or with what marks a rate in a node's name.
	s := strings.TrimSpace(a.quotaRuleMult)
	for _, mark := range []string{"x", "X", "×", "倍"} {
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, mark), mark))
	}
	rate, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(rate) || rate < 0 || rate > 100 {
		a.quotaSyncErr = "倍率要填 0 到 100 之间的数字，例如 2 或 0.5；填 0 表示不计流量。"
		return
	}
	cfg := a.quotaCfg
	// A list of its own: a question on its way reads the one before.
	rules := make([]quota.Rule, 0, len(cfg.Rules)+1)
	found := false
	for _, r := range cfg.Rules {
		if strings.EqualFold(strings.TrimSpace(r.Pattern), word) {
			r.Multiplier, found = rate, true
		}
		rules = append(rules, r)
	}
	if !found {
		rules = append(rules, quota.Rule{Pattern: word, Multiplier: rate})
	}
	cfg.Rules = rules
	if a.setQuota(cfg) {
		a.quotaRulePat, a.quotaRuleMult, a.quotaSyncErr = "", "", ""
	}
}

// removeQuotaRule removes the rule at a place among the rules.
func (a *app) removeQuotaRule(i int) {
	cfg := a.quotaCfg
	if i < 0 || i >= len(cfg.Rules) {
		return
	}
	rules := make([]quota.Rule, 0, len(cfg.Rules)-1)
	rules = append(rules, cfg.Rules[:i]...)
	cfg.Rules = append(rules, cfg.Rules[i+1:]...)
	if a.setQuota(cfg) {
		a.quotaSyncErr = ""
	}
}

// plan is how the plan stands now: what each proxy node carried since the
// quota last started over, or, of a plan that never does, of all that is
// recorded, each at its node's rate. There is none unless the user counts
// one, or a kernel's proxy provider reports a quota.
func (r request) plan(note func(error)) quota.Report {
	subs := r.col.Subscriptions()
	if !r.quota.Enabled && len(subs) == 0 {
		return quota.Report{}
	}
	f := store.Filter{Kinds: []tally.Kind{tally.Proxy}}
	if !r.quota.NoReset {
		f.From, f.To = quota.CycleSpan(r.now, r.quota.ResetDay)
	}
	rows, err := r.st.Top(f, store.DimNode, 0)
	note(err)
	nodes := make([]quota.NodeUsage, 0, len(rows))
	for _, row := range rows {
		nodes = append(nodes, quota.NodeUsage{Node: row.Name, Bytes: row.Bytes()})
	}
	return quota.Evaluate(r.quota, subs, nodes, r.now)
}

// nodeRate is the rate a proxy node's traffic counts against the plan at,
// and whether it is another than 1: what the ranking says beside the node.
func (a *app) nodeRate(node string) (rate float64, shown bool) {
	rate = quota.MultiplierOf(tally.Proxy, node, a.quotaCfg.Rules)
	return rate, rate != 1
}

// quotaServer reports whether what is used of the plan is what the
// subscription counted, on every device, rather than what this computer
// carried.
func quotaServer(q *quota.Report) bool {
	return q.Sub.Valid() && q.Sub.Used() > q.BilledBytes
}

// quotaUsedName names what is used of the plan: what the subscription
// counted, what this computer carried at the nodes' rates, or, where every
// node counts once, what this computer carried.
func quotaUsedName(q *quota.Report) string {
	switch {
	case quotaServer(q):
		return "服务端已用"
	case q.HasMultipliers:
		return "已折算"
	}
	return "本机已用"
}

// quotaUsed says what is used of the plan, and of how much.
func quotaUsed(q *quota.Report) string {
	s := quotaUsedName(q) + " " + formatBytes(q.EffectiveUsed)
	if q.TotalBytes > 0 {
		s += " / " + formatBytes(q.TotalBytes)
	}
	return s
}

// quotaCycle says where in its cycle the plan is, and when it ends.
func quotaCycle(q *quota.Report, now time.Time) string {
	s := "一次性套餐"
	if !q.To.IsZero() {
		s = fmt.Sprintf("本周期剩 %d 天 · %d/%d 重置", q.DaysLeft, int(q.To.Month()), q.To.Day())
	}
	if q.Sub.Expire > 0 {
		end := time.Unix(q.Sub.Expire, 0).In(now.Location())
		if end.After(now) {
			s += " · " + end.Format("2006/1/2") + " 到期"
		} else {
			s += " · 已于 " + end.Format("2006/1/2") + " 到期"
		}
	}
	return s
}

// quotaFacts is what else is to know of the plan's use: what this computer
// sent through a proxy and what that counts as, its share of what the
// subscription counted, and when the subscription was last asked.
func quotaFacts(q *quota.Report, now time.Time) string {
	var facts []string
	// What is left of the quota, or how far past it the plan is.
	switch over := q.EffectiveUsed - q.TotalBytes; {
	case q.TotalBytes <= 0:
	case over > 0:
		facts = append(facts, "已超出 "+formatBytes(over))
	case over == 0:
		facts = append(facts, "已用完")
	default:
		facts = append(facts, "剩余 "+formatBytes(q.Remaining))
	}
	switch {
	case q.HasMultipliers:
		facts = append(facts, "本机代理 "+formatBytes(q.RawProxyBytes)+" → 折算 "+formatBytes(q.BilledBytes))
	case quotaServer(q):
		facts = append(facts, "本机代理 "+formatBytes(q.RawProxyBytes))
	}
	if quotaServer(q) {
		facts = append(facts, "本机占比 "+formatShare(q.BilledBytes, q.Sub.Used()))
	}
	if q.Sub.Valid() {
		facts = append(facts, subSource(q.Sub, now))
	}
	return strings.Join(facts, " · ")
}

// subSource says where what a subscription says is from: a kernel's proxy
// provider, which the kernel keeps up to date, or the subscription's own
// address, as it answered when it was last asked.
func subSource(sub quota.SubInfo, now time.Time) string {
	if sub.Source != quota.SourceSubscription {
		return "来自订阅源 " + sub.Source
	}
	if sub.UpdatedAt.IsZero() {
		return "来自订阅链接"
	}
	at := sub.UpdatedAt.In(now.Location())
	layout := "1/2 15:04"
	if at.Year() != now.Year() {
		layout = "2006/1/2 15:04"
	}
	return "订阅链接同步于 " + at.Format(layout)
}

// subSummary says what a subscription reports of its plan, in a line.
func subSummary(sub quota.SubInfo, now time.Time) string {
	s := "已用 " + formatBytes(sub.Used())
	if sub.Total > 0 {
		s += " / " + formatBytes(sub.Total)
	}
	if sub.Expire > 0 {
		s += "，" + time.Unix(sub.Expire, 0).In(now.Location()).Format("2006/1/2") + " 到期"
	}
	return s + "（" + subSource(sub, now) + "）"
}

// providerSub is the quota the kernels' proxy providers report: the largest
// of them, as the plan takes it (quota.Evaluate).
func providerSub(subs []kernel.SubscriptionInfo) (sub quota.SubInfo, ok bool) {
	for _, p := range subs {
		if p.Total > sub.Total {
			sub = quota.SubInfo{Source: p.Provider, Upload: p.Upload, Download: p.Download, Total: p.Total, Expire: p.Expire}
		}
	}
	return sub, sub.Valid()
}

// planSummary says the plan as it is kept, in a line.
func planSummary(cfg quota.Config) string {
	s := "总量取订阅报告的"
	if cfg.TotalBytes > 0 {
		s = "总量 " + formatBytes(cfg.TotalBytes)
	}
	if cfg.NoReset {
		return "当前：" + s + "，一次性套餐，不重置"
	}
	return fmt.Sprintf("当前：%s，每月 %d 日重置", s, min(max(cfg.ResetDay, 1), 31))
}
