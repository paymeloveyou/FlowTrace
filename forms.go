package main

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"flowtally/internal/store"
)

// Some traffic shows in more than one form, each for a question of its
// own: a list for the exact numbers, a treemap for how the whole is
// shared, lines for when; a dial for the rhythm of a day, columns to
// compare its hours. The form chosen is kept, as a setting of the store.

// forms is the form each thing that has several shows in.
type forms struct {
	Rank    int // the ranking's rows: rankList, rankMap or rankTrend
	Clock   int // the hours of the day: clockDial or clockColumns
	Domains int // the overview's domains: domainsMap or domainsList
	Flow    int // the two ends of the flow, of flowPairs
	Spans   int // the history's columns: spansMonths, spansWeeks or spansWeekdays
}

const (
	rankList  = iota // a table: every number, in any order
	rankMap          // a treemap: how the whole is shared
	rankTrend        // a line each: when each was busy
)

const (
	clockDial    = iota // round the clock: the rhythm of the day
	clockColumns        // side by side on one line: the hours against each other
)

const (
	domainsMap  = iota // a treemap: the shares
	domainsList        // a list: every name, readable however small
)

const (
	spansMonths   = iota // month by month
	spansWeeks           // week by week
	spansWeekdays        // an average Monday, Tuesday and on
)

var (
	rankFormNames    = []string{"列表", "树图", "走势"}
	clockFormNames   = []string{"钟面", "柱状"}
	domainsFormNames = []string{"树图", "列表"}
	spansFormNames   = []string{"按月", "按周", "星期几"}
)

// flowPair is the two dimensions a flow goes between.
type flowPair struct {
	From, To store.Dim
}

// flowPairs are the flows to choose from: how rules sort traffic into
// groups, which nodes the groups chose, and which nodes sites and programs
// left by.
var flowPairs = []flowPair{
	{store.DimGroup, store.DimNode},
	{store.DimRule, store.DimGroup},
	{store.DimDomain, store.DimNode},
	{store.DimProcess, store.DimNode},
}

func (p flowPair) name() string { return dimNames[p.From] + " → " + dimNames[p.To] }

// pair is the flow chosen.
func (f forms) pair() flowPair { return flowPairs[f.Flow] }

// formSetting is the store's setting of the forms chosen.
const formSetting = "forms"

func (f forms) String() string {
	return fmt.Sprintf("%d,%d,%d,%d,%d", f.Rank, f.Clock, f.Domains, f.Flow, f.Spans)
}

// formsOf reads the forms kept, each the first where none is kept or what
// is kept is no form of it.
func formsOf(s string) forms {
	var f forms
	fmt.Sscanf(s, "%d,%d,%d,%d,%d", &f.Rank, &f.Clock, &f.Domains, &f.Flow, &f.Spans)
	fit := func(v *int, n int) {
		if *v < 0 || *v >= n {
			*v = 0
		}
	}
	fit(&f.Rank, len(rankFormNames))
	fit(&f.Clock, len(clockFormNames))
	fit(&f.Domains, len(domainsFormNames))
	fit(&f.Flow, len(flowPairs))
	fit(&f.Spans, len(spansFormNames))
	return f
}

// keepForms keeps the forms chosen, once they changed.
func (a *app) keepForms() {
	s := a.form.String()
	if s == a.formSaved {
		return
	}
	a.formSaved = s
	if err := a.st.SetSetting(formSetting, s); err != nil {
		a.settingsErr = "保存设置失败：" + err.Error()
	}
}

// ---- A treemap ----

// mapItem is a tile of a treemap.
type mapItem struct {
	Name    string
	Bytes   int64
	Proxied bool // most of it went through a proxy
	Other   bool // the rest of the names, as one
}

// treemap fills area with a tile for each item, as large as its traffic
// and in the color of how most of it left, and returns the place of the
// tile clicked, or -1. The items are sorted, the most first, with nothing
// empty among them; whole is what their shares are of. w and h are a size
// to lay them out in until the area has its own.
func (a *app) treemap(c *ui.Context, area ui.Element, items []mapItem, whole int64, w, h float32) int {
	l := lookOf(c.Theme())
	if b := area.Bounds(); b.W > 0 && b.H > 0 {
		w, h = b.W, b.H
	} else {
		// Laid out again at its size, once it has one.
		c.Invalidate()
	}
	vals := make([]float64, len(items))
	for i, it := range items {
		vals[i] = float64(it.Bytes)
	}
	rects := squarify(vals, ui.Rect{W: w, H: h})
	t := a.drawn
	clicked := -1
	area.Children(func() {
		for i, r := range rects {
			it := items[i]
			color := l.kindColor(it.Proxied)
			if it.Other {
				color = l.other
			}
			// Stronger the larger, as light through tinted glass.
			alpha := max(0.62-0.42*float32(i)/float32(max(len(items)-1, 8)), 0.2)
			if it.Other {
				// Not the faintest, though the last: it may hold much.
				alpha = 0.4
			}
			if !l.dark {
				alpha *= 0.8
			}
			cell := ui.Box(c.Key(i)).Absolute().LeftPercent(100 * r.X / w).TopPercent(100 * r.Y / h).
				WidthPercent(100 * r.W / w).HeightPercent(100 * r.H / h).Padding(2)
			// A cell too small to be read is a tile of color alone, its
			// corners in proportion to it; its name is in its tooltip.
			labeled := r.W >= 76 && r.H >= 48
			cell.Children(func() {
				tile := ui.ButtonBase(c.Key("tile")).Fill().Radius(min(10, (r.W-4)/3, (r.H-4)/3)).Clip().
					Column().AlignItems(ui.Start).Justify(ui.Start).
					Label(it.Name + " " + formatBytes(it.Bytes)).
					Tooltip(it.Name + "：" + formatBytes(it.Bytes) + "，占 " + formatShare(it.Bytes, whole))
				// Drawing in, the tiles light up from the largest.
				if k := stagger(t, i, len(rects), 0.45); k < 1 {
					tile.Opacity(k)
				}
				if labeled {
					tile.Padding(10, 12).Gap(1)
				}
				hot := tile.Hovered()
				if hot {
					alpha += 0.14
				}
				tile.LinearGradient(ui.LinearGradient{Angle: 180, From: color.Alpha(alpha), To: color.Alpha(alpha * 0.62)}).
					InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.16))
				if hot {
					tile.Border(1, color)
				}
				if tile.Clicked() {
					clicked = i
				}
				tile.Children(func() {
					if !labeled {
						return
					}
					size := float32(11)
					if r.W > 150 && r.H > 70 {
						size = 13
					}
					ui.Text(c, it.Name).FontSize(size).FontWeight(600).SingleLine().MaxWidth(r.W - 28)
					num(c, formatBytes(it.Bytes)).FontSize(size - 1).TextColor(l.ink.Alpha(0.66))
				})
			})
		}
	})
	return clicked
}

// mapItems are the tiles of the rows with the most traffic, up to n of
// them, and one for the rest; with what all of them add up to.
func mapItems(by store.Dim, rows []store.Row, n int) (items []mapItem, whole int64) {
	var rest int64
	for i, r := range rows {
		whole += r.Bytes()
		switch {
		case r.Bytes() <= 0:
		case i < n:
			items = append(items, mapItem{Name: displayName(by, r.Name), Bytes: r.Bytes(), Proxied: proxiedMostly(r)})
		default:
			rest += r.Bytes()
		}
	}
	if rest > 0 {
		items = append(items, mapItem{Name: fmt.Sprintf("其他 %d 个", len(rows)-len(items)), Bytes: rest, Other: true})
	}
	return items, whole
}
