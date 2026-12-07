package quota

import (
	"math"
	"sort"
	"time"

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
	Rules []Rule `json:"rules,omitempty"`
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
}

// Evaluate reports the plan at now. providerSubs is what the kernels'
// proxy providers report, and nodes what each proxy node carried in the
// cycle now is in (CycleSpan), or over all time for a plan that never
// starts over.
func Evaluate(cfg Config, providerSubs []kernel.SubscriptionInfo, nodes []NodeUsage, now time.Time) Report {
	var r Report

	// The provider with the largest quota is the plan; of several of one
	// size, the first.
	var provider SubInfo
	for _, p := range providerSubs {
		if p.Total > provider.Total {
			provider = SubInfo{Source: p.Provider, Upload: p.Upload, Download: p.Download, Total: p.Total, Expire: p.Expire}
		}
	}
	// The subscription the user named is asked for on purpose: what it
	// answered goes before what a kernel happens to report.
	switch {
	case cfg.SubURL != "" && cfg.CachedSub.Valid():
		r.Sub = cfg.CachedSub
	case provider.Valid():
		r.Sub = provider
	}
	r.Active = cfg.Enabled || provider.Valid()

	r.TotalBytes = cfg.TotalBytes
	if r.TotalBytes <= 0 {
		r.TotalBytes = max(r.Sub.Total, 0)
	}

	for _, n := range nodes {
		if n.Bytes <= 0 {
			continue
		}
		m := MultiplierOf(tally.Proxy, n.Node, cfg.Rules)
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

	r.EffectiveUsed = r.BilledBytes
	if r.Sub.Valid() && r.Sub.Used() > r.BilledBytes {
		r.EffectiveUsed = r.Sub.Used()
	}
	if r.TotalBytes > 0 {
		r.Remaining = max(r.TotalBytes-r.EffectiveUsed, 0)
		r.Ratio = float64(r.EffectiveUsed) / float64(r.TotalBytes)
	}

	if cfg.NoReset {
		return r
	}
	r.From, r.To = CycleSpan(now, cfg.ResetDay)
	r.DaysLeft = max(int(math.Ceil(r.To.Sub(now).Hours()/24)), 0)
	if elapsed, cycle := now.Sub(r.From), r.To.Sub(r.From); elapsed >= projectAfter && r.EffectiveUsed > 0 {
		projected := float64(r.EffectiveUsed) * cycle.Seconds() / elapsed.Seconds()
		r.ProjectedBytes = int64(min(projected, math.MaxInt64/2))
		r.OverrunLikely = r.TotalBytes > 0 && r.ProjectedBytes > r.TotalBytes
	}
	return r
}
