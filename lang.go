package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"flowtrace/internal/store"
)

// english is whether the interface speaks English rather than Chinese. It
// follows the language the app shows (main sets it as that changes); the
// tests, which set nothing, read Chinese.
var english atomic.Bool

// tr says a text of the interface in the language it speaks: zh in
// Chinese, en in English. The two stand side by side where the text is
// used, so that neither goes missing.
func tr(zh, en string) string {
	if english.Load() {
		return en
	}
	return zh
}

// The languages the interface speaks, as the settings offer them: the
// system's, or one chosen. languageTags are their tags for MyGo, which
// keeps the choice.
const (
	languageSystem = iota
	languageChinese
	languageEnglish
)

var languageTags = []string{"", "zh-Hans", "en"}

func languageNames() []string {
	return []string{tr("跟随系统", "System"), "中文", "English"}
}

// languageOf is the choice of a tag MyGo kept: the system's when it is
// none of those offered.
func languageOf(tag string) int {
	switch {
	case strings.HasPrefix(tag, "zh"):
		return languageChinese
	case strings.HasPrefix(tag, "en"):
		return languageEnglish
	}
	return languageSystem
}

// speaks makes the interface speak the language of a locale MyGo shows,
// and keeps what the app has chosen in the names of the other: the range
// of the ranking and its source, which it keeps by name.
func (a *app) speaks(locale string) {
	on := !strings.HasPrefix(locale, "zh")
	if english.Load() == on {
		return
	}
	rng, all := a.rangeIndex(), a.source == allSources()
	english.Store(on)
	a.rangeName = rangeNames()[rng]
	if all {
		a.source = allSources()
	}
	a.ask(true)
}

// dimNoun is a dimension as a count names it: "domains" in English, as
// the counts write them in a sentence, where Chinese has the name alone.
func dimNoun(d store.Dim) string {
	if !english.Load() {
		return dimName(d)
	}
	return dimNounsEN[d]
}

var monthsEN = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// monthShort is a month as an axis names it: 3月, Mar.
func monthShort(m time.Month) string {
	if english.Load() {
		return monthsEN[m-1]
	}
	return strconv.Itoa(int(m)) + "月"
}

// dayTitle is a day with its weekday, as a tooltip names it: 2026 年 12 月
// 7 日 周一, Mon, Dec 7, 2026.
func dayTitle(t time.Time) string {
	if english.Load() {
		return t.Format("Mon, Jan 2, 2006")
	}
	return t.Format("2006 年 1 月 2 日 ") + weekdays()[t.Weekday()]
}

// dayShort is a day of this year with its weekday: 12 月 7 日 周一, Mon,
// Dec 7.
func dayShort(t time.Time) string {
	if english.Load() {
		return t.Format("Mon, Jan 2")
	}
	return t.Format("1 月 2 日 ") + weekdays()[t.Weekday()]
}

// chooseLanguage speaks the language chosen in the settings from now on,
// which MyGo keeps for the next launches; without MyGo, as in the tests,
// the system's is Chinese.
func (a *app) chooseLanguage(i int) {
	i = min(max(i, 0), len(languageTags)-1)
	a.language, a.languageKept = i, i
	if a.setLocale != nil {
		a.setLocale(languageTags[i])
		return
	}
	locale := "zh-Hans"
	if i == languageEnglish {
		locale = "en"
	}
	a.speaks(locale)
}

// counted says a count of things: in Chinese by zh, in English by one or
// many as there is one of them or not. Each is a format of the count.
func counted(n int, zh, one, many string) string {
	switch {
	case !english.Load():
		return fmt.Sprintf(zh, n)
	case n == 1:
		return fmt.Sprintf(one, n)
	}
	return fmt.Sprintf(many, n)
}
