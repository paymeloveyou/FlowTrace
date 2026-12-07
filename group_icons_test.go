package main

import (
	"io/fs"
	"path"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
)

func TestStripLeadingEmoji(t *testing.T) {
	for _, c := range []struct{ in, emoji, clean string }{
		{"🤖 AI 服务", "🤖", "AI 服务"},
		{"Ⓜ️ 微软服务", "Ⓜ️", "微软服务"},
		{"☁️ 云服务", "☁️", "云服务"},
		{"🛡️ 防护", "🛡️", "防护"},
		{"DIRECT", "", "DIRECT"},
		{"", "", ""},
		{"RN 白名单", "", "RN 白名单"},
		{"AI🤖 服务", "", "AI🤖 服务"}, // only what it starts with
		// Flags, tones of skin, joined clusters, keycaps, tags.
		{"🇭🇰 香港", "🇭🇰", "香港"},
		{"🇺🇸🇯🇵 美日", "🇺🇸🇯🇵", "美日"},
		{"👍🏽 好", "👍🏽", "好"},
		{"👨‍💻 开发", "👨‍💻", "开发"},
		{"🏳️‍🌈 彩虹", "🏳️‍🌈", "彩虹"},
		{"1️⃣ 一号", "1️⃣", "一号"},
		{"🏴󠁧󠁢󠁳󠁣󠁴󠁿 苏格兰", "🏴󠁧󠁢󠁳󠁣󠁴󠁿", "苏格兰"},
		// Several, apart by spaces, and no space at all.
		{"🚀 ⚡ 自动", "🚀 ⚡", "自动"},
		{"🐟漏网之鱼", "🐟", "漏网之鱼"},
		{"  🤖  AI", "", "  🤖  AI"}, // a name that starts with spaces is as it is
		// All emoji.
		{"🤖", "🤖", ""},
		// Letters and digits by themselves are text.
		{"1 号", "", "1 号"},
		{"Ⓜ 微软", "", "Ⓜ 微软"},
	} {
		emoji, clean := stripLeadingEmoji(c.in)
		if emoji != c.emoji || clean != c.clean {
			t.Errorf("stripLeadingEmoji(%q) = %q, %q; want %q, %q", c.in, emoji, clean, c.emoji, c.clean)
		}
	}
}

func TestGroupBadge(t *testing.T) {
	for _, c := range []struct {
		raw, label string
		icon       *ui.SVG
	}{
		// The groups of a real profile.
		{"🤖 AI 服务", "AI 服务", iconGroupAI},
		{"🔍 谷歌服务", "谷歌服务", iconGroupSearch},
		{"🐦 推特/X", "推特/X", iconGroupSocial},
		{"🔒 国内服务", "国内服务", iconGroupHome},
		{"📦 RN 白名单", "RN 白名单", iconGroupList},
		{"💾 网盘存储", "网盘存储", iconGroupStorage},
		{"🐟 漏网之鱼", "漏网之鱼", iconGroupFinal},
		{"☁️ 云服务", "云服务", iconGroupCloud},
		{"Ⓜ️ 微软服务", "微软服务", iconGroupMS},
		{"🏠 私有网络", "私有网络", iconGroupLAN},
		{"DIRECT", "DIRECT", iconGroupLAN},
		{"🌍 非中国", "非中国", iconGroupAbroad},
		{"🐱 代码托管", "代码托管", iconGroupCode},
		{"📺 欧美流媒体", "欧美流媒体", iconGroupMedia},
		{"📹 油管视频", "油管视频", iconGroupMedia},
		{"📚 教育学术", "教育学术", iconGroupStudy},
		{"💳 支付平台", "支付平台", iconGroupPay},
		{"🛒 海淘购物", "海淘购物", iconGroupShop},
		{"📘 Meta 系", "Meta 系", iconGroupSocial},
		// Others profiles have.
		{"📲 Telegram", "Telegram", iconGroupTelegram},
		{"🎵 Spotify", "Spotify", iconGroupMusic},
		{"🍎 Apple Music", "Apple Music", iconGroupMusic},
		{"🍎 苹果服务", "苹果服务", iconGroupApple},
		{"🎮 Steam", "Steam", iconGroupGame},
		{"🛑 广告拦截", "广告拦截", iconGroupReject},
		{"🚀 节点选择", "节点选择", iconGroupSelect},
		{"♻️ 自动选择", "自动选择", iconGroupAuto},
		{"🎯 全球直连", "全球直连", iconGroupLAN},
		{"Proxy", "Proxy", iconGroupSelect},
		{"OneDrive", "OneDrive", iconGroupStorage},
		// "ai" is a word, not letters of one.
		{"Mail", "Mail", iconGroup},
		{"Taiwan", "Taiwan", iconGroup},
		// No word says: the emoji does.
		{"🐟 其他", "其他", iconGroupFinal},
		{"🤖 MyBot", "MyBot", iconGroupAI},
		{"Ⓜ️ M 家", "M 家", iconGroupMS},
		{"👨‍💻 小工具", "小工具", iconGroupCode},
		// Nothing says: any group's.
		{"我的分组", "我的分组", iconGroup},
		{"🦄 独角兽", "独角兽", iconGroup},
		// All emoji: the name stays whole.
		{"🤖", "🤖", iconGroupAI},
	} {
		icon, label := groupBadge(c.raw)
		if label != c.label || icon != c.icon {
			t.Errorf("groupBadge(%q) = %p, %q; want %p, %q", c.raw, icon, label, c.icon, c.label)
		}
	}
}

