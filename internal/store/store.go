// Package store keeps the ledger in a SQLite file: traffic per hour for the
// recent past, per day before that, for as long as the file lives.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
`

// Store is the database. It is safe for concurrent use.
type Store struct {
	db *sql.DB

	mu    sync.Mutex
	names map[string]int64

	// days are the local days of all traffic read by Series, by the Unix
	// time they start at; gen counts the writes, which forget the days
	// they write to.
	cacheMu sync.Mutex
	days    map[int64]Totals
	gen     uint64
}

// forget drops the days kept of the hours written to, or all of them.
func (s *Store) forget(hours map[int64]bool, all bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.gen++
	if all {
		clear(s.days)
		return
	}
	for h := range hours {
		t := time.Unix(h, 0).In(time.Local)
		delete(s.days, time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local).Unix())
	}
}

// Open opens the database at path, creating it and its directory.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	// WAL lets the window read while the collector writes; NORMAL syncs at
	// checkpoints, which loses at most the last write to a power cut and
	// never corrupts.
	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=cache_size(-1024)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &Store{db: db, names: map[string]int64{}, days: map[int64]Totals{}}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// nameID returns the number of a name, giving it one if it has none.
func (s *Store) nameID(tx *sql.Tx, name string) (int64, error) {
	if id, ok := s.names[name]; ok {
		return id, nil
	}
	var id int64
	err := tx.QueryRow(`INSERT INTO names (name) VALUES (?)
		ON CONFLICT (name) DO UPDATE SET name = excluded.name RETURNING id`, name).Scan(&id)
	if err != nil {
		return 0, err
	}
	s.names[name] = id
	return id, nil
}

// Write adds a source's ledger to what the database holds.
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
	added := map[string]bool{} // names this transaction gave numbers to
	defer func() {
		if err != nil {
			tx.Rollback()
			// Their numbers were rolled back with it.
			for name := range added {
				delete(s.names, name)
			}
		}
	}()
	id := func(name string) int64 {
		if err != nil {
			return 0
		}
		if _, ok := s.names[name]; !ok {
			added[name] = true
		}
		var n int64
		n, err = s.nameID(tx, name)
		return n
	}
	stmt, err := tx.Prepare(`INSERT INTO traffic
		(res, bucket, source, kind, host, node, grp, rule, process, domain, upload, download, conns)
		VALUES (0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (res, bucket, source, kind, host, node, grp, rule, process) DO UPDATE SET
			upload = upload + excluded.upload,
			download = download + excluded.download,
			conns = conns + excluded.conns`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	src := id(source)
	hours := map[int64]bool{}
	for k, c := range l {
		hours[k.Hour] = true
		host, node, grp, rule, process, domain := id(k.Host), id(k.Node), id(k.Group), id(k.Rule), id(k.Process), id(k.Domain)
		if err != nil {
			return err
		}
		if _, err = stmt.Exec(k.Hour, src, int(k.Kind), host, node, grp, rule, process, domain, c.Upload, c.Download, c.Conns); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.forget(hours, false)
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
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	s.forget(nil, true)
	return days, nil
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
