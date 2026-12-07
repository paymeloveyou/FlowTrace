package store

import (
	"database/sql"
	"encoding/binary"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"flowtrace/internal/tally"
)

// Dim is something traffic is counted by.
type Dim int

const (
	DimGroup Dim = iota
	DimRule
	DimDomain
	DimHost
	DimNode
	DimProcess
	DimSource
	numDims
)

var dimColumns = [numDims]string{
	DimGroup: "grp", DimRule: "rule", DimDomain: "domain", DimHost: "host",
	DimNode: "node", DimProcess: "process", DimSource: "source",
}

// column is the traffic's column of a dimension, "" for what is none.
func column(d Dim) string {
	if d < 0 || d >= numDims {
		return ""
	}
	return dimColumns[d]
}

// Filter says which traffic a question is about.
type Filter struct {
	From, To time.Time      // from From up to To; the zero time leaves that end open
	Where    map[Dim]string // only traffic whose dimension is that name
	Kinds    []tally.Kind   // only traffic of these kinds; none means every kind
}

// The buckets of a question whose end is left open.
const (
	minBucket = math.MinInt64
	maxBucket = math.MaxInt64
)

// cond is a Filter as the database is asked: the buckets, the names by
// their numbers, the kinds a bit each. Two filters that choose the same
// traffic are one cond, by which an answer is kept.
type cond struct {
	from, to int64          // the buckets from from up to to
	has      uint8          // the dimensions that must be a name, a bit each
	where    [numDims]int64 // the numbers of those names
	kinds    uint8          // the kinds, a bit each; 0 for every kind
}

const everyKind = 1<<tally.Proxy | 1<<tally.Direct | 1<<tally.Reject | 1<<tally.Unattributed

// kindLists are the kinds of each set of them, as a statement lists them.
var kindLists = func() (lists [everyKind + 1]string) {
	for set := range lists {
		var kinds []string
		for k := range 4 {
			if set&(1<<k) != 0 {
				kinds = append(kinds, strconv.Itoa(k))
			}
		}
		lists[set] = strings.Join(kinds, ",")
	}
	return lists
}()

// compile turns a filter into what the database is asked. ok is false for
// a filter that chooses nothing, whatever the traffic: a name the database
// has never seen, or kinds that are none. Nothing is asked then.
func (s *Store) compile(f Filter) (c cond, ok bool) {
	c.from, c.to = minBucket, maxBucket
	if !f.From.IsZero() {
		c.from = f.From.Unix()
	}
	if !f.To.IsZero() {
		c.to = f.To.Unix()
	}
	for d, name := range f.Where {
		if column(d) == "" {
			return c, false
		}
		id, known := s.names.id(name)
		if !known {
			return c, false
		}
		c.has |= 1 << d
		c.where[d] = id
	}
	for _, k := range f.Kinds {
		if k <= tally.Unattributed {
			c.kinds |= 1 << k
		}
	}
	switch {
	case len(f.Kinds) > 0 && c.kinds == 0:
		return c, false
	case c.kinds == everyKind:
		c.kinds = 0
	}
	return c, true
}

// What a statement reads: the traffic by the hour, by the day, or both, or
// the days' totals, which have no resolution.
const (
	readHours  = resHour
	readDays   = resDay
	readBoth   = -1
	readTotals = -2
)

// sql writes the FROM and the WHERE of a statement over the traffic, or
// over the days' totals, either named t, and adds its arguments to args.
func (c *cond) sql(b *strings.Builder, args []any, read int) []any {
	and := " WHERE "
	add := func(text string) {
		b.WriteString(and)
		b.WriteString(text)
		and = " AND "
	}
	// The resolution is named, so that a range of buckets is a search of
	// the primary key rather than a scan of the table.
	switch read {
	case readTotals:
		b.WriteString(" FROM day_totals t")
	case readBoth:
		b.WriteString(" FROM traffic t")
		add("t.res IN (0, 1)")
	case readHours:
		b.WriteString(" FROM traffic t")
		add("t.res = 0")
	case readDays:
		b.WriteString(" FROM traffic t")
		add("t.res = 1")
	}
	if c.from != minBucket {
		add("t.bucket >= ?")
		args = append(args, c.from)
	}
	if c.to != maxBucket {
		add("t.bucket < ?")
		args = append(args, c.to)
	}
	for d := range numDims {
		if c.has&(1<<d) != 0 {
			add("t." + dimColumns[d] + " = ?")
			args = append(args, c.where[d])
		}
	}
	if c.kinds != 0 {
		add("t.kind IN (" + kindLists[c.kinds] + ")")
	}
	return args
}

