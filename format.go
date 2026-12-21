package main

import (
	"fmt"
	"strings"
	"time"

	"flowtrace/internal/collector"
	"flowtrace/internal/store"
)

// formatBytes writes a number of bytes as people read sizes: 1.46 GB.
func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, unit := range []string{"KB", "MB", "GB", "TB"} {
		v /= 1024
		if v < 1024 || unit == "TB" {
			switch {
			case v >= 100:
				return fmt.Sprintf("%.0f %s", v, unit)
			case v >= 10:
				return fmt.Sprintf("%.1f %s", v, unit)
			}
			return fmt.Sprintf("%.2f %s", v, unit)
		}
	}
	return ""
}

// formatRate writes bytes a second.
func formatRate(bps float64) string { return formatBytes(int64(bps)) + "/s" }

// formatCount writes a count with its thousands apart.
func formatCount(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// formatShare writes a share of a whole, in percent.
func formatShare(part, whole int64) string {
	if whole <= 0 {
		return "0%"
	}
	p := 100 * float64(part) / float64(whole)
	switch {
	case part > 0 && p < 0.1:
		return "<0.1%"
	case p < 10:
		return fmt.Sprintf("%.1f%%", p)
	}
	return fmt.Sprintf("%.0f%%", p)
}

// The ranges of time the pages offer.
const (
	rangeToday = iota
	rangeYesterday
	range7Days
	range30Days
	rangeThisMonth
	rangeLastMonth
	rangeAll
	rangeCustom
)

func rangeNames() []string {
	return []string{tr("今天", "Today"), tr("昨天", "Yesterday"), tr("近 7 天", "Last 7 days"), tr("近 30 天", "Last 30 days"),
		tr("本月", "This month"), tr("上月", "Last month"), tr("全部", "All time"), tr("自定义", "Custom")}
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// spanOf is the time a range covers at now, from a start up to an end, and
// whether its traffic shows by the hour rather than by the day. first is
// when the oldest traffic kept is from, and from and to the days of a
// custom range.
func spanOf(r int, now, first, from, to time.Time) (start, end time.Time, hourly bool) {
	today := midnight(now)
	tomorrow := today.AddDate(0, 0, 1)
	switch r {
	case rangeToday:
		return today, tomorrow, true
	case rangeYesterday:
		return today.AddDate(0, 0, -1), today, true
	case range7Days:
		return today.AddDate(0, 0, -6), tomorrow, false
	case range30Days:
		return today.AddDate(0, 0, -29), tomorrow, false
	case rangeThisMonth:
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()), tomorrow, false
	case rangeLastMonth:
		this := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		return this.AddDate(0, -1, 0), this, false
	case rangeCustom:
		start, end = midnight(from), midnight(to).AddDate(0, 0, 1)
		if !end.After(start) {
			end = start.AddDate(0, 0, 1)
		}
		return start, end, end.Sub(start) <= 49*time.Hour
	}
	// All of it: from the day of the first traffic.
	if first.IsZero() || first.After(now) {
		first = now
	}
	start = midnight(first.In(now.Location()))
	return start, tomorrow, tomorrow.Sub(start) <= 49*time.Hour
}

// maxBars is how many bars a chart shows before days are summed by month.
const maxBars = 93

// bar is one bar of a chart of traffic over time.
type bar struct {
	Label string // under the axis
	Title string // in the tooltip
	store.Totals
}

// barsOf labels a series for a chart: hours as 14:00, days as 12-07, and
// months once there are too many days to tell apart.
func barsOf(points []store.Point, hourly bool) []bar {
	if !hourly && len(points) > maxBars {
		var out []bar
		for _, p := range points {
			label := p.Start.Format("2006-01")
			if n := len(out); n == 0 || out[n-1].Label != label {
				out = append(out, bar{Label: label, Title: p.Start.Format(tr("2006 年 1 月", "Jan 2006"))})
			}
			b := &out[len(out)-1]
			b.Proxy = sum(b.Proxy, p.Proxy)
			b.Direct = sum(b.Direct, p.Direct)
			b.Reject = sum(b.Reject, p.Reject)
			b.Unattributed = sum(b.Unattributed, p.Unattributed)
		}
		return out
	}
	out := make([]bar, len(points))
	for i, p := range points {
		out[i].Totals = p.Totals
		if hourly {
			out[i].Label = p.Start.Format("15:00")
			out[i].Title = p.Start.Format(tr("1 月 2 日 15:00", "Jan 2 15:00")) + "–" + p.Start.Add(time.Hour).Format("15:00")
		} else {
			out[i].Label = p.Start.Format("1/2")
			out[i].Title = dayTitle(p.Start)
		}
	}
	return out
}

func weekdays() []string {
	if english.Load() {
		return []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	}
	return []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
}

func sum(a, b store.Amount) store.Amount {
	return store.Amount{Upload: a.Upload + b.Upload, Download: a.Download + b.Download, Conns: a.Conns + b.Conns}
}

// sourceLabel is what the interface calls a source, from its key: the
// client that owns a pipe (pipe:Sparkle\mihomo is Sparkle), or the address
// of a controller, after its kernel when that is sing-box, or a v2ray or
// an Xray: a mihomo at the same address is another source.
func sourceLabel(key string) string {
	kind, rest, ok := strings.Cut(key, ":")
	if !ok {
		return key
	}
	switch kind {
	case "pipe":
		for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' }) {
			if !strings.EqualFold(part, "mihomo") && !strings.EqualFold(part, "sing-box") && !strings.EqualFold(part, "singbox") {
				return part
			}
		}
	case "singbox":
		return collector.KernelSingBox + " " + rest
	case "v2ray":
		// The key is one for a v2ray and an Xray, whichever answers there.
		return collector.KernelV2Ray + " " + rest
	}
	return rest
}

// kernelVersion is the kernel of a source and its version: mihomo
// v1.19.34, sing-box v1.14.8, and for a kernel that tells no version what
// it speaks, xray gRPC. Before the kernel has answered it is the
// kernel alone, which tells the two at one address apart. A source that
// names no kernel is a mihomo once it has answered, and nothing before.
func kernelVersion(s collector.Status) string {
	switch {
	case s.Version == "":
		return s.Kernel
	case s.Kernel == "":
		return collector.KernelMihomo + " " + s.Version
	}
	return s.Kernel + " " + s.Version
}

// splitBytes is formatBytes as a number and its unit apart, to set the
// unit smaller: "1.46", "GB".
func splitBytes(n int64) (value, unit string) {
	s := formatBytes(n)
	value, unit, _ = strings.Cut(s, " ")
	return
}

// splitRate is formatRate as a number and its unit apart.
func splitRate(bps float64) (value, unit string) {
	value, unit = splitBytes(int64(bps))
	return value, unit + "/s"
}

// formatChange writes how much larger now is than then, in percent: +18%,
// −5%. ok is false when then is nothing to compare with.
func formatChange(now, then int64) (s string, ok bool) {
	if then <= 0 {
		return "", false
	}
	p := 100 * (float64(now) - float64(then)) / float64(then)
	switch {
	case p >= 0.5:
		return fmt.Sprintf("+%.0f%%", p), true
	case p <= -0.5:
		return fmt.Sprintf("−%.0f%%", -p), true
	}
	return tr("持平", "Flat"), true
}
