package main

import (
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
)

// Chosen in the settings, English is spoken on every page at once: no
// text of the interface stays in Chinese, only the names of the traffic,
// which are the user's. Chinese again, the range chosen in the ranking
// keeps its place.
func TestEnglish(t *testing.T) {
	a, _ := newTestApp(t)
	t.Cleanup(func() { english.Store(false) })
	tt := ui.NewTester(a.view, 1280, 860)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("English"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !english.Load() || a.language != languageEnglish {
		t.Fatalf("English chosen, english %v, language %d", english.Load(), a.language)
	}
	// The names of the traffic, which the test's ledger has in Chinese.
	data := []string{"香港", "美国", "流媒体", "AI 服务", "节点选择", "全球直连", "私有网络", "中文"}
	chinese := func(page string) {
		t.Helper()
		tt.Advance(drawInTime + 100*time.Millisecond)
		tt.Frame()
	texts:
		for _, s := range tt.Texts() {
			if !strings.ContainsFunc(s, func(r rune) bool {
				return unicode.Is(unicode.Han, r) || strings.ContainsRune("：，；（）“”、", r)
			}) {
				continue
			}
			for _, d := range data {
				if strings.Contains(s, d) {
					continue texts
				}
			}
			t.Errorf("%s: %q is in Chinese", page, s)
		}
	}
	for _, page := range []string{"Overview", "History", "Flow", "Ranking", "Settings"} {
		if err := tt.Click(page); err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		chinese(page)
		snapshot(t, tt, "english-"+strings.ToLower(page))
	}
	if err := tt.Click("Flow"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Totals"); err != nil {
		t.Fatal(err)
	}
	chinese("Flow totals")
	snapshot(t, tt, "english-flow-totals")

	// Tooltips and folded flow labels also follow English.
	if strings.ContainsFunc(unattributedHelp(), func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		t.Errorf("unattributedHelp in English: %q", unattributedHelp())
	}
	otherFlow := flowModel{
		left:  []flowNode{{Name: otherName, Bytes: 100, Peers: 2}},
		total: 100,
	}
	if s := flowHeadline(otherFlow, flowPairs[0], -1, 0, -1); strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		t.Errorf("flowHeadline for otherName in English: %q", s)
	}

	// The range of the ranking is kept by name: it follows the language.
	a.rank(a.by(), range7Days)
	tt.Frame()
	if a.rangeName != "Last 7 days" {
		t.Errorf("the range in English is %q", a.rangeName)
	}
	chinese("Ranking, last 7 days")
	if err := tt.Click("Settings"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("中文"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if english.Load() || a.rangeName != "近 7 天" || a.source != "全部来源" {
		t.Errorf("Chinese again: english %v, range %q, source %q", english.Load(), a.rangeName, a.source)
	}
	if !hasTextContaining(tt, "设置") {
		t.Errorf("the settings in Chinese again: %q", tt.Texts())
	}
}