// wholeDays reports whether the traffic chosen is whole local days of all
// that a source carried, or of all sources: what the days' totals hold.
func (c *cond) wholeDays() bool {
	if c.has&^(1<<DimSource) != 0 {
		return false
	}
	return (c.from == minBucket || dayStart(c.from) == c.from) && (c.to == maxBucket || dayStart(c.to) == c.to)
}

// Amount is traffic in bytes.
type Amount struct {
	Upload, Download int64
	Conns            int64
}

// Bytes is both directions together.
func (a Amount) Bytes() int64 { return a.Upload + a.Download }

func (a *Amount) add(b Amount) {
	a.Upload += b.Upload
	a.Download += b.Download
	a.Conns += b.Conns
}

// Totals is traffic by how it left.
type Totals struct {
	Proxy, Direct, Reject, Unattributed Amount
}

// All is every kind together.
func (t Totals) All() Amount {
	var a Amount
	for _, k := range []Amount{t.Proxy, t.Direct, t.Reject, t.Unattributed} {
		a.add(k)
	}
	return a
}

func (t *Totals) of(kind tally.Kind) *Amount {
	switch kind {
	case tally.Direct:
		return &t.Direct
	case tally.Reject:
		return &t.Reject
	case tally.Unattributed:
		return &t.Unattributed
	}
	return &t.Proxy
}

func (t *Totals) add(b Totals) {
	t.Proxy.add(b.Proxy)
	t.Direct.add(b.Direct)
	t.Reject.add(b.Reject)
	t.Unattributed.add(b.Unattributed)
}

// Totals sums the traffic a filter chooses.
func (s *Store) Totals(f Filter) (Totals, error) {
	c, ok := s.compile(f)
	if !ok {
		return Totals{}, nil
	}
	return s.totals(c)
}

// totals sums the traffic chosen, from what is kept of it when it is.
func (s *Store) totals(c cond) (Totals, error) {
	k := cacheKey{op: opTotals, c: c}
	v, tk, ok := s.recall(k)
	if ok {
		return v.(Totals), nil
	}
	var t Totals
	var err error
	// What is before today is kept apart: it is most of the rows, and stays
	// while today's traffic comes in.
	sum := func(_ int64, kind tally.Kind, a Amount) { t.of(kind).add(a) }
	if past, rest, split := s.split(c); split {
		if t, err = s.totals(past); err == nil {
			err = s.readBuckets(&rest, rest.wholeDays(), false, sum)
		}
	} else {
		err = s.readBuckets(&c, c.wholeDays(), false, sum)
	}
	if err != nil {
		return Totals{}, err
	}
	s.keep(k, tk, t, sizeTotals)
	return t, nil
}

// bucketSums is what readBuckets reads of each bucket: its traffic by
// source and kind, which is the order the rows are kept in, so that the
// database sums them as it reads them and sorts nothing.
const bucketSums = `SELECT t.bucket, t.kind, SUM(t.upload), SUM(t.download), SUM(t.conns)`

// readBuckets reads the traffic chosen, summed by bucket and kind: from the
// days' totals when byDay, which holds whole local days of all a source
// carried, else from the traffic. A bucket and a kind may be told more than
// once, a source at a time. each is whether the buckets matter: when only
// the kinds do, the days' totals are summed by kind alone.
func (s *Store) readBuckets(c *cond, byDay, each bool, fn func(bucket int64, kind tally.Kind, a Amount)) error {
	var b strings.Builder
	var args []any
	var rows *sql.Rows
	var err error
	switch {
	case byDay && !each:
		b.WriteString(`SELECT 0, t.kind, SUM(t.upload), SUM(t.download), SUM(t.conns)`)
		args = c.sql(&b, args, readTotals)
		b.WriteString(" GROUP BY t.kind")
	case byDay:
		b.WriteString(bucketSums)
		args = c.sql(&b, args, readTotals)
		b.WriteString(" GROUP BY t.bucket, t.source, t.kind")
	default:
		// The hours and the days apart: each is in the order of its buckets.
		for i, read := range []int{readHours, readDays} {
			if i > 0 {
				b.WriteString(" UNION ALL ")
			}
			b.WriteString("SELECT * FROM (")
			b.WriteString(bucketSums)
			args = c.sql(&b, args, read)
			b.WriteString(" GROUP BY t.bucket, t.source, t.kind)")
		}
	}
	if byDay {
		// A few rows, asked for again and again: the statement is kept
		// compiled, as compiling it takes longer than running it.
		rows, err = s.query(b.String(), args...)
	} else {
		rows, err = s.db.Query(b.String(), args...)
	}
	if err != nil {
		return err
	}
	defer rows.Close()
	var bucket int64
	var kind int
	var a Amount
	for rows.Next() {
		if err := rows.Scan(&bucket, &kind, &a.Upload, &a.Download, &a.Conns); err != nil {
			return err
		}
		fn(bucket, tally.Kind(kind), a)
	}
	return rows.Err()
}

