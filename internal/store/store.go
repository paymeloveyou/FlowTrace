// Package store keeps the ledger in a SQLite file: traffic per hour for the
// recent past, per day before that, for as long as the file lives.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"flowtrace/internal/tally"
)

const (
	resHour = 0
	resDay  = 1
)

// KeepHourly is how long traffic stays per hour before Compact sums it
// per day.
const KeepHourly = 90 * 24 * time.Hour

// Names repeat on every row (a few hundred domains, a handful of nodes and
// groups), so rows hold their numbers and the names table the text.
//
// day_totals is the traffic again, summed by the local day, the source and
// the kind: a few rows a day, which answer for whole days without reading
// their hours. Every write adds to it what it adds to traffic, and summing
// hours into days moves nothing between days, so the two always agree.
const schema = `
CREATE TABLE IF NOT EXISTS names (
	id   INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE
);
CREATE TABLE IF NOT EXISTS traffic (
	res      INTEGER NOT NULL, -- 0: bucket is an hour, 1: a local day
	bucket   INTEGER NOT NULL, -- Unix time the hour or the day starts at
	source   INTEGER NOT NULL,
	kind     INTEGER NOT NULL, -- 0 proxy, 1 direct, 2 reject, 3 unattributed
	host     INTEGER NOT NULL,
	node     INTEGER NOT NULL,
	grp      INTEGER NOT NULL,
	rule     INTEGER NOT NULL,
	process  INTEGER NOT NULL,
	domain   INTEGER NOT NULL,
	upload   INTEGER NOT NULL,
	download INTEGER NOT NULL,
	conns    INTEGER NOT NULL,
	PRIMARY KEY (res, bucket, source, kind, host, node, grp, rule, process)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS day_totals (
	bucket   INTEGER NOT NULL, -- Unix time the local day starts at
	source   INTEGER NOT NULL,
	kind     INTEGER NOT NULL,
	upload   INTEGER NOT NULL,
	download INTEGER NOT NULL,
	conns    INTEGER NOT NULL,
	PRIMARY KEY (bucket, source, kind)
) WITHOUT ROWID;
`

const (
	// dayTotalsKey is set once day_totals holds all the traffic of a
	// database that had some before it had the table.
	dayTotalsKey = "day_totals_v1"
	// dayTotalsZoneKey is the time zone its days are of: in another, a day
	// starts at another time, and the table is made again.
	dayTotalsZoneKey = "day_totals_zone"
)

const (
	putTrafficSQL = `INSERT INTO traffic
		(res, bucket, source, kind, host, node, grp, rule, process, domain, upload, download, conns)
		VALUES (0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (res, bucket, source, kind, host, node, grp, rule, process) DO UPDATE SET
			upload = upload + excluded.upload,
			download = download + excluded.download,
			conns = conns + excluded.conns`
	putDaySQL = `INSERT INTO day_totals (bucket, source, kind, upload, download, conns)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (bucket, source, kind) DO UPDATE SET
			upload = upload + excluded.upload,
			download = download + excluded.download,
			conns = conns + excluded.conns`
	putNameSQL = `INSERT INTO names (name) VALUES (?)
		ON CONFLICT (name) DO UPDATE SET name = excluded.name RETURNING id`
)

// Store is the database. It is safe for concurrent use.
type Store struct {
	db *sql.DB
	// now tells the time, for which day is today: time.Now, or a test's.
	now func() time.Time

	// What every write runs, prepared once.
	putTraffic, putDay, putName *sql.Stmt

	// mu is held by whoever writes the traffic: Write and Compact.
	mu sync.Mutex
	// days is Write's own, kept from one to the next.
	days dayLedger

	names nameTable
	cache queryCache
	stmts stmtCache
}

// Open opens the database at path, creating it and its directory.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	// WAL lets the window read while the collector writes; NORMAL syncs at
	// checkpoints, which loses at most the last write to a power cut and
	// never corrupts. What a question sorts or groups it does in memory:
	// the answers are small, and a file for them is slow.
	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=cache_size(-1024)&_pragma=temp_store(MEMORY)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	s := &Store{db: db, now: time.Now}
	if err := s.init(); err != nil {
		s.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return s, nil
}

// init makes the tables, and reads what is kept in memory of them.
func (s *Store) init() (err error) {
	if _, err = s.db.Exec(schema); err != nil {
		return err
	}
	if s.putTraffic, err = s.db.Prepare(putTrafficSQL); err != nil {
		return err
	}
	if s.putDay, err = s.db.Prepare(putDaySQL); err != nil {
		return err
	}
	if s.putName, err = s.db.Prepare(putNameSQL); err != nil {
		return err
	}
	if err = s.names.load(s.db); err != nil {
		return err
	}
	return s.fillDayTotals()
}

