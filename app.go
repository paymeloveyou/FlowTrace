package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
	"flowtrace/internal/kernel"
	"flowtrace/internal/quota"
	"flowtrace/internal/store"
	"flowtrace/internal/sysproxy"
	"flowtrace/internal/tally"
)

// The pages of the window, by the IDs of their sidebar items.
const (
	pageOverview = "overview"
	pageHistory  = "history"
	pageFlow     = "flow"
	pageRank     = "rank"
	pageSettings = "settings"
)

// dimNames are what the interface calls the dimensions.
var dimNames = map[store.Dim]string{
	store.DimGroup: "策略组", store.DimRule: "规则", store.DimDomain: "域名", store.DimHost: "主机名",
	store.DimNode: "节点", store.DimProcess: "进程",
}

// dimIcon is the icon beside the names of a dimension.
func dimIcon(d store.Dim) *ui.SVG {
	switch d {
	case store.DimGroup:
		return iconGroup
	case store.DimRule:
		return iconRule
	case store.DimNode:
		return iconNode
	case store.DimProcess:
		return iconProcess
	}
	return iconDomain
}

// rankDims are what the ranking counts by before anything is chosen.
// Policy groups are named by each user's own profile, so rules and
// domains sort traffic where groups say little; hosts are every name
// asked for, where a domain is all of a site's.
var rankDims = []store.Dim{store.DimGroup, store.DimRule, store.DimDomain, store.DimHost, store.DimNode, store.DimProcess}

// drillDims are the dimensions to look into once something is chosen.
var drillDims = []store.Dim{store.DimDomain, store.DimHost, store.DimGroup, store.DimRule, store.DimNode, store.DimProcess}

// periods are the spans the overview and the flow look at: today, the
// last 7 days, the last 30, with the ranking's ranges of the same span.
var (
	periodNames  = []string{"今天", "7 天", "30 天"}
	periodLabels = []string{"今天", "近 7 天", "近 30 天"}
	periodRanges = []int{rangeToday, range7Days, range30Days}
)

// periodSpan is the time a period covers at now.
func periodSpan(period int, now time.Time) (from, to time.Time) {
	today := midnight(now)
	days := []int{0, 6, 29}[min(max(period, 0), 2)]
	return today.AddDate(0, 0, -days), today.AddDate(0, 0, 1)
}

// step is a choice made on the way into the traffic: this group, then
// this domain of it.
type step struct {
	Dim  store.Dim
	Name string
}

// backend is what the window shows: the store and the collector, or a
// test's.
type backend interface {
	Flush() error
	Status() []collector.Status
	Proxy() sysproxy.State
	Live(now time.Time) []collector.Rate
	Flows(now time.Time) []collector.Flow
	Manual() []collector.Manual
	SetManual([]collector.Manual)
	ProcessTracking() bool
	SetProcessTracking(bool)
	// Subscriptions is the quotas the kernels' proxy providers report.
	Subscriptions() []kernel.SubscriptionInfo
}