// Row is the traffic of one name of a dimension.
type Row struct {
	Name string
	Amount
	Proxied int64 // the bytes of it that went through a proxy
	// Node is the node most of it left by: the proxy node that carried the
	// most of what was proxied when most of it was, and else the node that
	// carried the most of the rest, which is DIRECT but for what a rule
	// dropped. A node is its own.
	Node string
	// ProxyNode is the proxy node that carried the most of what was proxied
	// of it, "" when nothing was: the node of that part of it, where it left
	// both ways.
	ProxyNode string
}

// exits tells which node carried the most of something. What was proxied
// and what was not are told apart, as the node most of it left by is one of
// the kind most of it was.
type exits struct {
	proxy, rest         string
	proxyMost, restMost int64
}

// add counts what a node carried: proxied bytes through a proxy, and other
// bytes not.
func (e *exits) add(node string, proxied, other int64) {
	if proxied > 0 && (proxied > e.proxyMost || proxied == e.proxyMost && node < e.proxy) {
		e.proxy, e.proxyMost = node, proxied
	}
	if other > 0 && (other > e.restMost || other == e.restMost && node < e.rest) {
		e.rest, e.restMost = node, other
	}
}

// node is the node most of bytes left by, proxied of them through a proxy.
func (e *exits) node(bytes, proxied int64) string {
	if proxied > 0 && 2*proxied >= bytes {
		return e.proxy
	}
	if e.restMost > 0 {
		return e.rest
	}
	return e.proxy
}

// groupSum is the traffic of the rows that have the same names in up to
// three dimensions, by the numbers of those names.
type groupSum struct {
	k [3]int64
	Amount
	proxied int64 // the bytes of it that went through a proxy
}

// sums is the traffic chosen, summed by the names of some dimensions. Of
// traffic that reaches from before today into it, what is before today is
// kept, and today's is read and added to it: a view of many days that is
// read again every few seconds reads today alone. What it returns is not
// the caller's to change.
func (s *Store) sums(c cond, by []Dim) ([]groupSum, error) {
	past, rest, ok := s.split(c)
	if !ok {
		return s.readSums(c, by)
	}
	k := cacheKey{op: opSums, c: past}
	for _, d := range by {
		k.x = k.x<<4 | int64(d+1)
	}
	var before []groupSum
	if v, tk, hit := s.recall(k); hit {
		before = v.([]groupSum)
	} else {
		var err error
		if before, err = s.readSums(past, by); err != nil {
			return nil, err
		}
		s.keep(k, tk, before, len(before)*sizeSum)
	}
	today, err := s.readSums(rest, by)
	if err != nil {
		return nil, err
	}
	switch {
	case len(today) == 0:
		return before, nil
	case len(before) == 0:
		return today, nil
	}
	// Today's, added to the same names before today, or after them.
	at := make(map[[3]int64]int32, len(today))
	for i := range today {
		at[today[i].k] = int32(i)
	}
	out := make([]groupSum, len(before), len(before)+len(today))
	copy(out, before)
	added := make([]bool, len(today))
	for i := range out {
		if j, ok := at[out[i].k]; ok {
			out[i].Amount.add(today[j].Amount)
			out[i].proxied += today[j].proxied
			added[j] = true
		}
	}
	for j := range today {
		if !added[j] {
			out = append(out, today[j])
		}
	}
	return out, nil
}

