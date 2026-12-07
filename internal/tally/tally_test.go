package tally

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"flowtrace/internal/kernel"
)

const hour0 = 1_700_000_000 / 3600 * 3600

func snap(up, down int64, conns ...kernel.Conn) *kernel.Snapshot {
	return &kernel.Snapshot{UploadTotal: up, DownloadTotal: down, Conns: conns}
}

func proxied(id, host string, up, down int64) kernel.Conn {
	return kernel.Conn{ID: id, Upload: up, Download: down, Host: host, Node: "node-a", Group: "Proxy", Rule: "Match"}
}

// booked is the traffic of the connections to a host, and of no one when
// host is "".
func booked(l Ledger, host string) (up, down int64) {
	for k, c := range l {
		if k.Host == host && (host != "" || k.Kind == Unattributed) {
			up += c.Upload
			down += c.Download
		}
	}
	return
}

func wantTotal(t *testing.T, l Ledger, up, down int64) {
	t.Helper()
	if gotUp, gotDown := l.Total(); gotUp != up || gotDown != down {
		t.Errorf("ledger total %d up %d down, want %d up %d down\n%v", gotUp, gotDown, up, down, l)
	}
}

func TestFirstSnapshotBooksNothing(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(5000, 90000, proxied("a", "example.com", 4000, 80000)), hour0, l)
	if len(l) != 0 {
		t.Errorf("first snapshot booked %v", l)
	}
}

func TestGrowthAndNewConnections(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(1000, 2000, proxied("a", "a.example.com", 1000, 2000)), hour0, l)
	tr.Apply(snap(1650, 2900,
		proxied("a", "a.example.com", 1500, 2600), // grew by 500 and 600
		proxied("b", "b.test.org", 150, 300),      // opened since: all of it
	), hour0, l)

	if up, down := booked(l, "a.example.com"); up != 500 || down != 600 {
		t.Errorf("a booked %d/%d, want 500/600", up, down)
	}
	if up, down := booked(l, "b.test.org"); up != 150 || down != 300 {
		t.Errorf("b booked %d/%d, want 150/300", up, down)
	}
	wantTotal(t, l, 650, 900)
	for k, c := range l {
		if k.Host == "b.test.org" && (c.Conns != 1 || k.Domain != "test.org" || k.Kind != Proxy) {
			t.Errorf("b: %+v %+v", k, c)
		}
		if k.Host == "a.example.com" && c.Conns != 0 {
			t.Errorf("a counted as opened again: %+v", c)
		}
	}
}

// What a connection carried after the last snapshot that showed it, and a
// connection no snapshot showed, are in the kernel's totals alone.
func TestClosedAndUnseenConnectionsAreUnattributed(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(1000, 1000, proxied("a", "a.example.com", 1000, 1000)), hour0, l)
	// a carried 300/700 more and closed; an unseen connection carried 40/60.
	tr.Apply(snap(1340, 1760), hour0, l)
	if up, down := booked(l, ""); up != 340 || down != 760 {
		t.Errorf("unattributed %d/%d, want 340/760", up, down)
	}
	wantTotal(t, l, 340, 760)
	if tr.Open() != 0 {
		t.Errorf("%d connections still tracked", tr.Open())
	}
}

func TestKernelRestartStartsTotalsOver(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(9_000_000, 80_000_000, proxied("a", "a.example.com", 5000, 6000)), hour0, l)
	tr.Apply(snap(9_000_100, 80_000_200, proxied("a", "a.example.com", 5100, 6200)), hour0, l)
	wantTotal(t, l, 100, 200)

	// The kernel restarted: totals from zero, new IDs. All of it is new.
	tr.Apply(snap(700, 900, proxied("z", "z.example.com", 600, 800)), hour0, l)
	if up, down := booked(l, "z.example.com"); up != 600 || down != 800 {
		t.Errorf("z booked %d/%d, want 600/800", up, down)
	}
	wantTotal(t, l, 100+700, 200+900)

	// And it goes on from there.
	tr.Apply(snap(750, 1000, proxied("z", "z.example.com", 650, 900)), hour0, l)
	wantTotal(t, l, 100+750, 200+1000)
}