// app is the state of the window. The view and Window.Update's functions
// read and change it on the main thread; queries run on goroutines and
// hand their results over.
type app struct {
	st   *store.Store
	col  backend
	now  func() time.Time
	path string // of the database

	// update runs fn on the main thread and draws; the window's Update,
	// or a test's.
	update func(fn func())
	// Settings of the system, which tests leave out.
	openAtLogin    func() bool
	setOpenAtLogin func(bool) error
	openFolder     func(path string)
	// applyAppearance has the system draw the app light, dark or as it is
	// itself: the window's buttons, the menus.
	applyAppearance func(appearance int)
	// unseen reports whether nothing of the open window shows on a screen:
	// under other windows, on another desktop, off the screens, the screen
	// locked or off. What only moves to be looked at stands still then, and
	// the window is drawn again when it shows. Tests leave it out.
	unseen func() bool

	page    string
	shown   string // the page the view last built
	arrived bool   // the page was opened at a place of it, which turn keeps
	// inline answers questions on the main thread, for tests.
	inline bool

	// The overview and the flow: today, 7 days or 30.
	period     int
	flowPeriod int

	// The history: how much of the year shows, and the days chosen.
	histSpan       int
	selFrom, selTo time.Time
	selecting      bool
	selAnchor      time.Time

	// The ranking.
	rangeName  string // one of rangeNames
	customFrom time.Time
	customTo   time.Time
	source     string // a source's label, or allSources
	byIndex    int    // which of the page's dimensions
	steps      []step // what was chosen on the way in
	table      ui.ListState
	selected   int
	sort       ui.SortOrder
	query      string    // what the names listed must hold
	search     ui.Handle // the field it is typed in
	list       listing   // the rows listed, kept from frame to frame
	// The rows whose lines of traffic showed in the last frame, and the
	// question they were rows of: a refresh reads their lines too. lining
	// is set while the lines of rows that came into view are being read.
	inView    []string
	inViewKey string
	lining    bool
	// mapExp holds an in-place expanded tile of the ranking treemap.
	mapExp mapExpand
	// mapZoom holds the zoom of the ranking treemap between the levels of a
	// drill-down: the transition under way, and the tiles looked into on the
	// way in, to zoom back out about. It lasts while the treemap shows the
	// same range, source and search.
	mapZoom mapZoomState

	// The forms things show in, and what of them the store keeps.
	form      forms
	formSaved string
	// The flow of this moment, from frame to frame.
	live liveState

	// What the settings page edits: the controller to add by hand, with
	// its kernel as its place among manualKernels. noSecret is what the
	// field for a secret holds for a kernel that takes none: nothing.
	newKernel          int
	newAddr, newSecret string
	noSecret           string
	settingsErr        string
	process            bool
	login              bool
	// secretInput is the field the secret of that controller is typed in,
	// for the focus to be sent to.
	secretInput ui.Handle

	// The plan (quota.go): its quota and the rates of the nodes, as the
	// store keeps them, and quotaRev how many times they changed, which the
	// question of the overview says. The rest is what the settings page
	// edits of them: the quota in GB, the day it starts over on, the
	// subscription's address, and a rate to add for the nodes of a name.
	quotaCfg      quota.Config
	quotaRev      int
	quotaTotalGB  string
	quotaResetDay string
	quotaSubURL   string
	// links reads the subscriptions of the clients that keep no plan of
	// theirs (quota.DiscoverClientLinks): none are when it is nil.
	links         *clientLinks
	quotaRulePat  string
	quotaRuleMult string
	quotaSyncing  bool   // the subscription is being asked
	quotaSyncErr  string // what went wrong with the plan's settings, or with asking
	// A plan may be of several pools, each counted against the nodes of its
	// own (quota.Pool): quotaPool is the one the settings page edits, by its
	// ID, and the fields above are of it, as are its name and the words its
	// nodes are known by. quotaUsedGB is what the user says is used of the
	// plan now, to count from (quota.Baseline), and quotaCalibrating whether
	// what this computer has counted is being read for it.
	quotaPool        string
	quotaPoolName    string
	quotaPoolMatch   string
	quotaUsedGB      string
	quotaCalibrating bool
	// fetchUserinfoVia asks a subscription what is left of its plan, through
	// a proxy where one is given: quota.FetchUserinfoVia, or a test's.
	// fetchUserinfo is a test's that is told of no proxy.
	fetchUserinfoVia func(ctx context.Context, rawURL, proxyServer string) (quota.SubInfo, error)
	fetchUserinfo    func(ctx context.Context, rawURL string) (quota.SubInfo, error)
	// quotaAutoSyncing is whether a subscription is being asked on its own
	// (autoSyncQuota), and quotaAutoTried when each, by its address, last was.
	quotaAutoSyncing bool
	quotaAutoTried   map[string]time.Time

	// appearance is whether the window is light, dark or as the system is,
	// and appearanceKept what of it the store keeps.
	appearance, appearanceKept int

	// Motion: calm is the user's asking for less of it here, kept in the
	// store; drawn is how far the page's charts have drawn themselves in,
	// from 0 to 1, in this frame, and drawnKey the question of the data
	// they last drew in.
	calm     bool
	drawn    float32
	drawnKey string

	// What the pointer was over in the charts in the last frame, which
	// headings above a chart say: the chart is built after them.
	hot    map[string]int
	hotDay time.Time
	// hued is the names the ranking's lines are drawn together of, by their
	// places among the colors: a name keeps its place, and with it its color,
	// while it is among them.
	hued []string
	// huedColors are the colors of those names, by their places: the hues,
	// or where the names are nodes, the nodes' own.
	huedColors []ui.Color

	// nodeSlots are the proxy nodes that have a color of their own, by
	// their places among the colors (nodes.go); slotsKept is what of them
	// the store keeps, and slotsRead when the nodes that carry most were
	// last asked for.
	nodeSlots nodeSlots
	slotsKept string
	slotsRead time.Time

	// Loading.
	want     string // the question the view asks for now
	asked    string // the question a goroutine is answering
	loading  bool
	again    bool          // ask again once the answer is in
	answered time.Time     // when the last answer came
	cost     time.Duration // how long it took

	data data
}

const allSources = "全部来源"