// readSums reads the traffic chosen, summed by the names of some
// dimensions. Only numbers are read, no name is looked up for a row, and
// the rows are summed here as they come: the database would sort them all
// by those names first, which takes longer than reading them.
func (s *Store) readSums(c cond, by []Dim) ([]groupSum, error) {
	var b strings.Builder
	b.WriteString("SELECT ")
	for _, d := range by {
		b.WriteString("t." + dimColumns[d] + ", ")
	}
	b.WriteString("t.kind, t.upload, t.download, t.conns")
	args := c.sql(&b, nil, readBoth)
	rows, err := s.db.Query(b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var key [3]int64
	var kind int
	var a Amount
	dest := make([]any, 0, len(by)+4)
	for i := range by {
		dest = append(dest, &key[i])
	}
	dest = append(dest, &kind, &a.Upload, &a.Download, &a.Conns)
	var out []groupSum
	at := map[[3]int64]int32{}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		i, seen := at[key]
		if !seen {
			i = int32(len(out))
			at[key] = i
			out = append(out, groupSum{k: key})
		}
		g := &out[i]
		g.Amount.add(a)
		if tally.Kind(kind) == tally.Proxy {
			g.proxied += a.Bytes()
		}
	}
	return out, rows.Err()
}

// Top lists the names of a dimension with the most traffic, the most
// first: up to limit of them, or all with a limit of 0. Traffic booked to
// no one has no name in any dimension, and is left out unless the filter
// asks for its kind. Each row names the node most of it left by, which the
// traffic as it was always kept says: nothing more is kept for it.
func (s *Store) Top(f Filter, by Dim, limit int) ([]Row, error) {
	if len(f.Kinds) == 0 {
		f.Kinds = []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}
	}
	c, ok := s.compile(f)
	if !ok || column(by) == "" {
		if by == DimNode {
			return nil, nil
		}
		return []Row{}, nil
	}
	k := cacheKey{op: opTop, c: c, x: int64(by), y: int64(limit)}
	v, tk, ok := s.recall(k)
	if ok {
		return slices.Clone(v.([]Row)), nil
	}
	out, err := s.top(c, by, limit)
	if err != nil {
		return nil, err
	}
	s.keep(k, tk, out, len(out)*sizeRow)
	return slices.Clone(out), nil
}

func (s *Store) top(c cond, by Dim, limit int) ([]Row, error) {
	// By the name and the node, in one pass: the names are summed here, each
	// with the node that carried the most of it. A node is its own.
	dims := []Dim{by, DimNode}
	if by == DimNode {
		dims = dims[:1]
	}
	sums, err := s.sums(c, dims)
	if err != nil {
		return nil, err
	}
	type sum struct {
		Row
		exits
	}
	rows := make([]sum, 0, 64)
	at := make(map[int64]int32, 64)
	for i := range sums {
		g := &sums[i]
		node := ""
		if by != DimNode {
			var known bool
			if node, known = s.nameOf(g.k[1]); !known {
				continue
			}
		}
		j, seen := at[g.k[0]]
		if !seen {
			name, known := s.nameOf(g.k[0])
			if !known {
				continue
			}
			j = int32(len(rows))
			at[g.k[0]] = j
			rows = append(rows, sum{Row: Row{Name: name}})
		}
		r := &rows[j]
		r.Amount.add(g.Amount)
		r.Proxied += g.proxied
		r.exits.add(node, g.proxied, g.Bytes()-g.proxied)
	}
	sort.Slice(rows, func(i, j int) bool {
		if a, b := rows[i].Bytes(), rows[j].Bytes(); a != b {
			return a > b
		}
		return rows[i].Name < rows[j].Name
	})
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	if by == DimNode && len(rows) == 0 {
		return nil, nil
	}
	out := make([]Row, len(rows))
	for i := range rows {
		r := &rows[i]
		if by == DimNode {
			r.Node = r.Name
			if r.Proxied > 0 {
				r.ProxyNode = r.Name
			}
		} else {
			r.Node, r.ProxyNode = r.exits.node(r.Bytes(), r.Proxied), r.exits.proxy
		}
		out[i] = r.Row
	}
	return out, nil
}

// Point is the traffic of one step of a series.
type Point struct {
	Start time.Time
	Totals
}

// gridKey tells the steps of one series from those of another: from when
// up to when, by the hour or by the day, and the day of which place.
type gridKey struct {
	from, to     int64
	fromNs, toNs int32
	loc          *time.Location
	hourly       bool
}