// A kernel that restarted and has already carried more than before shows
// totals that did not go down. The connections, all new, are booked in
// full, and no traffic is taken back for it later.
func TestRestartWithLargerTotals(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	const before = 50 << 20
	tr.Apply(snap(before, before), hour0, l)
	tr.Apply(snap(before+(60<<20), before+(60<<20), proxied("n", "n.example.com", 110<<20, 110<<20)), hour0, l)
	wantTotal(t, l, 110<<20, 110<<20)
	// A connection closes with 1000 bytes no snapshot showed.
	tr.Apply(snap(before+(60<<20)+1000, before+(60<<20)+1000, proxied("n", "n.example.com", 110<<20, 110<<20)), hour0, l)
	if up, down := booked(l, ""); up != 1000 || down != 1000 {
		t.Errorf("unattributed %d/%d, want 1000/1000", up, down)
	}
}

// The kernel reads its totals before its connections, so a connection can
// be ahead of them. The next snapshot evens it out: nothing is booked
// twice, and nothing to no one.
func TestSkewEvensOut(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(1000, 1000, proxied("a", "a.example.com", 1000, 1000)), hour0, l)
	tr.Apply(snap(2000, 2000, proxied("a", "a.example.com", 2050, 2080)), hour0, l) // 50/80 ahead
	tr.Apply(snap(3000, 3000, proxied("a", "a.example.com", 3000, 3000)), hour0, l)
	if up, down := booked(l, ""); up != 0 || down != 0 {
		t.Errorf("unattributed %d/%d from skew alone", up, down)
	}
	wantTotal(t, l, 2000, 2000)
}

func TestCountThatWentDownBooksNothing(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(1000, 1000, proxied("a", "a.example.com", 1000, 1000)), hour0, l)
	tr.Apply(snap(1000, 1000, proxied("a", "a.example.com", 400, 300)), hour0, l)
	for k, c := range l {
		if c.Upload < 0 || c.Download < 0 {
			t.Errorf("negative count %+v %+v", k, c)
		}
	}
	wantTotal(t, l, 0, 0)
}

func TestHours(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(0, 0), hour0, l)
	tr.Apply(snap(100, 100, proxied("a", "a.example.com", 100, 100)), hour0, l)
	tr.Apply(snap(250, 350, proxied("a", "a.example.com", 250, 350)), hour0+3600, l)
	got := map[int64]Count{}
	for k, c := range l {
		got[k.Hour] = c
	}
	if got[hour0] != (Count{100, 100, 1}) || got[hour0+3600] != (Count{150, 250, 0}) {
		t.Errorf("by hour: %v", got)
	}
}

func TestKinds(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.SetOutbounds([]string{"my-direct"}, []string{"blackhole"})
	tr.Apply(snap(0, 0), hour0, l)
	tr.Apply(snap(4, 0,
		kernel.Conn{ID: "1", Upload: 1, Node: "DIRECT", Group: "Domestic"},
		kernel.Conn{ID: "2", Upload: 1, Node: "my-direct", Group: "Domestic"},
		kernel.Conn{ID: "3", Upload: 1, Node: "blackhole", Group: "Ads"},
		kernel.Conn{ID: "4", Upload: 1, Node: "hk-01", Group: "Proxy"},
	), hour0, l)
	want := map[string]Kind{"DIRECT": Direct, "my-direct": Direct, "blackhole": Reject, "hk-01": Proxy}
	for k := range l {
		if want[k.Node] != k.Kind {
			t.Errorf("%s is kind %d, want %d", k.Node, k.Kind, want[k.Node])
		}
	}
}

// The outbounds sing-box's profiles name direct and block are told apart
// before the kernel has listed its outbounds, and after a list that does
// not name them.
func TestKindsOfSingBoxOutbounds(t *testing.T) {
	want := map[string]Kind{"direct": Direct, "DIRECT": Direct, "block": Reject, "reject": Reject,
		"REJECT": Reject, "REJECT-DROP": Reject, "Direct": Proxy, "hk-01": Proxy,
		// As v2ray's and Xray's protocols name them.
		"freedom": Direct, "blackhole": Reject}
	check := func(tr *Tracker) {
		t.Helper()
		l := Ledger{}
		tr.Apply(snap(0, 0), hour0, l)
		var conns []kernel.Conn
		for node := range want {
			conns = append(conns, kernel.Conn{ID: node, Upload: 1, Node: node, Group: "PROXY"})
		}
		tr.Apply(snap(int64(len(conns)), 0, conns...), hour0, l)
		if len(l) != len(want) {
			t.Errorf("%d counts for %d nodes: %v", len(l), len(want), l)
		}
		for k := range l {
			if want[k.Node] != k.Kind {
				t.Errorf("%s is kind %d, want %d", k.Node, k.Kind, want[k.Node])
			}
		}
	}
	check(NewTracker())
	listed := NewTracker()
	listed.SetOutbounds([]string{"wan"}, nil)
	check(listed)
}

