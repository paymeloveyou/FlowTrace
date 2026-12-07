// Package tally turns the snapshots of a kernel's open connections into
// traffic per hour and per (domain, node, group, rule, process).
//
// A kernel reports, for each open connection, the bytes it has carried so
// far. The traffic of an interval is the difference between two snapshots.
// What a connection carried between the last snapshot that showed it and
// its close is in no snapshot, nor is a connection that opened and closed
// between two of them: the kernel's own totals make up the difference, so
// that the sum is what the kernel carried. That difference goes to the
// connections that closed in the interval, by how busy each was when last
// seen, and to no one (Unattributed) when none of them was busy.
package tally

import (
	"math"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/publicsuffix"

	"flowtrace/internal/kernel"
)

// Kind is how traffic left the machine.
type Kind uint8

const (
	Proxy        Kind = iota // through a proxy node
	Direct                   // without a proxy
	Reject                   // dropped by the kernel
	Unattributed             // carried by the kernel, by connections no snapshot showed
)

// Dims says whose traffic a count is.
type Dims struct {
	Kind    Kind
	Host    string // the domain asked for, else the sniffed one, else the IP
	Domain  string // the registrable domain of Host (example.com), or the IP
	Node    string
	Group   string
	Rule    string
	Process string
}

// Key is a count's place in the ledger.
type Key struct {
	Hour int64 // Unix time of the start of the hour
	Dims
}

// Count is the traffic of a Key.
type Count struct {
	Upload, Download int64
	Conns            int64 // connections first seen in that hour
}

// Ledger is the traffic not written to the database yet.
type Ledger map[Key]Count

func (l Ledger) add(k Key, up, down, conns int64) {
	if up == 0 && down == 0 && conns == 0 {
		return
	}
	c := l[k]
	c.Upload += up
	c.Download += down
	c.Conns += conns
	l[k] = c
}

// Total sums a ledger.
func (l Ledger) Total() (up, down int64) {
	for _, c := range l {
		up += c.Upload
		down += c.Download
	}
	return
}

// skewTolerance is how far the connections' own counts may run ahead of
// the kernel's totals. A snapshot is not atomic: the kernel reads its
// totals, then each connection, so the connections can be a few
// milliseconds of traffic ahead, which the next snapshot evens out. More
// than this is not skew: the totals started over.
const skewTolerance = 8 << 20

type conn struct {
	up, down int64
	dims     Dims
	seen     uint64
	// recent is how busy it was when last seen: what it carried in the
	// last interval, both ways together, and what it carried before that,
	// counting for less the longer ago.
	recent float64
}

// Tracker follows one kernel from snapshot to snapshot. It is not safe
// for concurrent use.
type Tracker struct {
	primed           bool
	lastUp, lastDown int64 // the kernel's totals at the last snapshot
	// carryUp and carryDown are what the kernel's totals grew by, less what
	// the connections account for, not booked yet. Negative while the
	// connections are ahead.
	carryUp, carryDown int64
	conns              map[string]*conn
	gen                uint64
	gone               []*conn  // scratch: the connections that closed in this Apply
	booked             [4]Count // what the last Apply booked, by kind
	// NoTails books what closed connections carried after their last
	// snapshot to no one, instead of to them.
	NoTails bool
	// TailMemory is the time in which how busy a connection was counts for
	// half as much, with ApplyAt. Zero counts the last interval alone.
	TailMemory time.Duration
	// Each, when set, is told all that an Apply books, whose it is: the
	// traffic of this moment, for whoever shows it as it flows.
	Each           func(d Dims, up, down int64)
	lastAt         time.Time
	direct, reject map[string]bool
	// domains is the registrable domain of each host seen lately: the
	// connections that open every second go to the same few hosts. It
	// holds maxDomains at most, and is emptied when full.
	domains map[string]string
}

// maxDomains is how many hosts a Tracker keeps the domains of.
const maxDomains = 4096

// NewTracker returns a tracker that has seen nothing.
func NewTracker() *Tracker {
	t := &Tracker{conns: map[string]*conn{}}
	t.SetOutbounds(nil, nil)
	return t
}

// SetOutbounds tells which nodes leave without a proxy and which drop
// traffic. mihomo's built-in ones are always known, the names sing-box's
// have by custom, and those of v2ray's and Xray's protocols for them.
func (t *Tracker) SetOutbounds(direct, reject []string) {
	t.direct = map[string]bool{"DIRECT": true, "direct": true, "freedom": true}
	t.reject = map[string]bool{"REJECT": true, "REJECT-DROP": true, "block": true, "reject": true, "blackhole": true}
	for _, n := range direct {
		t.direct[n] = true
	}
	for _, n := range reject {
		t.reject[n] = true
	}
}