// data is the answer to one question, as the view shows it.
type data struct {
	key      string
	at       time.Time
	status   []collector.Status
	proxy    sysproxy.State // how this computer sends its traffic to a proxy
	sources  []string       // the keys of the sources with traffic or a status
	first    time.Time
	hasFirst bool
	// active is the proxy nodes with traffic lately, the most first, when
	// they were read with this answer (hasActive): who the colors go to.
	active    []string
	hasActive bool

	// What the sidebar's foot says on every page: today's traffic and the
	// plans, the overview's own where it is the page.
	today  store.Totals
	quotas []quota.Report

	ov   overviewData
	hist historyData
	flow flowData

	// The ranking.
	totals store.Totals
	bars   []bar
	rows   []store.Row
	cut    bool               // there are more rows than were read
	spark  map[string][]int64 // the traffic of rows over the range, step by step
	by         store.Dim
	rankFilter store.Filter
	// What the lines are of: the traffic chosen, from lineFrom on, by the
	// hour or by the day.
	lineFilter store.Filter
	lineHourly bool
	// lineAll is what all the names carried together at each step of the
	// lines: what the first of them leave to the rest.
	lineAll []int64

	// Settings.
	manual []collector.Manual
	subs   []kernel.SubscriptionInfo // the quotas the kernels' proxy providers report
	links  []quota.ClientLink        // the subscriptions of the clients that keep no plan
	dbSize int64
	err    string
}

// overviewData is what the overview shows, besides the live rate.
type overviewData struct {
	today, yesterdaySoFar      store.Totals // today, and yesterday up to this time of day
	todayHours, yesterdayHours []int64      // bytes in each hour of the two days
	month                      store.Totals
	monthDays, lastMonthDays   []int64 // bytes in each day of this month so far, and of the last
	monthStart                 time.Time

	period store.Totals // of the period chosen
	// clock is the traffic of each hour of the day over the period, proxied
	// and the rest, a day's worth; average is the last 7 days' before
	// today, a day's worth, when the period is today.
	clock      [24][2]int64
	average    [24]int64
	hasAverage bool

	// The domains with the most traffic, up to mapDomains of them; the
	// traffic of the rest, proxied and not, and how many have such; how
	// many domains there are; and the lines of the first few.
	domains     []store.Row
	domainRest  [2]int64
	domainRestN [2]int
	domainCount int
	domainSpark map[string][]int64

	nodes, groups         []store.Row
	nodeSpark, groupSpark map[string][]int64
	// exits is what each proxy node carried of the period through a proxy:
	// the arcs of the ring.
	exits map[string]int64

	// quotas are how the plans stand, when any is counted (quota.go): the
	// pools of the plan, or the one plan; quota is the first of them.
	quotas []quota.Report
	quota  quota.Report
}

// historyData is a year of days, and the months.
type historyData struct {
	start time.Time      // the first day
	days  []store.Totals // from it to today
}

// flowData is the traffic of the period between the names of two
// dimensions.
type flowData struct {
	links    []store.Link
	from, to store.Dim
}

func newApp(st *store.Store, col backend, path string) *app {
	now := time.Now()
	calm, _ := st.Setting(calmSetting)
	a := &app{
		st: st, col: col, now: time.Now, path: path, calm: calm == "1", drawn: 1,
		page: pageOverview, rangeName: rangeNames[rangeToday], source: allSources,
		customFrom: midnight(now).AddDate(0, 0, -6), customTo: midnight(now),
		selected: -1, hot: map[string]int{},
		sort:   ui.SortOrder{Column: colTotal, Descending: true},
		update: func(fn func()) { fn() },
	}
	kept, _ := st.Setting(appearanceSetting)
	a.appearance = appearanceOf(kept)
	a.appearanceKept = a.appearance
	a.formSaved, _ = st.Setting(formSetting)
	a.form = formsOf(a.formSaved)
	a.slotsKept, _ = st.Setting(nodeSlotsSetting)
	a.nodeSlots = slotsOf(a.slotsKept)
	keptQuota, _ := st.Setting(quota.SettingKey)
	a.quotaCfg = quotaOf(keptQuota)
	a.quotaForm()
	return a
}

// hotGet is what the pointer was over in a chart in the last frame, -1
// for nothing.
func (a *app) hotGet(key string) int {
	if v, ok := a.hot[key]; ok {
		return v
	}
	return -1
}

// hotSet keeps what the pointer is over in a chart, and builds the view
// again when it changed, for what is said about it above the chart.
func (a *app) hotSet(c *ui.Context, key string, v int) {
	if a.hotGet(key) != v {
		a.hot[key] = v
		c.Invalidate()
	}
}

// dims are the dimensions the ranking counts by now.
func (a *app) dims() []store.Dim {
	if len(a.steps) == 0 {
		return rankDims
	}
	var out []store.Dim
	for _, d := range drillDims {
		taken := false
		for _, s := range a.steps {
			// A host is of one domain: no domains to tell apart in it.
			if s.Dim == d || (s.Dim == store.DimHost && d == store.DimDomain) {
				taken = true
			}
		}
		if !taken {
			out = append(out, d)
		}
	}
	return out
}

