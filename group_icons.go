package main

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
)

// Policy groups are named by each user's profile, and profiles start their
// names with an emoji: "🤖 AI 服务", "Ⓜ️ 微软服务". Windows draws those in
// its own colors, which have nothing to do with the rest of the window.
// The interface shows a group by its name without the emoji, and beside it
// a Kubai icon in the theme's colors that says what the group is for, read
// from the words of its name or else from its emoji. The store keeps the
// names as the kernel gives them: what is looked into, kept and searched is
// the whole name.

// The icons of groups, by what they are for.
var (
	iconGroupAI       = kubaiIcon("duotone", "bot")
	iconGroupSearch   = kubaiIcon("duotone", "search")
	iconGroupSocial   = kubaiIcon("duotone", "message-circle")
	iconGroupTelegram = kubaiIcon("duotone", "send")
	iconGroupHome     = kubaiIcon("duotone", "shield") // what stays in the country
	iconGroupList     = kubaiIcon("duotone", "package")
	iconGroupStorage  = kubaiIcon("duotone", "hard-drive")
	iconGroupFinal    = kubaiIcon("duotone", "fish")
	iconGroupCloud    = kubaiIcon("duotone", "cloud")
	iconGroupMS       = kubaiIcon("duotone", "grid")
	iconGroupLAN      = kubaiIcon("duotone", "home")
	iconGroupCode     = kubaiIcon("duotone", "code")
	iconGroupMedia    = kubaiIcon("duotone", "play")
	iconGroupMusic    = kubaiIcon("duotone", "music")
	iconGroupGame     = kubaiIcon("duotone", "gamepad")
	iconGroupApple    = kubaiIcon("duotone", "smartphone")
	iconGroupReject   = kubaiIcon("duotone", "ban")
	iconGroupSelect   = kubaiIcon("duotone", "rocket")
	iconGroupAuto     = kubaiIcon("duotone", "zap")
	iconGroupStudy    = kubaiIcon("duotone", "graduation-cap")
	iconGroupPay      = kubaiIcon("duotone", "credit-card")
	iconGroupShop     = kubaiIcon("duotone", "shopping-cart")
	iconGroupAbroad   = iconDomain // globe
)

// groupWords are the words that say what a group is for, the first that a
// name holds deciding: so the more particular come before the more general
// ("非中国" before "中国", "自动选择" before "选择", "OneDrive" before
// "微软"). Words of ASCII letters match whole words only, so that "ai"
// is not found in "mail"; others anywhere in the name. Case is ignored.
var groupWords = []struct {
	icon  *ui.SVG
	words []string
}{
	{iconGroupReject, []string{"广告", "拦截", "拒绝", "reject", "adblock", "ads", "ad block", "block"}},
	{iconGroupFinal, []string{"漏网", "兜底", "其他流量", "final", "fallback", "match", "others"}},
	{iconGroupAI, []string{"人工智能", "ai", "openai", "chatgpt", "gpt", "claude", "gemini", "copilot", "anthropic", "perplexity", "grok"}},
	{iconGroupTelegram, []string{"电报", "telegram", "tg"}},
	{iconGroupSearch, []string{"谷歌", "搜索", "google", "bing", "search"}},
	{iconGroupSocial, []string{"推特", "社交", "twitter", "x", "discord", "reddit", "social", "meta", "facebook", "instagram", "whatsapp", "threads"}},
	{iconGroupCode, []string{"代码", "开发", "github", "gitlab", "git", "dev", "developer"}},
	{iconGroupMusic, []string{"音乐", "网易云", "spotify", "apple music", "music", "tidal"}},
	{iconGroupMedia, []string{"流媒体", "油管", "视频", "奈飞", "哔哩", "b站", "抖音", "youtube", "netflix", "bilibili", "tiktok", "media", "streaming", "disney", "hbo", "emby", "video"}},
	{iconGroupGame, []string{"游戏", "任天堂", "steam", "epic", "game", "games", "gaming", "playstation", "xbox", "nintendo"}},
	{iconGroupApple, []string{"苹果", "apple", "icloud", "ios"}},
	{iconGroupStorage, []string{"网盘", "云盘", "存储", "下载", "drive", "onedrive", "storage", "dropbox", "download"}},
	{iconGroupMS, []string{"微软", "microsoft", "office", "windows"}},
	{iconGroupCloud, []string{"云服务", "云计算", "cloud", "aws", "azure", "cloudflare", "gcp"}},
	{iconGroupList, []string{"白名单", "规则集", "whitelist", "ruleset", "rule-set"}},
	{iconGroupStudy, []string{"教育", "学术", "学习", "edu", "education", "scholar", "academic"}},
	{iconGroupPay, []string{"支付", "银行", "金融", "pay", "paypal", "payment", "bank", "finance"}},
	{iconGroupShop, []string{"购物", "海淘", "电商", "亚马逊", "shop", "shopping", "amazon"}},
	{iconGroupAbroad, []string{"非中国", "非国内", "国外", "海外", "全球代理", "国际", "global", "foreign", "overseas", "international", "!cn"}},
	{iconGroupHome, []string{"国内", "中国", "大陆", "domestic", "cn", "china", "mainland"}},
	{iconGroupLAN, []string{"私有", "内网", "局域网", "家庭", "本地", "直连", "lan", "local", "direct", "private"}},
	{iconGroupAuto, []string{"自动", "故障", "负载", "测速", "延迟", "auto", "url-test", "urltest", "load-balance", "balance", "failover", "best"}},
	{iconGroupSelect, []string{"节点选择", "手动", "选择", "代理", "proxy", "proxies", "select", "manual"}},
}

