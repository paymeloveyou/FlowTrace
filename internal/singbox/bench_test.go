package singbox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func buildSingBoxConnectionsPayload(n int) []byte {
	var sb strings.Builder
	sb.Grow(n * 340)
	sb.WriteString(`{"downloadTotal":9876543210,"uploadTotal":1234567890,"connections":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"id":"sb-%06d","metadata":{"network":"tcp","type":"mixed/mixed-in","sourceIP":"127.0.0.1","destinationIP":"104.21.%d.%d","sourcePort":"%d","destinationPort":"443","host":"api%d.site-%03d.example.com","dnsMode":"normal","processPath":"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe"},"upload":%d,"download":%d,"start":"2026-12-07T15:00:00Z","chains":["香港 01 [2x]","PROXY"],"rule":"domain=site-%03d.example.com => route(PROXY)","rulePayload":""}`,
			i, i%250, (i*7)%250, 20000+i, i%4, i%80, 1024+i*13, 65536+i*257, i%80)
	}
	sb.WriteString(`],"memory":5447680}`)
	return []byte(sb.String())
}

func BenchmarkSnapshot500(b *testing.B) {
	payload := buildSingBoxConnectionsPayload(500)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(payload)
	}))
	defer srv.Close()

	c := NewTCP(srv.URL, "flowtally-test")
	defer c.Close()
	ctx := context.Background()

	if _, err := c.Snapshot(ctx); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap, err := c.Snapshot(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if len(snap.Conns) != 500 {
			b.Fatalf("got %d conns", len(snap.Conns))
		}
	}
}