// A group shows without its emoji wherever its name shows, and with its
// icon; the names of other dimensions are as the kernel has them.
func TestGroupNames(t *testing.T) {
	if got := displayName(store.DimGroup, "🤖 AI 服务"); got != "AI 服务" {
		t.Errorf("group: %q", got)
	}
	if got := displayName(store.DimGroup, ""); got != "（未知）" {
		t.Errorf("no group: %q", got)
	}
	if got := displayName(store.DimNode, "🇭🇰 香港 01"); got != "🇭🇰 香港 01" {
		t.Errorf("node: %q", got)
	}
	if groupIcon(store.DimGroup, "🤖 AI 服务") != iconGroupAI || groupIcon(store.DimNode, "🤖 AI 服务") != nil || groupIcon(store.DimGroup, "") != nil {
		t.Error("groupIcon")
	}
	// The tiles of a treemap of groups carry their icons, and their keys
	// the names as they are.
	m := mapOf(store.DimGroup, []store.Row{{Name: "🤖 AI 服务", Proxied: 10, Amount: store.Amount{Download: 10}}}, [2]int64{}, [2]int{})
	if it := m.kinds[0][0]; it.Name != "AI 服务" || it.Key != "🤖 AI 服务" || it.Icon != iconGroupAI {
		t.Errorf("tile %+v", it)
	}
	if m := mapOf(store.DimDomain, []store.Row{{Name: "x.com", Proxied: 10, Amount: store.Amount{Download: 10}}}, [2]int64{}, [2]int{}); m.kinds[0][0].Icon != nil {
		t.Error("a domain's tile has an icon")
	}
}

// A search finds a group by its name as it shows, and as the kernel has
// it, emoji and all.
func TestGroupSearch(t *testing.T) {
	a := &app{}
	a.data.by = store.DimGroup
	a.data.rows = []store.Row{{Name: "🤖 AI 服务"}, {Name: "🐦 推特/X"}, {Name: "DIRECT"}}
	for query, want := range map[string]string{"ai": "🤖 AI 服务", "推特": "🐦 推特/X", "🐦": "🐦 推特/X", "direct": "DIRECT"} {
		a.query = query
		found := a.listed().found
		if len(found) != 1 || found[0].Name != want {
			t.Errorf("searching %q: %+v", query, found)
		}
	}
	// By name, as they show.
	a.query = ""
	sorted := sortRows(store.DimGroup, a.data.rows, ui.SortOrder{Column: colName})
	var names []string
	for _, r := range sorted {
		names = append(names, displayName(store.DimGroup, r.Name))
	}
	if strings.Join(names, ",") != "AI 服务,DIRECT,推特/X" {
		t.Errorf("by name: %q", names)
	}
}

// Every icon embedded parses, the duotone ones in the shape the Kubai
// exporter gives them: a 16 grid in the current color, the light tone at
// 40%.
func TestKubaiIcons(t *testing.T) {
	n := 0
	err := fs.WalkDir(kubai, "assets/kubai", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".svg" {
			return err
		}
		n++
		b, err := kubai.ReadFile(p)
		if err != nil {
			return err
		}
		if _, err := ui.ParseSVG(b); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		s := string(b)
		if strings.Contains(p, "/duotone/") {
			if !strings.HasPrefix(s, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" width="24" height="24" fill="none">`) ||
				!strings.Contains(s, `fill="currentColor"`) || strings.Contains(s, "data-l") || strings.Contains(s, "__K__") {
				t.Errorf("%s is not as the exporter makes it", p)
			}
			if strings.Contains(s, "opacity=") && !strings.Contains(s, `opacity="0.4"`) {
				t.Errorf("%s: its light tone is not at 40%%", p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bot", "search", "message-circle", "send", "shield", "package", "hard-drive", "fish", "cloud",
		"grid", "home", "code", "play", "music", "gamepad", "smartphone", "ban", "rocket", "zap", "graduation-cap", "credit-card", "shopping-cart"} {
		if _, err := kubai.ReadFile("assets/kubai/duotone/" + name + ".svg"); err != nil {
			t.Errorf("no %s: %v", name, err)
		}
	}
	if n < 40 {
		t.Errorf("only %d icons", n)
	}
	// The icons of groups are all drawn: none of them is the empty SVG.
	for _, g := range groupWords {
		if g.icon == nil {
			t.Errorf("no icon for %q", g.words)
		}
	}
}
