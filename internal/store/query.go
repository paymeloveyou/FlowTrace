package store

import (
	"database/sql"
	"sort"
	"strings"
	"time"

	"flowtally/internal/tally"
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
)

var dimColumn = map[Dim]string{
	DimGroup: "grp", DimRule: "rule", DimDomain: "domain", DimHost: "host",
	DimNode: "node", DimProcess: "process", DimSource: "source",
}

// Filter says which traffic a question is about.
type Filter struct {
	From, To time.Time      // from From up to To; the zero time leaves that end open
	Where    map[Dim]string // only traffic whose dimension is that name
	Kinds    []tally.Kind   // only traffic of these kinds; none means every kind
}

func (f Filter) sql() (where string, args []any) {
	// Both resolutions, named, so that a range of buckets is a search of
	// the primary key rather than a scan of the table.
	conds := []string{"t.res IN (0, 1)"}
	if !f.From.IsZero() {
		conds = append(conds, "t.bucket >= ?")
		args = append(args, f.From.Unix())
	}
	if !f.To.IsZero() {
		conds = append(conds, "t.bucket < ?")
		args = append(args, f.To.Unix())
	}
	// In the order of the dimensions, so that a question has one text.
	dims := make([]Dim, 0, len(f.Where))
	for d := range f.Where {
		dims = append(dims, d)
	}
	sort.Slice(dims, func(i, j int) bool { return dims[i] < dims[j] })
	for _, d := range dims {
		// A name the database has never seen matches nothing.
		conds = append(conds, "t."+dimColumn[d]+" = COALESCE((SELECT id FROM names WHERE name = ?), -1)")
		args = append(args, f.Where[d])
	}
	if len(f.Kinds) > 0 {
		marks := make([]string, len(f.Kinds))
		for i, k := range f.Kinds {
			marks[i] = "?"
			args = append(args, int(k))
		}
		conds = append(conds, "t.kind IN ("+strings.Join(marks, ",")+")")
	}
	return strings.Join(conds, " AND "), args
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

// Totals sums the traffic a filter chooses.
func (s *Store) Totals(f Filter) (Totals, error) {
	var t Totals
	where, args := f.sql()
	rows, err := s.db.Query(`SELECT t.kind, SUM(t.upload), SUM(t.download), SUM(t.conns)
		FROM traffic t WHERE `+where+` GROUP BY t.kind`, args...)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind int
		var a Amount
		if err := rows.Scan(&kind, &a.Upload, &a.Download, &a.Conns); err != nil {
			return t, err
		}
		t.of(tally.Kind(kind)).add(a)
	}
	return t, rows.Err()
}

// Row is the traffic of one name of a dimension.
type Row struct {
	Name string
	Amount
	Proxied int64 // the bytes of it that went through a proxy
}

// Top lists the names of a dimension with the most traffic, the most
// first: up to limit of them, or all with a limit of 0. Traffic booked to
// no one has no name in any dimension, and is left out unless the filter
// asks for its kind.
func (s *Store) Top(f Filter, by Dim, limit int) ([]Row, error) {
	if len(f.Kinds) == 0 {
		f.Kinds = []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}
	}
	where, args := f.sql()
	col := "t." + dimColumn[by]
	q := `SELECT n.name, SUM(t.upload), SUM(t.download), SUM(t.conns),
			SUM(CASE WHEN t.kind = 0 THEN t.upload + t.download ELSE 0 END)
		FROM traffic t JOIN names n ON n.id = ` + col + `
		WHERE ` + where + ` GROUP BY ` + col + `
		ORDER BY SUM(t.upload) + SUM(t.download) DESC, n.name`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		if err := rows.Scan(&r.Name, &r.Upload, &r.Download, &r.Conns, &r.Proxied); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Point is the traffic of one step of a series.
type Point struct {
	Start time.Time
	Totals
}

