package tally

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"golang.org/x/net/publicsuffix"

	"flowtrace/internal/kernel"
)

// hostOfAsItWas and domainOfAsItWas are HostOf and DomainOf as they were
// written before they took shortcuts.
func hostOfAsItWas(host, sniffed, ip string) string {
	for _, h := range []string{host, sniffed, ip} {
		if h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), ".")); h != "" {
			return h
		}
	}
	return ""
}

func domainOfAsItWas(host string) string {
	if host == "" {
		return ""
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	if d, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return d
	}
	return host
}

var hosts = []string{
	"", " ", ".", "..", "a", "a.", "a..", " a ", "\ta.b.\n", "API.Example.COM.", "api.example.com", "api.example.com.",
	"Api.example.com", "rr3---sn-abc.googlevideo.com", "www.bilibili.com", "github.com", "cdn0.site-012.example.co.uk",
	"192.168.1.20", "192.168.1.20.", " 10.0.0.1 ", "1.2.3", "1.2.3.4.5", "01.2.3.4", "1.2.3.256", "999.1.1.1", "1..2.3",
	"::1", "[::1]", "2606:4700::6810:84e5", "fe80::1%eth0", "FE80::1", "::ffff:1.2.3.4", "1.2.3.4%eth0", "%eth0",
	"163.com", "360.cn", "0.pool.ntp.org", "1e100.net", "123", "1234567890", "1.2.3.4:443", "a:b", "localhost",
	"例子.中国", "ÄÖÜ.de", " example.com ", "\u0085x.com", "x\x7f.com", "x\x01.com", "xn--fiqs8s.cn",
	"İstanbul.tr", "K.example",
}

// What a host is kept as, and its domain, are what they were.
func TestHostAndDomainAsTheyWere(t *testing.T) {
	for _, h := range hosts {
		for _, triple := range [][3]string{{h, "", ""}, {"", h, ""}, {"", "", h}, {h, "sniffed.example", "1.1.1.1"}, {" ", h, "x"}} {
			if got, want := HostOf(triple[0], triple[1], triple[2]), hostOfAsItWas(triple[0], triple[1], triple[2]); got != want {
				t.Errorf("HostOf(%q, %q, %q) = %q, want %q", triple[0], triple[1], triple[2], got, want)
			}
		}
		if got, want := DomainOf(h), domainOfAsItWas(h); got != want {
			t.Errorf("DomainOf(%q) = %q, want %q", h, got, want)
		}
		if _, err := netip.ParseAddr(h); err == nil && !mayBeIP(h) {
			t.Errorf("%q is an IP, taken for none", h)
		}
	}
}

// A host written as hosts are kept is returned as it is. Its domain costs
// no more than publicsuffix makes of it (the error of its own look for an
// IP), and nothing once a tracker has seen it.
func TestHostAndDomainMakeNothing(t *testing.T) {
	if allocs := testing.AllocsPerRun(100, func() {
		if HostOf("api.example.com", "", "") != "api.example.com" {
			t.Fatal("host changed")
		}
	}); allocs != 0 {
		t.Errorf("%v allocations for a host", allocs)
	}
	for _, h := range []string{"api.example.com", "rr3---sn-abc.googlevideo.com", "192.168.1.20", "2606:4700::6810:84e5"} {
		theirs := testing.AllocsPerRun(100, func() { publicsuffix.EffectiveTLDPlusOne(h) })
		if _, err := netip.ParseAddr(h); err == nil {
			theirs = 0
		}
		if allocs := testing.AllocsPerRun(100, func() { DomainOf(h) }); allocs > theirs {
			t.Errorf("%v allocations for the domain of %q, publicsuffix makes %v", allocs, h, theirs)
		}
	}
	tr := NewTracker()
	tr.domainOf("api.example.com")
	if allocs := testing.AllocsPerRun(100, func() { tr.domainOf("api.example.com") }); allocs != 0 {
		t.Errorf("%v allocations for the domain of a host seen", allocs)
	}
}

// A tracker keeps the domains of the hosts it saw, as many as maxDomains,
// and books each to its domain however many it saw.
func TestTrackerKeepsDomains(t *testing.T) {
	tr := NewTracker()
	l := Ledger{}
	snap := func(tick, n int) *kernel.Snapshot {
		s := &kernel.Snapshot{}
		for i := range n {
			s.Conns = append(s.Conns, kernel.Conn{
				ID:   fmt.Sprintf("%d-%d", tick, i),
				Host: fmt.Sprintf("Api%d.Site-%d.example.co.uk.", i%3, i),
				Node: "node", Upload: 1,
			})
			s.UploadTotal++
		}
		return s
	}
	tr.Apply(snap(0, 10), 0, l)
	for tick := 1; tick <= 3; tick++ {
		clear(l)
		tr.Apply(snap(tick, 3000), 0, l)
		if len(tr.domains) > maxDomains {
			t.Fatalf("%d domains kept, at most %d", len(tr.domains), maxDomains)
		}
		for k := range l {
			if want := domainOfAsItWas(k.Host); k.Domain != want {
				t.Fatalf("%q booked to %q, want %q", k.Host, k.Domain, want)
			}
		}
		if len(l) != 3000 {
			t.Fatalf("tick %d booked %d keys, want 3000", tick, len(l))
		}
	}
	// A tracker made without NewTracker keeps them too.
	var zero Tracker
	zero.conns = map[string]*conn{}
	zero.SetOutbounds(nil, nil)
	if d := zero.domainOf("a.b.example.com"); d != "example.com" || zero.domains["a.b.example.com"] != "example.com" {
		t.Errorf("the domain of a zero tracker: %q, %v", d, zero.domains)
	}
}
