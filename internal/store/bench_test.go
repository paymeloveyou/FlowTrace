package store

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"flowtrace/internal/tally"
)

// seedBenchDB builds a realistic multi-week ledger (~100k rows across 60 days,
// 24 hours/day, ~70 distinct flows/hour) for reproducible query benchmarks.
func seedBenchDB(b *testing.B) (*Store, time.Time, []string) {
	b.Helper()
	st, err := Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })

	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)

	const numDomains = 60
	domains := make([]string, numDomains)
	for i := range domains {
		domains[i] = fmt.Sprintf("site-%03d.example.com", i)
	}
	nodes := []string{"香港 01 [2x]", "日本 02", "美国 03 [0.5x]", "新加坡 04", "DIRECT"}
	groups := []string{"🚀 节点选择", "📺 流媒体", "🤖 AI 服务", "🎯 全球直连"}
	rules := []string{"RuleSet(proxy)", "RuleSet(ai)", "GeoSite(cn)", "MATCH"}
	procs := []string{"chrome.exe", "node.exe", "git.exe", "curl.exe", ""}

	// 30 days * 24 hours * 70 entries = 50,400 rows (representative large ledger).
	l := tally.Ledger{}
	for day := 0; day < 30; day++ {
		for hour := 0; hour < 24; hour++ {
			at := today.AddDate(0, 0, -day).Add(time.Duration(hour) * time.Hour)
			if at.After(now) {
				continue
			}
			h := at.Unix()
			for i := 0; i < 70; i++ {
				dom := domains[i%numDomains]
				host := fmt.Sprintf("cdn%d.%s", i%4, dom)
				node := nodes[i%len(nodes)]
				kind := tally.Proxy
				if node == "DIRECT" {
					kind = tally.Direct
				}
				k := tally.Key{
					Hour: h,
					Dims: tally.Dims{
						Kind:    kind,
						Host:    host,
						Domain:  dom,
						Node:    node,
						Group:   groups[i%len(groups)],
						Rule:    rules[i%len(rules)],
						Process: procs[i%len(procs)],
					},
				}
				l[k] = tally.Count{Upload: int64(1024 + i*17), Download: int64(65536 + i*313), Conns: 2}
			}
		}
	}
	if err := st.Write(`pipe:Sparkle\mihomo`, l); err != nil {
		b.Fatal(err)
	}
	return st, now, domains
}

func BenchmarkStoreQueries(b *testing.B) {
	st, now, domains := seedBenchDB(b)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	from30 := today.AddDate(0, 0, -29)
	to := today.AddDate(0, 0, 1)
	f30 := Filter{From: from30, To: to}
	fToday := Filter{From: today, To: to}

	b.Run("Span", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, _, err := st.Span(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Sources", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := st.Sources(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("TotalsToday", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := st.Totals(fToday); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Totals30d", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := st.Totals(f30); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("TopDomain30d", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := st.Top(f30, DimDomain, 100); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("TopNode30d", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := st.Top(f30, DimNode, 100); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("SeriesOf60Domains30d", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := st.SeriesOf(f30, DimDomain, domains, false); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("LinksGroupNode30d", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := st.Links(f30, DimGroup, DimNode, 0); err != nil {
				b.Fatal(err)
			}
		}
	})

	// The questions above are answered from what the store kept of them
	// after the first time. The same questions follow twice more, so that
	// what the database itself takes is measured too.
	queries := []struct {
		name string
		ask  func() error
	}{
		{"Span", func() error { _, _, err := st.Span(); return err }},
		{"Sources", func() error { _, err := st.Sources(); return err }},
		{"TotalsToday", func() error { _, err := st.Totals(fToday); return err }},
		{"Totals30d", func() error { _, err := st.Totals(f30); return err }},
		{"SeriesDays30d", func() error { _, err := st.Series(f30, false); return err }},
		{"SeriesHours30d", func() error { _, err := st.Series(f30, true); return err }},
		{"TopDomain30d", func() error { _, err := st.Top(f30, DimDomain, 100); return err }},
		{"TopNode30d", func() error { _, err := st.Top(f30, DimNode, 100); return err }},
		{"SeriesOf60Domains30d", func() error { _, err := st.SeriesOf(f30, DimDomain, domains, false); return err }},
		{"LinksGroupNode30d", func() error { _, err := st.Links(f30, DimGroup, DimNode, 0); return err }},
	}

	// Cold: nothing is kept from one question to the next, so each is read
	// from the database in full.
	for _, q := range queries {
		b.Run("Cold/"+q.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				forgetAll(st)
				if err := q.ask(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	// Refresh: what the window does every few seconds while traffic comes
	// in. A row is written to this hour, then the question is asked again:
	// the write forgets what was kept of today, and leaves the days before
	// it. Write is the write alone, to take off the others. The store is
	// told the time the ledger was made for, so that its today is today.
	forgetAll(st)
	st.cache.pastLine, st.cache.today = 0, daySpan{}
	st.now = func() time.Time { return now }
	defer func() { st.now = time.Now }()
	hour := now.Truncate(time.Hour).Unix()
	fresh := tally.Ledger{{Hour: hour, Dims: tally.Dims{
		Kind: tally.Proxy, Host: "cdn0.site-000.example.com", Domain: "site-000.example.com",
		Node: "香港 01 [2x]", Group: "🚀 节点选择", Rule: "RuleSet(proxy)", Process: "chrome.exe",
	}}: {Upload: 512, Download: 4096, Conns: 1}}
	refresh := append([]struct {
		name string
		ask  func() error
	}{{"Write", func() error { return nil }}}, queries...)
	for _, q := range refresh {
		b.Run("Refresh/"+q.name, func(b *testing.B) {
			if err := q.ask(); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := st.Write(`pipe:Sparkle\mihomo`, fresh); err != nil {
					b.Fatal(err)
				}
				if err := q.ask(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// forgetAll makes the store forget all it kept of the traffic, as one just
// opened has: the answers, the time of the first traffic and the sources.
func forgetAll(st *Store) {
	c := &st.cache
	c.mu.Lock()
	c.entries, c.bytes = nil, 0
	c.spanKnown, c.sourcesKnown = false, false
	c.mu.Unlock()
}

func BenchmarkStoreWrite200(b *testing.B) {
	st, err := Open(filepath.Join(b.TempDir(), "write.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })

	hour := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local).Unix()
	l := tally.Ledger{}
	for i := 0; i < 200; i++ {
		dom := fmt.Sprintf("site-%03d.example.com", i%50)
		k := tally.Key{
			Hour: hour,
			Dims: tally.Dims{
				Kind:    tally.Proxy,
				Host:    fmt.Sprintf("api%d.%s", i%4, dom),
				Domain:  dom,
				Node:    "香港 01 [2x]",
				Group:   "🚀 节点选择",
				Rule:    "RuleSet(proxy)",
				Process: "chrome.exe",
			},
		}
		l[k] = tally.Count{Upload: 4096, Download: 65536, Conns: 1}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := st.Write(`pipe:Sparkle\mihomo`, l); err != nil {
			b.Fatal(err)
		}
	}
}