// by is the dimension the table lists.
func (a *app) by() store.Dim {
	dims := a.dims()
	if len(dims) == 0 {
		return store.DimHost
	}
	return dims[min(max(a.byIndex, 0), len(dims)-1)]
}

func (a *app) rangeIndex() int {
	for i, name := range rangeNames {
		if name == a.rangeName {
			return i
		}
	}
	return rangeToday
}

// rank opens the ranking at a dimension, over a range, with choices made.
func (a *app) rank(by store.Dim, rng int, steps ...step) {
	a.page, a.arrived = pageRank, true
	a.rangeName = rangeNames[rng]
	a.steps = steps
	a.byIndex, a.selected, a.query = 0, -1, ""
	for i, d := range a.dims() {
		if d == by {
			a.byIndex = i
		}
	}
}

// question says what the view shows, so that the same question is asked
// once.
func (a *app) question() string {
	var b strings.Builder
	// The plan as well, on every page: the sidebar's foot shows it, as does
	// the overview's card. The ranking reads the rates as it draws, and asks
	// nothing of them.
	fmt.Fprintf(&b, "%s|q%d", a.page, a.quotaRev)
	switch a.page {
	case pageOverview:
		fmt.Fprintf(&b, "|%d", a.period)
	case pageFlow:
		fmt.Fprintf(&b, "|%d|%d", a.flowPeriod, a.form.Flow)
	case pageRank:
		fmt.Fprintf(&b, "|%s|%s|%d", a.rangeName, a.source, a.by())
		if a.rangeIndex() == rangeCustom {
			fmt.Fprintf(&b, "|%d|%d", a.customFrom.Unix(), a.customTo.Unix())
		}
		for _, s := range a.steps {
			fmt.Fprintf(&b, "|%d=%s", s.Dim, s.Name)
		}
	}
	return b.String()
}

// ask answers the view's question on a goroutine, unless it is being
// answered or was. refresh asks though it was answered, for the traffic
// since.
func (a *app) ask(refresh bool) {
	q := a.question()
	a.want = q
	if a.loading {
		if refresh || a.asked != q {
			a.again = true
		}
		return
	}
	if !refresh && a.data.key == q {
		return
	}
	a.loading, a.asked, a.again = true, q, false
	req := a.request()
	if now := a.now(); a.slotsDue(now) {
		req.slots, a.slotsRead = true, now
	}
	answer := func() {
		start := time.Now()
		d := req.run()
		cost := time.Since(start)
		a.update(func() {
			a.loading, a.answered, a.cost = false, time.Now(), cost
			// The colors of the nodes first: the answer is drawn in them.
			if d.hasActive {
				a.syncNodeSlots(d.active)
			}
			if d.key == a.want || a.data.key == "" {
				keepSelection := a.data.key == d.key
				a.data = d
				if !keepSelection {
					a.selected = -1
				}
			}
			if a.again || a.want != d.key {
				a.ask(a.again)
			}
		})
	}
	if a.inline {
		answer()
	} else {
		go answer()
	}
}

// request is a question with what answering it needs, taken on the main
// thread for a goroutine to run.
type request struct {
	st      *store.Store
	col     backend
	key     string
	page    string
	now     time.Time
	period  int
	rng     int
	from    time.Time
	to      time.Time
	source  string
	by      store.Dim
	steps   []step
	path    string
	sources []string
	pair    flowPair
	lines   []string     // rows to read the lines of, besides the first
	quota   quota.Config // the plan, as it was when the question was asked
	slots   bool         // read the proxy nodes that carry most as well
	links   *clientLinks
}

func (a *app) request() request {
	period := a.period
	if a.page == pageFlow {
		period = a.flowPeriod
	}
	r := request{
		st: a.st, col: a.col, key: a.question(), page: a.page, now: a.now(), period: period,
		rng: a.rangeIndex(), from: a.customFrom, to: a.customTo,
		source: a.source, by: a.by(), steps: append([]step(nil), a.steps...),
		path: a.path, sources: a.data.sources, pair: a.form.pair(), quota: a.quotaCfg,
		links: a.links,
	}
	if a.inViewKey == r.key {
		r.lines = append([]string(nil), a.inView...)
	}
	return r
}

