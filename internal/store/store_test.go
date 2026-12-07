package store

import (
	"path/filepath"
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