// Open is the number of connections in the last snapshot.
func (t *Tracker) Open() int { return len(t.conns) }

// Conns tells whose each connection of the last snapshot is.
func (t *Tracker) Conns(fn func(Dims)) {
	for _, c := range t.conns {
		fn(c.dims)
	}
}

// Apply books the traffic since the last snapshot to the hour into l.
//
// The first snapshot books nothing: what the kernel carried before
// FlowTrace looked is not FlowTrace's to count. A later one books, for
// each connection, what it grew by, and the whole of a connection not
// seen before, which opened since.
func (t *Tracker) Apply(s *kernel.Snapshot, hour int64, l Ledger) {
	t.apply(s, hour, 0, l)
}

// ApplyAt is Apply for a snapshot taken at a time: it books to the hour of
// that time, and lets how busy a connection was fade with the time since,
// rather than with each snapshot.
func (t *Tracker) ApplyAt(s *kernel.Snapshot, at time.Time, l Ledger) {
	fade := 0.0
	if !t.lastAt.IsZero() && t.TailMemory > 0 {
		fade = math.Pow(0.5, at.Sub(t.lastAt).Seconds()/t.TailMemory.Seconds())
	}
	t.lastAt = at
	t.apply(s, at.Unix()/3600*3600, fade, l)
}

func (t *Tracker) apply(s *kernel.Snapshot, hour int64, fade float64, l Ledger) {
	t.booked = [4]Count{}
	t.gen++
	if !t.primed {
		for i := range s.Conns {
			k := &s.Conns[i]
			t.conns[k.ID] = &conn{up: k.Upload, down: k.Download, dims: t.dims(k), seen: t.gen}
		}
		t.primed = true
		t.lastUp, t.lastDown = s.UploadTotal, s.DownloadTotal
		return
	}

	// Totals that went down started over at zero: the kernel restarted, and
	// everything it reports is new. Its connections are new too, as their
	// IDs are.
	totalUp, totalDown := s.UploadTotal-t.lastUp, s.DownloadTotal-t.lastDown
	if s.UploadTotal < t.lastUp || s.DownloadTotal < t.lastDown {
		totalUp, totalDown = s.UploadTotal, s.DownloadTotal
		clear(t.conns)
		t.carryUp, t.carryDown = 0, 0
	}
	t.lastUp, t.lastDown = s.UploadTotal, s.DownloadTotal

	var seenUp, seenDown int64
	for i := range s.Conns {
		k := &s.Conns[i]
		c := t.conns[k.ID]
		var up, down, opened int64
		if c == nil {
			c = &conn{dims: t.dims(k)}
			t.conns[k.ID] = c
			up, down = k.Upload, k.Download
			// A counter of an outbound is no connection that opened.
			if !s.Aggregate {
				opened = 1
			}
		} else {
			// A count never goes down. One that did is taken as it stands,
			// booking nothing.
			up, down = max(0, k.Upload-c.up), max(0, k.Download-c.down)
			if c.dims.Process == "" && k.Process != "" {
				c.dims.Process = k.Process
			}
		}
		c.up, c.down, c.seen = k.Upload, k.Download, t.gen
		c.recent = c.recent*fade + float64(up+down)
		seenUp += up
		seenDown += down
		t.book(l, Key{Hour: hour, Dims: c.dims}, up, down, opened)
	}
	// The connections that closed since the last snapshot.
	t.gone = t.gone[:0]
	for id, c := range t.conns {
		if c.seen != t.gen {
			t.gone = append(t.gone, c)
			delete(t.conns, id)
		}
	}

	t.carryUp = settle(t.carryUp + totalUp - seenUp)
	t.carryDown = settle(t.carryDown + totalDown - seenDown)
	up, down := max(0, t.carryUp), max(0, t.carryDown)
	t.carryUp, t.carryDown = min(0, t.carryUp), min(0, t.carryDown)
	if up == 0 && down == 0 {
		return
	}
	// What the totals grew by beyond the connections still open is what
	// connections carried and closed since: mostly the last of those that
	// closed while busy, as a download that ends, or a reply that streams
	// until its connection closes. It goes to the connections that closed,
	// by how busy each was when last seen. One that was idle (kept alive
	// until it timed out) carried nothing more, and gets nothing; when
	// none was busy, or none closed, the traffic was of connections no
	// snapshot showed, and is booked to no one.
	var busy float64
	for _, c := range t.gone {
		if c.recent < 1 {
			c.recent = 0 // less than a byte: idle
		}
		busy += c.recent
	}
	if !t.NoTails && busy > 0 {
		restUp, restDown := up, down
		var most *conn
		for _, c := range t.gone {
			if c.recent == 0 {
				continue
			}
			if most == nil || c.recent > most.recent {
				most = c
			}
			u, d := min(restUp, share(up, c.recent, busy)), min(restDown, share(down, c.recent, busy))
			restUp -= u
			restDown -= d
			t.book(l, Key{Hour: hour, Dims: c.dims}, u, d, 0)
		}
		// What rounding left over.
		t.book(l, Key{Hour: hour, Dims: most.dims}, restUp, restDown, 0)
		return
	}
	t.book(l, Key{Hour: hour, Dims: Dims{Kind: Unattributed}}, up, down, 0)
}