func (r request) run() data {
	d := data{key: r.key, at: r.now, by: r.by}
	note := func(err error) {
		if err != nil && d.err == "" {
			d.err = err.Error()
		}
	}
	// The last seconds are still in the collector.
	note(r.col.Flush())
	d.status = r.col.Status()
	d.proxy = r.col.Proxy()

	known, err := r.st.Sources()
	note(err)
	seen := map[string]bool{}
	for _, key := range known {
		seen[key] = true
	}
	for _, s := range d.status {
		if !seen[s.Key] {
			known = append(known, s.Key)
		}
	}
	sort.Strings(known)
	d.sources = known
	d.first, d.hasFirst, err = r.st.Span()
	note(err)
	if r.page != pageOverview {
		today := midnight(r.now)
		d.today, err = r.st.Totals(store.Filter{From: today, To: today.AddDate(0, 0, 1)})
		note(err)
		d.quotas = r.plans(note)
	}
	if r.slots {
		d.active, d.hasActive = r.activeNodes(note), true
	}

	switch r.page {
	case pageOverview:
		d.ov = r.overview(note)
		d.today, d.quotas = d.ov.today, d.ov.quotas
	case pageHistory:
		d.hist = r.history(note)
	case pageFlow:
		from, to := periodSpan(r.period, r.now)
		d.flow.from, d.flow.to = r.pair.From, r.pair.To
		d.flow.links, err = r.st.Links(store.Filter{From: from, To: to}, r.pair.From, r.pair.To, 0)
		note(err)
	case pageSettings:
		d.manual = r.col.Manual()
		d.subs = r.col.Subscriptions()
		d.links = r.links.get(r.now)
		if fi, err := os.Stat(r.path); err == nil {
			d.dbSize = fi.Size()
		}
	default:
		where := map[store.Dim]string{}
		for _, key := range known {
			if r.source != allSources && sourceLabel(key) == r.source {
				where[store.DimSource] = key
			}
		}
		from, to, hourly := spanOf(r.rng, r.now, d.first, r.from, r.to)
		for _, s := range r.steps {
			where[s.Dim] = s.Name
		}
		f := store.Filter{From: from, To: to, Where: where}
		d.rankFilter = f
		d.totals, err = r.st.Totals(f)
		note(err)
		points, err := r.st.Series(f, hourly)
		note(err)
		d.bars = barsOf(points, hourly)
		// One more than is kept, to know that there are more.
		d.rows, err = r.st.Top(f, r.by, rankLimit+1)
		note(err)
		if len(d.rows) > rankLimit {
			d.rows, d.cut = d.rows[:rankLimit], true
		}
		// The rows' traffic over the range, for a line beside each: by the
		// step the chart shows, up to the last 31 days. The first rows' are
		// read with them, and those of the rows in view; the rest when
		// they come into view.
		if !hourly && to.Sub(from) > 31*24*time.Hour {
			f.From = to.AddDate(0, 0, -31)
			points, err = r.st.Series(f, hourly)
			note(err)
		}
		d.lineFilter, d.lineHourly = f, hourly
		d.lineAll = make([]int64, len(points))
		for i, p := range points {
			d.lineAll[i] = p.Proxy.Bytes() + p.Direct.Bytes() + p.Reject.Bytes()
		}
		names := make([]string, 0, sparkRows+len(r.lines))
		listed := map[string]bool{}
		for i, row := range d.rows {
			if i == sparkRows {
				break
			}
			names, listed[row.Name] = append(names, row.Name), true
		}
		for _, name := range r.lines {
			if !listed[name] {
				names, listed[name] = append(names, name), true
			}
		}
		d.spark, err = r.st.SeriesOf(f, r.by, names, hourly)
		note(err)
	}
	return d
}

// activeNodes is the proxy nodes that carried traffic in the last
// slotsDays days, the most first: who the colors of the nodes go to. It is
// of one span whatever the page shows, so that a node has one color on
// every page and over every range.
func (r request) activeNodes(note func(error)) []string {
	today := midnight(r.now)
	rows, err := r.st.Top(store.Filter{From: today.AddDate(0, 0, 1-slotsDays), To: today.AddDate(0, 0, 1),
		Kinds: []tally.Kind{tally.Proxy}}, store.DimNode, 0)
	note(err)
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Name != "" && row.Bytes() > 0 {
			names = append(names, row.Name)
		}
	}
	return names
}

// rankLimit is how many rows of the ranking are read at the most: far more
// than a profile has of anything but hosts, and enough of those to hold
// all but a sliver of their traffic. Past it the page says what is left
// out.
var rankLimit = 20000

// sparkRows is how many rows of the ranking have the lines of their
// traffic read with them.
const sparkRows = 60

// lineRows is how many rows have their lines read at once, when they come
// into view.
const lineRows = 120