func gridOf(f Filter, hourly bool) gridKey {
	return gridKey{f.From.Unix(), f.To.Unix(), int32(f.From.Nanosecond()), int32(f.To.Nanosecond()),
		f.From.Location(), hourly}
}

// steps are the steps of a series from a filter's From up to its To.
type steps struct {
	starts []time.Time
	// bounds are the Unix times the steps start at, and the one the last
	// ends at: a bucket is of the step it lies in.
	bounds []int64
	// width is how long every step is, in seconds, when they are all as
	// long: all but the days of a range in which the clocks change.
	width int64
	// days is whether the steps are the local days of this computer, as the
	// days' totals are.
	days bool
}

func stepsOf(f Filter, hourly bool) steps {
	loc := f.From.Location()
	next := func(t time.Time) time.Time {
		if hourly {
			return t.Add(time.Hour)
		}
		return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
	}
	t := f.From.Truncate(time.Hour)
	if !hourly {
		t = time.Date(f.From.Year(), f.From.Month(), f.From.Day(), 0, 0, 0, 0, loc)
	}
	var st steps
	if !t.Before(f.To) {
		return st
	}
	step := 24 * time.Hour
	if hourly {
		step = time.Hour
	}
	n := int(min(f.To.Sub(t)/step, 4096)) + 2
	st.starts = make([]time.Time, 0, n)
	st.bounds = make([]int64, 0, n+1)
	for ; t.Before(f.To); t = next(t) {
		st.starts = append(st.starts, t)
		st.bounds = append(st.bounds, t.Unix())
	}
	st.bounds = append(st.bounds, t.Unix())
	st.width = st.bounds[1] - st.bounds[0]
	for i := 2; i < len(st.bounds); i++ {
		if st.bounds[i]-st.bounds[i-1] != st.width {
			st.width = 0
			break
		}
	}
	st.days = !hourly && loc == time.Local
	return st
}

