package quota

import (
	"fmt"
	"testing"
	"time"

	"flowtrace/internal/tally"
)

func BenchmarkParseMultiplier(b *testing.B) {
	nodes := []string{
		"香港 01 [2x]",
		"日本 02 0.5X",
		"美国 IPLC x3",
		"新加坡 *1.5",
		"台湾 2倍",
		"普通节点 HK 01",
		"服务器 x86_64 5G",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ParseMultiplier(nodes[i%len(nodes)])
	}
}

func BenchmarkEvaluate200Nodes(b *testing.B) {
	nodes := make([]NodeUsage, 200)
	for i := range nodes {
		nodes[i] = NodeUsage{Node: fmt.Sprintf("香港 %02d [%gx]", i, []float64{1, 2, 0.5, 1.5, 0.1}[i%5]), Bytes: int64((i + 1) << 20)}
	}
	cfg := Config{
		Enabled:    true,
		TotalBytes: 200 << 30,
		ResetDay:   15,
		Rules:      []Rule{{Pattern: "IPLC", Multiplier: 3}, {Pattern: "公益", Multiplier: 0.1}},
	}
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Evaluate(cfg, nil, nodes, now)
	}
}

func BenchmarkMultiplierOf(b *testing.B) {
	rules := []Rule{{Pattern: "IPLC", Multiplier: 3}, {Pattern: "公益", Multiplier: 0.1}}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = MultiplierOf(tally.Proxy, "香港 01 [2x]", rules)
	}
}