// lines keeps which rows showed a line in this frame, and reads the lines
// of those that have none yet: rows past the first, which a sort, a search
// or scrolling brought into view.
func (a *app) lines(seen, missing []string) {
	d := &a.data
	if len(seen) > lineRows {
		seen = seen[:lineRows]
	}
	a.inView, a.inViewKey = seen, d.key
	if len(missing) == 0 || a.lining || d.spark == nil || d.key != a.question() {
		return
	}
	if len(missing) > lineRows {
		missing = missing[:lineRows]
	}
	a.lining = true
	st, key, f, by, hourly := a.st, d.key, d.lineFilter, d.by, d.lineHourly
	names := append([]string(nil), missing...)
	answer := func() {
		m, err := st.SeriesOf(f, by, names, hourly)
		a.update(func() {
			a.lining = false
			if err != nil || a.data.key != key || a.data.spark == nil {
				return
			}
			for name, line := range m {
				a.data.spark[name] = line
			}
		})
	}
	if a.inline {
		answer()
	} else {
		go answer()
	}
}

// lineStep is when step i of the rows' lines starts.
func (d *data) lineStep(i int) time.Time {
	from := d.lineFilter.From
	if d.lineHourly {
		return from.Add(time.Duration(i) * time.Hour)
	}
	return from.AddDate(0, 0, i)
}

func bytesOf(points []store.Point) []int64 {
	out := make([]int64, len(points))
	for i, p := range points {
		out[i] = p.All().Bytes()
	}
	return out
}

func (r request) overview(note func(error)) overviewData {
	var ov overviewData
	var err error
	now := r.now
	today := midnight(now)
	tomorrow := today.AddDate(0, 0, 1)
	yesterday := today.AddDate(0, 0, -1)
	ov.today, err = r.st.Totals(store.Filter{From: today, To: tomorrow})
	note(err)
	ov.yesterdaySoFar, err = r.st.Totals(store.Filter{From: yesterday, To: now.AddDate(0, 0, -1)})
	note(err)
	hours, err := r.st.Series(store.Filter{From: yesterday, To: tomorrow}, true)
	note(err)
	if b := bytesOf(hours); len(b) >= 48 {
		ov.yesterdayHours, ov.todayHours = b[:24], b[24:48]
	}

	ov.monthStart = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	last := ov.monthStart.AddDate(0, -1, 0)
	days, err := r.st.Series(store.Filter{From: last, To: tomorrow}, false)
	note(err)
	for _, p := range days {
		if p.Start.Before(ov.monthStart) {
			ov.lastMonthDays = append(ov.lastMonthDays, p.All().Bytes())
			continue
		}
		ov.monthDays = append(ov.monthDays, p.All().Bytes())
		ov.month.Proxy = sum(ov.month.Proxy, p.Proxy)
		ov.month.Direct = sum(ov.month.Direct, p.Direct)
		ov.month.Reject = sum(ov.month.Reject, p.Reject)
		ov.month.Unattributed = sum(ov.month.Unattributed, p.Unattributed)
	}

	from, to := periodSpan(r.period, now)
	f := store.Filter{From: from, To: to}
	ov.period, err = r.st.Totals(f)
	note(err)

	// The hours of the day: today's, against the 7 days before; or a
	// day's worth of the period's.
	clockFrom := from
	if r.period == 0 {
		clockFrom = today.AddDate(0, 0, -7)
	}
	hourly, err := r.st.Series(store.Filter{From: clockFrom, To: to}, true)
	note(err)
	ndays := int64(to.Sub(from).Hours()/24 + 0.5)
	var avg [24]int64
	// The days before today that have a record: the average is of those,
	// and there is none before the first.
	recorded := map[time.Time]bool{}
	for _, p := range hourly {
		h := p.Start.Hour()
		if p.Start.Before(from) {
			avg[h] += p.All().Bytes()
			if p.All().Bytes() > 0 {
				recorded[midnight(p.Start)] = true
			}
			continue
		}
		ov.clock[h][0] += p.Proxy.Bytes()
		ov.clock[h][1] += p.Direct.Bytes() + p.Reject.Bytes()
	}
	switch {
	case r.period == 0 && len(recorded) > 0:
		ov.hasAverage = true
		for h := range avg {
			ov.average[h] = avg[h] / int64(len(recorded))
		}
	case r.period > 0:
		for h := range ov.clock {
			ov.clock[h][0] /= ndays
			ov.clock[h][1] /= ndays
		}
	}

	domains, err := r.st.Top(f, store.DimDomain, 0)
	note(err)
	ov.domainCount = len(domains)
	for i, row := range domains {
		if i < mapDomains {
			ov.domains = append(ov.domains, row)
			continue
		}
		for k, n := range [2]int64{row.Proxied, row.Bytes() - row.Proxied} {
			if n > 0 {
				ov.domainRest[k] += n
				ov.domainRestN[k]++
			}
		}
	}

	spark := func(dim store.Dim, rows []store.Row) map[string][]int64 {
		names := make([]string, len(rows))
		for i, row := range rows {
			names[i] = row.Name
		}
		m, err := r.st.SeriesOf(f, dim, names, r.period == 0)
		note(err)
		return m
	}
	ov.domainSpark = spark(store.DimDomain, ov.domains[:min(len(ov.domains), sparkDomains)])
	// All the nodes, for the ring; the first of them are listed.
	nodes, err := r.st.Top(f, store.DimNode, 0)
	note(err)
	ov.exits = map[string]int64{}
	for _, row := range nodes {
		if row.Proxied > 0 {
			ov.exits[row.Name] += row.Proxied
		}
	}
	ov.nodes = nodes[:min(len(nodes), listNodes)]
	ov.nodeSpark = spark(store.DimNode, ov.nodes)
	ov.groups, err = r.st.Top(f, store.DimGroup, listNodes)
	note(err)
	ov.groupSpark = spark(store.DimGroup, ov.groups)
	if ov.quotas = r.plans(note); len(ov.quotas) > 0 {
		ov.quota = ov.quotas[0]
	}
	return ov
}

