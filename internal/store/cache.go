package store

import (
	"database/sql"
	"slices"
	"sync"
	"time"
	"unsafe"
)

// The answers kept: no more of them than maxEntries, none larger than
// maxEntryBytes, and together no more than maxCacheBytes.
const (
	maxEntries    = 64
	maxEntryBytes = 1 << 20
	maxCacheBytes = 4 << 20
)

// What a kept answer is of.
const (
	opTotals = iota + 1
	opSeries
	opSeriesPast
	opTop
	opLinks
	opSums
	opSeriesOf
	opSeriesOfPast
)

// cacheKey is a question: what is asked, of which traffic, and with what
// else the answer depends on.
type cacheKey struct {
	op   uint8
	c    cond
	grid gridKey
	x, y int64  // a dimension or two, a limit
	ids  string // the numbers of the names a SeriesOf is of
}

type cacheEntry struct {
	val  any
	size int
	// past is whether the answer is of days before today alone: it then
	// stands until one of those days is written to (gen is of pastGen), and
	// else until the next write (gen is of gen).
	past bool
	gen  uint64
	used uint64 // when it was last asked for, by tick
}

// ticket is what an answer read from the database is kept by: whether it
// is of the past alone, and the count of writes it was read at. An answer
// read while a write came in is not kept: it may lack the write.
type ticket struct {
	past bool
	gen  uint64
}

// queryCache is what the store remembers of the traffic between writes.
//
// A write to today leaves every day before it as it was, and most of what
// is asked is of many days of which today is the last. So the writes are
// counted twice: gen counts them all, and pastGen those to a day before
// today (as the hours of yesterday written just after midnight) and the
// summing of hours into days. An answer of days before today alone is kept
// by pastGen, and stays while today's traffic comes in; an answer that
// reaches into today is kept by gen, for as long as nothing is written,
// and its part before today is kept apart, by pastGen, to be added to
// today's the next time.
type queryCache struct {
	mu      sync.Mutex
	gen     uint64
	pastGen uint64
	// pastLine is when today started, the last time something was asked: the
	// days before it are the past. It never goes back, so that what is kept
	// by pastGen stays right if the clock does.
	pastLine int64
	// today is the day pastLine was read from the clock for.
	today daySpan
	// landing is set while a write is on its way into the database, from just
	// before it is in until it is counted. An answer read then may have the
	// write or lack it, so none is kept, and none kept is given: what was
	// kept is from before the write, and one who was just told of the write
	// would be told of less.
	landing bool
	entries map[cacheKey]*cacheEntry
	bytes   int
	tick    uint64

	// The time of the first traffic, once read.
	first               int64
	hasFirst, spanKnown bool
	// The sources with traffic, in the order of their names, once read.
	sources      []string
	sourceIDs    map[int64]struct{}
	sourcesKnown bool
}

// line is when today started. The cache's lock is held.
func (c *queryCache) line(now time.Time) int64 {
	if at := now.Unix(); at < c.today.from || at >= c.today.to {
		c.today = daySpan{dayStart(at), dayEnd(at)}
	}
	c.pastLine = max(c.pastLine, c.today.from)
	return c.pastLine
}

// recall is the answer kept to a question, when there is one that still
// stands, and the ticket to keep one by when there is none.
func (s *Store) recall(k cacheKey) (val any, t ticket, ok bool) {
	c := &s.cache
	now := s.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	t.past = k.c.to <= c.line(now)
	t.gen = c.gen
	if t.past {
		t.gen = c.pastGen
	}
	if e := c.entries[k]; e != nil && !c.landing && e.past == t.past && e.gen == t.gen {
		c.tick++
		e.used = c.tick
		return e.val, t, true
	}
	return nil, t, false
}

// keep remembers the answer to a question, read from the database with a
// ticket. val is not changed after: whoever asked gets a copy.
func (s *Store) keep(k cacheKey, t ticket, val any, size int) {
	if size > maxEntryBytes {
		return
	}
	c := &s.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	// Unless a write came in meanwhile, which what was read may lack.
	if c.landing || (t.past && t.gen != c.pastGen) || (!t.past && t.gen != c.gen) {
		return
	}
	if old := c.entries[k]; old != nil {
		c.bytes -= old.size
		delete(c.entries, k)
	}
	// Room for it: the answers no longer asked for go first.
	for len(c.entries) >= maxEntries || (c.bytes+size > maxCacheBytes && len(c.entries) > 0) {
		var oldest cacheKey
		least := ^uint64(0)
		for key, e := range c.entries {
			if e.used < least {
				oldest, least = key, e.used
			}
		}
		c.bytes -= c.entries[oldest].size
		delete(c.entries, oldest)
	}
	if c.entries == nil {
		c.entries = map[cacheKey]*cacheEntry{}
	}
	c.tick++
	c.entries[k] = &cacheEntry{val: val, size: size, past: t.past, gen: t.gen, used: c.tick}
	c.bytes += size
}

// split divides the traffic of a question that reaches from before today
// into it: what is before today, which stays as it is while today's traffic
// comes in, and the rest.
func (s *Store) split(c cond) (past, rest cond, ok bool) {
	now := s.now()
	s.cache.mu.Lock()
	line := s.cache.line(now)
	s.cache.mu.Unlock()
	if c.from >= line || c.to <= line {
		return c, c, false
	}
	past, rest = c, c
	past.to, rest.from = line, line
	return past, rest, true
}