// Close closes the database.
func (s *Store) Close() error {
	s.stmts.close()
	for _, st := range []*sql.Stmt{s.putTraffic, s.putDay, s.putName} {
		if st != nil {
			st.Close()
		}
	}
	return s.db.Close()
}

// dayStart is the Unix time the local day of a Unix time starts at.
func dayStart(unix int64) int64 {
	t := time.Unix(unix, 0)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local).Unix()
}

// dayEnd is the Unix time the local day of a Unix time ends at: when the
// next starts.
func dayEnd(unix int64) int64 {
	t := time.Unix(unix, 0)
	return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.Local).Unix()
}

// zoneSign tells this computer's time zone from another: what it is ahead
// of UTC by in winter and in summer. It is the same all year, as the zone's
// name here is not.
func zoneSign() string {
	_, winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.Local).Zone()
	_, summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.Local).Zone()
	return strconv.Itoa(winter) + "/" + strconv.Itoa(summer)
}

// fillDayTotals makes day_totals of the traffic there is, once for a
// database that had traffic before it had the table, and again when the
// days it was made for were another time zone's.
func (s *Store) fillDayTotals() (err error) {
	done, err := s.Setting(dayTotalsKey)
	if err != nil {
		return err
	}
	zone, err := s.Setting(dayTotalsZoneKey)
	if err != nil {
		return err
	}
	sign := zoneSign()
	if done == "1" && zone == sign {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	type dayKey struct {
		day, source int64
		kind        int
	}
	sums := map[dayKey]Amount{}
	var order []dayKey
	// By the hour and by the day apart: each in the order of its rows, so
	// that nothing is sorted to sum them.
	for _, res := range []int{resHour, resDay} {
		rows, err := tx.Query(`SELECT bucket, source, kind, SUM(upload), SUM(download), SUM(conns)
			FROM traffic WHERE res = ? GROUP BY bucket, source, kind`, res)
		if err != nil {
			return err
		}
		var from, to int64 // the day of the last row
		for rows.Next() {
			var bucket int64
			var k dayKey
			var a Amount
			if err = rows.Scan(&bucket, &k.source, &k.kind, &a.Upload, &a.Download, &a.Conns); err != nil {
				rows.Close()
				return err
			}
			if bucket < from || bucket >= to {
				from, to = dayStart(bucket), dayEnd(bucket)
			}
			k.day = from
			sum, seen := sums[k]
			if !seen {
				order = append(order, k)
			}
			sum.add(a)
			sums[k] = sum
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`DELETE FROM day_totals`); err != nil {
		return err
	}
	put := tx.Stmt(s.putDay)
	for _, k := range order {
		a := sums[k]
		if _, err = put.Exec(k.day, k.source, k.kind, a.Upload, a.Download, a.Conns); err != nil {
			return err
		}
	}
	for key, value := range map[string]string{dayTotalsKey: "1", dayTotalsZoneKey: sign} {
		if _, err = tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// dayLedger is what a write adds to day_totals: the traffic of its ledger,
// summed by day and by kind. A write is of an hour or two, so of a day or
// two.
type dayLedger struct {
	days []daySpan
	sums []daySum
}

// daySpan is a local day, from the Unix time it starts at up to the one it
// ends at.
type daySpan struct{ from, to int64 }

type daySum struct {
	day  int64
	kind tally.Kind
	tally.Count
}

func (d *dayLedger) reset() { d.days, d.sums = d.days[:0], d.sums[:0] }

// add counts what an hour carried for its day.
func (d *dayLedger) add(hour int64, kind tally.Kind, c tally.Count) {
	day := int64(math.MinInt64)
	// The last day found first: a ledger's hours are mostly of one.
	for i := len(d.days) - 1; i >= 0; i-- {
		if hour >= d.days[i].from && hour < d.days[i].to {
			day = d.days[i].from
			if i != len(d.days)-1 {
				d.days[i], d.days[len(d.days)-1] = d.days[len(d.days)-1], d.days[i]
			}
			break
		}
	}
	if day == math.MinInt64 {
		span := daySpan{dayStart(hour), dayEnd(hour)}
		d.days = append(d.days, span)
		day = span.from
	}
	for i := len(d.sums) - 1; i >= 0; i-- {
		if sum := &d.sums[i]; sum.day == day && sum.kind == kind {
			sum.Upload += c.Upload
			sum.Download += c.Download
			sum.Conns += c.Conns
			return
		}
	}
	d.sums = append(d.sums, daySum{day: day, kind: kind, Count: c})
}

// Write adds a source's ledger to what the database holds: to the traffic
// by the hour, and to the days' totals, at once or not at all.
func (s *Store) Write(source string, l tally.Ledger) (err error) {
	if len(l) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	// The names this write gives numbers to are its own until it is in the
	// database: a write that fails leaves the names as they were.
	w := naming{names: &s.names, tx: tx, stmt: s.putName}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	src, err := w.id(source)
	if err != nil {
		return err
	}
	put := tx.Stmt(s.putTraffic)
	s.days.reset()
	first := int64(math.MaxInt64)
	for k, c := range l {
		ids, err := w.ids(&k.Dims)
		if err != nil {
			return err
		}
		if _, err = put.Exec(k.Hour, src, int64(k.Kind), ids[0], ids[1], ids[2], ids[3], ids[4], ids[5],
			c.Upload, c.Download, c.Conns); err != nil {
			return err
		}
		s.days.add(k.Hour, k.Kind, c)
		first = min(first, k.Hour)
	}
	putDay := tx.Stmt(s.putDay)
	for _, d := range s.days.sums {
		if _, err = putDay.Exec(d.day, src, int64(d.kind), d.Upload, d.Download, d.Conns); err != nil {
			return err
		}
	}
	s.cache.lands()
	if err = tx.Commit(); err != nil {
		s.cache.failed()
		return err
	}
	s.names.add(w.fresh)
	s.cache.wrote(first, src, source)
	return nil
}

// Compact sums the hours older than KeepHourly into days, a whole local
// day at a time, and reports how many days it summed.
func (s *Store) Compact(now time.Time) (days int, err error) {
	old := now.Add(-KeepHourly)
	cutoff := time.Date(old.Year(), old.Month(), old.Day(), 0, 0, 0, 0, now.Location())

	s.mu.Lock()
	defer s.mu.Unlock()
	var first sql.NullInt64
	if err := s.db.QueryRow(`SELECT MIN(bucket) FROM traffic WHERE res = 0 AND bucket < ?`, cutoff.Unix()).Scan(&first); err != nil {
		return 0, err
	}
	if !first.Valid {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	t := time.Unix(first.Int64, 0).In(now.Location())
	for day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location()); day.Before(cutoff); day = day.AddDate(0, 0, 1) {
		from, to := day.Unix(), day.AddDate(0, 0, 1).Unix()
		res, err := tx.Exec(`INSERT INTO traffic
			(res, bucket, source, kind, host, node, grp, rule, process, domain, upload, download, conns)
			SELECT 1, ?, source, kind, host, node, grp, rule, process, MAX(domain), SUM(upload), SUM(download), SUM(conns)
			FROM traffic WHERE res = 0 AND bucket >= ? AND bucket < ?
			GROUP BY source, kind, host, node, grp, rule, process
			ON CONFLICT (res, bucket, source, kind, host, node, grp, rule, process) DO UPDATE SET
				upload = upload + excluded.upload,
				download = download + excluded.download,
				conns = conns + excluded.conns`, from, from, to)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			days++
		}
		if _, err = tx.Exec(`DELETE FROM traffic WHERE res = 0 AND bucket >= ? AND bucket < ?`, from, to); err != nil {
			return 0, err
		}
	}
	s.cache.lands()
	if err = tx.Commit(); err != nil {
		s.cache.failed()
		return 0, err
	}
	// The days' totals are as they were: a day's hours became that day.
	s.cache.compacted()
	return days, nil
}

// Gen counts the writes to the traffic: while it stays, the traffic is as
// it was, and what was read of it need not be read again.
func (s *Store) Gen() uint64 {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	return s.cache.gen
}

// ShrinkMemory gives back what the store holds to answer faster: the
// answers it kept, and the pages of the database its connections read. It
// is for when nothing asks for a while, as with the window closed. The
// names, the sources and the time of the first traffic stay: they are
// small, and every write needs the names.
func (s *Store) ShrinkMemory() {
	s.cache.drop()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Moved into the database, what was written no longer waits in the log.
	// The log's pages are a connection's to read too.
	s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
	// Each connection has pages of its own: those open are taken at once, so
	// that none is asked twice and none is opened for it.
	var held []*sql.Conn
	for range min(s.db.Stats().OpenConnections, 2) {
		c, err := s.db.Conn(ctx)
		if err != nil {
			break
		}
		held = append(held, c)
	}
	for _, c := range held {
		c.ExecContext(ctx, `PRAGMA shrink_memory`)
		c.Close()
	}
}

// Setting reads a value kept beside the traffic, "" when there is none.
func (s *Store) Setting(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetSetting keeps a value.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.ExecContext(context.Background(),
		`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