const (
	// mapDomains is how many domains the overview's treemap is given: it
	// shows apart those large enough to read.
	mapDomains = 40
	// listDomains is how many its list shows apart.
	listDomains = 9
	// sparkDomains is how many have the line of their traffic read: the
	// treemap's largest tiles show it.
	sparkDomains = 6
	// listNodes is how many nodes, and how many groups, the overview lists.
	listNodes = 5
)

// The history shows up to 53 weeks, and the 12 months.
const historyWeeks = 53

func (r request) history(note func(error)) historyData {
	today := midnight(r.now)
	monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	start := monday.AddDate(0, 0, -7*(historyWeeks-1))
	if months := time.Date(r.now.Year(), r.now.Month()-11, 1, 0, 0, 0, 0, r.now.Location()); months.Before(start) {
		start = months
	}
	points, err := r.st.Series(store.Filter{From: start, To: today.AddDate(0, 0, 1)}, false)
	note(err)
	h := historyData{start: start, days: make([]store.Totals, len(points))}
	for i, p := range points {
		h.days[i] = p.Totals
	}
	return h
}

// The table's columns, by their IDs.
const (
	colName  = "name"
	colTrend = "trend"
	colTotal = "total"
	colUp    = "up"
	colDown  = "down"
	colConns = "conns"
)

// listing is the rows the ranking shows: of the answer's, those whose
// names hold what is searched for. It is made once for an answer, a search
// and an order, as there may be thousands of rows.
type listing struct {
	made   bool
	src    []store.Row // the answer's rows it was made of
	by     store.Dim
	query  string // what was searched for, in small letters
	sort   ui.SortOrder
	found  []store.Row // by traffic, the most first
	sorted []store.Row // in the order the table's header asks for
	// What the rows found add up to.
	total   store.Amount
	proxied int64
	// The rows as the tiles of a treemap, once it is shown.
	tiles *mapData
}

// listed is the listing of what the ranking shows now.
func (a *app) listed() *listing {
	d, li := &a.data, &a.list
	query := strings.ToLower(strings.TrimSpace(a.query))
	same := len(li.src) == len(d.rows) && (len(d.rows) == 0 || &li.src[0] == &d.rows[0])
	if li.made && same && li.by == d.by && li.query == query && li.sort == a.sort {
		return li
	}
	*li = listing{made: true, src: d.rows, by: d.by, query: query, sort: a.sort, found: d.rows}
	if query != "" {
		li.found = nil
		// The name as it shows, and as the kernel has it: a group is found by
		// its emoji too.
		for _, r := range d.rows {
			if strings.Contains(strings.ToLower(displayName(d.by, r.Name)), query) || strings.Contains(strings.ToLower(r.Name), query) {
				li.found = append(li.found, r)
			}
		}
	}
	for _, r := range li.found {
		li.total = sum(li.total, r.Amount)
		li.proxied += r.Proxied
	}
	li.sorted = sortRows(d.by, li.found, a.sort)
	return li
}

// sortRows returns rows of the dimension by in the order the table's header
// asks for: names by how they show.
func sortRows(by store.Dim, from []store.Row, order ui.SortOrder) []store.Row {
	rows := append([]store.Row(nil), from...)
	less := func(i, j int) bool { return rows[i].Bytes() > rows[j].Bytes() }
	switch order.Column {
	case colName:
		less = func(i, j int) bool { return displayName(by, rows[i].Name) < displayName(by, rows[j].Name) }
	case colUp:
		less = func(i, j int) bool { return rows[i].Upload > rows[j].Upload }
	case colDown:
		less = func(i, j int) bool { return rows[i].Download > rows[j].Download }
	case colConns:
		less = func(i, j int) bool { return rows[i].Conns > rows[j].Conns }
	}
	// Numbers start with the largest, names with A; Descending is that
	// way round for numbers.
	reverse := order.Descending == (order.Column == colName)
	if order.Column == "" {
		reverse = false
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if reverse {
			return less(j, i)
		}
		return less(i, j)
	})
	return rows
}