// groupEmoji are what a group's emoji says it is for, where its words say
// nothing: "🐟 其他" is the group of what no rule took. The emoji are
// without their variation selectors.
var groupEmoji = map[string]*ui.SVG{
	"🤖": iconGroupAI, "🧠": iconGroupAI, "✨": iconGroupAI,
	"🔍": iconGroupSearch, "🔎": iconGroupSearch,
	"🐦": iconGroupSocial, "🐤": iconGroupSocial, "💬": iconGroupSocial, "🗨": iconGroupSocial, "📘": iconGroupSocial, "👥": iconGroupSocial,
	"✈": iconGroupTelegram, "📨": iconGroupTelegram, "📩": iconGroupTelegram, "📮": iconGroupTelegram,
	"🔒": iconGroupHome, "🛡": iconGroupHome, "🇨🇳": iconGroupHome, "🏮": iconGroupHome,
	"📦": iconGroupList, "📋": iconGroupList,
	"💾": iconGroupStorage, "💽": iconGroupStorage, "🗄": iconGroupStorage, "📥": iconGroupStorage,
	"🐟": iconGroupFinal, "🐠": iconGroupFinal, "🐡": iconGroupFinal, "🎣": iconGroupFinal,
	"☁": iconGroupCloud, "⛅": iconGroupCloud,
	"Ⓜ": iconGroupMS, "🪟": iconGroupMS,
	"🏠": iconGroupLAN, "🏡": iconGroupLAN, "🎯": iconGroupLAN,
	"🐱": iconGroupCode, "💻": iconGroupCode, "👨‍💻": iconGroupCode, "🧑‍💻": iconGroupCode, "🐙": iconGroupCode,
	"📺": iconGroupMedia, "📹": iconGroupMedia, "🎬": iconGroupMedia, "🎥": iconGroupMedia, "▶": iconGroupMedia, "📽": iconGroupMedia,
	"🎵": iconGroupMusic, "🎶": iconGroupMusic, "🎧": iconGroupMusic,
	"🎮": iconGroupGame, "🕹": iconGroupGame, "👾": iconGroupGame,
	"🍎": iconGroupApple, "🍏": iconGroupApple, "📱": iconGroupApple,
	"🚫": iconGroupReject, "⛔": iconGroupReject, "🛑": iconGroupReject, "🙅": iconGroupReject,
	"🚀": iconGroupSelect, "🔰": iconGroupSelect,
	"⚡": iconGroupAuto, "♻": iconGroupAuto, "🔁": iconGroupAuto, "⚖": iconGroupAuto,
	"🌍": iconGroupAbroad, "🌎": iconGroupAbroad, "🌏": iconGroupAbroad, "🌐": iconGroupAbroad,
	"📚": iconGroupStudy, "🎓": iconGroupStudy, "🏫": iconGroupStudy,
	"💳": iconGroupPay, "💰": iconGroupPay, "💵": iconGroupPay, "🏦": iconGroupPay,
	"🛒": iconGroupShop, "🛍": iconGroupShop,
}

// emojiBase is whether r is drawn as an emoji by itself: pictographs,
// symbols and dingbats, and the letters of flags.
func emojiBase(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF: // pictographs, emoticons, flags' letters, …
		return true
	case r >= 0x2600 && r <= 0x27BF: // symbols and dingbats
		return true
	case r >= 0x2300 && r <= 0x23FF: // ⌚ ⏰ ⏩ …
		return true
	case r >= 0x2B00 && r <= 0x2BFF: // ⭐ ⬛ …
		return true
	}
	return false
}

// emojiMark is whether r belongs to the emoji before it: a variation
// selector, a tone of skin, a keycap, or a tag of a subdivision's flag.
func emojiMark(r rune) bool {
	switch {
	case r == 0xFE0F || r == 0xFE0E || r == 0x20E3:
		return true
	case r >= 0x1F3FB && r <= 0x1F3FF:
		return true
	case r >= 0xE0020 && r <= 0xE007F:
		return true
	}
	return false
}