// index is the step a bucket lies in, -1 when it lies in none. It looks no
// date up: a series of a month by the hour is of tens of thousands of rows.
func (st *steps) index(bucket int64) int {
	b := st.bounds
	if len(b) == 0 || bucket < b[0] || bucket >= b[len(b)-1] {
		return -1
	}
	if st.width > 0 {
		return int((bucket - b[0]) / st.width)
	}
	// The last step that starts at the bucket or before it.
	lo, hi := 0, len(b)-1
	for hi-lo > 1 {
		if mid := int(uint(lo+hi) >> 1); b[mid] <= bucket {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo
}

// Series is the traffic a filter chooses, step by step from From up to To,
// which must both be set: by the hour when hourly, else by the local day.
// Steps without traffic are there too, empty. Traffic old enough to be
// kept per day shows in hourly steps at the hour its day starts.
func (s *Store) Series(f Filter, hourly bool) ([]Point, error) {
	c, ok := s.compile(f)
	if !ok {
		st := stepsOf(f, hourly)
		return pointsOf(&st, nil), nil
	}
	k := cacheKey{op: opSeries, c: c, grid: gridOf(f, hourly)}
	v, tk, ok := s.recall(k)
	if ok {
		return slices.Clone(v.([]Point)), nil
	}
	st := stepsOf(f, hourly)
	totals, err := s.stepTotals(c, &st, k.grid)
	if err != nil {
		return nil, err
	}
	points := pointsOf(&st, totals)
	s.keep(k, tk, points, len(points)*sizePoint)
	return slices.Clone(points), nil
}

func pointsOf(st *steps, totals []Totals) []Point {
	points := make([]Point, len(st.starts))
	for i, t := range st.starts {
		points[i].Start = t
		if i < len(totals) {
			points[i].Totals = totals[i]
		}
	}
	return points
}

// stepTotals is the traffic chosen, step by step. What is before today is
// kept, and today's read and added to it.
func (s *Store) stepTotals(c cond, st *steps, grid gridKey) ([]Totals, error) {
	out := make([]Totals, len(st.starts))
	if len(out) == 0 {
		return out, nil
	}
	past, rest, ok := s.split(c)
	if !ok {
		return out, s.readSteps(out, &c, st)
	}
	k := cacheKey{op: opSeriesPast, c: past, grid: grid}
	if v, tk, hit := s.recall(k); hit {
		copy(out, v.([]Totals))
	} else {
		before := make([]Totals, len(out))
		if err := s.readSteps(before, &past, st); err != nil {
			return nil, err
		}
		s.keep(k, tk, before, len(before)*sizeTotals)
		copy(out, before)
	}
	return out, s.readSteps(out, &rest, st)
}

// readSteps adds the traffic chosen to the steps it lies in: read from the
// days' totals when it is whole days of local days, else from the traffic.
func (s *Store) readSteps(out []Totals, c *cond, st *steps) error {
	return s.readBuckets(c, st.days && c.wholeDays(), true, func(bucket int64, kind tally.Kind, a Amount) {
		if i := st.index(bucket); i >= 0 && i < len(out) {
			out[i].of(kind).add(a)
		}
	})
}

// SeriesOf is the traffic of some names of a dimension, step by step as
// Series has it: bytes both ways together, by name, a name the filter
// gives no traffic to all zeros. Traffic booked to no one is left out,
// as Top leaves it out.
func (s *Store) SeriesOf(f Filter, by Dim, names []string, hourly bool) (map[string][]int64, error) {
	out := make(map[string][]int64, len(names))
	if len(names) == 0 {
		return out, nil
	}
	if len(f.Kinds) == 0 {
		f.Kinds = []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}
	}
	c, possible := s.compile(f)
	// The names the database knows, by their numbers: each has a line of
	// the cells, in the order they were first asked for. A name it has never
	// seen has no traffic, and is not asked for.
	var ids []int64
	var line map[int64]int32
	if possible && column(by) != "" {
		line = make(map[int64]int32, len(names))
		for _, name := range names {
			if id, known := s.names.id(name); known {
				if _, seen := line[id]; !seen {
					line[id] = int32(len(ids))
					ids = append(ids, id)
				}
			}
		}
	}
	var cells []int64 // a line of steps for each of ids
	n := 0            // how many steps there are
	if len(ids) == 0 {
		st := stepsOf(f, hourly)
		n = len(st.starts)
	} else {
		key := make([]byte, 0, 8*len(ids))
		for _, id := range ids {
			key = binary.LittleEndian.AppendUint64(key, uint64(id))
		}
		k := cacheKey{op: opSeriesOf, c: c, grid: gridOf(f, hourly), x: int64(by), ids: string(key)}
		if v, tk, hit := s.recall(k); hit {
			cells = v.([]int64)
		} else {
			st := stepsOf(f, hourly)
			var err error
			if cells, err = s.nameSteps(c, &st, k, ids, line); err != nil {
				return nil, err
			}
			s.keep(k, tk, cells, 8*len(cells))
		}
		n = len(cells) / len(ids)
	}
	// The lines are the caller's: of one block, each its own part of it.
	block := make([]int64, len(names)*n)
	for i, name := range names {
		mine := block[i*n : (i+1)*n : (i+1)*n]
		if id, known := s.names.id(name); known && len(ids) > 0 {
			if at, ok := line[id]; ok {
				copy(mine, cells[int(at)*n:(int(at)+1)*n])
			}
		}
		out[name] = mine
	}
	return out, nil
}

// nameSteps is the traffic chosen of the names with the numbers ids, step
// by step: a line of steps for each, one after another. What is before
// today is kept, and today's read and added to it. k is the question the
// whole of it answers.
func (s *Store) nameSteps(c cond, st *steps, k cacheKey, ids []int64, line map[int64]int32) ([]int64, error) {
	by := Dim(k.x)
	out := make([]int64, len(ids)*len(st.starts))
	if len(out) == 0 {
		return out, nil
	}
	past, rest, ok := s.split(c)
	if !ok {
		return out, s.readNameSteps(out, &c, st, by, ids, line)
	}
	k.op, k.c = opSeriesOfPast, past
	if v, tk, hit := s.recall(k); hit {
		copy(out, v.([]int64))
	} else {
		before := make([]int64, len(out))
		if err := s.readNameSteps(before, &past, st, by, ids, line); err != nil {
			return nil, err
		}
		s.keep(k, tk, before, 8*len(before))
		copy(out, before)
	}
	return out, s.readNameSteps(out, &rest, st, by, ids, line)
}

// readNameSteps adds the traffic chosen of the names with the numbers ids
// to their lines of steps.
func (s *Store) readNameSteps(out []int64, c *cond, st *steps, by Dim, ids []int64, line map[int64]int32) error {
	col := "t." + dimColumns[by]
	var b strings.Builder
	b.WriteString("SELECT " + col + ", t.bucket, t.upload + t.download")
	args := c.sql(&b, nil, readBoth)
	// The names by their numbers, written out: they are numbers, and a
	// statement takes only so many arguments.
	b.WriteString(" AND " + col + " IN (")
	var num [20]byte
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(strconv.AppendInt(num[:0], id, 10))
	}
	b.WriteByte(')')
	rows, err := s.db.Query(b.String(), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	// The rows are summed here as they come, as readSums sums its own. They
	// come in the order of their buckets, so that most are of the step the
	// one before was of.
	n := len(st.starts)
	step, from, to := -1, int64(0), int64(0)
	var id, bucket, bytes int64
	for rows.Next() {
		if err := rows.Scan(&id, &bucket, &bytes); err != nil {
			return err
		}
		if bucket < from || bucket >= to {
			if step = st.index(bucket); step < 0 || step >= n {
				step, from, to = -1, 0, 0
				continue
			}
			from, to = st.bounds[step], st.bounds[step+1]
		}
		if l, ok := line[id]; ok {
			out[int(l)*n+step] += bytes
		}
	}
	return rows.Err()
}

// Link is the traffic that went by a name of one dimension and a name of
// another: a policy group and the node it chose.
type Link struct {
	From, To string
	Amount
	Proxied int64 // the bytes of it that went through a proxy
	// Node is the node most of it left by, as a Row's is, and ProxyNode the
	// proxy node that carried the most of what was proxied of it.
	Node, ProxyNode string
}

// Links sums traffic by pairs of names of two dimensions, the most first:
// up to limit of them, or all with a limit of 0. Traffic booked to no one
// is left out, as Top leaves it out.
func (s *Store) Links(f Filter, from, to Dim, limit int) ([]Link, error) {
	if len(f.Kinds) == 0 {
		f.Kinds = []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}
	}
	c, ok := s.compile(f)
	if !ok || column(from) == "" || column(to) == "" {
		return []Link{}, nil
	}
	k := cacheKey{op: opLinks, c: c, x: int64(from)<<8 | int64(to), y: int64(limit)}
	v, tk, ok := s.recall(k)
	if ok {
		return slices.Clone(v.([]Link)), nil
	}
	out, err := s.links(c, from, to, limit)
	if err != nil {
		return nil, err
	}
	s.keep(k, tk, out, len(out)*sizeLink)
	return slices.Clone(out), nil
}