// The counters of a kernel's outbounds (v2ray, Xray) are booked by what
// they grew by, as connections are, but are no connections: one that shows
// for the first time opened nothing, and a kernel that starts over is
// booked from zero.
func TestAggregateCountersAreNoConnections(t *testing.T) {
	counters := func(proxy, direct [2]int64) *kernel.Snapshot {
		s := snap(proxy[0]+direct[0], proxy[1]+direct[1],
			kernel.Conn{ID: "outbound:proxy", Node: "proxy", Upload: proxy[0], Download: proxy[1]},
			kernel.Conn{ID: "outbound:direct", Node: "direct", Upload: direct[0], Download: direct[1]})
		s.Aggregate = true
		return s
	}
	tr, l := NewTracker(), Ledger{}
	tr.Apply(counters([2]int64{1000, 9000}, [2]int64{10, 20}), hour0, l)
	if len(l) != 0 {
		t.Fatalf("the first snapshot booked %v", l)
	}
	tr.Apply(counters([2]int64{1300, 9500}, [2]int64{10, 60}), hour0, l)
	// The kernel restarts, and has carried a little since.
	tr.Apply(counters([2]int64{7, 8}, [2]int64{0, 0}), hour0, l)
	// An outbound whose counter shows later is booked in full.
	late := counters([2]int64{7, 8}, [2]int64{0, 0})
	late.Conns = append(late.Conns, kernel.Conn{ID: "outbound:hk", Node: "hk", Upload: 5, Download: 50})
	late.UploadTotal, late.DownloadTotal = 12, 58
	tr.Apply(late, hour0, l)

	want := map[string]Count{"proxy": {307, 508, 0}, "direct": {0, 40, 0}, "hk": {5, 50, 0}}
	kinds := map[string]Kind{"proxy": Proxy, "direct": Direct, "hk": Proxy}
	if len(l) != len(want) {
		t.Errorf("%d counts, want %d: %v", len(l), len(want), l)
	}
	for k, c := range l {
		if c != want[k.Node] || k.Kind != kinds[k.Node] || k.Host != "" {
			t.Errorf("%+v booked %+v, want %+v of kind %d", k, c, want[k.Node], kinds[k.Node])
		}
	}
	wantTotal(t, l, 312, 598)
}

// The process is looked up as a connection opens, but a kernel may report
// it a snapshot late.
func TestProcessLearnedLater(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(0, 0), hour0, l)
	a := proxied("a", "a.example.com", 10, 10)
	tr.Apply(snap(10, 10, a), hour0, l)
	a.Upload, a.Download, a.Process = 30, 30, "curl.exe"
	tr.Apply(snap(30, 30, a), hour0, l)
	var named int64
	for k, c := range l {
		if k.Process == "curl.exe" {
			named += c.Upload
		}
	}
	if named != 20 {
		t.Errorf("%d bytes booked to curl.exe, want 20", named)
	}
}

func TestHostOf(t *testing.T) {
	for _, tc := range []struct{ host, sniffed, ip, want string }{
		{"Example.COM", "sniffed.example", "1.2.3.4", "example.com"},
		// A connection to a bare IP whose TLS names the domain: the case
		// that turned a 477 GB upload into a list of IPs elsewhere.
		{"", "d.pcs.baidu.com", "180.76.1.2", "d.pcs.baidu.com"},
		{"", "", "180.76.1.2", "180.76.1.2"},
		{"example.com.", "", "", "example.com"},
		{"", "", "", ""},
	} {
		if got := HostOf(tc.host, tc.sniffed, tc.ip); got != tc.want {
			t.Errorf("HostOf(%q, %q, %q) = %q, want %q", tc.host, tc.sniffed, tc.ip, got, tc.want)
		}
	}
}

