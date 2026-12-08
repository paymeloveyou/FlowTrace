package quota

import (
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"flowtrace/internal/kernel"
	"flowtrace/internal/tally"
)

// SettingKey is the store's setting the Config is kept in, as JSON.
const SettingKey = "quota"

// Config is what the user said of their plan.
type Config struct {
	// Enabled is whether the plan is counted here at all. A kernel whose
	// proxy provider reports a quota is counted without it.
	Enabled bool `json:"enabled,omitempty"`
	// TotalBytes is the plan's quota as the user gave it; with none, the
	// subscription's own is taken.
	TotalBytes int64 `json:"totalBytes,omitempty"`
	// ResetDay is the day of the month the quota starts over on, 1 to 31; a
	// month without that day starts over on its last. 0 is the 1st.
	ResetDay int `json:"resetDay,omitempty"`
	// NoReset is a plan that never starts over: a quota bought once, which
	// everything recorded counts against.
	NoReset bool `json:"noReset,omitempty"`
	// SubURL is the address of the subscription, to ask it what is left of
	// the plan (FetchUserinfo), and CachedSub what it last answered.
	SubURL    string  `json:"subURL,omitempty"`
	CachedSub SubInfo `json:"cachedSub,omitzero"`
	// Rules are the user's own rates, before those the nodes' names tell.
	// They are of every pool alike.
	Rules []Rule `json:"rules,omitempty"`
	// Baseline is what the user said was used of the one plan above, at a
	// moment of its cycle: a plan counted from the middle of its cycle on.
	Baseline Baseline `json:"baseline,omitzero"`
	// Pools are the plans counted apart, each against the nodes of its own:
	// with any, they are what is counted, and the one plan above is not.
	Pools []Pool `json:"pools,omitempty"`
}

// Baseline is what was used of a plan at a moment the user said it:
// UsedBytes at RecordedAt, as the provider counts it. LocalAtBaseline is what
// this computer had counted for the plan then, in its cycle, so that what is
// used from then on is what this computer has counted since, to the byte,
// whatever the store keeps its traffic by:
//
//	used = UsedBytes + max(counted now - LocalAtBaseline, 0)
//
// It is of the cycle it was said in: once the plan starts over, it says
// nothing. Of a plan that never starts over it holds for good.
type Baseline struct {
	UsedBytes       int64     `json:"usedBytes,omitempty"`
	LocalAtBaseline int64     `json:"localAtBaseline,omitempty"`
	RecordedAt      time.Time `json:"recordedAt,omitzero"`
}

// active reports whether the baseline says something of a plan now: it
// names what was used, at a moment of the cycle from from up to to, or at
// any moment for a plan that never starts over.
func (b Baseline) active(noReset bool, from, to time.Time) bool {
	if b.UsedBytes <= 0 || b.RecordedAt.IsZero() {
		return false
	}
	return noReset || (!b.RecordedAt.Before(from) && b.RecordedAt.Before(to))
}

// Pool is a plan counted apart from the others: a quota of its own, which
// the proxy nodes whose names hold one of the words of Match use up. Match
// is those words, with commas, semicolons or line ends between them, in any
// case of letters; with none, every proxy node counts against the pool.
type Pool struct {
	ID         string   `json:"id,omitempty"`
	Name       string   `json:"name,omitempty"`
	Match      string   `json:"match,omitempty"`
	TotalBytes int64    `json:"totalBytes,omitempty"`
	ResetDay   int      `json:"resetDay,omitempty"`
	NoReset    bool     `json:"noReset,omitempty"`
	SubURL     string   `json:"subURL,omitempty"`
	CachedSub  SubInfo  `json:"cachedSub,omitzero"`
	Baseline   Baseline `json:"baseline,omitzero"`
}