// lands tells that a write is about to be in the database. wrote, compacted
// or failed follows.
func (c *queryCache) lands() {
	c.mu.Lock()
	c.landing = true
	c.mu.Unlock()
}

// failed counts a write that may or may not be in the database, as the
// database could not say: every answer kept is forgotten.
func (c *queryCache) failed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.landing = false
	c.gen++
	c.pastGen++
	clear(c.entries)
	c.bytes = 0
	c.spanKnown, c.sourcesKnown = false, false
}

// wrote counts a write: of traffic from the hour first on, by a source. The
// answers it may have changed are forgotten.
func (c *queryCache) wrote(first, source int64, name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.landing = false
	c.gen++
	past := first < c.pastLine
	if past {
		c.pastGen++
	}
	for k, e := range c.entries {
		if past || !e.past {
			c.bytes -= e.size
			delete(c.entries, k)
		}
	}
	if c.spanKnown && (!c.hasFirst || first < c.first) {
		c.first, c.hasFirst = first, true
	}
	if c.sourcesKnown {
		if _, seen := c.sourceIDs[source]; !seen {
			c.sourceIDs[source] = struct{}{}
			at, _ := slices.BinarySearch(c.sources, name)
			c.sources = slices.Insert(c.sources, at, name)
		}
	}
}

// compacted counts the summing of hours into days: the sums stay, but the
// hours of those days are gone, and the first of them with them.
func (c *queryCache) compacted() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.landing = false
	c.gen++
	c.pastGen++
	clear(c.entries)
	c.bytes = 0
	c.spanKnown = false
}

// drop forgets the answers kept. The time of the first traffic and the
// sources stay: they are a few words.
func (c *queryCache) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.bytes = 0
}

// Span is the time of the first traffic kept, and whether there is any.
func (s *Store) Span() (first time.Time, ok bool, err error) {
	c := &s.cache
	c.mu.Lock()
	if c.spanKnown {
		at, has := c.first, c.hasFirst
		c.mu.Unlock()
		if !has {
			return time.Time{}, false, nil
		}
		return time.Unix(at, 0), true, nil
	}
	gen := c.gen
	c.mu.Unlock()

	// The first hour and the first day apart, each the first row of its
	// kind: the first bucket of them all is found only by reading them all.
	var min sql.NullInt64
	err = s.db.QueryRow(`SELECT MIN(b) FROM (
		SELECT MIN(bucket) AS b FROM traffic WHERE res = 0
		UNION ALL
		SELECT MIN(bucket) AS b FROM traffic WHERE res = 1)`).Scan(&min)
	if err != nil {
		return time.Time{}, false, err
	}
	c.mu.Lock()
	// Unless a write came in meanwhile, which what was read may lack.
	if c.gen == gen {
		c.first, c.hasFirst, c.spanKnown = min.Int64, min.Valid, true
	}
	c.mu.Unlock()
	if !min.Valid {
		return time.Time{}, false, nil
	}
	return time.Unix(min.Int64, 0), true, nil
}

// Sources lists the sources that have traffic.
func (s *Store) Sources() ([]string, error) {
	c := &s.cache
	c.mu.Lock()
	if c.sourcesKnown {
		out := slices.Clone(c.sources)
		c.mu.Unlock()
		return out, nil
	}
	gen := c.gen
	c.mu.Unlock()

	// The days' totals name every source the traffic does, in far fewer
	// rows.
	rows, err := s.db.Query(`SELECT DISTINCT source FROM day_totals`)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	seen := make(map[int64]struct{}, len(ids))
	var names []string
	for _, id := range ids {
		if name, ok := s.nameOf(id); ok {
			seen[id] = struct{}{}
			names = append(names, name)
		}
	}
	slices.Sort(names)
	c.mu.Lock()
	if c.gen == gen {
		c.sources, c.sourceIDs, c.sourcesKnown = names, seen, true
	}
	c.mu.Unlock()
	return slices.Clone(names), nil
}

// stmtCache is the statements of the questions asked again and again of a
// few rows, as today's total: compiled once, as compiling one takes longer
// than running it. A question that reads thousands of rows is compiled each
// time, which is nothing beside reading them.
type stmtCache struct {
	mu    sync.Mutex
	stmts map[string]*sql.Stmt
}

// maxStmts is how many statements are kept. They are of a few forms; past
// that many, a statement is compiled each time rather than another dropped,
// which a question may be running.
const maxStmts = 32

// query runs a statement of a form asked for again and again.
func (s *Store) query(text string, args ...any) (*sql.Rows, error) {
	sc := &s.stmts
	sc.mu.Lock()
	st := sc.stmts[text]
	if st == nil && len(sc.stmts) < maxStmts {
		if prepared, err := s.db.Prepare(text); err == nil {
			if sc.stmts == nil {
				sc.stmts = map[string]*sql.Stmt{}
			}
			sc.stmts[text] = prepared
			st = prepared
		}
	}
	sc.mu.Unlock()
	if st == nil {
		return s.db.Query(text, args...)
	}
	return st.Query(args...)
}

func (sc *stmtCache) close() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, st := range sc.stmts {
		st.Close()
	}
	sc.stmts = nil
}

// The sizes of what is kept, a value each.
const (
	sizeTotals = int(unsafe.Sizeof(Totals{}))
	sizePoint  = int(unsafe.Sizeof(Point{}))
	sizeRow    = int(unsafe.Sizeof(Row{}))
	sizeLink   = int(unsafe.Sizeof(Link{}))
	sizeSum    = int(unsafe.Sizeof(groupSum{}))
)