func TestDomainOf(t *testing.T) {
	for host, want := range map[string]string{
		"rr3---sn-abc.googlevideo.com": "googlevideo.com",
		"d.pcs.baidu.com":              "baidu.com",
		"www.bbc.co.uk":                "bbc.co.uk",
		"example.com":                  "example.com",
		"1.2.3.4":                      "1.2.3.4",
		"2606:4700::1111":              "2606:4700::1111",
		"localhost":                    "localhost",
		"nas.lan":                      "nas.lan",
		"":                             "",
	} {
		if got := DomainOf(host); got != want {
			t.Errorf("DomainOf(%q) = %q, want %q", host, got, want)
		}
	}
}

// sim is a kernel: connections open, carry traffic and close between the
// snapshots a tracker takes, and now and then it restarts.
type sim struct {
	r        *rand.Rand
	up, down int64 // the kernel's totals
	conns    map[string]*kernel.Conn
	next     int
	// carried is everything it carried since the tracker's first snapshot,
	// across restarts.
	carriedUp, carriedDown int64
}

func (s *sim) step() {
	// Open some, move traffic on some, close some.
	for range s.r.IntN(4) {
		s.next++
		id := fmt.Sprint("c", s.next)
		s.conns[id] = &kernel.Conn{ID: id, Host: fmt.Sprintf("h%d.example.com", s.r.IntN(5)), Node: "node", Group: "g"}
	}
	for _, c := range s.conns {
		if s.r.IntN(2) == 0 {
			u, d := s.r.Int64N(5000), s.r.Int64N(50000)
			c.Upload += u
			c.Download += d
			s.up += u
			s.down += d
			s.carriedUp += u
			s.carriedDown += d
		}
	}
	for id := range s.conns {
		if s.r.IntN(5) == 0 {
			delete(s.conns, id)
		}
	}
}

func (s *sim) restart() {
	s.up, s.down = 0, 0
	clear(s.conns)
}

func (s *sim) snapshot() *kernel.Snapshot {
	out := &kernel.Snapshot{UploadTotal: s.up, DownloadTotal: s.down}
	for _, c := range s.conns {
		out.Conns = append(out.Conns, *c)
	}
	return out
}

// Whatever opens, closes or restarts between snapshots, the ledger sums to
// what the kernel carried, and no count is negative.
func TestLedgerSumsToWhatTheKernelCarried(t *testing.T) {
	for seed := range uint64(200) {
		s := &sim{r: rand.New(rand.NewPCG(seed, 7)), conns: map[string]*kernel.Conn{}}
		tr, l := NewTracker(), Ledger{}
		// Traffic before the first snapshot is not counted.
		for range 5 {
			s.step()
		}
		tr.Apply(s.snapshot(), hour0, l)
		s.carriedUp, s.carriedDown = 0, 0

		restarted := false
		for i := range 300 {
			for range 1 + s.r.IntN(3) {
				s.step()
			}
			// A restart followed by less traffic than before is seen by
			// the totals going down, which is the case here, as the
			// totals before it are large. (One the totals do not show is
			// TestRestartWithLargerTotals.)
			if i > 50 && s.r.IntN(60) == 0 && s.up > 1_000_000 {
				tr.Apply(s.snapshot(), hour0+int64(i/100)*3600, l)
				s.restart()
				restarted = true
				s.step()
			}
			tr.Apply(s.snapshot(), hour0+int64(i/100)*3600, l)
		}
		up, down := l.Total()
		if up != s.carriedUp || down != s.carriedDown {
			t.Fatalf("seed %d (restarted %v): ledger %d/%d, kernel carried %d/%d", seed, restarted, up, down, s.carriedUp, s.carriedDown)
		}
		for k, c := range l {
			if c.Upload < 0 || c.Download < 0 || c.Conns < 0 {
				t.Fatalf("seed %d: negative count %+v %+v", seed, k, c)
			}
		}
	}
}

// A kernel that started while FlowTrace was waiting for it has carried
// nothing FlowTrace should leave out.
func TestStartFreshBooksTheFirstSnapshot(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.StartFresh()
	tr.Apply(snap(500, 900, proxied("a", "a.example.com", 400, 700)), hour0, l)
	if up, down := booked(l, "a.example.com"); up != 400 || down != 700 {
		t.Errorf("a booked %d/%d, want 400/700", up, down)
	}
	wantTotal(t, l, 500, 900)

	// It does nothing to a tracker that already follows a kernel.
	tr.StartFresh()
	tr.Apply(snap(600, 1000, proxied("a", "a.example.com", 500, 800)), hour0, l)
	wantTotal(t, l, 600, 1000)
}