// Series is the traffic a filter chooses, step by step from From up to To,
// which must both be set: by the hour when hourly, else by the local day.
// Steps without traffic are there too, empty. Traffic old enough to be
// kept per day shows in hourly steps at the hour its day starts.
func (s *Store) Series(f Filter, hourly bool) ([]Point, error) {
	st := stepsOf(f, hourly)
	points := make([]Point, len(st.starts))
	for i, t := range st.starts {
		points[i].Start = t
	}
	// Days of all traffic are kept once read: they change only with a
	// write to them, which forgets them. Only the days after the last kept
	// one are read.
	cached := !hourly && len(f.Where) == 0 && len(f.Kinds) == 0 && st.loc == time.Local
	var gen uint64
	if cached {
		s.cacheMu.Lock()
		gen = s.gen
		read := len(points)
		for i := range points {
			t, ok := s.days[points[i].Start.Unix()]
			if !ok {
				read = i
				break
			}
			points[i].Totals = t
		}
		s.cacheMu.Unlock()
		if read == len(points) {
			return points, nil
		}
		f.From = points[read].Start
	}
	index, start, loc := st.index, st.start, st.loc

	where, args := f.sql()
	rows, err := s.db.Query(`SELECT t.bucket, t.kind, SUM(t.upload), SUM(t.download), SUM(t.conns)
		FROM traffic t WHERE `+where+` GROUP BY t.bucket, t.kind`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket int64
		var kind int
		var a Amount
		if err := rows.Scan(&bucket, &kind, &a.Upload, &a.Download, &a.Conns); err != nil {
			return nil, err
		}
		if i, ok := index[start(time.Unix(bucket, 0).In(loc)).Unix()]; ok {
			points[i].of(tally.Kind(kind)).add(a)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cached {
		s.cacheMu.Lock()
		// Unless a write came in meanwhile, which what was read may lack.
		if s.gen == gen {
			for _, p := range points {
				if !p.Start.Before(f.From) {
					s.days[p.Start.Unix()] = p.Totals
				}
			}
		}
		s.cacheMu.Unlock()
	}
	return points, nil
}

// Span is the time of the first traffic kept, and whether there is any.
func (s *Store) Span() (first time.Time, ok bool, err error) {
	var min sql.NullInt64
	if err := s.db.QueryRow(`SELECT MIN(bucket) FROM traffic`).Scan(&min); err != nil || !min.Valid {
		return time.Time{}, false, err
	}
	return time.Unix(min.Int64, 0), true, nil
}

// Sources lists the sources that have traffic.
func (s *Store) Sources() ([]string, error) {
	rows, err := s.db.Query(`SELECT n.name FROM names n
		WHERE n.id IN (SELECT DISTINCT source FROM traffic) ORDER BY n.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// steps are the steps of a series from a filter's From up to its To.
type steps struct {
	starts []time.Time
	index  map[int64]int // a step's start, as Unix time, to its place
	start  func(time.Time) time.Time
	loc    *time.Location
}

func stepsOf(f Filter, hourly bool) steps {
	st := steps{index: map[int64]int{}, loc: f.From.Location()}
	loc := st.loc
	next := func(t time.Time) time.Time {
		if hourly {
			return t.Add(time.Hour)
		}
		return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
	}
	st.start = func(t time.Time) time.Time {
		if hourly {
			return t.Truncate(time.Hour)
		}
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	}
	for t := st.start(f.From); t.Before(f.To); t = next(t) {
		st.index[t.Unix()] = len(st.starts)
		st.starts = append(st.starts, t)
	}
	return st
}

// SeriesOf is the traffic of some names of a dimension, step by step as
// Series has it: bytes both ways together, by name, a name the filter
// gives no traffic to all zeros. Traffic booked to no one is left out,
// as Top leaves it out.
func (s *Store) SeriesOf(f Filter, by Dim, names []string, hourly bool) (map[string][]int64, error) {
	st := stepsOf(f, hourly)
	out := make(map[string][]int64, len(names))
	for _, n := range names {
		out[n] = make([]int64, len(st.starts))
	}
	if len(names) == 0 {
		return out, nil
	}
	if len(f.Kinds) == 0 {
		f.Kinds = []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}
	}
	where, args := f.sql()
	marks := make([]string, len(names))
	for i, n := range names {
		marks[i] = "?"
		args = append(args, n)
	}
	col := "t." + dimColumn[by]
	rows, err := s.db.Query(`SELECT n.name, t.bucket, SUM(t.upload) + SUM(t.download)
		FROM traffic t JOIN names n ON n.id = `+col+`
		WHERE `+where+` AND n.name IN (`+strings.Join(marks, ",")+`)
		GROUP BY `+col+`, t.bucket`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var bucket, n int64
		if err := rows.Scan(&name, &bucket, &n); err != nil {
			return nil, err
		}
		if i, ok := st.index[st.start(time.Unix(bucket, 0).In(st.loc)).Unix()]; ok && out[name] != nil {
			out[name][i] += n
		}
	}
	return out, rows.Err()
}

// Link is the traffic that went by a name of one dimension and a name of
// another: a policy group and the node it chose.
type Link struct {
	From, To string
	Amount
	Proxied int64 // the bytes of it that went through a proxy
}

// Links sums traffic by pairs of names of two dimensions, the most first:
// up to limit of them, or all with a limit of 0. Traffic booked to no one
// is left out, as Top leaves it out.
func (s *Store) Links(f Filter, from, to Dim, limit int) ([]Link, error) {
	if len(f.Kinds) == 0 {
		f.Kinds = []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}
	}
	where, args := f.sql()
	a, b := "t."+dimColumn[from], "t."+dimColumn[to]
	q := `SELECT na.name, nb.name, SUM(t.upload), SUM(t.download), SUM(t.conns),
			SUM(CASE WHEN t.kind = 0 THEN t.upload + t.download ELSE 0 END)
		FROM traffic t JOIN names na ON na.id = ` + a + ` JOIN names nb ON nb.id = ` + b + `
		WHERE ` + where + ` GROUP BY ` + a + `, ` + b + `
		ORDER BY SUM(t.upload) + SUM(t.download) DESC, na.name, nb.name`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.From, &l.To, &l.Upload, &l.Download, &l.Conns, &l.Proxied); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
