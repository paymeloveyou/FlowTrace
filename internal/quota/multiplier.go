// Package quota counts the traffic of a subscription against its plan: how
// much of the plan's quota this computer has used in the billing cycle, each
// node's traffic times the rate the provider bills it at, beside what the
// provider's server says was used, and where the cycle is heading.
//
// A provider bills some nodes at more or less than they carry (a node named
// "香港 01 [2x]" costs twice its traffic) and writes the rate into the
// node's name. The rate is read from there, or from a rule of the user's;
// what left without a proxy costs nothing of the plan.
package quota

import (
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"flowtrace/internal/tally"
)

// Rule is a rate of the user's for the nodes whose names hold Pattern,
// whatever their names say: for a node that is billed at a rate and does
// not name it, or names another.
type Rule struct {
	Pattern    string  `json:"pattern"`
	Multiplier float64 `json:"multiplier"`
}

// maxMultiplier is the largest rate a name is read as: a number past it
// beside an x is something else, as x264.
const maxMultiplier = 100

// ParseMultiplier reads the rate a node is billed at from its name, as
// providers write it: after a label (倍率:2), before a mark (2x, 0.5X, 2×,
// 2倍), or after one (x3, ×2, *1.5), in brackets or not. The mark stands
// apart from the letters and digits around it, so that what only looks like
// a rate is none: x86, x64, x264, 0x10, v2, 5G, 100M, and the number of a
// node (HK 01). A rate is more than nothing and 100 at the most. ok is
// false, and the rate 1, when the name tells none.
func ParseMultiplier(node string) (m float64, ok bool) {
	rs := []rune(node)
	if v, ok := labelled(rs); ok {
		return v, true
	}
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; {
		case isDigit(r):
			v, end, isNumber := number(rs, i)
			if isNumber && !glued(rs, i) {
				// The number, then its mark, a space between them or not.
				j := end
				for j < len(rs) && isSpace(rs[j]) {
					j++
				}
				if j < len(rs) && isMark(rs[j], false) && closes(rs, j) && valid(v) {
					return v, true
				}
			}
			// The digits of a number are not looked at again.
			i = max(end, i+1) - 1
		case isMark(r, true) && !glued(rs, i) && i+1 < len(rs) && isDigit(rs[i+1]):
			v, end, isNumber := number(rs, i+1)
			if !isNumber || !valid(v) || (end < len(rs) && isWord(rs[end])) {
				continue
			}
			// The names of processors, which start as a rate does.
			if (r == 'x' || r == 'X') && (v == 86 || v == 64 || v == 32) {
				continue
			}
			return v, true
		}
	}
	return 1, false
}

// labelled reads the rate after the word for it: 倍率:2, 倍率 0.5, 倍率1.5.
func labelled(rs []rune) (float64, bool) {
	label := []rune("倍率")
	for i := 0; i+len(label) <= len(rs); i++ {
		if rs[i] != label[0] || rs[i+1] != label[1] {
			continue
		}
		j := i + len(label)
		for j < len(rs) && (isSpace(rs[j]) || rs[j] == ':' || rs[j] == '：' || rs[j] == '=') {
			j++
		}
		if j < len(rs) && isDigit(rs[j]) {
			if v, _, ok := number(rs, j); ok && valid(v) {
				return v, true
			}
		}
	}
	return 0, false
}

// number reads the number that starts at i: digits, and a point with
// digits after it. end is where it ends. It is no number of a rate when it
// starts with a zero that another digit follows, as the 01 of a node.
func number(rs []rune, i int) (v float64, end int, ok bool) {
	end = i
	for end < len(rs) && isDigit(rs[end]) {
		end++
	}
	whole := end - i
	if end+1 < len(rs) && rs[end] == '.' && isDigit(rs[end+1]) {
		end++
		for end < len(rs) && isDigit(rs[end]) {
			end++
		}
	}
	if whole == 0 || (whole > 1 && rs[i] == '0') {
		return 0, end, false
	}
	v, err := strconv.ParseFloat(string(rs[i:end]), 64)
	return v, end, err == nil
}