// share is n times part over whole, rounded down, for numbers whose product
// may not fit an int64.
func share(n int64, part, whole float64) int64 {
	return int64(float64(n) * (part / whole))
}

// settle forgets a debt too large to be skew: the totals started over
// without going down (a kernel that restarted and has already carried
// more than before), and the connections were booked in full.
func settle(carry int64) int64 {
	if carry < -skewTolerance {
		return 0
	}
	return carry
}

func (t *Tracker) dims(k *kernel.Conn) Dims {
	d := Dims{Node: k.Node, Group: k.Group, Rule: k.Rule, Process: k.Process}
	d.Host = HostOf(k.Host, k.Sniffed, k.DestIP)
	d.Domain = t.domainOf(d.Host)
	switch {
	case t.direct[k.Node]:
		d.Kind = Direct
	case t.reject[k.Node]:
		d.Kind = Reject
	}
	return d
}

// domainOf is DomainOf, of the hosts seen lately as it was then.
func (t *Tracker) domainOf(host string) string {
	if d, ok := t.domains[host]; ok {
		return d
	}
	d := DomainOf(host)
	if t.domains == nil {
		t.domains = make(map[string]string, 64)
	} else if len(t.domains) >= maxDomains {
		clear(t.domains)
	}
	t.domains[host] = d
	return d
}

// HostOf picks what a connection went to: the domain the client asked for,
// else the one sniffed from the traffic, else the IP. A connection made to
// an IP whose TLS names a domain is booked to that domain, not to the IP.
func HostOf(host, sniffed, ip string) string {
	for _, h := range [...]string{host, sniffed, ip} {
		if h = hostOf(h); h != "" {
			return h
		}
	}
	return ""
}

// hostOf is a host in small letters, without the space around it or the
// dot it may end with: as most hosts are written already, and returned
// then as they are.
func hostOf(h string) string {
	if h == "" || h[len(h)-1] == '.' {
		return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
	}
	for i := 0; i < len(h); i++ {
		// Space, letters of more than ASCII (some of them space too) and
		// capitals are made what they are kept as.
		if c := h[i]; c <= ' ' || c >= utf8.RuneSelf || 'A' <= c && c <= 'Z' {
			return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
		}
	}
	return h
}

// DomainOf is the registrable domain of a host, which gathers its
// subdomains (rr3.sn-abc.googlevideo.com is googlevideo.com). An IP, and a
// host without a known suffix, is itself.
func DomainOf(host string) string {
	if host == "" {
		return ""
	}
	if mayBeIP(host) {
		if _, err := netip.ParseAddr(host); err == nil {
			return host
		}
	}
	if d, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return d
	}
	return host
}

// mayBeIP reports whether a host may be an IP address, as netip.ParseAddr
// reads one: of version 4, digits and dots alone; of version 6, with a
// colon. A domain is neither, and is known without the error ParseAddr
// would make of it.
func mayBeIP(host string) bool {
	for i := 0; i < len(host); i++ {
		if c := host[i]; c != '.' && (c < '0' || c > '9') {
			return strings.IndexByte(host[i:], ':') >= 0
		}
	}
	return true
}

// Primed reports whether the tracker has taken its first snapshot.
func (t *Tracker) Primed() bool { return t.primed }

// StartFresh tells a tracker that has seen nothing that its kernel started
// while FlowTrace was already watching for it: all the kernel has carried
// is new, so the first snapshot is booked in full instead of taken as the
// starting point.
func (t *Tracker) StartFresh() {
	if !t.primed {
		t.primed = true
		t.lastUp, t.lastDown = 0, 0
	}
}

// book adds traffic to the ledger, and to what this Apply booked.
func (t *Tracker) book(l Ledger, k Key, up, down, conns int64) {
	l.add(k, up, down, conns)
	if t.Each != nil && (up > 0 || down > 0) {
		t.Each(k.Dims, up, down)
	}
	b := &t.booked[k.Kind]
	b.Upload += up
	b.Download += down
	b.Conns += conns
}

// Booked is what the last Apply booked, by kind: Proxy, Direct, Reject
// and Unattributed, in that order.
func (t *Tracker) Booked() [4]Count { return t.booked }
