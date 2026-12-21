package tally

import (
	"fmt"
	"testing"
	"time"

	"flowtrace/internal/kernel"
)

func BenchmarkTrackerApply500(b *testing.B) {
	tr := NewTracker()
	tr.TailMemory = 2 * time.Second
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)

	makeSnap := func(tick int) *kernel.Snapshot {
		conns := make([]kernel.Conn, 500)
		var upTot, dnTot int64
		for i := 0; i < 500; i++ {
			id := fmt.Sprintf("c-%05d", i)
			if i < 50 {
				// 10% connection churn every tick (realistic browsing).
				id = fmt.Sprintf("churn-%d-%d", tick, i)
			}
			up := int64((tick+1)*128 + i*7)
			dn := int64((tick+1)*4096 + i*31)
			upTot += up
			dnTot += dn
			conns[i] = kernel.Conn{
				ID:       id,
				Upload:   up,
				Download: dn,
				Host:     fmt.Sprintf("api%d.site-%03d.example.com", i%4, i%60),
				Node:     "香港 01 [2x]",
				Group:    "🚀 节点选择",
				Rule:     "RuleSet(proxy)",
				Process:  "chrome.exe",
			}
		}
		return &kernel.Snapshot{UploadTotal: upTot, DownloadTotal: dnTot, Conns: conns}
	}

	l := Ledger{}
	tr.ApplyAt(makeSnap(0), now, l)
	snaps := make([]*kernel.Snapshot, 16)
	for i := range snaps {
		snaps[i] = makeSnap(i + 1)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		clear(l)
		tr.ApplyAt(snaps[i%len(snaps)], now.Add(time.Duration(i+1)*500*time.Millisecond), l)
	}
}

func BenchmarkDomainOf(b *testing.B) {
	hosts := []string{
		"rr3---sn-abc.googlevideo.com",
		"api.anthropic.com",
		"www.bilibili.com",
		"github.com",
		"192.168.1.20",
		"cdn0.site-012.example.co.uk",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = DomainOf(hosts[i%len(hosts)])
	}
}