// glued reports whether what starts at i continues a word or a number
// before it: the 2 of v2, the x of 0x10, the 5 of 1.5.
func glued(rs []rune, i int) bool {
	return i > 0 && (isWord(rs[i-1]) || rs[i-1] == '.')
}

// closes reports whether the mark at i, after its number, ends there: no
// letter or digit follows it, as in 2xl or 2×3. 倍 is a word of its own,
// whatever follows.
func closes(rs []rune, i int) bool {
	return rs[i] == '倍' || i+1 == len(rs) || !isWord(rs[i+1])
}

// isMark reports whether r marks a rate: an x or a cross, and after its
// number 倍, or before it a star.
func isMark(r rune, before bool) bool {
	switch r {
	case 'x', 'X', '×', '✕', '✖':
		return true
	case '倍':
		return !before
	case '*':
		return before
	}
	return false
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

// isWord reports whether r is a letter or a digit of ASCII: what a word of
// a name that is no rate is written in.
func isWord(r rune) bool {
	return isDigit(r) || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isSpace(r rune) bool { return r == ' ' || r == '\t' || r == ' ' || r == '　' }

func valid(v float64) bool { return v > 0 && v <= maxMultiplier }

// MultiplierOf is the rate traffic of a kind through a node is billed at:
// nothing for what did not go through a proxy, as it costs nothing of the
// plan; else the rate of the first of the rules whose pattern the node's
// name holds, in any case of letters; else the rate the name tells, and 1
// when it tells none.
func MultiplierOf(kind tally.Kind, node string, rules []Rule) float64 {
	if kind != tally.Proxy {
		return 0
	}
	for _, r := range rules {
		pattern := strings.TrimSpace(r.Pattern)
		if pattern != "" && r.Multiplier >= 0 && containsFold(node, pattern) {
			return r.Multiplier
		}
	}
	m, _ := ParseMultiplier(node)
	return m
}

// containsFold reports whether s holds substr in any case of its letters:
// whether strings.ToLower(s) holds strings.ToLower(substr), without making
// either.
func containsFold(s, substr string) bool {
	if substr == "" {
		return true
	}
	// A match starts at a letter that is the first of substr in small
	// letters. Of a first letter of ASCII, the letters of more than ASCII
	// are none but one for i and one for k (İ and the Kelvin sign), and
	// the others are passed over without being read as letters.
	first, n := utf8.DecodeRuneInString(substr)
	first = unicode.ToLower(first)
	rest := substr[n:]
	wide := rune(-1)
	switch first {
	case 'i':
		wide = 'İ'
	case 'k':
		wide = 'K'
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c < utf8.RuneSelf:
			if rune(lowerASCII(c)) == first && hasPrefixFold(s[i+1:], rest) {
				return true
			}
			i++
		case first < utf8.RuneSelf && wide < 0:
			i++
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			if (r == wide || first >= utf8.RuneSelf && unicode.ToLower(r) == first) && hasPrefixFold(s[i+size:], rest) {
				return true
			}
			i += size
		}
	}
	return false
}

// hasPrefixFold reports whether s starts with prefix in any case of its
// letters, as strings.ToLower makes them: letter by letter in small
// letters, and a byte that is no UTF-8 as the replacement character.
func hasPrefixFold(s, prefix string) bool {
	for prefix != "" {
		if s == "" {
			return false
		}
		if a, b := s[0], prefix[0]; a < utf8.RuneSelf && b < utf8.RuneSelf {
			if a != b && lowerASCII(a) != lowerASCII(b) {
				return false
			}
			s, prefix = s[1:], prefix[1:]
			continue
		}
		r1, n1 := utf8.DecodeRuneInString(s)
		r2, n2 := utf8.DecodeRuneInString(prefix)
		if r1 != r2 && unicode.ToLower(r1) != unicode.ToLower(r2) {
			return false
		}
		s, prefix = s[n1:], prefix[n2:]
	}
	return true
}

func lowerASCII(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// FormatMultiplier writes a rate as providers do: 2x, 0.5x, 1.5x.
func FormatMultiplier(m float64) string {
	return strconv.FormatFloat(math.Round(m*1000)/1000, 'f', -1, 64) + "x"
}