// DefaultPool is the one plan of a Config that names no pools, as a pool:
// one every proxy node counts against.
func (cfg Config) DefaultPool() Pool {
	return Pool{TotalBytes: cfg.TotalBytes, ResetDay: cfg.ResetDay, NoReset: cfg.NoReset,
		SubURL: cfg.SubURL, CachedSub: cfg.CachedSub, Baseline: cfg.Baseline}
}

// Calibrated reports whether what the user said was used of the pool holds
// at now: it was said in the cycle now is in, or the pool never starts over.
// What a subscription reports still goes before it (EvaluatePool).
func (p Pool) Calibrated(now time.Time) bool {
	var from, to time.Time
	if !p.NoReset {
		from, to = CycleSpan(now, p.ResetDay)
	}
	return p.Baseline.active(p.NoReset, from, to)
}

// MatchNode reports whether a node counts against a pool of the words
// pattern: its name holds one of them, in any case of letters. The words
// stand apart by commas, semicolons, as they are typed in Chinese too, or
// line ends, and the spaces around them are of no matter. A pattern that
// names no word takes every node.
func MatchNode(pattern, node string) bool {
	words := false
	for pattern != "" {
		word := pattern
		if i := strings.IndexAny(pattern, ",，;；\n"); i >= 0 {
			_, size := utf8.DecodeRuneInString(pattern[i:])
			word, pattern = pattern[:i], pattern[i+size:]
		} else {
			pattern = ""
		}
		if word = strings.TrimSpace(word); word == "" {
			continue
		}
		if containsFold(node, word) {
			return true
		}
		words = true
	}
	return !words
}

// CycleSpan is the billing cycle now is in, from its first moment up to the
// first of the next: a month that starts on resetDay, at midnight where now
// is. A month shorter than that starts on its last day: with the 31st, a
// cycle starts on the 28th or the 29th of February. A resetDay below 1 is
// the 1st, the calendar month.
func CycleSpan(now time.Time, resetDay int) (from, to time.Time) {
	resetDay = min(max(resetDay, 1), 31)
	// The reset of the month that is so many after this one.
	reset := func(months int) time.Time {
		first := time.Date(now.Year(), now.Month()+time.Month(months), 1, 0, 0, 0, 0, now.Location())
		last := first.AddDate(0, 1, -1).Day()
		return time.Date(first.Year(), first.Month(), min(resetDay, last), 0, 0, 0, 0, now.Location())
	}
	if this := reset(0); !now.Before(this) {
		return this, reset(1)
	}
	return reset(-1), reset(0)
}

// NodeUsage is the traffic a proxy node carried in the cycle.
type NodeUsage struct {
	Node  string
	Bytes int64
}

// NodeBilled is a node's traffic and what it costs of the plan: the
// traffic times the node's rate.
type NodeBilled struct {
	Node        string
	RawBytes    int64
	Multiplier  float64
	BilledBytes int64
}

// projectAfter is how much of a cycle must have passed before its course
// says where it is heading: the first hours say little.
const projectAfter = 6 * time.Hour

// Report is the plan at one moment.
type Report struct {
	// Active is whether there is a plan to show: the user counts one, or a
	// kernel's proxy provider reports a quota.
	Active bool
	// From and To are the billing cycle now is in, and DaysLeft the days up
	// to its end, the day now is in among them. A plan that never starts
	// over has none.
	From, To time.Time
	DaysLeft int
	// TotalBytes is the plan's quota: the user's, or else the
	// subscription's.
	TotalBytes int64
	// RawProxyBytes is what this computer sent through a proxy in the
	// cycle, and BilledBytes what that costs of the plan, each node's
	// traffic times its rate. HasMultipliers is whether any node that
	// carried something is billed at another rate than 1.
	RawProxyBytes  int64
	BilledBytes    int64
	HasMultipliers bool
	// Sub is what the subscription itself says, where it is known: the
	// user's subscription as it last answered, or else a kernel's provider.
	Sub SubInfo
	// EffectiveUsed is what is used of the plan: what the subscription
	// says, which counts every device, unless this computer alone has
	// counted more.
	EffectiveUsed int64
	Remaining     int64   // of the quota, never below nothing
	Ratio         float64 // EffectiveUsed of TotalBytes; 0 without a quota
	// ProjectedBytes is what will be used at the end of the cycle at the
	// pace so far, once enough of the cycle has passed to tell; 0 before,
	// and for a plan that never starts over. OverrunLikely is whether that
	// is more than the quota.
	ProjectedBytes int64
	OverrunLikely  bool
	// TopNodes are the nodes that carried something, the costliest first.
	TopNodes []NodeBilled
	// PoolID, Name and Match are the pool's, when the plan is one counted
	// apart (EvaluatePool).
	PoolID, Name, Match string
	// Calibrated is whether what is used is what the user said was used at
	// a moment of the cycle, BaselineUsed at BaselineAt, and what this
	// computer has counted since.
	Calibrated   bool
	BaselineAt   time.Time
	BaselineUsed int64
}

