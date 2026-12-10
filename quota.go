package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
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

// quotaPoolsMost is how many pools the plan may be counted as, and
// quotaNameMost how long the name of one may be, in runes.
const (
	quotaPoolsMost = 8
	quotaNameMost  = 24
)

// poolAt is the place among the pools of cfg of the one of an ID, or -1.
func poolAt(cfg quota.Config, id string) int {
	for i, p := range cfg.Pools {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// planIn is the plan of cfg of an ID: the pool of that ID, or, of a plan
// that is of no pools, the one plan, whose ID is none. ok is false where
// cfg has no such plan: the pool was removed, or the one plan made pools.
func planIn(cfg quota.Config, id string) (plan quota.Pool, ok bool) {
	if i := poolAt(cfg, id); i >= 0 {
		return cfg.Pools[i], true
	}
	if len(cfg.Pools) == 0 && id == "" {
		return cfg.DefaultPool(), true
	}
	return quota.Pool{}, false
}

// onePlan is cfg with its one plan made what its first pool says. The one
// plan is what is counted while the pools are not (quota.EvaluateAll), and
// what a build that knows no pools reads.
func onePlan(cfg quota.Config) quota.Config {
	if len(cfg.Pools) > 0 {
		p := cfg.Pools[0]
		cfg.TotalBytes, cfg.ResetDay, cfg.NoReset = p.TotalBytes, p.ResetDay, p.NoReset
		cfg.SubURL, cfg.CachedSub, cfg.Baseline = p.SubURL, p.CachedSub, p.Baseline
	}
	return cfg
}

// withPlan is cfg with its plan of an ID made p; cfg as it is where it has
// no such plan (planIn).
func withPlan(cfg quota.Config, id string, p quota.Pool) quota.Config {
	if i := poolAt(cfg, id); i >= 0 {
		// A list of its own: a question on its way reads the one before.
		pools := append([]quota.Pool(nil), cfg.Pools...)
		pools[i] = p
		cfg.Pools = pools
		return onePlan(cfg)
	}
	if len(cfg.Pools) == 0 && id == "" {
		cfg.TotalBytes, cfg.ResetDay, cfg.NoReset = p.TotalBytes, p.ResetDay, p.NoReset
		cfg.SubURL, cfg.CachedSub, cfg.Baseline = p.SubURL, p.CachedSub, p.Baseline
	}
	return cfg
}

// planIDs are the IDs of the plans of cfg, in their order: of its pools, or
// the one plan's, which is none.
func planIDs(cfg quota.Config) []string {
	if len(cfg.Pools) == 0 {
		return []string{""}
	}
	ids := make([]string, len(cfg.Pools))
	for i, p := range cfg.Pools {
		ids[i] = p.ID
	}
	return ids
}

// chosenPool is the ID of the plan the settings page edits: the pool last
// chosen, or the first once that one is gone; none where the plan is of no
// pools.
func (a *app) chosenPool() string {
	if poolAt(a.quotaCfg, a.quotaPool) >= 0 {
		return a.quotaPool
	}
	if len(a.quotaCfg.Pools) > 0 {
		return a.quotaCfg.Pools[0].ID
	}
	return ""
}

// chosenPlan is the plan the settings page edits.
func (a *app) chosenPlan() quota.Pool {
	plan, _ := planIn(a.quotaCfg, a.chosenPool())
	return plan
}

// poolTitle is what a pool is called where it is chosen: its name, or, of
// one without, its place among the pools.
func poolTitle(p quota.Pool, i int) string {
	if p.Name != "" {
		return p.Name
	}
	return fmt.Sprintf("池 %d", i+1)
}

// poolName is the name of a pool as it is kept: of one line, and no longer
// than a name may be.
func poolName(typed string) string {
	name := strings.Join(strings.Fields(typed), " ")
	if r := []rune(name); len(r) > quotaNameMost {
		name = strings.TrimSpace(string(r[:quotaNameMost]))
	}
	return name
}

// matchWords are the words a pool knows its nodes by, as they were typed
// with commas, semicolons or line ends between them: each once, in any case
// of letters (quota.MatchNode).
func matchWords(typed string) []string {
	var words []string
	for _, word := range strings.FieldsFunc(typed, func(r rune) bool { return strings.ContainsRune(",，;；\n\r", r) }) {
		word = strings.TrimSpace(word)
		if word == "" || slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, word) }) {
			continue
		}
		words = append(words, word)
	}
	return words
}

