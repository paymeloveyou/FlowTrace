package store

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"flowtrace/internal/tally"
)

func open(t *testing.T) *Store {
	t.Helper()
	// A directory with a space and non-ASCII letters, as a user's profile
	// may have.
	s, err := Open(filepath.Join(t.TempDir(), "数据 目录", "flowtrace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func key(hour time.Time, kind tally.Kind, host, node, group string) tally.Key {
	return tally.Key{Hour: hour.Unix(), Dims: tally.Dims{
		Kind: kind, Host: host, Domain: tally.DomainOf(host), Node: node, Group: group, Rule: "Match",
	}}
}

func TestWriteAndAsk(t *testing.T) {
	s := open(t)
	h := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	l := tally.Ledger{
		key(h, tally.Proxy, "a.example.com", "hk-01", "Proxy"):             {Upload: 100, Download: 1000, Conns: 2},
		key(h, tally.Proxy, "b.example.com", "hk-01", "AI"):                {Upload: 10, Download: 50, Conns: 1},
		key(h, tally.Direct, "www.baidu.com", "DIRECT", "Domestic"):        {Upload: 5, Download: 70, Conns: 1},
		key(h.Add(time.Hour), tally.Proxy, "a.example.com", "jp-02", "AI"): {Upload: 1, Download: 2, Conns: 1},
		{Hour: h.Unix(), Dims: tally.Dims{Kind: tally.Unattributed}}:       {Upload: 3, Download: 4},
	}
	if err := s.Write("pipe:Test", l); err != nil {
		t.Fatal(err)
	}
	// Written again, the counts add up.
	if err := s.Write("pipe:Test", tally.Ledger{key(h, tally.Proxy, "a.example.com", "hk-01", "Proxy"): {Upload: 1, Download: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("tcp:router", tally.Ledger{key(h, tally.Proxy, "c.example.org", "us-03", "Proxy"): {Upload: 7, Download: 9, Conns: 1}}); err != nil {
		t.Fatal(err)
	}

	all, err := s.Totals(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if all.Proxy != (Amount{119, 1062, 5}) || all.Direct != (Amount{5, 70, 1}) || all.Unattributed != (Amount{3, 4, 0}) {
		t.Errorf("totals %+v", all)
	}
	if got := all.All().Bytes(); got != 119+1062+5+70+3+4 {
		t.Errorf("all %d", got)
	}

	one, _ := s.Totals(Filter{From: h, To: h.Add(time.Hour), Where: map[Dim]string{DimSource: "pipe:Test"}})
	if one.Proxy != (Amount{111, 1051, 3}) {
		t.Errorf("first hour of one source: %+v", one.Proxy)
	}
	none, _ := s.Totals(Filter{Where: map[Dim]string{DimNode: "never-seen"}})
	if none.All().Bytes() != 0 {
		t.Errorf("an unknown node has traffic: %+v", none)
	}

	domains, err := s.Top(Filter{}, DimDomain, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(domains) != 3 || domains[0].Name != "example.com" || domains[0].Bytes() != 101+1001+60+3 ||
		domains[0].Proxied != domains[0].Bytes() || domains[1].Name != "baidu.com" || domains[1].Proxied != 0 {
		t.Errorf("domains %+v", domains)
	}
	hosts, _ := s.Top(Filter{Where: map[Dim]string{DimDomain: "example.com"}}, DimHost, 1)
	if len(hosts) != 1 || hosts[0].Name != "a.example.com" {
		t.Errorf("hosts of example.com %+v", hosts)
	}
	groups, _ := s.Top(Filter{Where: map[Dim]string{DimNode: "hk-01"}}, DimGroup, 0)
	if len(groups) != 2 || groups[0].Name != "Proxy" || groups[1].Name != "AI" {
		t.Errorf("groups of hk-01 %+v", groups)
	}
	sources, _ := s.Sources()
	if len(sources) != 2 || sources[0] != "pipe:Test" || sources[1] != "tcp:router" {
		t.Errorf("sources %q", sources)
	}

	series, err := s.Series(Filter{From: h.Add(-time.Hour), To: h.Add(2 * time.Hour)}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 3 || series[0].All().Bytes() != 0 || series[1].Proxy.Upload != 118 || series[2].Proxy.Download != 2 {
		t.Errorf("series %+v", series)
	}
	day := time.Date(2026, 12, 7, 0, 0, 0, 0, time.Local)
	days, _ := s.Series(Filter{From: day.AddDate(0, 0, -1), To: day.AddDate(0, 0, 1)}, false)
	if len(days) != 2 || days[0].All().Bytes() != 0 || days[1].All() != all.All() {
		t.Errorf("days %+v", days)
	}
}

func TestCompactKeepsTheSums(t *testing.T) {
	s := open(t)
	now := time.Date(2026, 12, 7, 15, 30, 0, 0, time.Local)
	old := time.Date(2026, 6, 1, 0, 0, 0, 0, time.Local) // more than 90 days before
	l := tally.Ledger{}
	for h := 0; h < 48; h++ { // two whole days, an hour at a time
		l[key(old.Add(time.Duration(h)*time.Hour), tally.Proxy, "a.example.com", "hk-01", "Proxy")] = tally.Count{Upload: 1, Download: 10, Conns: 1}
	}
	recent := now.Add(-24 * time.Hour).Truncate(time.Hour)
	l[key(recent, tally.Proxy, "a.example.com", "hk-01", "Proxy")] = tally.Count{Upload: 5, Download: 5, Conns: 1}
	if err := s.Write("pipe:Test", l); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Totals(Filter{})

	days, err := s.Compact(now)
	if err != nil {
		t.Fatal(err)
	}
	if days != 2 {
		t.Errorf("compacted %d days, want 2", days)
	}
	after, _ := s.Totals(Filter{})
	if after != before {
		t.Errorf("totals changed: %+v, were %+v", after, before)
	}
	var hourRows, dayRows int
	s.db.QueryRow(`SELECT COUNT(*) FROM traffic WHERE res = 0`).Scan(&hourRows)
	s.db.QueryRow(`SELECT COUNT(*) FROM traffic WHERE res = 1`).Scan(&dayRows)
	if hourRows != 1 || dayRows != 2 {
		t.Errorf("%d hour rows and %d day rows, want 1 and 2", hourRows, dayRows)
	}
	// The days still answer for their dates.
	first, _ := s.Totals(Filter{From: old, To: old.AddDate(0, 0, 1)})
	if first.Proxy != (Amount{24, 240, 24}) {
		t.Errorf("first day %+v", first.Proxy)
	}
	series, _ := s.Series(Filter{From: old, To: old.AddDate(0, 0, 3)}, false)
	if len(series) != 3 || series[0].Proxy.Upload != 24 || series[1].Proxy.Upload != 24 || series[2].All().Bytes() != 0 {
		t.Errorf("series %+v", series)
	}
	// Nothing left to do.
	if days, _ := s.Compact(now); days != 0 {
		t.Errorf("compacted %d days again", days)
	}
}

func TestSettings(t *testing.T) {
	s := open(t)
	if v, err := s.Setting("x"); v != "" || err != nil {
		t.Errorf("unset: %q, %v", v, err)
	}
	s.SetSetting("x", "1")
	s.SetSetting("x", "2")
	if v, _ := s.Setting("x"); v != "2" {
		t.Errorf("got %q", v)
	}
}

func TestReopenKeepsNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	h := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Write("pipe:Test", tally.Ledger{key(h, tally.Proxy, "a.example.com", "hk-01", "Proxy"): {Upload: 1, Download: 1}}); err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	s, _ := Open(path)
	defer s.Close()
	rows, _ := s.Top(Filter{}, DimHost, 0)
	if len(rows) != 1 || rows[0].Bytes() != 4 {
		t.Errorf("rows %+v", rows)
	}
}

func TestLinksAndSeriesOf(t *testing.T) {
	s := open(t)
	h := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	l := tally.Ledger{
		key(h, tally.Proxy, "a.example.com", "hk-01", "Video"):                  {Upload: 10, Download: 90},
		key(h, tally.Proxy, "b.example.com", "jp-02", "Video"):                  {Upload: 5, Download: 15},
		key(h, tally.Proxy, "c.example.com", "hk-01", "AI"):                     {Upload: 1, Download: 9},
		key(h, tally.Direct, "www.baidu.com", "DIRECT", "Domestic"):             {Upload: 2, Download: 48},
		key(h.Add(2*time.Hour), tally.Proxy, "a.example.com", "hk-01", "Video"): {Upload: 0, Download: 100},
		{Hour: h.Unix(), Dims: tally.Dims{Kind: tally.Unattributed}}:            {Upload: 3, Download: 4},
	}
	if err := s.Write("pipe:Test", l); err != nil {
		t.Fatal(err)
	}
	links, err := s.Links(Filter{}, DimGroup, DimNode, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []Link{
		{From: "Video", To: "hk-01", Amount: Amount{10, 190, 0}, Proxied: 200, Node: "hk-01", ProxyNode: "hk-01"},
		{From: "Domestic", To: "DIRECT", Amount: Amount{2, 48, 0}, Node: "DIRECT"},
		{From: "Video", To: "jp-02", Amount: Amount{5, 15, 0}, Proxied: 20, Node: "jp-02", ProxyNode: "jp-02"},
		{From: "AI", To: "hk-01", Amount: Amount{1, 9, 0}, Proxied: 10, Node: "hk-01", ProxyNode: "hk-01"},
	}
	if len(links) != len(want) {
		t.Fatalf("links %+v", links)
	}
	for i := range want {
		if links[i] != want[i] {
			t.Errorf("link %d = %+v, want %+v", i, links[i], want[i])
		}
	}

	series, err := s.SeriesOf(Filter{From: h, To: h.Add(4 * time.Hour)}, DimNode, []string{"hk-01", "DIRECT", "none"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := series["hk-01"]; len(got) != 4 || got[0] != 110 || got[1] != 0 || got[2] != 100 {
		t.Errorf("hk-01 %v", got)
	}
	if got := series["DIRECT"]; got[0] != 50 {
		t.Errorf("DIRECT %v", got)
	}
	if got := series["none"]; len(got) != 4 || got[0] != 0 {
		t.Errorf("a name without traffic: %v", got)
	}
}

func TestSeriesOfDaysFollowsWrites(t *testing.T) {
	s := open(t)
	d0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	k := key(d0.Add(10*time.Hour), tally.Proxy, "a.example.com", "hk-01", "Proxy")
	if err := s.Write("pipe:Test", tally.Ledger{k: {Upload: 1, Download: 9}}); err != nil {
		t.Fatal(err)
	}
	f := Filter{From: d0, To: d0.AddDate(0, 0, 3)}
	for _, want := range []int64{10, 10} { // the second time from what was kept
		p, err := s.Series(f, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != 3 || p[0].All().Bytes() != want || p[1].All().Bytes() != 0 {
			t.Fatalf("days %+v", p)
		}
	}
	// A write to a day kept is read again.
	k2 := key(d0.Add(34*time.Hour), tally.Direct, "b.example.com", "DIRECT", "Direct")
	if err := s.Write("pipe:Test", tally.Ledger{k: {Download: 5}, k2: {Download: 7}}); err != nil {
		t.Fatal(err)
	}
	p, err := s.Series(f, false)
	if err != nil {
		t.Fatal(err)
	}
	if p[0].All().Bytes() != 15 || p[1].All().Bytes() != 7 || p[1].Direct.Download != 7 {
		t.Errorf("after the write: %+v", p)
	}
	// Compacting keeps the sums.
	if _, err := s.Compact(d0.Add(KeepHourly + 72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Series(f, false)
	if p[0].All().Bytes() != 15 || p[1].All().Bytes() != 7 {
		t.Errorf("after compacting: %+v", p)
	}
}

// A row names the node most of it left by: the proxy node that carried the
// most of what was proxied when most of it was, else the node the rest left
// by. It is read from the traffic as it was always kept.
func TestTopNode(t *testing.T) {
	s := open(t)
	h := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	l := tally.Ledger{
		// AI: two proxy nodes, the second carrying more over two hours.
		key(h, tally.Proxy, "api.example.com", "zgo-xhttp", "AI"):              {Upload: 10, Download: 90},
		key(h, tally.Proxy, "chat.example.com", "rn-cdn", "AI"):                {Upload: 5, Download: 55},
		key(h.Add(time.Hour), tally.Proxy, "chat.example.com", "rn-cdn", "AI"): {Upload: 5, Download: 55},
		// Mixed: mostly direct, a little through a proxy.
		key(h, tally.Direct, "www.mixed.cn", "DIRECT", "Mixed"):   {Upload: 10, Download: 290},
		key(h, tally.Proxy, "cdn.mixed.cn", "zgo-xhttp", "Mixed"): {Upload: 1, Download: 99},
		// Half and half counts as proxied, as the window colors it.
		key(h, tally.Proxy, "a.half.org", "rn-cdn", "Half"):  {Upload: 0, Download: 50},
		key(h, tally.Direct, "b.half.org", "DIRECT", "Half"): {Upload: 0, Download: 50},
		// Direct alone, and dropped alone.
		key(h, tally.Direct, "www.baidu.com", "DIRECT", "Domestic"):  {Upload: 2, Download: 48},
		key(h, tally.Reject, "ads.example.net", "REJECT", "Ads"):     {Upload: 1, Download: 0},
		{Hour: h.Unix(), Dims: tally.Dims{Kind: tally.Unattributed}}: {Upload: 3, Download: 4},
	}
	if err := s.Write("pipe:Test", l); err != nil {
		t.Fatal(err)
	}
	groups, err := s.Top(Filter{}, DimGroup, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{
		{Name: "Mixed", Amount: Amount{11, 389, 0}, Proxied: 100, Node: "DIRECT", ProxyNode: "zgo-xhttp"},
		{Name: "AI", Amount: Amount{20, 200, 0}, Proxied: 220, Node: "rn-cdn", ProxyNode: "rn-cdn"},
		{Name: "Half", Amount: Amount{0, 100, 0}, Proxied: 50, Node: "rn-cdn", ProxyNode: "rn-cdn"},
		{Name: "Domestic", Amount: Amount{2, 48, 0}, Node: "DIRECT"},
		{Name: "Ads", Amount: Amount{1, 0, 0}, Node: "REJECT"},
	}
	if len(groups) != len(want) {
		t.Fatalf("groups %+v", groups)
	}
	for i := range want {
		if groups[i] != want[i] {
			t.Errorf("group %d = %+v, want %+v", i, groups[i], want[i])
		}
	}
	// The first of them alone are the same rows, cut.
	if two, _ := s.Top(Filter{}, DimGroup, 2); len(two) != 2 || two[0] != want[0] || two[1] != want[1] {
		t.Errorf("the first two %+v", two)
	}
	// Within a filter, the node is of that traffic: the first hour of AI
	// went mostly by the other node.
	first, _ := s.Top(Filter{From: h, To: h.Add(time.Hour)}, DimGroup, 0)
	for _, r := range first {
		if r.Name == "AI" && (r.Node != "zgo-xhttp" || r.Bytes() != 160) {
			t.Errorf("the first hour of AI %+v", r)
		}
	}
	// A domain's, as a group's.
	domains, _ := s.Top(Filter{}, DimDomain, 0)
	nodes := map[string]string{}
	for _, r := range domains {
		nodes[r.Name] = r.Node
	}
	if nodes["example.com"] != "rn-cdn" || nodes["mixed.cn"] != "DIRECT" || nodes["baidu.com"] != "DIRECT" {
		t.Errorf("the nodes of the domains %v", nodes)
	}
	// A node is its own, with nothing else read for it.
	byNode, _ := s.Top(Filter{}, DimNode, 0)
	for _, r := range byNode {
		proxy := r.Name
		if r.Proxied == 0 {
			proxy = ""
		}
		if r.Node != r.Name || r.ProxyNode != proxy {
			t.Errorf("node %+v", r)
		}
	}
	if len(byNode) != 4 || byNode[0].Name != "DIRECT" || byNode[1].Name != "zgo-xhttp" || byNode[1].Proxied != 200 {
		t.Errorf("nodes %+v", byNode)
	}
	// Between two dimensions neither of which is the node, a link names it.
	links, _ := s.Links(Filter{}, DimRule, DimGroup, 0)
	for _, k := range links {
		for _, w := range want {
			if k.To == w.Name && (k.Node != w.Node || k.ProxyNode != w.ProxyNode || k.Bytes() != w.Bytes()) {
				t.Errorf("link %+v, want the node of %+v", k, w)
			}
		}
	}
	if len(links) != len(want) {
		t.Errorf("links %+v", links)
	}
}

// entry is a count of a ledger and the source it was written for: what the
// store was told, kept beside it to answer the questions another way.
type entry struct {
	source string
	tally.Key
	tally.Count
}

// model answers the questions the store answers, from the entries
// themselves and one row at a time: as the database did when it joined the
// names and looked each row's date up.
type model []entry

func (e *entry) name(d Dim) string {
	switch d {
	case DimGroup:
		return e.Group
	case DimRule:
		return e.Rule
	case DimDomain:
		return e.Domain
	case DimHost:
		return e.Host
	case DimNode:
		return e.Node
	case DimProcess:
		return e.Process
	}
	return e.source
}

// chosen is the entries a filter chooses. named is whether the question is
// one that leaves out what is booked to no one unless its kind is asked for.
func (m model) chosen(f Filter, named bool) model {
	kinds := f.Kinds
	if len(kinds) == 0 && named {
		kinds = []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}
	}
	var out model
next:
	for _, e := range m {
		if (!f.From.IsZero() && e.Hour < f.From.Unix()) || (!f.To.IsZero() && e.Hour >= f.To.Unix()) {
			continue
		}
		for d, name := range f.Where {
			if e.name(d) != name {
				continue next
			}
		}
		if len(kinds) > 0 && !slices.Contains(kinds, e.Kind) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (m model) totals(f Filter) Totals {
	var t Totals
	for _, e := range m.chosen(f, false) {
		t.of(e.Kind).add(Amount{e.Upload, e.Download, e.Conns})
	}
	return t
}

// stepOf is the step of a series an hour is of, by its date, -1 for none.
func stepOf(starts []time.Time, hour int64, hourly bool) int {
	loc := time.Local
	if len(starts) > 0 {
		loc = starts[0].Location()
	}
	t := time.Unix(hour, 0).In(loc)
	at := t.Truncate(time.Hour)
	if !hourly {
		at = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	}
	for i, s := range starts {
		if s.Equal(at) {
			return i
		}
	}
	return -1
}

func startsOf(f Filter, hourly bool) []time.Time {
	loc := f.From.Location()
	t := f.From.Truncate(time.Hour)
	if !hourly {
		t = time.Date(f.From.Year(), f.From.Month(), f.From.Day(), 0, 0, 0, 0, loc)
	}
	var starts []time.Time
	for t.Before(f.To) {
		starts = append(starts, t)
		if hourly {
			t = t.Add(time.Hour)
		} else {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
		}
	}
	return starts
}

func (m model) series(f Filter, hourly bool) []Point {
	starts := startsOf(f, hourly)
	points := make([]Point, len(starts))
	for i, t := range starts {
		points[i].Start = t
	}
	for _, e := range m.chosen(f, false) {
		if i := stepOf(starts, e.Hour, hourly); i >= 0 {
			points[i].of(e.Kind).add(Amount{e.Upload, e.Download, e.Conns})
		}
	}
	return points
}

func (m model) seriesOf(f Filter, by Dim, names []string, hourly bool) map[string][]int64 {
	starts := startsOf(f, hourly)
	out := map[string][]int64{}
	for _, n := range names {
		out[n] = make([]int64, len(starts))
	}
	for _, e := range m.chosen(f, true) {
		if line, ok := out[e.name(by)]; ok {
			if i := stepOf(starts, e.Hour, hourly); i >= 0 {
				line[i] += e.Upload + e.Download
			}
		}
	}
	return out
}

// sumOf is what the entries of one name, or of one pair of names, add up
// to, and what each node carried of it.
type sumOf struct {
	Amount
	proxied int64
	nodes   map[string][2]int64 // proxied and other bytes, by node
}

func (s *sumOf) add(e entry) {
	if s.nodes == nil {
		s.nodes = map[string][2]int64{}
	}
	s.Amount.add(Amount{e.Upload, e.Download, e.Conns})
	n := s.nodes[e.Node]
	if e.Kind == tally.Proxy {
		s.proxied += e.Upload + e.Download
		n[0] += e.Upload + e.Download
	} else {
		n[1] += e.Upload + e.Download
	}
	s.nodes[e.Node] = n
}

func (s *sumOf) exits() (node, proxyNode string) {
	var x exits
	for name, n := range s.nodes {
		x.add(name, n[0], n[1])
	}
	return x.node(s.Bytes(), s.proxied), x.proxy
}

func (m model) top(f Filter, by Dim, limit int) []Row {
	sums := map[string]*sumOf{}
	for _, e := range m.chosen(f, true) {
		if sums[e.name(by)] == nil {
			sums[e.name(by)] = &sumOf{}
		}
		sums[e.name(by)].add(e)
	}
	out := []Row{}
	for name, s := range sums {
		r := Row{Name: name, Amount: s.Amount, Proxied: s.proxied}
		if by == DimNode {
			r.Node = name
			if r.Proxied > 0 {
				r.ProxyNode = name
			}
		} else {
			r.Node, r.ProxyNode = s.exits()
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := out[i].Bytes(), out[j].Bytes(); a != b {
			return a > b
		}
		return out[i].Name < out[j].Name
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (m model) links(f Filter, from, to Dim, limit int) []Link {
	sums := map[[2]string]*sumOf{}
	for _, e := range m.chosen(f, true) {
		key := [2]string{e.name(from), e.name(to)}
		if sums[key] == nil {
			sums[key] = &sumOf{}
		}
		sums[key].add(e)
	}
	out := []Link{}
	for key, s := range sums {
		l := Link{From: key[0], To: key[1], Amount: s.Amount, Proxied: s.proxied}
		l.Node, l.ProxyNode = s.exits()
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		switch {
		case x.Bytes() != y.Bytes():
			return x.Bytes() > y.Bytes()
		case x.From != y.From:
			return x.From < y.From
		}
		return x.To < y.To
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// compacted is the entries as they are once the hours before cutoff are
// summed into their days.
func (m model) compacted(cutoff time.Time) model {
	out := slices.Clone(m)
	for i := range out {
		if out[i].Hour < cutoff.Unix() {
			out[i].Hour = dayStart(out[i].Hour)
		}
	}
	return out
}

// sameRows compares rows that may be none: the store has none as nil or as
// an empty list, by the dimension, as it always did.
func sameRows[T any](a, b []T) bool {
	return len(a) == len(b) && (len(a) == 0 || reflect.DeepEqual(a, b))
}

// check asks the store every kind of question over many filters, and
// compares each answer with the model's.
func (m model) check(t *testing.T, s *Store, what string, days []time.Time) {
	t.Helper()
	first, last := days[0], days[len(days)-1].AddDate(0, 0, 1)
	mid := days[len(days)/2]
	spans := [][2]time.Time{
		{first, last}, {mid, last}, {first, mid}, {mid, mid.AddDate(0, 0, 1)},
		{first.Add(5 * time.Hour), last.Add(-7 * time.Hour)},                 // no whole days
		{mid.Add(-30 * time.Minute), mid.Add(90 * time.Minute)},              // not even whole hours
		{last.AddDate(0, 0, -1), last}, {first.AddDate(0, 0, -3), first}, {}, // the last day, before any, all
		{{}, mid}, {mid, {}},
	}
	wheres := []map[Dim]string{
		nil, {DimSource: "pipe:A"}, {DimSource: "tcp:B"}, {DimNode: "hk-01"}, {DimGroup: "AI", DimNode: "jp-02"},
		{DimSource: "pipe:A", DimDomain: "example.com"}, {DimProcess: ""}, {DimNode: "never-seen"}, {DimSource: "never-seen"},
	}
	kindSets := [][]tally.Kind{nil, {tally.Proxy}, {tally.Direct, tally.Reject}, {tally.Unattributed},
		{tally.Proxy, tally.Direct, tally.Reject, tally.Unattributed}}
	tops := []Dim{DimDomain, DimSource, DimProcess, DimHost, DimGroup, DimRule}
	pairs := [][2]Dim{{DimGroup, DimNode}, {DimRule, DimGroup}, {DimNode, DimDomain}, {DimSource, DimProcess}, {DimDomain, DimDomain}}
	lines := []struct {
		by    Dim
		names []string
	}{
		{DimNode, []string{"hk-01", "DIRECT", "never-seen", "jp-02", "hk-01"}},
		{DimDomain, []string{"example.com", "example.org", "baidu.com"}},
		{DimSource, []string{"pipe:A", "tcp:B"}},
	}
	// Every filter is asked for its totals and its series; of the rest, each
	// is asked one kind of question, in turn.
	turn := 0
	for i, span := range spans {
		for _, where := range wheres {
			turn++
			kinds := kindSets[turn%len(kindSets)]
			f := Filter{From: span[0], To: span[1], Where: where, Kinds: kinds}
			id := fmt.Sprintf("%s: span %d, where %v, kinds %v", what, i, where, kinds)

			if got, err := s.Totals(f); err != nil || got != m.totals(f) {
				t.Errorf("%s: totals %+v, %v; want %+v", id, got, err, m.totals(f))
			}
			for _, by := range []Dim{tops[turn%len(tops)], DimNode} {
				limit := (turn / 2) % 3
				got, err := s.Top(f, by, limit)
				if want := m.top(f, by, limit); err != nil || !sameRows(got, want) {
					t.Errorf("%s: top by %d, limit %d:\n %+v, %v\nwant\n %+v", id, by, limit, got, err, want)
				}
			}
			pair, limit := pairs[turn%len(pairs)], turn%4
			got, err := s.Links(f, pair[0], pair[1], limit)
			if want := m.links(f, pair[0], pair[1], limit); err != nil || !sameRows(got, want) {
				t.Errorf("%s: links %v, limit %d:\n %+v, %v\nwant\n %+v", id, pair, limit, got, err, want)
			}
			if span[0].IsZero() || span[1].IsZero() {
				continue // a series is from a time up to a time
			}
			for _, hourly := range []bool{false, true} {
				got, err := s.Series(f, hourly)
				if want := m.series(f, hourly); err != nil || !sameRows(got, want) {
					t.Errorf("%s: series, hourly %v:\n %+v, %v\nwant\n %+v", id, hourly, got, err, want)
				}
			}
			of, hourly := lines[turn%len(lines)], turn%2 == 0
			series, err := s.SeriesOf(f, of.by, of.names, hourly)
			if want := m.seriesOf(f, of.by, of.names, hourly); err != nil || !reflect.DeepEqual(series, want) {
				t.Errorf("%s: series of %v, hourly %v:\n %v, %v\nwant\n %v", id, of.names, hourly, series, err, want)
			}
		}
	}
	if turn == 0 {
		t.Fatal("nothing was asked")
	}
}

var sourcesOfLedgers = []string{"pipe:A", "tcp:B"}

// ledgers makes up what two sources carried over some days: a few hosts
// through a few nodes, every kind of traffic, some hours with none.
func ledgers(rnd *rand.Rand, days []time.Time) (map[string]tally.Ledger, model) {
	hosts := []string{"a.example.com", "b.example.com", "c.example.org", "www.baidu.com", "ads.example.net", "10.0.0.7"}
	nodes := []string{"hk-01", "jp-02", "us-03 [2x]", "DIRECT", "REJECT"}
	groups := []string{"Proxy", "AI", "Video", "Domestic"}
	procs := []string{"chrome.exe", "curl.exe", ""}
	out := map[string]tally.Ledger{}
	for _, source := range sourcesOfLedgers {
		out[source] = tally.Ledger{}
	}
	for _, day := range days {
		// Every hour of the day, of which there are not always 24.
		for at := day; at.Before(day.AddDate(0, 0, 1)); at = at.Add(time.Hour) {
			hour := at.Unix()
			for _, source := range sourcesOfLedgers {
				l := out[source]
				if rnd.IntN(4) == 0 {
					continue
				}
				for range 1 + rnd.IntN(6) {
					node := nodes[rnd.IntN(len(nodes))]
					host := hosts[rnd.IntN(len(hosts))]
					k := tally.Key{Hour: hour, Dims: tally.Dims{
						Host: host, Domain: tally.DomainOf(host), Node: node, Group: groups[rnd.IntN(len(groups))],
						Rule: "Rule" + strconv.Itoa(rnd.IntN(3)), Process: procs[rnd.IntN(len(procs))],
					}}
					switch node {
					case "DIRECT":
						k.Kind = tally.Direct
					case "REJECT":
						k.Kind = tally.Reject
					}
					if rnd.IntN(12) == 0 {
						k = tally.Key{Hour: hour, Dims: tally.Dims{Kind: tally.Unattributed}}
					}
					c := tally.Count{Upload: rnd.Int64N(5000), Download: rnd.Int64N(90000), Conns: rnd.Int64N(3)}
					if rnd.IntN(9) == 0 {
						c.Upload, c.Download = 0, 0 // a connection that carried nothing
					}
					sum := l[k]
					sum.Upload += c.Upload
					sum.Download += c.Download
					sum.Conns += c.Conns
					l[k] = sum
				}
			}
		}
	}
	var m model
	for _, source := range sourcesOfLedgers {
		m = append(m, entries(source, out[source])...)
	}
	return out, m
}

// entries is a ledger written for a source, as the model has it.
func entries(source string, l tally.Ledger) model {
	var m model
	for k, c := range l {
		m = append(m, entry{source, k, c})
	}
	return m
}

// dayRow is a row of the days' totals: a local day, a source and a kind.
type dayRow struct{ day, source, kind int64 }

// daysOf reads the rows of a table of buckets, sources, kinds and what they
// carried, and sums them by the local day of the bucket.
func daysOf(t *testing.T, s *Store, table string) map[dayRow]Amount {
	t.Helper()
	rows, err := s.db.Query(`SELECT bucket, source, kind, upload, download, conns FROM ` + table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[dayRow]Amount{}
	for rows.Next() {
		var r dayRow
		var a Amount
		if err := rows.Scan(&r.day, &r.source, &r.kind, &a.Upload, &a.Download, &a.Conns); err != nil {
			t.Fatal(err)
		}
		r.day = dayStart(r.day)
		sum := out[r]
		sum.add(a)
		out[r] = sum
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// daysAgree checks that the days' totals are the traffic, summed by day.
func daysAgree(t *testing.T, s *Store, what string) {
	t.Helper()
	got, want := daysOf(t, s, "day_totals"), daysOf(t, s, "traffic")
	if len(want) == 0 {
		t.Fatalf("%s: there is no traffic", what)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: the days' totals are\n %v\nand the traffic by day\n %v", what, got, want)
	}
}

// namesAgree checks that the store has the names the database has, each by
// the number the database gave it, and no other.
func namesAgree(t *testing.T, s *Store, what string) {
	t.Helper()
	rows, err := s.db.Query(`SELECT id, name FROM names`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		n++
		if got, ok := s.names.id(name); !ok || got != id {
			t.Errorf("%s: %q is number %d, %v to the store; %d in the database", what, name, got, ok, id)
		}
		s.names.mu.RLock()
		got, ok := s.names.name(id)
		s.names.mu.RUnlock()
		if !ok || got != name {
			t.Errorf("%s: number %d is %q, %v to the store; %q in the database", what, id, got, ok, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	s.names.mu.RLock()
	defer s.names.mu.RUnlock()
	if len(s.names.ids) != n {
		t.Errorf("%s: the store has %d names, the database %d", what, len(s.names.ids), n)
	}
}

// The store answers from what it keeps in memory, from the days' totals,
// and from the days before today kept apart from today: whichever it is,
// the answer is what reading every row gives. It is asked with today before
// the traffic, in the middle of it and after it, each time twice, as the
// second answer is from what was kept; after more is written to today, and
// to a day before it; with the clock put back; opened again; and after the
// hours are summed into days.
func TestAnswersAreWhatTheRowsSay(t *testing.T) {
	t.Run("here", func(t *testing.T) {
		answersAreWhatTheRowsSay(t, time.Date(2026, 11, 28, 0, 0, 0, 0, time.Local))
	})
	// Where the clocks are put back an hour in the night of the fourth day,
	// which so has 25, and the days are not all as long.
	t.Run("where the clocks change", func(t *testing.T) {
		loc, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Skip(err)
		}
		defer func(was *time.Location) { time.Local = was }(time.Local)
		time.Local = loc
		first := time.Date(2026, 10, 29, 0, 0, 0, 0, time.Local)
		if long := first.AddDate(0, 0, 3); long.AddDate(0, 0, 1).Sub(long) != 25*time.Hour {
			t.Fatalf("%v is not a day of 25 hours", long)
		}
		answersAreWhatTheRowsSay(t, first)
	})
}

func answersAreWhatTheRowsSay(t *testing.T, first time.Time) {
	rnd := rand.New(rand.NewPCG(7, 11))
	var days []time.Time
	for d := 0; d < 9; d++ {
		days = append(days, first.AddDate(0, 0, d))
	}
	mid, last := days[len(days)/2], days[len(days)-1]
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	clock := first.AddDate(0, 0, -2).Add(9 * time.Hour)
	tell := func() time.Time { return clock }
	s.now = tell

	var m model
	write := func(days ...time.Time) {
		t.Helper()
		more, added := ledgers(rnd, days)
		for _, source := range sourcesOfLedgers {
			if err := s.Write(source, more[source]); err != nil {
				t.Fatal(err)
			}
		}
		m = append(m, added...)
	}
	check := func(what string) {
		t.Helper()
		m.check(t, s, what, days)
		m.check(t, s, what+", again", days)
		daysAgree(t, s, what)
		namesAgree(t, s, what)
	}

	write(days...)
	check("today before it all")
	clock = mid.Add(13 * time.Hour)
	check("today in the middle")
	// What is kept of the days before today stays, and is added to.
	write(mid, days[len(days)-2])
	check("more written to today and after")
	write(days[1])
	check("more written before today")
	clock = last.AddDate(0, 0, 5)
	check("today after it all")
	// The days that were before today once are no later ones for it.
	clock = mid.Add(13 * time.Hour)
	write(days[len(days)-3])
	check("the clock put back")

	// A store opened on the same file has read nothing yet.
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	s.now = tell
	check("opened again")

	// The hours of the first days, summed into days: the sums stay, and
	// those days' hours are their first.
	cutoff := days[3]
	if n, err := s.Compact(cutoff.Add(KeepHourly + 5*time.Hour)); err != nil || n != 3 {
		t.Fatalf("compacted %d days, %v; want 3", n, err)
	}
	m = m.compacted(cutoff)
	check("after compacting")
}

// asked is the answers to what a window asks of some days.
type asked struct {
	Totals, OfNode Totals
	Hosts, Nodes   []Row
	Links          []Link
	Days, Hours    []Point
	Lines          map[string][]int64
	Sources        []string
	First          time.Time
	Any            bool
}

var askedNodes = []string{"hk-01", "jp-02"}

func ask(t *testing.T, s *Store, f Filter) asked {
	t.Helper()
	of := f
	of.Where = map[Dim]string{DimNode: "hk-01"}
	var a asked
	var errs [10]error
	a.Totals, errs[0] = s.Totals(f)
	a.OfNode, errs[1] = s.Totals(of)
	a.Hosts, errs[2] = s.Top(f, DimHost, 0)
	a.Nodes, errs[3] = s.Top(f, DimNode, 0)
	a.Links, errs[4] = s.Links(f, DimGroup, DimNode, 0)
	a.Days, errs[5] = s.Series(f, false)
	a.Hours, errs[6] = s.Series(f, true)
	a.Lines, errs[7] = s.SeriesOf(f, DimNode, askedNodes, false)
	a.Sources, errs[8] = s.Sources()
	a.First, a.Any, errs[9] = s.Span()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("question %d: %v", i, err)
		}
	}
	return a
}

// asked is what the store is to answer of the entries.
func (m model) asked(f Filter) asked {
	of := f
	of.Where = map[Dim]string{DimNode: "hk-01"}
	a := asked{
		Totals: m.totals(f), OfNode: m.totals(of),
		Hosts: m.top(f, DimHost, 0), Nodes: m.top(f, DimNode, 0),
		Links: m.links(f, DimGroup, DimNode, 0),
		Days:  m.series(f, false), Hours: m.series(f, true),
		Lines: m.seriesOf(f, DimNode, askedNodes, false),
	}
	seen := map[string]bool{}
	for _, e := range m {
		if !seen[e.source] {
			seen[e.source] = true
			a.Sources = append(a.Sources, e.source)
		}
		if at := time.Unix(e.Hour, 0); !a.Any || at.Before(a.First) {
			a.First, a.Any = at, true
		}
	}
	sort.Strings(a.Sources)
	return a
}

// same compares the answers that the traffic of a filter decides: all but
// the sources and the first traffic, which are of all the traffic.
func (a asked) same(b asked) bool {
	return a.Totals == b.Totals && a.OfNode == b.OfNode && sameRows(a.Hosts, b.Hosts) && sameRows(a.Nodes, b.Nodes) &&
		sameRows(a.Links, b.Links) && sameRows(a.Days, b.Days) && sameRows(a.Hours, b.Hours) &&
		reflect.DeepEqual(a.Lines, b.Lines)
}

// all compares those too.
func (a asked) all(b asked) bool {
	return a.same(b) && sameRows(a.Sources, b.Sources) && a.Any == b.Any && a.First.Equal(b.First)
}

// weekOf writes a week of traffic up to a today at three in the afternoon,
// to a store that is told so.
func weekOf(t *testing.T, s *Store, seed uint64) (today time.Time, week Filter, m model, clock *time.Time) {
	t.Helper()
	today = time.Date(2026, 12, 7, 0, 0, 0, 0, time.Local)
	at := today.Add(15 * time.Hour)
	clock = &at
	s.now = func() time.Time { return *clock }
	var days []time.Time
	for d := -6; d <= 0; d++ {
		days = append(days, today.AddDate(0, 0, d))
	}
	written, m := ledgers(rand.New(rand.NewPCG(seed, 5)), days)
	for _, source := range sourcesOfLedgers {
		if err := s.Write(source, written[source]); err != nil {
			t.Fatal(err)
		}
	}
	return today, Filter{From: days[0], To: today.AddDate(0, 0, 1)}, m, clock
}

// writeOne writes one count, and gives it as the model has it.
func writeOne(t *testing.T, s *Store, source string, at time.Time, kind tally.Kind, host, node string, c tally.Count) entry {
	t.Helper()
	e := entry{source, key(at, kind, host, node, "Proxy"), c}
	if err := s.Write(source, tally.Ledger{e.Key: e.Count}); err != nil {
		t.Fatal(err)
	}
	return e
}

// wipe takes the traffic from under the store, as no program does: what the
// store answers after is what it kept, and what it reads is what is written
// from then on.
func wipe(t *testing.T, s *Store) {
	t.Helper()
	for _, table := range []string{"traffic", "day_totals"} {
		if _, err := s.db.Exec(`DELETE FROM ` + table); err != nil {
			t.Fatal(err)
		}
	}
}

// What is kept of the days before today stays while today is written to,
// and is forgotten when one of those days is; what reaches into today is
// read again after every write, today's part of it alone. Which days are
// before today is by the clock, and the days that were once stay so.
func TestThePastStaysWhileTodayIsWritten(t *testing.T) {
	s := open(t)
	today, week, m, clock := weekOf(t, s, 3)
	before := Filter{From: week.From, To: today}
	var past model
	for _, e := range m {
		if e.Hour < today.Unix() {
			past = append(past, e)
		}
	}
	if len(past) == 0 || len(past) == len(m) {
		t.Fatal("the traffic is not of today and of days before it")
	}
	expect := func(what string, f Filter, want model) {
		t.Helper()
		if got, want := ask(t, s, f), want.asked(f); !got.same(want) {
			t.Errorf("%s:\n %+v\nwant\n %+v", what, got, want)
		}
	}
	expect("the week", week, m)
	expect("the days before today", before, m)
	gen, pastGen := s.Gen(), s.cache.pastGen

	wipe(t, s)
	expect("the week, kept", week, m)
	expect("the days before today, kept", before, m)
	if s.Gen() != gen {
		t.Errorf("asking counted as %d writes", s.Gen()-gen)
	}

	// A write to today: the days before are as they were kept, and today is
	// read, which is now this one count.
	one := writeOne(t, s, "pipe:A", today.Add(15*time.Hour), tally.Proxy, "new.example.com", "hk-01", tally.Count{Upload: 7, Download: 70, Conns: 1})
	if s.Gen() != gen+1 || s.cache.pastGen != pastGen {
		t.Errorf("a write to today counted as %d writes, %d of them to the past; want 1 and 0", s.Gen()-gen, s.cache.pastGen-pastGen)
	}
	expect("the days before today, after a write to today", before, m)
	expect("the week, after a write to today", week, append(slices.Clone(past), one))
	expect("the week, after a write to today, kept", week, append(slices.Clone(past), one))

	// A write to yesterday: nothing kept of the days before today stands.
	two := writeOne(t, s, "tcp:B", today.Add(-10*time.Hour), tally.Direct, "old.example.com", "DIRECT", tally.Count{Upload: 3, Download: 30, Conns: 2})
	if s.Gen() != gen+2 || s.cache.pastGen != pastGen+1 {
		t.Errorf("a write to yesterday counted as %d writes, %d of them to the past; want 1 and 1", s.Gen()-gen-1, s.cache.pastGen-pastGen)
	}
	expect("the days before today, after a write to yesterday", before, model{one, two})
	expect("the week, after a write to yesterday", week, model{one, two})

	// After midnight, today is a day before today: kept as one from then on.
	day := Filter{From: today, To: today.AddDate(0, 0, 1)}
	expect("today", day, model{one, two})
	*clock = today.AddDate(0, 0, 1).Add(time.Hour)
	expect("yesterday, which was today", day, model{one, two})
	wipe(t, s)
	three := writeOne(t, s, "pipe:A", *clock, tally.Proxy, "new.example.com", "hk-01", tally.Count{Upload: 1, Download: 10, Conns: 1})
	expect("yesterday, after a write to today", day, model{one, two})
	four := writeOne(t, s, "pipe:A", today.Add(20*time.Hour), tally.Proxy, "late.example.com", "jp-02", tally.Count{Upload: 2, Download: 20, Conns: 1})
	expect("yesterday, after a write to it", day, model{four})
	expect("both days", Filter{From: today, To: today.AddDate(0, 0, 2)}, model{three, four})

	// The clock put back: that day stays a day before today, though the
	// clock has it as today, so that a write to it then is not taken for one
	// that leaves it as it was. Something is asked meanwhile, as it is then
	// that the store reads the clock.
	*clock = today.Add(15 * time.Hour)
	if _, err := s.Totals(Filter{}); err != nil {
		t.Fatal(err)
	}
	five := writeOne(t, s, "pipe:A", today.Add(15*time.Hour), tally.Proxy, "back.example.com", "hk-01", tally.Count{Upload: 4, Download: 40, Conns: 1})
	*clock = today.AddDate(0, 0, 1).Add(2 * time.Hour)
	expect("the day, written to while the clock was put back", day, model{four, five})

	// Summing hours into days leaves no answer standing either.
	if n, err := s.Compact(today.AddDate(0, 0, 1).Add(KeepHourly + time.Hour)); err != nil || n != 1 {
		t.Fatalf("compacted %d days, %v; want 1", n, err)
	}
	expect("the day, summed", day, model{four, five}.compacted(today.AddDate(0, 0, 1)))
	if s.Gen() != gen+6 {
		t.Errorf("%d writes were counted, want 6: five counts and the summing", s.Gen()-gen)
	}
}

// What the store kept it answers without the database, and what cannot be
// it does not ask: here the database is closed, and reading it an error.
func TestWhatIsKeptNeedsNoDatabase(t *testing.T) {
	s := open(t)
	today, week, m, _ := weekOf(t, s, 9)
	want := ask(t, s, week)
	if !want.all(m.asked(week)) {
		t.Fatalf("the week:\n %+v\nwant\n %+v", want, m.asked(week))
	}
	s.db.Close()
	if got := ask(t, s, week); !got.all(want) {
		t.Errorf("asked again:\n %+v\nwant\n %+v", got, want)
	}

	// A name the database has never seen has no traffic.
	never := Filter{From: week.From, To: week.To, Where: map[Dim]string{DimHost: "never-seen.example.com"}}
	if got, err := s.Totals(never); err != nil || got != (Totals{}) {
		t.Errorf("totals of a name never seen: %+v, %v", got, err)
	}
	if got, err := s.Top(never, DimNode, 0); err != nil || len(got) != 0 {
		t.Errorf("top of a name never seen: %+v, %v", got, err)
	}
	if got, err := s.Links(never, DimGroup, DimNode, 0); err != nil || len(got) != 0 {
		t.Errorf("links of a name never seen: %+v, %v", got, err)
	}
	for _, hourly := range []bool{false, true} {
		steps := 7
		if hourly {
			steps = 7 * 24
		}
		points, err := s.Series(never, hourly)
		if err != nil || len(points) != steps {
			t.Fatalf("series of a name never seen: %d steps, %v; want %d", len(points), err, steps)
		}
		for i, p := range points {
			if p.Totals != (Totals{}) || p.Start.IsZero() || (i > 0 && !p.Start.After(points[i-1].Start)) {
				t.Errorf("series of a name never seen: step %d is %+v", i, p)
			}
		}
		lines, err := s.SeriesOf(week, DimHost, []string{"never-a.example.com", "never-b.example.com"}, hourly)
		if err != nil || len(lines) != 2 {
			t.Fatalf("series of names never seen: %v, %v", lines, err)
		}
		for name, line := range lines {
			if len(line) != steps || slices.Max(line) != 0 || slices.Min(line) != 0 {
				t.Errorf("series of %q, never seen: %v", name, line)
			}
		}
	}
	// Anything else is read, and here cannot be: were the answers above
	// read, they would have been errors too.
	late := Filter{From: today.Add(time.Hour), To: week.To}
	if _, err := s.Totals(late); err == nil {
		t.Error("totals that were not kept were answered with the database closed")
	}
	if _, err := s.Top(late, DimHost, 0); err == nil {
		t.Error("a list that was not kept was answered with the database closed")
	}
}

// An answer is its asker's, to write over, sort and add to, as the window
// does: the next asker gets it as it was.
func TestAnswersAreTheirAskers(t *testing.T) {
	s := open(t)
	_, week, m, _ := weekOf(t, s, 21)
	want := m.asked(week)
	for turn := range 3 {
		got := ask(t, s, week)
		if !got.all(want) {
			t.Fatalf("asked %d times:\n %+v\nwant\n %+v", turn+1, got, want)
		}
		if len(got.Hosts) < 2 || len(got.Nodes) < 2 || len(got.Links) < 2 || len(got.Sources) < 2 || len(got.Lines) < 2 {
			t.Fatal("there is too little to write over")
		}
		for i := range got.Hosts {
			got.Hosts[i] = Row{Name: "written over"}
		}
		for i := range got.Nodes {
			got.Nodes[i] = Row{Name: "written over"}
		}
		for i := range got.Links {
			got.Links[i] = Link{From: "written", To: "over"}
		}
		for i := range got.Days {
			got.Days[i] = Point{}
		}
		for i := range got.Hours {
			got.Hours[i] = Point{}
		}
		for i := range got.Sources {
			got.Sources[i] = "written over"
		}
		_ = append(got.Hosts, Row{Name: "added"})
		_ = append(got.Sources, "added")
		// A line added to is not the start of the next: each is written over
		// with a number of its own, then added to.
		for n, name := range askedNodes {
			line := got.Lines[name]
			for i := range line {
				line[i] = -int64(n + 1)
			}
		}
		for _, name := range askedNodes {
			_ = append(got.Lines[name], 77, 77, 77)
		}
		for n, name := range askedNodes {
			if line := got.Lines[name]; len(line) != 7 || slices.Max(line) != -int64(n+1) || slices.Min(line) != -int64(n+1) {
				t.Errorf("the line of %q was written over by another's: %v", name, line)
			}
		}
		delete(got.Lines, askedNodes[0])
	}
}

// A database from before the days' totals has traffic and no table of
// them. Opening it makes the table of the traffic there is, by the hour
// and by the day: once, and again only when it was left half made or its
// days were another time zone's.
func TestDayTotalsOfADatabaseFromBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	today, week, m, clock := weekOf(t, s, 13)
	tell := func() time.Time { return *clock }
	// The first two days are kept by the day, the rest by the hour.
	cutoff := week.From.AddDate(0, 0, 2)
	if n, err := s.Compact(cutoff.Add(KeepHourly + time.Hour)); err != nil || n != 2 {
		t.Fatalf("compacted %d days, %v; want 2", n, err)
	}
	m = m.compacted(cutoff)
	daysAgree(t, s, "as written")
	want := daysOf(t, s, "day_totals")
	reopen := func() {
		t.Helper()
		s.Close()
		if s, err = Open(path); err != nil {
			t.Fatal(err)
		}
		s.now = tell
	}
	said := func(key string) string {
		t.Helper()
		v, err := s.Setting(key)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	exec := func(text string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(text, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Whole days, of all sources and of one: what the days' totals answer.
	whole := func(what string) {
		t.Helper()
		for _, f := range []Filter{
			week, {}, {From: week.From.AddDate(0, 0, 1), To: today}, {From: today, To: week.To},
			{From: week.From, To: week.To, Where: map[Dim]string{DimSource: "tcp:B"}},
			{From: week.From, To: week.To, Kinds: []tally.Kind{tally.Direct, tally.Unattributed}},
		} {
			if got, err := s.Totals(f); err != nil || got != m.totals(f) {
				t.Errorf("%s: totals of %+v: %+v, %v; want %+v", what, f, got, err, m.totals(f))
			}
			if f.From.IsZero() {
				continue
			}
			if got, err := s.Series(f, false); err != nil || !sameRows(got, m.series(f, false)) {
				t.Errorf("%s: days of %+v:\n %+v, %v\nwant\n %+v", what, f, got, err, m.series(f, false))
			}
		}
		if got, err := s.Sources(); err != nil || !slices.Equal(got, sourcesOfLedgers) {
			t.Errorf("%s: sources %v, %v; want %v", what, got, err, sourcesOfLedgers)
		}
	}
	whole("as written")

	// As it was before there was such a table.
	exec(`DROP TABLE day_totals`)
	exec(`DELETE FROM meta WHERE key IN (?, ?)`, dayTotalsKey, dayTotalsZoneKey)
	reopen()
	if got := daysOf(t, s, "day_totals"); !reflect.DeepEqual(got, want) {
		t.Errorf("the days' totals made on opening are\n %v\nwant\n %v", got, want)
	}
	if said(dayTotalsKey) != "1" || said(dayTotalsZoneKey) != zoneSign() {
		t.Errorf("made: %q, of the zone %q; want 1 and %q", said(dayTotalsKey), said(dayTotalsZoneKey), zoneSign())
	}
	whole("made on opening")
	namesAgree(t, s, "made on opening")

	// It is written to as any other from then on.
	m = append(m, writeOne(t, s, "pipe:A", today.Add(11*time.Hour), tally.Proxy, "more.example.com", "hk-01", tally.Count{Upload: 9, Download: 90, Conns: 1}))
	daysAgree(t, s, "written to after")
	whole("written to after")
	want = daysOf(t, s, "day_totals")

	// Once: a table that is made is not made again, were it even wrong.
	exec(`UPDATE day_totals SET upload = upload + 1`)
	reopen()
	if got := daysOf(t, s, "day_totals"); reflect.DeepEqual(got, want) {
		t.Error("the days' totals were made again on opening")
	}
	// But one left half made is, as is one whose days are another zone's.
	for _, undo := range []func(){
		func() { exec(`DELETE FROM meta WHERE key = ?`, dayTotalsKey) },
		func() { exec(`UPDATE meta SET value = 'elsewhere' WHERE key = ?`, dayTotalsZoneKey) },
	} {
		exec(`UPDATE day_totals SET download = download + 1`)
		exec(`INSERT INTO day_totals (bucket, source, kind, upload, download, conns) VALUES (86400, 1, 0, 1, 1, 1)`)
		undo()
		reopen()
		if got := daysOf(t, s, "day_totals"); !reflect.DeepEqual(got, want) {
			t.Errorf("the days' totals made again are\n %v\nwant\n %v", got, want)
		}
		if said(dayTotalsKey) != "1" || said(dayTotalsZoneKey) != zoneSign() {
			t.Errorf("made again: %q, of the zone %q; want 1 and %q", said(dayTotalsKey), said(dayTotalsZoneKey), zoneSign())
		}
		whole("made again")
	}

	// A database with no traffic has none to make it of.
	empty, err := Open(filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	if got := daysOf(t, empty, "day_totals"); len(got) != 0 {
		t.Errorf("the days' totals of no traffic: %v", got)
	}
	if v, err := empty.Setting(dayTotalsKey); err != nil || v != "1" {
		t.Errorf("made of no traffic: %q, %v", v, err)
	}
	if got, err := empty.Totals(Filter{}); err != nil || got != (Totals{}) {
		t.Errorf("totals of no traffic: %+v, %v", got, err)
	}
	if _, ok, err := empty.Span(); err != nil || ok {
		t.Errorf("first traffic of none: %v, %v", ok, err)
	}
	if got, err := empty.Sources(); err != nil || len(got) != 0 {
		t.Errorf("sources of no traffic: %v, %v", got, err)
	}
}

// kept is what the database holds: its names by their numbers, how many
// rows of traffic, and the days' totals.
type kept struct {
	names   map[string]int64
	traffic int
	days    map[dayRow]Amount
}

func keptOf(t *testing.T, s *Store) kept {
	t.Helper()
	k := kept{names: map[string]int64{}, days: daysOf(t, s, "day_totals")}
	rows, err := s.db.Query(`SELECT id, name FROM names`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		k.names[name] = id
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM traffic`).Scan(&k.traffic); err != nil {
		t.Fatal(err)
	}
	return k
}

// A write that fails leaves nothing: no traffic, nothing in the days'
// totals, and no name, in the database or in the store, where a number
// given to a name that was never written would be the next name's. Here
// the database refuses a row of the traffic, after some of the write's
// rows and names are in it, and then a row of the days' totals, after all
// of them are.
func TestAWriteThatFailsLeavesNothing(t *testing.T) {
	for _, tc := range []struct{ what, table, when string }{
		{"the traffic", "traffic", "NEW.conns = 99"},
		{"the days' totals", "day_totals", "NEW.conns = 103"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			s := open(t)
			today, week, m, _ := weekOf(t, s, 17)
			exec := func(text string) {
				t.Helper()
				if _, err := s.db.Exec(text); err != nil {
					t.Fatal(err)
				}
			}
			was, gen := keptOf(t, s), s.Gen()
			answers := ask(t, s, week)
			if !answers.all(m.asked(week)) {
				t.Fatalf("before:\n %+v\nwant\n %+v", answers, m.asked(week))
			}

			// Names of its own in every dimension, a source of its own, and a
			// day before any other's. Its connections are 103, 99 of them one
			// row's.
			ghost := tally.Ledger{}
			ghostNames := []string{"pipe:ghost", "ghost-node", "Ghosts", "GhostRule", "ghost.exe", "ghost.example.net"}
			for i := range 5 {
				host := fmt.Sprintf("h%d.ghost.example.net", i)
				ghostNames = append(ghostNames, host)
				k := tally.Key{Hour: week.From.AddDate(0, 0, -3).Add(time.Duration(i) * time.Hour).Unix(), Dims: tally.Dims{
					Host: host, Domain: "ghost.example.net", Node: "ghost-node", Group: "Ghosts", Rule: "GhostRule", Process: "ghost.exe",
				}}
				ghost[k] = tally.Count{Upload: 10, Download: 100, Conns: 1}
				if i == 2 {
					ghost[k] = tally.Count{Upload: 10, Download: 100, Conns: 99}
				}
			}
			exec(`CREATE TRIGGER refuse BEFORE INSERT ON ` + tc.table + ` WHEN ` + tc.when + `
				BEGIN SELECT RAISE(ABORT, 'refused'); END`)
			for turn := range 3 {
				if err := s.Write("pipe:ghost", ghost); err == nil {
					t.Fatal("the write the database refused was no error")
				}
				what := fmt.Sprintf("refused %d times", turn+1)
				if got := keptOf(t, s); !reflect.DeepEqual(got, was) {
					t.Errorf("%s: the database holds\n %+v\nwant, as before\n %+v", what, got, was)
				}
				namesAgree(t, s, what)
				for _, name := range ghostNames {
					if id, ok := s.names.id(name); ok {
						t.Errorf("%s: the store has %q as number %d", what, name, id)
					}
				}
				if s.Gen() != gen {
					t.Errorf("%s: counted as %d writes", what, s.Gen()-gen)
				}
				if got := ask(t, s, week); !got.all(answers) {
					t.Errorf("%s: the answers are\n %+v\nwant, as before\n %+v", what, got, answers)
				}
				// Nor read again, with nothing kept.
				forgetAll(s)
				if got := ask(t, s, week); !got.all(answers) {
					t.Errorf("%s: read again, the answers are\n %+v\nwant, as before\n %+v", what, got, answers)
				}
			}
			exec(`DROP TRIGGER refuse`)

			// The numbers it was given are given again, to the names of the
			// next write: they are theirs, to the store too.
			m = append(m, writeOne(t, s, "pipe:next", today.Add(11*time.Hour), tally.Proxy, "next.example.net", "next-node", tally.Count{Upload: 7, Download: 70, Conns: 1}))
			namesAgree(t, s, "written after")
			daysAgree(t, s, "written after")
			if got := ask(t, s, week); !got.all(m.asked(week)) {
				t.Errorf("written after:\n %+v\nwant\n %+v", got, m.asked(week))
			}
			// And the write that failed is written as any other, once it can be.
			if err := s.Write("pipe:ghost", ghost); err != nil {
				t.Fatal(err)
			}
			m = append(m, entries("pipe:ghost", ghost)...)
			namesAgree(t, s, "written at last")
			daysAgree(t, s, "written at last")
			all := Filter{From: week.From.AddDate(0, 0, -7), To: week.To}
			for _, f := range []Filter{week, all, {}} {
				got, err := s.Top(f, DimHost, 0)
				if want := m.top(f, DimHost, 0); err != nil || !sameRows(got, want) {
					t.Errorf("written at last, hosts of %+v:\n %+v, %v\nwant\n %+v", f, got, err, want)
				}
			}
			if got := ask(t, s, all); !got.all(m.asked(all)) {
				t.Errorf("written at last:\n %+v\nwant\n %+v", got, m.asked(all))
			}
			if s.Gen() != gen+2 {
				t.Errorf("%d writes were counted, want 2", s.Gen()-gen)
			}
		})
	}
}

// A ledger with nothing in it is no write.
func TestNothingWrittenIsNoWrite(t *testing.T) {
	s := open(t)
	_, week, _, _ := weekOf(t, s, 2)
	want, gen := ask(t, s, week), s.Gen()
	if gen == 0 {
		t.Fatal("no write was counted")
	}
	for _, l := range []tally.Ledger{nil, {}} {
		if err := s.Write("pipe:nobody", l); err != nil {
			t.Fatal(err)
		}
	}
	if s.Gen() != gen {
		t.Errorf("counted as %d writes", s.Gen()-gen)
	}
	if _, ok := s.names.id("pipe:nobody"); ok {
		t.Error("a source that wrote nothing was given a number")
	}
	if got := ask(t, s, week); !got.all(want) {
		t.Errorf("the answers are\n %+v\nwant, as before\n %+v", got, want)
	}
}

// Another program with the database open gives names numbers the store has
// not seen: it reads the names again when it meets one. Traffic of a number
// that has no name at all is left out of what is listed by name, as it
// always was, and counted in the totals.
func TestNamesAnotherProgramWrote(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	today, week, m, clock := weekOf(t, s, 4)
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.now = func() time.Time { return *clock }
	m = append(m, writeOne(t, other, "pipe:other", today.Add(9*time.Hour), tally.Proxy, "other.example.net", "other-node", tally.Count{Upload: 8, Download: 80, Conns: 1}))
	if _, ok := s.names.id("other-node"); ok {
		t.Fatal("the store has a name it was not told of")
	}
	if got := ask(t, s, week); !got.all(m.asked(week)) {
		t.Errorf("after another program wrote:\n %+v\nwant\n %+v", got, m.asked(week))
	}
	namesAgree(t, s, "after another program wrote")

	// A name the other program has given a number, and the store has not
	// met, is written by that number.
	m = append(m,
		writeOne(t, other, "pipe:other", today.Add(10*time.Hour), tally.Proxy, "second.example.net", "second-node", tally.Count{Upload: 2, Download: 20, Conns: 1}),
		writeOne(t, s, "pipe:A", today.Add(10*time.Hour), tally.Direct, "second.example.net", "DIRECT", tally.Count{Upload: 3, Download: 30, Conns: 1}))
	if got := ask(t, s, week); !got.same(m.asked(week)) {
		t.Errorf("after both wrote:\n %+v\nwant\n %+v", got, m.asked(week))
	}
	namesAgree(t, s, "after both wrote")

	// A row whose host and whose node are numbers of no name.
	src, _ := s.names.id("pipe:A")
	any, _ := s.names.id("Proxy")
	if _, err := s.db.Exec(`INSERT INTO traffic
		(res, bucket, source, kind, host, node, grp, rule, process, domain, upload, download, conns)
		VALUES (0, ?, ?, 0, 900001, 900002, ?, ?, ?, ?, 5, 50, 1)`, today.Add(12*time.Hour).Unix(), src, any, any, any, any); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(putDaySQL, today.Unix(), src, 0, 5, 50, 1); err != nil {
		t.Fatal(err)
	}
	want := m.asked(week)
	want.Totals.Proxy.add(Amount{5, 50, 1})
	for range 2 {
		forgetAll(s) // the row is none the store was told of
		got := ask(t, s, week)
		if !sameRows(got.Hosts, want.Hosts) || !sameRows(got.Nodes, want.Nodes) || !sameRows(got.Links, want.Links) ||
			!reflect.DeepEqual(got.Lines, want.Lines) || got.OfNode != want.OfNode {
			t.Errorf("with a row of no name:\n %+v\nwant\n %+v", got, want)
		}
		if got.Totals != want.Totals {
			t.Errorf("totals with a row of no name: %+v, want %+v", got.Totals, want.Totals)
		}
	}
	// The names are not read again for such a number with every question.
	s.names.mu.RLock()
	_, known := s.names.absent[900002]
	s.names.mu.RUnlock()
	if !known {
		t.Error("the number of no name is not known to have none")
	}
}

// ShrinkMemory gives back the answers kept, and leaves the store as able
// to answer and to be written to as it was.
func TestShrinkMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flowtrace.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	today, week, m, _ := weekOf(t, s, 6)
	want := ask(t, s, week)
	if !want.all(m.asked(week)) {
		t.Fatalf("the week:\n %+v\nwant\n %+v", want, m.asked(week))
	}
	keptNow := func() (entries, bytes int) {
		s.cache.mu.Lock()
		defer s.cache.mu.Unlock()
		return len(s.cache.entries), s.cache.bytes
	}
	if n, bytes := keptNow(); n == 0 || bytes == 0 {
		t.Fatalf("%d answers of %d bytes are kept: nothing to give back", n, bytes)
	}
	size := func() int64 {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	gen, before := s.Gen(), size()

	s.ShrinkMemory()
	if n, bytes := keptNow(); n != 0 || bytes != 0 {
		t.Errorf("%d answers of %d bytes are kept after", n, bytes)
	}
	if s.Gen() != gen {
		t.Errorf("counted as %d writes", s.Gen()-gen)
	}
	// What was written waited in the log, and is moved into the database.
	if after := size(); after <= before {
		t.Errorf("the database is %d bytes, and was %d before: nothing was moved into it", after, before)
	}
	namesAgree(t, s, "after")
	if got := ask(t, s, week); !got.all(want) {
		t.Errorf("after:\n %+v\nwant, as before\n %+v", got, want)
	}
	if n, _ := keptNow(); n == 0 {
		t.Error("nothing is kept of what was asked after")
	}
	// Again and again, with nothing to give back the second time, and
	// written to between.
	s.ShrinkMemory()
	s.ShrinkMemory()
	m = append(m, writeOne(t, s, "pipe:A", today.Add(14*time.Hour), tally.Proxy, "after.example.com", "jp-02", tally.Count{Upload: 6, Download: 60, Conns: 1}))
	s.ShrinkMemory()
	if got := ask(t, s, week); !got.all(m.asked(week)) {
		t.Errorf("written to after:\n %+v\nwant\n %+v", got, m.asked(week))
	}
	daysAgree(t, s, "written to after")

	// A store that is closed has nothing to give back, and is not waited for.
	s.Close()
	done := make(chan struct{})
	go func() {
		s.ShrinkMemory()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a closed store was waited for")
	}
}

// No more is kept than there is room for, however much is asked: the
// answers least asked for go.
func TestWhatIsKeptIsBounded(t *testing.T) {
	s := open(t)
	today, week, m, _ := weekOf(t, s, 8)
	inRoom := func(what string) {
		t.Helper()
		s.cache.mu.Lock()
		defer s.cache.mu.Unlock()
		sum := 0
		for _, e := range s.cache.entries {
			sum += e.size
		}
		if n, bytes := len(s.cache.entries), s.cache.bytes; n > maxEntries || bytes > maxCacheBytes || bytes != sum {
			t.Fatalf("%s: %d answers of %d bytes are kept, which are %d; the most are %d and %d",
				what, n, bytes, sum, maxEntries, maxCacheBytes)
		}
	}
	first := Filter{From: week.From, To: today}
	if _, err := s.Top(first, DimHost, 0); err != nil {
		t.Fatal(err)
	}
	for i := range 3 * maxEntries {
		f := Filter{From: week.From.Add(time.Duration(i) * time.Minute), To: week.To}
		got, err := s.Top(f, DimHost, 0)
		if want := m.top(f, DimHost, 0); err != nil || !sameRows(got, want) {
			t.Fatalf("question %d:\n %+v, %v\nwant\n %+v", i, got, err, want)
		}
		// One asked for all along stays.
		if i%8 == 0 {
			if _, err := s.Top(first, DimHost, 0); err != nil {
				t.Fatal(err)
			}
		}
		inRoom(fmt.Sprintf("after %d questions", i+1))
	}
	s.cache.mu.Lock()
	n := len(s.cache.entries)
	s.cache.mu.Unlock()
	if n != maxEntries {
		t.Errorf("%d answers are kept of more than %d asked for, want %d", n, maxEntries, maxEntries)
	}
	c, _ := s.compile(Filter{From: first.From, To: first.To, Kinds: []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}})
	if _, _, ok := s.recall(cacheKey{op: opTop, c: c, x: int64(DimHost)}); !ok {
		t.Error("the answer asked for all along was not kept")
	}

	// Large answers: as many as there is room for, and none larger than any
	// may be.
	large := func(i int) cacheKey { return cacheKey{op: opTop, x: int64(1000 + i)} }
	for i := range 8 {
		s.keep(large(i), ticket{gen: s.Gen()}, []Row{}, maxEntryBytes-1)
		inRoom(fmt.Sprintf("after %d large answers", i+1))
	}
	s.cache.mu.Lock()
	n, last := len(s.cache.entries), s.cache.entries[large(7)]
	s.cache.mu.Unlock()
	if want := maxCacheBytes / maxEntryBytes; n != want || last == nil {
		t.Errorf("%d large answers are kept, the last of them %v; want %d and the last", n, last != nil, want)
	}
	s.keep(large(99), ticket{gen: s.Gen()}, []Row{}, maxEntryBytes+1)
	s.cache.mu.Lock()
	tooLarge := s.cache.entries[large(99)]
	s.cache.mu.Unlock()
	if tooLarge != nil {
		t.Error("an answer larger than any may be was kept")
	}
	inRoom("after one too large")
}

// Asked while it is written to, the store answers what is in the database
// at some time while it is asked, and never less than it answered before:
// what it kept from before a write is not given to one who may have been
// told of the write.
func TestAskedWhileWritten(t *testing.T) {
	s := open(t)
	today, week, m, _ := weekOf(t, s, 12)
	const rounds = 40
	var writing, asking sync.WaitGroup
	stop := make(chan struct{})
	writing.Add(1)
	go func() {
		defer writing.Done()
		for i := range rounds {
			l := tally.Ledger{}
			for j := range 3 {
				host := fmt.Sprintf("h%d.round%d.example.com", j, i%7)
				l[key(today.Add(15*time.Hour), tally.Proxy, host, askedNodes[j%2], "Proxy")] = tally.Count{Upload: 1, Download: 10, Conns: 1}
			}
			// Every few, to yesterday too: what is kept of the past goes.
			if i%5 == 4 {
				l[key(today.Add(-3*time.Hour), tally.Direct, "late.example.com", "DIRECT", "Domestic")] = tally.Count{Upload: 2, Download: 20, Conns: 1}
			}
			if err := s.Write("pipe:A", l); err != nil {
				t.Error(err)
				return
			}
			m = append(m, entries("pipe:A", l)...)
		}
	}()
	for reader := range 3 {
		asking.Add(1)
		go func() {
			defer asking.Done()
			var last, lastHosts, lastHours int64
			for turn := 0; ; turn++ {
				select {
				case <-stop:
					return
				default:
				}
				totals, err := s.Totals(week)
				if err != nil {
					t.Error(err)
					return
				}
				if conns := totals.All().Conns; conns < last {
					t.Errorf("the week had %d connections, and then %d", last, conns)
				} else {
					last = conns
				}
				hosts, err := s.Top(week, DimHost, 0)
				if err != nil {
					t.Error(err)
					return
				}
				var conns int64
				for _, r := range hosts {
					conns += r.Conns
				}
				if conns < lastHosts {
					t.Errorf("the week's hosts had %d connections, and then %d", lastHosts, conns)
				} else {
					lastHosts = conns
				}
				hours, err := s.Series(week, true)
				if err != nil {
					t.Error(err)
					return
				}
				conns = 0
				for _, p := range hours {
					conns += p.All().Conns
				}
				if conns < lastHours {
					t.Errorf("the week's hours had %d connections, and then %d", lastHours, conns)
				} else {
					lastHours = conns
				}
				if _, err := s.SeriesOf(week, DimNode, askedNodes, turn%2 == 0); err != nil {
					t.Error(err)
				}
				if _, err := s.Links(week, DimGroup, DimNode, 5); err != nil {
					t.Error(err)
				}
				if _, _, err := s.Span(); err != nil {
					t.Error(err)
				}
				if _, err := s.Sources(); err != nil {
					t.Error(err)
				}
				s.Gen()
				if reader == 0 && turn%9 == 8 {
					s.ShrinkMemory()
				}
			}
		}()
	}
	writing.Wait()
	close(stop)
	asking.Wait()
	if got := ask(t, s, week); !got.all(m.asked(week)) {
		t.Errorf("after it all:\n %+v\nwant\n %+v", got, m.asked(week))
	}
	namesAgree(t, s, "after it all")
	daysAgree(t, s, "after it all")
}

// The first traffic and the sources are kept once read, and kept right by
// every write: from a database that has none on, through earlier traffic,
// another source, and the summing of hours into days, by which the first
// hour becomes the start of its day.
func TestTheFirstTrafficAndTheSourcesFollowWrites(t *testing.T) {
	s := open(t)
	day := time.Date(2026, 12, 7, 0, 0, 0, 0, time.Local)
	clock := day.Add(15 * time.Hour)
	s.now = func() time.Time { return clock }
	var m model
	expect := func(what string) {
		t.Helper()
		want := m.asked(Filter{})
		for _, how := range []string{"", ", read again"} {
			first, ok, err := s.Span()
			if err != nil || ok != want.Any || (ok && !first.Equal(want.First)) {
				t.Errorf("%s%s: first traffic %v, %v, %v; want %v, %v", what, how, first, ok, err, want.First, want.Any)
			}
			sources, err := s.Sources()
			if err != nil || !sameRows(sources, want.Sources) {
				t.Errorf("%s%s: sources %v, %v; want %v", what, how, sources, err, want.Sources)
			}
			forgetAll(s)
		}
		// Kept for the next time, as the write after it is to find them.
		s.Span()
		s.Sources()
	}
	write := func(source string, at time.Time) {
		t.Helper()
		m = append(m, writeOne(t, s, source, at, tally.Proxy, "a.example.com", "hk-01", tally.Count{Upload: 1, Download: 10, Conns: 1}))
	}
	expect("with no traffic")
	write("pipe:M", day.Add(9*time.Hour))
	expect("after the first write")
	write("pipe:M", day.Add(12*time.Hour))
	expect("after a later hour")
	write("tcp:Z", day.Add(7*time.Hour))
	expect("after an earlier hour of another source")
	write("pipe:A", day.AddDate(0, 0, -2).Add(5*time.Hour))
	expect("after an earlier day of a source that sorts first")
	write("pipe:N", day.Add(13*time.Hour))
	expect("after a source that sorts between")

	if n, err := s.Compact(day.Add(KeepHourly + time.Hour)); err != nil || n != 1 {
		t.Fatalf("compacted %d days, %v; want 1", n, err)
	}
	m = m.compacted(day)
	if first, _, _ := s.Span(); !first.Equal(day.AddDate(0, 0, -2)) {
		t.Errorf("first traffic after summing %v, want the start of its day %v", first, day.AddDate(0, 0, -2))
	}
	expect("after summing hours into days")
	write("pipe:A", day.AddDate(0, 0, -5).Add(3*time.Hour))
	expect("after a write before the days summed")
}
