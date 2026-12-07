package quota

import (
	"strings"
	"testing"

	"flowtrace/internal/tally"
)

// containsFold is strings.Contains of both in small letters.
func TestContainsFold(t *testing.T) {
	words := []string{
		"", "a", "A", "iplc", "IPLC", "IpLc", "香港 01 [2x]", "香港 IPLC 01", "香港 iplc 01", "公益", "公益节点", "美国 IPLC x3",
		"ÄÖÜ", "äöü", "Straße", "STRASSE", "K", "k", "K", "İ", "i", "ı", "I", "ǅ", "ǆ", "Ǆ", "Σ", "σ", "ς",
		"\xff", "a\xffb", "�", "x�y", "🚀 节点选择", "🚀", "HK", "hk", "Hk-Premium", "premium",
	}
	for _, s := range words {
		for _, sub := range words {
			if sub == "" {
				continue
			}
			want := strings.Contains(strings.ToLower(s), strings.ToLower(sub))
			if got := containsFold(s, sub); got != want {
				t.Errorf("containsFold(%q, %q) = %v, want %v", s, sub, got, want)
			}
		}
	}
}

// The rate of a node by the rules is what it was before, and costs nothing
// to find.
func TestMultiplierOfMakesNothing(t *testing.T) {
	rules := []Rule{{Pattern: " IPLC ", Multiplier: 3}, {Pattern: "公益", Multiplier: 0.1}, {Pattern: "", Multiplier: 9}, {Pattern: "neg", Multiplier: -1}}
	for node, want := range map[string]float64{
		"美国 iplc 01": 3, "美国 IPLC 01": 3, "公益节点 [2x]": 0.1, "香港 01 [2x]": 2, "NEG 01": 1, "日本": 1,
	} {
		if got := MultiplierOf(tally.Proxy, node, rules); got != want {
			t.Errorf("MultiplierOf(%q) = %v, want %v", node, got, want)
		}
		if got := MultiplierOf(tally.Direct, node, rules); got != 0 {
			t.Errorf("MultiplierOf(direct, %q) = %v, want 0", node, got)
		}
	}
	allocs := testing.AllocsPerRun(100, func() { MultiplierOf(tally.Proxy, "香港 01 [2x]", rules) })
	if allocs != 0 {
		t.Errorf("%v allocations for a rate", allocs)
	}
}