// A connection that closes while busy carried its last bytes after the
// last snapshot that showed it: a download that ends, a reply streamed
// until the connection closes. They are its own.
func TestBusyConnectionThatClosesGetsItsTail(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(0, 0), hour0, l)
	tr.Apply(snap(100, 1000, proxied("a", "a.example.com", 100, 1000)), hour0, l)
	// a carried 50/4000 more, then closed.
	tr.Apply(snap(150, 5000), hour0, l)
	if up, down := booked(l, "a.example.com"); up != 150 || down != 5000 {
		t.Errorf("a booked %d/%d, want 150/5000", up, down)
	}
	if up, down := booked(l, ""); up != 0 || down != 0 {
		t.Errorf("unattributed %d/%d, want none", up, down)
	}
	wantTotal(t, l, 150, 5000)
}

// A connection that was idle when it closed (kept alive until it timed
// out) carried nothing more: what the totals grew by is not its.
func TestIdleConnectionThatClosesGetsNothing(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(0, 0), hour0, l)
	tr.Apply(snap(100, 1000, proxied("a", "a.example.com", 100, 1000)), hour0, l)
	tr.Apply(snap(100, 1000, proxied("a", "a.example.com", 100, 1000)), hour0, l) // idle
	tr.Apply(snap(130, 1700), hour0, l)                                           // closed; something unseen carried 30/700
	if up, down := booked(l, "a.example.com"); up != 100 || down != 1000 {
		t.Errorf("a booked %d/%d, want 100/1000", up, down)
	}
	if up, down := booked(l, ""); up != 30 || down != 700 {
		t.Errorf("unattributed %d/%d, want 30/700", up, down)
	}
}

func TestTailIsSharedByHowBusyTheClosedWere(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(0, 0), hour0, l)
	tr.Apply(snap(400, 4000,
		proxied("a", "a.example.com", 300, 3000), // three times as busy as b
		proxied("b", "b.example.com", 100, 1000),
		proxied("c", "c.example.com", 0, 0),
	), hour0, l)
	// a and b closed, c stays; 1001 up and 4003 down more, of which c
	// shows 1 and 3.
	tr.Apply(snap(1401, 8003, proxied("c", "c.example.com", 1, 3)), hour0, l)
	aUp, aDown := booked(l, "a.example.com")
	bUp, bDown := booked(l, "b.example.com")
	if aUp != 300+750 || aDown != 3000+3000 || bUp != 100+250 || bDown != 1000+1000 {
		t.Errorf("a %d/%d, b %d/%d; want 1050/6000 and 350/2000", aUp, aDown, bUp, bDown)
	}
	wantTotal(t, l, 1401, 8003)
}

func TestNoTails(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.NoTails = true
	tr.Apply(snap(0, 0), hour0, l)
	tr.Apply(snap(100, 1000, proxied("a", "a.example.com", 100, 1000)), hour0, l)
	tr.Apply(snap(150, 5000), hour0, l)
	if up, down := booked(l, ""); up != 50 || down != 4000 {
		t.Errorf("unattributed %d/%d, want 50/4000", up, down)
	}
}

func TestBookedIsTheLastApplyByKind(t *testing.T) {
	tr, l := NewTracker(), Ledger{}
	tr.Apply(snap(0, 0), hour0, l)
	tr.Apply(snap(10, 100,
		kernel.Conn{ID: "1", Upload: 4, Download: 60, Node: "hk-01"},
		kernel.Conn{ID: "2", Upload: 6, Download: 30, Node: "DIRECT"},
	), hour0, l)
	b := tr.Booked()
	if b[Proxy] != (Count{4, 60, 1}) || b[Direct] != (Count{6, 30, 1}) || b[Unattributed] != (Count{0, 10, 0}) {
		t.Errorf("booked %+v", b)
	}
	// The next Apply starts over.
	tr.Apply(snap(10, 100,
		kernel.Conn{ID: "1", Upload: 4, Download: 60, Node: "hk-01"},
		kernel.Conn{ID: "2", Upload: 6, Download: 30, Node: "DIRECT"},
	), hour0, l)
	if b := tr.Booked(); b != [4]Count{} {
		t.Errorf("nothing carried, booked %+v", b)
	}
}