// Evaluate reports the one plan of a Config at now. providerSubs is what
// the kernels' proxy providers and the clients on this computer report, and
// nodes what each proxy node carried in the cycle now is in (CycleSpan), or
// over all time for a plan that never starts over.
func Evaluate(cfg Config, providerSubs []kernel.SubscriptionInfo, nodes []NodeUsage, now time.Time) Report {
	// The provider with the largest quota is the plan; of several of one
	// size, the first.
	provider := largestSub(providerSubs, "")
	// The subscription the user named is asked for on purpose: what it
	// answered goes before what a kernel happens to report.
	sub := provider
	if cfg.SubURL != "" && cfg.CachedSub.Valid() {
		sub = cfg.CachedSub
	}
	r := evaluate(cfg.DefaultPool(), cfg.Rules, sub, nodes, now)
	r.Active = cfg.Enabled || provider.Valid()
	return r
}

// EvaluatePool reports a pool at now: a plan counted against the nodes of
// nodes whose names its Match takes, at the rates of rules. What the
// subscription says is what the pool's own subscription last answered; else
// what is reported by the provider its Match takes, the largest of them, so
// that a pool of some nodes is not given the quota of a subscription that
// is none of its own. A pool is a plan the user counts: it is Active.
func EvaluatePool(pool Pool, rules []Rule, providerSubs []kernel.SubscriptionInfo, nodes []NodeUsage, now time.Time) Report {
	sub := largestSub(providerSubs, pool.Match)
	if pool.SubURL != "" && pool.CachedSub.Valid() {
		sub = pool.CachedSub
	}
	// A list of its own: the nodes are another pool's too.
	matched := make([]NodeUsage, 0, len(nodes))
	for _, n := range nodes {
		if MatchNode(pool.Match, n.Node) {
			matched = append(matched, n)
		}
	}
	r := evaluate(pool, rules, sub, matched, now)
	r.Active = true
	r.PoolID, r.Name, r.Match = pool.ID, pool.Name, pool.Match
	return r
}

// EvaluateAll reports every plan of a Config at now, in their order: its
// pools, or, where it names none, its one plan. nodesForCycle is what each
// proxy node carried in the cycle now is in of a plan that starts over on
// resetDay, or over all time for one that never does; it is asked once for
// each plan there is to report. There is none unless the user counts one,
// or something reports a quota: then the one plan shows it, whatever pools
// there are.
func EvaluateAll(cfg Config, providerSubs []kernel.SubscriptionInfo, nodesForCycle func(resetDay int, noReset bool) []NodeUsage, now time.Time) []Report {
	if cfg.Enabled && len(cfg.Pools) > 0 {
		reports := make([]Report, 0, len(cfg.Pools))
		for _, pool := range cfg.Pools {
			reports = append(reports, EvaluatePool(pool, cfg.Rules, providerSubs, nodesForCycle(pool.ResetDay, pool.NoReset), now))
		}
		return reports
	}
	if !cfg.Enabled && !largestSub(providerSubs, "").Valid() {
		return nil
	}
	return []Report{Evaluate(cfg, providerSubs, nodesForCycle(cfg.ResetDay, cfg.NoReset), now)}
}