// gbOf writes bytes as gigabytes, to the thousandth, as the fields hold
// them.
func gbOf(bytes int64) string {
	return strconv.FormatFloat(math.Round(float64(bytes)/quotaGB*1000)/1000, 'f', -1, 64)
}

// quotaForm writes the plan the settings page edits, as it is kept, into
// the fields of the page. A plan without a day starts over on the 1st, and
// one that never starts over is written as the day 0.
func (a *app) quotaForm() {
	a.quotaPool = a.chosenPool()
	plan := a.chosenPlan()
	a.quotaTotalGB = ""
	if plan.TotalBytes > 0 {
		a.quotaTotalGB = gbOf(plan.TotalBytes)
	}
	a.quotaResetDay = strconv.Itoa(min(max(plan.ResetDay, 1), 31))
	if plan.NoReset {
		a.quotaResetDay = "0"
	}
	a.quotaSubURL = plan.SubURL
	a.quotaPoolName, a.quotaPoolMatch = plan.Name, plan.Match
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

// quotaFields reads the fields of the settings page into the plan they edit,
// as it is kept: its quota, the day it starts over on and the subscription's
// address, and of a pool its name and the words its nodes are known by.
// What else is kept of it stays, but what the subscription last answered
// when its address is another. ok is false, with what is wrong said, when a
// field holds what it cannot.
func (a *app) quotaFields() (cfg quota.Config, ok bool) {
	cfg = a.quotaCfg
	id := a.chosenPool()
	plan, _ := planIn(cfg, id)
	plan.TotalBytes = 0
	if s := strings.TrimSpace(a.quotaTotalGB); s != "" {
		gb, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(gb) || gb <= 0 || gb > quotaMostGB {
			a.quotaSyncErr = "套餐总量要填大于 0 的数字，单位是 GB；留空则用订阅报告的总量。"
			return cfg, false
		}
		plan.TotalBytes = int64(math.Round(gb * quotaGB))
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
	plan.ResetDay, plan.NoReset = day, day == 0
	address := strings.TrimSpace(a.quotaSubURL)
	if address != "" {
		if u, err := url.Parse(address); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			a.quotaSyncErr = "订阅链接要以 http:// 或 https:// 开头。"
			return cfg, false
		}
	}
	if address != plan.SubURL {
		// Another subscription, or none: what the last one answered is not
		// of it.
		plan.SubURL, plan.CachedSub = address, quota.SubInfo{}
	}
	if id != "" {
		plan.Name = poolName(a.quotaPoolName)
		plan.Match = strings.Join(matchWords(a.quotaPoolMatch), ", ")
	}
	return withPlan(cfg, id, plan), true
}

// saveQuota keeps the plan as the fields of the settings page say it.
func (a *app) saveQuota() bool {
	before := a.quotaCfg
	cfg, ok := a.quotaFields()
	if !ok || !a.setQuota(cfg) {
		return false
	}
	a.quotaSyncErr = ""
	a.quotaForm()
	a.rebaseQuota(before)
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

// addQuotaPool adds a pool to the plan, and has the settings page edit it.
// The first one added makes the one plan a pool too, the first of them: a
// plan of pools counts each against the nodes of its own.
func (a *app) addQuotaPool() {
	cfg := a.quotaCfg
	if len(cfg.Pools) >= quotaPoolsMost {
		a.quotaSyncErr = fmt.Sprintf("最多可以有 %d 个流量池。", quotaPoolsMost)
		return
	}
	// A list of its own: a question on its way reads the one before.
	pools := append(make([]quota.Pool, 0, len(cfg.Pools)+2), cfg.Pools...)
	if len(pools) == 0 {
		first := cfg.DefaultPool()
		first.ID, first.Name = "p1", "默认"
		pools = append(pools, first)
	}
	// An ID no pool has had while these were kept, and a name none has.
	added := quota.Pool{ResetDay: 1}
	last := 0
	for _, p := range pools {
		if n, err := strconv.Atoi(strings.TrimPrefix(p.ID, "p")); err == nil {
			last = max(last, n)
		}
	}
	added.ID = "p" + strconv.Itoa(last+1)
	for n := len(pools) + 1; added.Name == ""; n++ {
		name := fmt.Sprintf("池 %d", n)
		if !slices.ContainsFunc(pools, func(p quota.Pool) bool { return p.Name == name }) {
			added.Name = name
		}
	}
	cfg.Pools = append(pools, added)
	if a.setQuota(onePlan(cfg)) {
		a.chooseQuotaPool(added.ID)
	}
}

// chooseQuotaPool has the settings page edit the pool of an ID: its fields
// hold that pool as it is kept, and what was typed of another is gone.
func (a *app) chooseQuotaPool(id string) {
	a.quotaPool, a.quotaUsedGB, a.quotaSyncErr = id, "", ""
	a.quotaForm()
}

// removeQuotaPool removes the pool of an ID from the plan, but the last of
// them. A pool left alone that every node counts against is the one plan
// again, as it was before there were pools.
func (a *app) removeQuotaPool(id string) {
	cfg := a.quotaCfg
	i := poolAt(cfg, id)
	if i < 0 || len(cfg.Pools) < 2 {
		return
	}
	pools := make([]quota.Pool, 0, len(cfg.Pools)-1)
	pools = append(pools, cfg.Pools[:i]...)
	cfg.Pools = append(pools, cfg.Pools[i+1:]...)
	cfg = onePlan(cfg)
	if len(cfg.Pools) == 1 && len(matchWords(cfg.Pools[0].Match)) == 0 {
		cfg.Pools = nil
	}
	if a.setQuota(cfg) {
		a.chooseQuotaPool(a.chosenPool())
	}
}

// cycle is what a plan counts the traffic of: a month from a day of it on,
// or all that is recorded.
type cycle struct {
	day   int
	whole bool
}

func cycleOf(resetDay int, noReset bool) cycle {
	if noReset {
		return cycle{whole: true}
	}
	return cycle{day: min(max(resetDay, 1), 31)}
}

// cycleNodes answers what each proxy node carried in the cycle now is in of
// a plan that starts over on a day, or of all that is recorded for one that
// never does. The store is read once for each cycle asked of: pools that
// start over on one day are counted from one reading.
func cycleNodes(st *store.Store, now time.Time, note func(error)) func(resetDay int, noReset bool) []quota.NodeUsage {
	read := map[cycle][]quota.NodeUsage{}
	return func(resetDay int, noReset bool) []quota.NodeUsage {
		of := cycleOf(resetDay, noReset)
		if nodes, ok := read[of]; ok {
			return nodes
		}
		f := store.Filter{Kinds: []tally.Kind{tally.Proxy}}
		if !of.whole {
			f.From, f.To = quota.CycleSpan(now, of.day)
		}
		rows, err := st.Top(f, store.DimNode, 0)
		note(err)
		nodes := make([]quota.NodeUsage, 0, len(rows))
		for _, row := range rows {
			nodes = append(nodes, quota.NodeUsage{Node: row.Name, Bytes: row.Bytes()})
		}
		read[of] = nodes
		return nodes
	}
}

// countedOf is what this computer has counted for the plan of an ID of cfg
// in its cycle: the traffic of its nodes, each at its rate.
func countedOf(cfg quota.Config, id string, nodes func(resetDay int, noReset bool) []quota.NodeUsage, now time.Time) int64 {
	plan, ok := planIn(cfg, id)
	if !ok {
		return 0
	}
	return quota.EvaluatePool(plan, cfg.Rules, nil, nodes(plan.ResetDay, plan.NoReset), now).BilledBytes
}

// sameCounting reports whether the plan of an ID counts the same traffic
// the same way in two plans: over one cycle, of the same nodes, at the same
// rates.
func sameCounting(a, b quota.Config, id string) bool {
	was, had := planIn(a, id)
	is, has := planIn(b, id)
	return had && has && cycleOf(was.ResetDay, was.NoReset) == cycleOf(is.ResetDay, is.NoReset) &&
		slices.Equal(matchWords(was.Match), matchWords(is.Match)) && slices.Equal(a.Rules, b.Rules)
}

// sameCalibration reports whether two baselines are of one saying of what
// was used.
func sameCalibration(a, b quota.Baseline) bool {
	return a.UsedBytes == b.UsedBytes && a.RecordedAt.Equal(b.RecordedAt)
}

// calibrateQuota keeps what the user says is used of the plan now, in GB,
// beside what this computer has counted for the plan in its cycle up to
// now: from here on, what is used is what was said and what is counted
// since (quota.Baseline). The plan is kept as the fields say it first, as
// that is what is counted; the counting is read on a goroutine, which hands
// it over.
func (a *app) calibrateQuota() {
	if a.quotaCalibrating {
		return
	}
	s := strings.TrimSpace(a.quotaUsedGB)
	gb, err := strconv.ParseFloat(s, 64)
	used := int64(math.Round(gb * quotaGB))
	if s == "" || err != nil || math.IsNaN(gb) || gb <= 0 || gb > quotaMostGB || used <= 0 {
		a.quotaSyncErr = "当前已用要填大于 0 的数字，单位是 GB。"
		return
	}
	if !a.saveQuota() {
		return
	}
	id, cfg, now := a.chosenPool(), a.quotaCfg, a.now()
	st, col := a.st, a.col
	a.quotaCalibrating = true
	answer := func() {
		// The last seconds are still in the collector.
		err := col.Flush()
		counted := countedOf(cfg, id, cycleNodes(st, now, func(e error) {
			if err == nil {
				err = e
			}
		}), now)
		a.update(func() {
			a.quotaCalibrating = false
			if err != nil {
				a.quotaSyncErr = "校准失败：" + err.Error()
				return
			}
			// What was counted is of the plan as it was asked for.
			if !sameCounting(cfg, a.quotaCfg, id) {
				a.quotaSyncErr = "套餐设置在校准时变了，请再校准一次。"
				return
			}
			plan, _ := planIn(a.quotaCfg, id)
			plan.Baseline = quota.Baseline{UsedBytes: used, LocalAtBaseline: counted, RecordedAt: now}
			if a.setQuota(withPlan(a.quotaCfg, id, plan)) {
				a.quotaUsedGB, a.quotaSyncErr = "", ""
			}
		})
	}
	if a.inline {
		answer()
	} else {
		go answer()
	}
}

// clearCalibration forgets what the user said was used of the plan the
// settings page edits.
func (a *app) clearCalibration() {
	id := a.chosenPool()
	plan, ok := planIn(a.quotaCfg, id)
	if !ok {
		return
	}
	plan.Baseline = quota.Baseline{}
	if a.setQuota(withPlan(a.quotaCfg, id, plan)) {
		a.quotaSyncErr = ""
	}
}

// rebaseQuota keeps what the user said was used of the plans true across a
// change of what counts against them: another day to start over on, other
// nodes, other rates. A baseline holds what this computer had counted when
// it was said (quota.Baseline), and counted otherwise that is another
// number, which would show as traffic that never was, or hide what comes.
// So what was counted then is moved by as much as what is counted now
// moved: what was used since it was said stays what it was, to the byte.
// before is the plan as it was; the store is read on a goroutine.
func (a *app) rebaseQuota(before quota.Config) {
	after := a.quotaCfg
	var ids []string
	for _, id := range planIDs(after) {
		was, had := planIn(before, id)
		is, _ := planIn(after, id)
		if had && is.Baseline.UsedBytes > 0 && sameCalibration(was.Baseline, is.Baseline) && !sameCounting(before, after, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	st, now := a.st, a.now()
	answer := func() {
		var err error
		nodes := cycleNodes(st, now, func(e error) {
			if err == nil {
				err = e
			}
		})
		moved := make([]int64, len(ids))
		for i, id := range ids {
			moved[i] = countedOf(after, id, nodes, now) - countedOf(before, id, nodes, now)
		}
		a.update(func() {
			if err != nil {
				return
			}
			cfg, changed := a.quotaCfg, false
			for i, id := range ids {
				plan, ok := planIn(cfg, id)
				is, _ := planIn(after, id)
				// Said anew or forgotten since: there is nothing to move.
				if !ok || moved[i] == 0 || !sameCalibration(plan.Baseline, is.Baseline) {
					continue
				}
				plan.Baseline.LocalAtBaseline += moved[i]
				cfg, changed = withPlan(cfg, id, plan), true
			}
			if changed {
				a.setQuota(cfg)
			}
		})
	}
	if a.inline {
		answer()
	} else {
		go answer()
	}
}

// syncTimeout is how long the subscription has to say what is left of its
// plan, asked both ways it may be.
const syncTimeout = 30 * time.Second

// syncQuota keeps the plan as the fields say it, and asks its subscription
// what is left of it: on a goroutine, which hands the answer over. Only the
// answer's Subscription-Userinfo header is read (quota.FetchUserinfoVia).
// It is asked through the proxy this computer sends its traffic to, where
// it has one, as many a subscription answers only there, and without it
// when the proxy does not carry the question.
func (a *app) syncQuota() {
	if a.quotaSyncing || !a.saveQuota() {
		return
	}
	id := a.chosenPool()
	address := a.chosenPlan().SubURL
	if address == "" {
		a.quotaSyncErr = "先填订阅链接，再同步。"
		return
	}
	fetch, server := a.userinfoFetch()
	a.quotaSyncing = true
	answer := func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
		info, err := fetch(ctx, address, server)
		cancel()
		a.update(func() {
			a.quotaSyncing = false
			// The subscription was changed while it was asked, or its plan
			// removed: the answer is of another.
			plan, ok := planIn(a.quotaCfg, id)
			if !ok || plan.SubURL != address {
				return
			}
			if err != nil {
				a.quotaSyncErr = "同步失败：" + withoutAddress(syncError(err), address)
				return
			}
			plan.CachedSub = info
			if a.setQuota(withPlan(a.quotaCfg, id, plan)) {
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

// userinfoFetch is how a subscription is asked what is left of its plan,
// and the proxy it is asked through: the one this computer sends its
// traffic to, where it has one.
func (a *app) userinfoFetch() (fetch func(ctx context.Context, rawURL, proxyServer string) (quota.SubInfo, error), server string) {
	if p := a.col.Proxy(); p.ProxyEnabled {
		server = p.ProxyServer
	}
	fetch = a.fetchUserinfoVia
	switch one := a.fetchUserinfo; {
	case fetch != nil:
	case one != nil:
		fetch = func(ctx context.Context, rawURL, _ string) (quota.SubInfo, error) { return one(ctx, rawURL) }
	default:
		fetch = quota.FetchUserinfoVia
	}
	return fetch, server
}

// quotaAutoEvery is how old what a subscription last answered may grow
// before it is asked again on its own, and quotaAutoRetry how long one
// that could not be asked waits to be asked again.
const (
	quotaAutoEvery = time.Hour
	quotaAutoRetry = 10 * time.Minute
)

// autoSyncQuota asks a subscription of the plans counted what is left of
// its plan, on its own, where what it last answered is older than
// quotaAutoEvery: what the server counts goes on, and with it every device
// and what passed while FlowTrace was closed. One question at a time, none
// while the user's own is on its way, and the fields of the settings page
// are left as they are typed. What goes wrong is not said: the settings
// page tells when the subscription last answered, and its button still asks.
func (a *app) autoSyncQuota(now time.Time) {
	if a.quotaSyncing || a.quotaAutoSyncing || !a.quotaCfg.Enabled {
		return
	}
	for _, id := range planIDs(a.quotaCfg) {
		plan, _ := planIn(a.quotaCfg, id)
		address := plan.SubURL
		if address == "" || now.Sub(plan.CachedSub.UpdatedAt) < quotaAutoEvery || now.Sub(a.quotaAutoTried[address]) < quotaAutoRetry {
			continue
		}
		if a.quotaAutoTried == nil {
			a.quotaAutoTried = map[string]time.Time{}
		}
		a.quotaAutoTried[address] = now
		fetch, server := a.userinfoFetch()
		a.quotaAutoSyncing = true
		answer := func() {
			ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
			info, err := fetch(ctx, address, server)
			cancel()
			a.update(func() {
				a.quotaAutoSyncing = false
				plan, ok := planIn(a.quotaCfg, id)
				if err != nil || !ok || plan.SubURL != address {
					return
				}
				plan.CachedSub = info
				a.setQuota(withPlan(a.quotaCfg, id, plan))
			})
		}
		if a.inline {
			answer()
		} else {
			go answer()
		}
		return
	}
}

// withoutAddress is what is said of a subscription without its address, or
// what of the address holds its token: no error tells them (syncError), and
// should one, it is not shown.
func withoutAddress(said, address string) string {
	said = strings.ReplaceAll(said, address, "订阅链接")
	if u, err := url.Parse(address); err == nil {
		for _, secret := range []string{u.RequestURI(), u.RawQuery, u.Path} {
			if len(secret) > 1 {
				said = strings.ReplaceAll(said, secret, "…")
			}
		}
	}
	return said
}

// syncError says why a subscription did not tell what is left of its plan:
// its address is none, it took too long, it was not reached, it answered
// with an error of its own, or it answered without the header. The address
// is never in it: it holds the subscription's token.
func syncError(err error) string {
	// Asked through the proxy, and then without: what went wrong each way.
	if via := (*quota.ViaError)(nil); errors.As(err, &via) {
		direct, proxied := syncError(via.Direct), syncError(via.Proxy)
		if direct == proxied {
			return direct + "经系统代理和直连都是这样。"
		}
		return "经系统代理：" + proxied + "直连：" + direct
	}
	var (
		status  *quota.StatusError
		lookup  *net.DNSError
		dial    *net.OpError
		timeout interface{ Timeout() bool }
	)
	switch {
	case errors.Is(err, quota.ErrBadURL):
		return "订阅链接要以 http:// 或 https:// 开头。"
	case errors.Is(err, quota.ErrNoUserinfo):
		return "订阅没有返回流量信息（Subscription-Userinfo）：可以直接填写套餐总量，再用“当前已用校准”填一次已用的流量。"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "订阅服务器没有在限定时间内回应。"
	case errors.As(err, &status):
		switch code := status.Code; {
		case code == 401 || code == 403:
			return fmt.Sprintf("订阅服务器拒绝了请求（HTTP %d）：链接可能已失效，或不接受这样的访问。", code)
		case code == 404 || code == 410:
			return fmt.Sprintf("订阅服务器上没有这个链接（HTTP %d）：检查链接是否完整。", code)
		case code >= 500:
			return fmt.Sprintf("订阅服务器出错了（HTTP %d）：稍后再试。", code)
		}
		return fmt.Sprintf("订阅服务器返回了 HTTP %d。", status.Code)
	case errors.As(err, &lookup):
		return "找不到订阅服务器：检查链接里的域名，或网络是否通。"
	case errors.As(err, &dial):
		if dial.Op == "proxyconnect" {
			return "连不上系统代理：检查代理客户端是否在运行。"
		}
		return "连不上订阅服务器：检查网络，或开启代理后再试。"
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
	before := a.quotaCfg
	cfg := before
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
		a.rebaseQuota(before)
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
	before := cfg
	cfg.Rules = append(rules, cfg.Rules[i+1:]...)
	if a.setQuota(cfg) {
		a.quotaSyncErr = ""
		a.rebaseQuota(before)
	}
}

// plans is how the plans stand now, in their order: each pool, or the one
// plan, counted against what its proxy nodes carried since its quota last
// started over, or, of one that never does, of all that is recorded, each
// node at its rate. There is none unless the user counts one, or something
// reports a quota: a kernel's proxy provider, or a client on this computer.
func (r request) plans(note func(error)) []quota.Report {
	subs := r.col.Subscriptions()
	if !r.quota.Enabled && len(subs) == 0 {
		return nil
	}
	return quota.EvaluateAll(r.quota, subs, cycleNodes(r.st, r.now, note), r.now)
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
// counted, what the user said was used and this computer has counted
// since, what this computer carried at the nodes' rates, or, where every
// node counts once, what this computer carried.
func quotaUsedName(q *quota.Report) string {
	switch {
	case quotaServer(q):
		return "服务端已用"
	case q.Calibrated:
		return "已校准"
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
	case q.Calibrated:
		// What was said, and what this computer has counted since.
		facts = append(facts, "校准于 "+moment(q.BaselineAt, now), "本机增量 "+formatBytes(max(q.EffectiveUsed-q.BaselineUsed, 0)))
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

// moment writes a moment as the day and the time of day, with its year
// where that is another than now's.
func moment(at, now time.Time) string {
	at = at.In(now.Location())
	if at.Year() != now.Year() {
		return at.Format("2006/1/2 15:04")
	}
	return at.Format("1/2 15:04")
}

// subSource says where what a subscription says is from: the subscription's
// own address, as it answered when it was last asked; a client on this
// computer, which keeps what its subscription last told it; or a kernel's
// proxy provider, which the kernel keeps up to date.
func subSource(sub quota.SubInfo, now time.Time) string {
	switch {
	case sub.Source != quota.SourceSubscription && quota.ClientSource(sub.Source):
		return "来自客户端 " + sub.Source
	case sub.Source != quota.SourceSubscription:
		return "来自订阅源 " + sub.Source
	case sub.UpdatedAt.IsZero():
		return "来自订阅链接"
	}
	return "订阅链接同步于 " + moment(sub.UpdatedAt, now)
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

// subOf is what a kernel's proxy provider or a client reports of a
// subscription, as the plan takes it.
func subOf(p kernel.SubscriptionInfo) quota.SubInfo {
	return quota.SubInfo{Source: p.Provider, Upload: p.Upload, Download: p.Download, Total: p.Total, Expire: p.Expire}
}

// providerSub is the quota the plan takes of those the kernels' proxy
// providers and the clients report: the largest of them, of those whose
// names the words of match take, as a pool knows its own (quota.Evaluate,
// quota.EvaluatePool).
func providerSub(subs []kernel.SubscriptionInfo, match string) (sub quota.SubInfo, ok bool) {
	for _, p := range subs {
		if p.Total > sub.Total && quota.MatchNode(match, p.Provider) {
			sub = subOf(p)
		}
	}
	return sub, sub.Valid()
}

// reportedMost is how many of the subscriptions found without asking the
// settings list.
const reportedMost = 4

// reportedLines says the subscriptions that were found without the user
// naming any: what the kernels' proxy providers report, and what the
// clients on this computer keep of theirs, the largest quota first; of
// those, the ones whose names the words of match take, as a pool knows its
// own. Past the first few, and of those that are another pool's, only how
// many there are is said.
func reportedLines(subs []kernel.SubscriptionInfo, match string, now time.Time) []string {
	found := make([]kernel.SubscriptionInfo, 0, len(subs))
	others := 0
	for _, p := range subs {
		switch {
		case p.Total <= 0:
		case quota.MatchNode(match, p.Provider):
			found = append(found, p)
		default:
			others++
		}
	}
	slices.SortStableFunc(found, func(a, b kernel.SubscriptionInfo) int {
		switch {
		case a.Total > b.Total:
			return -1
		case a.Total < b.Total:
			return 1
		}
		return 0
	})
	var lines []string
	for i, p := range found {
		if i == reportedMost && len(found) > reportedMost+1 {
			lines = append(lines, fmt.Sprintf("还发现了另外 %d 个订阅。", len(found)-i))
			break
		}
		says := "内核报告："
		if quota.ClientSource(p.Provider) {
			says = "自动发现订阅："
		}
		lines = append(lines, says+subSummary(subOf(p), now))
	}
	if others > 0 {
		lines = append(lines, fmt.Sprintf("另发现 %d 个订阅，名称里没有这个流量池的节点关键词，不计入它。", others))
	}
	return lines
}

// planSummary says a plan as it is kept, in a line.
func planSummary(plan quota.Pool) string {
	s := "总量取订阅报告的"
	if plan.TotalBytes > 0 {
		s = "总量 " + formatBytes(plan.TotalBytes)
	}
	if plan.NoReset {
		return "当前：" + s + "，一次性套餐，不重置"
	}
	return fmt.Sprintf("当前：%s，每月 %d 日重置", s, min(max(plan.ResetDay, 1), 31))
}

// calibrationNote says what the user said was used of a plan, while that
// holds, or else what saying it is for. reported is whether a subscription
// tells what is used of the plan: then that is what counts, as it counts
// every device.
func calibrationNote(plan quota.Pool, reported bool, now time.Time) string {
	if !plan.Calibrated(now) {
		return "套餐不是从今天开始，或订阅不报告已用量时，可以在这里填一次当前已用的 GB 数，作为校准起点。"
	}
	s := "已于 " + moment(plan.Baseline.RecordedAt, now) + " 校准为 " + gbOf(plan.Baseline.UsedBytes) + " GB"
	switch {
	case reported:
		return s + "；订阅报告了已用流量，现在以订阅的为准。"
	case plan.NoReset:
		return s + "（一次性套餐，一直有效）"
	}
	return s + "（跨过下个重置日自动清零）"
}

// linksEvery is how often the subscriptions of the clients that keep no
// plan are read anew: the settings page asks for them each time it is read.
const linksEvery = 30 * time.Second

// clientLinks is the subscriptions of the clients that keep no plan of
// theirs, as read lately. It may be asked from several goroutines.
type clientLinks struct {
	read  func() []quota.ClientLink
	mu    sync.Mutex
	at    time.Time
	links []quota.ClientLink
}

// get is the subscriptions, read anew when they were read longer than
// linksEvery before now. A nil clientLinks has none.
func (l *clientLinks) get(now time.Time) []quota.ClientLink {
	if l == nil || l.read == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.at.IsZero() || now.Sub(l.at) >= linksEvery || now.Before(l.at) {
		l.links, l.at = l.read(), now
	}
	return l.links
}

// maxLinks is how many subscriptions of the clients are offered at the most.
const maxLinks = 3

// unusedLinks is the subscriptions of the clients that no plan asks yet.
func unusedLinks(links []quota.ClientLink, cfg quota.Config) []quota.ClientLink {
	used := map[string]bool{cfg.SubURL: true}
	for _, p := range cfg.Pools {
		used[p.SubURL] = true
	}
	var out []quota.ClientLink
	for _, l := range links {
		if !used[l.URL] {
			out = append(out, l)
		}
	}
	return out
}

// useLink asks the subscription a client holds what is left of the plan
// chosen, as though its address were typed in: it is kept with the plan
// once the user chose it so.
func (a *app) useLink(l quota.ClientLink) {
	a.quotaSubURL = l.URL
	a.syncQuota()
}

// linkLabel is how a subscription a client holds is told, without its
// address.
func linkLabel(l quota.ClientLink) string {
	if l.Name == "" {
		return "在 " + l.Client + " 里找到一个订阅"
	}
	return "在 " + l.Client + " 里找到订阅「" + l.Name + "」"
}
