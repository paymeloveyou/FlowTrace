package store

import (
	"database/sql"
	"sync"

	"flowtrace/internal/tally"
)

// denseNames is how many names are kept by their numbers in a row: the
// database numbers them from 1 on, so all of them are, but for a database
// that was numbered otherwise.
const denseNames = 1 << 20

// nameTable is the names table in memory, both ways: a question asks for
// the number of a name, and its answer for the names of numbers, neither of
// which the database is then asked for. It holds the names of the database
// as they were when it was opened, and those written since.
type nameTable struct {
	mu   sync.RWMutex
	ids  map[string]int64
	list []string         // by number, below denseNames
	more map[int64]string // the names of the numbers from denseNames on
	// absent are numbers the table was read again for and still has no name
	// of, so that it is not read again for them with every question.
	absent map[int64]struct{}
}

// load reads the names of the database.
func (t *nameTable) load(db *sql.DB) error {
	rows, err := db.Query(`SELECT id, name FROM names`)
	if err != nil {
		return err
	}
	defer rows.Close()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ids == nil {
		t.ids = map[string]int64{}
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		t.put(name, id)
	}
	clear(t.absent)
	return rows.Err()
}

// put keeps a name and its number. The table's lock is held.
func (t *nameTable) put(name string, id int64) {
	t.ids[name] = id
	if id < 0 || id >= denseNames {
		if t.more == nil {
			t.more = map[int64]string{}
		}
		t.more[id] = name
		return
	}
	if int(id) >= len(t.list) {
		if int(id) < cap(t.list) {
			t.list = t.list[:id+1]
		} else {
			grown := make([]string, id+1, max(2*cap(t.list), int(id)+1, 64))
			copy(grown, t.list)
			t.list = grown
		}
	}
	t.list[id] = name
}

// add keeps the names a write gave numbers to, once it is in the database.
func (t *nameTable) add(fresh map[string]int64) {
	if len(fresh) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for name, id := range fresh {
		t.put(name, id)
	}
	clear(t.absent)
}

// id is the number of a name, when it has one.
func (t *nameTable) id(name string) (int64, bool) {
	t.mu.RLock()
	id, ok := t.ids[name]
	t.mu.RUnlock()
	return id, ok
}

// name is the name of a number. The table's lock is held, to read.
func (t *nameTable) name(id int64) (string, bool) {
	if id >= 0 && id < int64(len(t.list)) {
		if name := t.list[id]; name != "" {
			return name, true
		}
		// No name, or the name that is nothing: the process of a connection
		// whose process is not known.
		if at, ok := t.ids[""]; ok && at == id {
			return "", true
		}
		return "", false
	}
	name, ok := t.more[id]
	return name, ok
}

// nameOf is the name of a number in the traffic. ok is false for a number
// the database has no name of, whose traffic is left out, as it was when
// the database joined the names itself. A number the table does not know
// was given its name by another program that has the database open: the
// table is read again, once.
func (s *Store) nameOf(id int64) (name string, ok bool) {
	t := &s.names
	t.mu.RLock()
	name, ok = t.name(id)
	_, absent := t.absent[id]
	t.mu.RUnlock()
	if ok || absent {
		return name, ok
	}
	if err := t.load(s.db); err != nil {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if name, ok = t.name(id); !ok {
		if t.absent == nil {
			t.absent = map[int64]struct{}{}
		}
		t.absent[id] = struct{}{}
	}
	return name, ok
}

// naming gives the names of a write their numbers: those the table has,
// and new ones for the rest, which are the write's own (fresh) until it is
// in the database.
type naming struct {
	names *nameTable
	tx    *sql.Tx
	stmt  *sql.Stmt // putNameSQL
	put   *sql.Stmt // stmt in the write's transaction, once a name needs it
	fresh map[string]int64
}

// id is the number of a name, giving it one if it has none.
func (w *naming) id(name string) (int64, error) {
	if id, ok := w.names.id(name); ok {
		return id, nil
	}
	return w.number(name)
}

// number gives a name the table does not have its number.
func (w *naming) number(name string) (int64, error) {
	if id, ok := w.fresh[name]; ok {
		return id, nil
	}
	// Most writes are of names the table has, and give no number.
	if w.put == nil {
		w.put = w.tx.Stmt(w.stmt)
	}
	var id int64
	if err := w.put.QueryRow(name).Scan(&id); err != nil {
		return 0, err
	}
	if w.fresh == nil {
		w.fresh = map[string]int64{}
	}
	w.fresh[name] = id
	return id, nil
}

// ids is the numbers of the names of a count, in the order of the traffic's
// columns: host, node, group, rule, process, domain.
func (w *naming) ids(d *tally.Dims) (ids [6]int64, err error) {
	names := [6]string{d.Host, d.Node, d.Group, d.Rule, d.Process, d.Domain}
	var known [6]bool
	t := w.names
	t.mu.RLock()
	for i, name := range names {
		ids[i], known[i] = t.ids[name]
	}
	t.mu.RUnlock()
	for i, name := range names {
		if !known[i] {
			if ids[i], err = w.number(name); err != nil {
				return ids, err
			}
		}
	}
	return ids, nil
}