// largestSub is what the provider with the largest quota reports, of those
// whose names the words of pattern take (MatchNode): of several of one
// size, the first.
func largestSub(providerSubs []kernel.SubscriptionInfo, pattern string) SubInfo {
	var sub SubInfo
	for _, p := range providerSubs {
		if p.Total > sub.Total && MatchNode(pattern, p.Provider) {
			sub = SubInfo{Source: p.Provider, Upload: p.Upload, Download: p.Download, Total: p.Total, Expire: p.Expire}
		}
	}
	return sub
}

// evaluate counts a plan at now: its quota, the day it starts over on and
// what the user said was used of it, as a pool says them, against nodes at
// the rates of rules, beside what its subscription says, sub.
func evaluate(plan Pool, rules []Rule, sub SubInfo, nodes []NodeUsage, now time.Time) Report {
	r := Report{Sub: sub}
	r.TotalBytes = plan.TotalBytes
	if r.TotalBytes <= 0 {
		r.TotalBytes = max(r.Sub.Total, 0)
	}

	for _, n := range nodes {
		if n.Bytes <= 0 {
			continue
		}
		m := MultiplierOf(tally.Proxy, n.Node, rules)
		billed := int64(math.Round(float64(n.Bytes) * m))
		r.RawProxyBytes += n.Bytes
		r.BilledBytes += billed
		r.HasMultipliers = r.HasMultipliers || m != 1
		r.TopNodes = append(r.TopNodes, NodeBilled{Node: n.Node, RawBytes: n.Bytes, Multiplier: m, BilledBytes: billed})
	}
	sort.SliceStable(r.TopNodes, func(i, j int) bool {
		a, b := r.TopNodes[i], r.TopNodes[j]
		if a.BilledBytes != b.BilledBytes {
			return a.BilledBytes > b.BilledBytes
		}
		return a.Node < b.Node
	})

	if !plan.NoReset {
		r.From, r.To = CycleSpan(now, plan.ResetDay)
		r.DaysLeft = max(int(math.Ceil(r.To.Sub(now).Hours()/24)), 0)
	}
	r.EffectiveUsed = r.BilledBytes
	switch {
	case r.Sub.Valid():
		// The server counts every device, and goes before what the user
		// said once.
		r.EffectiveUsed = max(r.Sub.Used(), r.BilledBytes)
	case plan.Baseline.active(plan.NoReset, r.From, r.To):
		// What was used when the user said it, and what this computer has
		// counted since.
		r.EffectiveUsed = plan.Baseline.UsedBytes + max(r.BilledBytes-plan.Baseline.LocalAtBaseline, 0)
		r.Calibrated, r.BaselineAt, r.BaselineUsed = true, plan.Baseline.RecordedAt, plan.Baseline.UsedBytes
	}
	if r.TotalBytes > 0 {
		r.Remaining = max(r.TotalBytes-r.EffectiveUsed, 0)
		r.Ratio = float64(r.EffectiveUsed) / float64(r.TotalBytes)
	}

	if plan.NoReset {
		return r
	}
	// What is used is of the whole cycle, also where the user said it in
	// the middle of it: its pace is that of the cycle so far.
	if elapsed, cycle := now.Sub(r.From), r.To.Sub(r.From); elapsed >= projectAfter && r.EffectiveUsed > 0 {
		projected := float64(r.EffectiveUsed) * cycle.Seconds() / elapsed.Seconds()
		r.ProjectedBytes = int64(min(projected, math.MaxInt64/2))
		r.OverrunLikely = r.TotalBytes > 0 && r.ProjectedBytes > r.TotalBytes
	}
	return r
}