// open looks into a name of the dimension listed.
func (a *app) open(name string) {
	a.mapExp.clear()
	a.steps = append(a.steps, step{Dim: a.by(), Name: name})
	a.byIndex, a.selected, a.query = 0, -1, ""
}

// openPath looks into the names expanded in place in the treemap, the
// outermost first: each is a choice made on the way in, as far as a
// dimension is left to list by after it. The page it shows is the names'
// own, with nothing expanded in it.
func (a *app) openPath(path []expandLevel) {
	for i := range path {
		if len(a.steps) >= len(drillDims)-1 {
			break
		}
		a.steps = append(a.steps, step{Dim: path[i].dim, Name: path[i].key})
	}
	a.mapExp.clear()
	a.byIndex, a.selected, a.query = 0, -1, ""
}

// listPath lists the names inside the deepest of path, levels expanded in
// place in the treemap: on the page of that name, as openPath opens it, by
// the dimension its tile showed them by. That is the first left to list by,
// but where the domain's one host was skipped for another.
func (a *app) listPath(path []expandLevel) {
	if len(path) == 0 {
		return
	}
	by := path[len(path)-1].subDim
	a.openPath(path)
	a.form.Rank = rankList
	for i, d := range a.dims() {
		if d == by {
			a.byIndex = i
		}
	}
}

// nextExpandDim is the first dimension left to look into below the names
// expanded in place in the treemap: the one after those chosen on the way
// in (a.steps), the one listed (a.by()), and those of frames, each the
// dimension of a tile expanded and the one that shows inside it. With no
// frames it is what shows inside a tile of the treemap itself; with frames,
// what shows inside a tile of the deepest of them.
func (a *app) nextExpandDim(frames []expandLevel) (store.Dim, bool) {
	taken := a.expandTaken(frames)
	for _, d := range drillDims {
		if !taken(d) {
			return d, true
		}
	}
	return 0, false
}

// expandTaken says of a dimension whether it is looked into already on the
// way down to the names inside frames: chosen on the way in (a.steps), the
// one listed (a.by()), or that of a tile of frames or of what shows inside
// it. A host is of one domain: no domains to tell apart in it. And a domain
// whose one host of its own name was skipped (skippedHost) has had its hosts
// looked into all the same: they are not gone back to below it.
func (a *app) expandTaken(frames []expandLevel) func(store.Dim) bool {
	by := a.by()
	return func(d store.Dim) bool {
		takes := func(x store.Dim) bool { return x == d || (x == store.DimHost && d == store.DimDomain) }
		taken := takes(by)
		for _, s := range a.steps {
			taken = taken || takes(s.Dim)
		}
		for i := range frames {
			f := &frames[i]
			taken = taken || takes(f.dim) || takes(f.subDim) || (f.skippedHost && takes(store.DimHost))
		}
		return taken
	}
}

// back returns to the n first choices.
func (a *app) back(n int) {
	if n < len(a.steps) {
		a.mapExp.clear()
		a.steps = a.steps[:n]
		a.byIndex, a.selected, a.query = 0, -1, ""
	}
}

// displayName is how a name of a dimension shows: what the kernel calls
// it, a group without the emoji it starts with (its icon shows instead), or
// what it means when the kernel has no name for it.
func displayName(d store.Dim, name string) string {
	if name != "" && d == store.DimGroup {
		_, label := groupBadge(name)
		return label
	}
	if name != "" {
		return name
	}
	switch d {
	case store.DimProcess:
		return "（未识别进程）"
	case store.DimHost, store.DimDomain:
		return "（无域名）"
	}
	return "（未知）"
}

// kindOf says how a row's traffic left, for a tag beside its name.
func kindOf(r store.Row) string {
	switch {
	case r.Bytes() == 0:
		return ""
	case r.Proxied == 0:
		return "直连"
	case r.Proxied >= r.Bytes():
		return "代理"
	}
	return "混合"
}

// proxiedMostly is whether most of a row's traffic went through a proxy:
// the node it shows in the color of is then a proxy node.
func proxiedMostly(r store.Row) bool { return 2*r.Proxied >= r.Bytes() && r.Proxied > 0 }

// rowColor is the color a row shows in: that of the node most of its
// traffic left by.
func (a *app) rowColor(l *look, r store.Row) ui.Color {
	return a.nodeColor(l, r.Node, proxiedMostly(r))
}