func (s *Store) links(c cond, from, to Dim, limit int) ([]Link, error) {
	// By the node as well, which one of the two may be.
	sums, err := s.sums(c, []Dim{from, to, DimNode})
	if err != nil {
		return nil, err
	}
	type sum struct {
		Link
		exits
	}
	links := make([]sum, 0, 64)
	at := make(map[[2]int64]int32, 64)
	for i := range sums {
		g := &sums[i]
		node, known := s.nameOf(g.k[2])
		if !known {
			continue
		}
		key := [2]int64{g.k[0], g.k[1]}
		j, seen := at[key]
		if !seen {
			a, knownA := s.nameOf(g.k[0])
			b, knownB := s.nameOf(g.k[1])
			if !knownA || !knownB {
				continue
			}
			j = int32(len(links))
			at[key] = j
			links = append(links, sum{Link: Link{From: a, To: b}})
		}
		r := &links[j]
		r.Amount.add(g.Amount)
		r.Proxied += g.proxied
		r.exits.add(node, g.proxied, g.Bytes()-g.proxied)
	}
	sort.Slice(links, func(i, j int) bool {
		x, y := &links[i], &links[j]
		switch {
		case x.Bytes() != y.Bytes():
			return x.Bytes() > y.Bytes()
		case x.From != y.From:
			return x.From < y.From
		}
		return x.To < y.To
	})
	if limit > 0 && len(links) > limit {
		links = links[:limit]
	}
	out := make([]Link, len(links))
	for i := range links {
		r := &links[i]
		r.Node, r.ProxyNode = r.exits.node(r.Bytes(), r.Proxied), r.exits.proxy
		out[i] = r.Link
	}
	return out, nil
}