// emojiAt is the length in bytes of the emoji s starts with, a cluster of
// any number joined by zero width joiners, or 0. A symbol or a digit
// counts only followed by the selector of emoji or a keycap ("Ⓜ️", "1️⃣"),
// as they are text by themselves.
func emojiAt(s string) int {
	at := 0
	for {
		r, n := utf8.DecodeRuneInString(s[at:])
		if n == 0 || r == utf8.RuneError {
			return at
		}
		next, _ := utf8.DecodeRuneInString(s[at+n:])
		if !emojiBase(r) && !(r > ' ' && (next == 0xFE0F || next == 0x20E3) && (unicode.IsSymbol(r) || unicode.IsDigit(r) || r == '#' || r == '*' || r > 0x7F)) {
			return at
		}
		at += n
		for {
			r, n := utf8.DecodeRuneInString(s[at:])
			if n == 0 || !emojiMark(r) {
				break
			}
			at += n
		}
		// A joiner joins the next to it, whatever it is.
		if r, n := utf8.DecodeRuneInString(s[at:]); r == 0x200D {
			at += n
			continue
		}
		return at
	}
}

// stripLeadingEmoji parts the emoji a name starts with, and the spaces
// after them, from the rest: "🤖 AI 服务" is "🤖" and "AI 服务".
func stripLeadingEmoji(s string) (emoji, clean string) {
	at := 0
	for {
		n := emojiAt(s[at:])
		if n == 0 {
			break
		}
		at += n
		rest := strings.TrimLeftFunc(s[at:], unicode.IsSpace)
		if emojiAt(rest) == 0 {
			break
		}
		at = len(s) - len(rest)
	}
	if at == 0 {
		return "", s
	}
	return strings.TrimRightFunc(s[:at], unicode.IsSpace), strings.TrimLeftFunc(s[at:], unicode.IsSpace)
}

// hasWord reports whether name, in lower case, holds word: anywhere, or as
// a whole word where the word is of ASCII letters and digits.
func hasWord(name, word string) bool {
	ascii := true
	for i := 0; i < len(word); i++ {
		if word[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if !ascii {
		return strings.Contains(name, word)
	}
	wordy := func(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' }
	for from := 0; ; {
		i := strings.Index(name[from:], word)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(word)
		if (i == 0 || !wordy(name[i-1])) && (end == len(name) || !wordy(name[end])) {
			return true
		}
		from = i + 1
	}
}

// groupLook is how a group shows: its icon and its name without its emoji.
type groupLook struct {
	icon  *ui.SVG
	label string
}

// groupLooks keeps how each group shows, as it is asked for every frame.
var groupLooks sync.Map // string → groupLook

// groupBadge is how the group raw shows: the icon of what it is for, by the
// words of its name, else by its emoji, else that of any group; and its
// name without the emoji it starts with, or all of it, where it is all
// emoji.
func groupBadge(raw string) (icon *ui.SVG, label string) {
	if v, ok := groupLooks.Load(raw); ok {
		g := v.(groupLook)
		return g.icon, g.label
	}
	emoji, label := stripLeadingEmoji(raw)
	if label == "" {
		label = raw
	}
	icon = groupIconOf(emoji, label)
	groupLooks.Store(raw, groupLook{icon, label})
	return icon, label
}

// groupIconOf is the icon of a group named label after emoji.
func groupIconOf(emoji, label string) *ui.SVG {
	lower := strings.ToLower(label)
	for _, g := range groupWords {
		for _, w := range g.words {
			if hasWord(lower, w) {
				return g.icon
			}
		}
	}
	// Each emoji in turn, without its selectors, whole and then by its
	// first: "👨‍💻" is known whole, "🙅‍♂️" by "🙅".
	plain := strings.NewReplacer("\uFE0F", "", "\uFE0E", "")
	for _, e := range strings.Fields(emoji) {
		for e != "" {
			n := emojiAt(e)
			if n == 0 {
				break
			}
			if icon, ok := groupEmoji[plain.Replace(e[:n])]; ok {
				return icon
			}
			r, _ := utf8.DecodeRuneInString(e)
			if icon, ok := groupEmoji[string(r)]; ok {
				return icon
			}
			e = e[n:]
		}
	}
	return iconGroup
}

// groupIcon is the icon of a name of a group, or nil for a name of another
// dimension, which shows without one.
func groupIcon(d store.Dim, name string) *ui.SVG {
	if d != store.DimGroup || name == "" {
		return nil
	}
	icon, _ := groupBadge(name)
	return icon
}
