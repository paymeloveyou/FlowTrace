// Package kernel describes what FlowTrace needs from a proxy kernel,
// whichever kernel that is. A kernel adapter (packages mihomo, singbox and
// v2ray) turns its own API into these types.
package kernel

import (
	"context"
	"errors"
)

// Conn is one open connection as the kernel reports it. Upload and
// Download are the bytes it has carried since it opened.
type Conn struct {
	ID       string
	Upload   int64
	Download int64

	Host    string // domain the client asked for; empty for a bare IP
	Sniffed string // domain sniffed from the traffic (TLS SNI, HTTP Host)
	DestIP  string
	Node    string // the outbound that carries it, e.g. a proxy node or DIRECT
	Group   string // the policy group the rule chose
	Rule    string // the rule that matched, e.g. "RuleSet(ai)"
	Process string // name of the process that opened it, when the kernel knows
}

// Snapshot is every open connection at one moment, with the totals the
// kernel has carried since it started.
type Snapshot struct {
	UploadTotal   int64
	DownloadTotal int64
	Conns         []Conn
	// Aggregate is true when Conns are per-outbound traffic counters
	// rather than individual open connections (as in v2ray/xray StatsService).
	Aggregate bool
}

// Source is a running kernel FlowTrace reads.
type Source interface {
	// Key identifies the source in the database. It stays the same across
	// restarts of the kernel and of FlowTrace.
	Key() string
	// Name is what the interface shows for it.
	Name() string
	// Version asks the kernel what it is, which also tells whether it is
	// there.
	Version(ctx context.Context) (string, error)
	// Snapshot reads the open connections.
	Snapshot(ctx context.Context) (*Snapshot, error)
	// Outbounds lists the outbounds that leave without a proxy, and
	// those that drop traffic.
	Outbounds(ctx context.Context) (direct, reject []string, err error)
	// Close frees its connections.
	Close()
}

// ProcessFinder is a source that can be told, while it runs, to look up
// the process of every connection.
type ProcessFinder interface {
	// ProcessMode reports the mode in force.
	ProcessMode(ctx context.Context) (string, error)
	// SetProcessMode changes it until the kernel reloads its configuration.
	// It touches no file.
	SetProcessMode(ctx context.Context, mode string) error
}

// NamedKernel is optionally implemented by a Source to report its kernel
// family name (for example "mihomo" or "sing-box").
type NamedKernel interface {
	Kernel() string
}

// SubscriptionInfo is quota metadata reported by a kernel's proxy provider:
// what the subscription says was used of how much, as the provider's server
// last told the kernel.
type SubscriptionInfo struct {
	Provider string
	Upload   int64
	Download int64
	Total    int64
	Expire   int64 // Unix timestamp, 0 when unset
}

// SubscriptionReader is optionally implemented by a Source that can report
// proxy-provider subscription quotas (such as mihomo /providers/proxies).
type SubscriptionReader interface {
	Subscriptions(ctx context.Context) ([]SubscriptionInfo, error)
}

// ErrUnauthorized is returned when the kernel refuses the secret.
var ErrUnauthorized = errors.New("kernel refused the secret")
