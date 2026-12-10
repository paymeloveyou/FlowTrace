package quota

import (
	"database/sql"
	"encoding/json"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"flowtrace/internal/sysproxy"
)

// runningClients is the clients whose programs run, each with the folders
// its programs are in. Only the names of the programs that run are read, and
// the paths of those that are a client's.
func runningClients() clientPlaces {
	snap := sysproxy.TakeSnapshot()
	places := clientPlaces{programs: map[int][]string{}}
	for pid := range snap.PIDs(func(name string) bool { return clientOfProgram(name) >= 0 }) {
		i := clientOfProgram(snap.ProcessName(pid))
		places.running = true
		places.programs[i] = append(places.programs[i], programDirs(pid)...)
	}
	for i, dirs := range places.programs {
		slices.Sort(dirs)
		places.programs[i] = slices.Compact(dirs)
	}
	return places
}

// programDirs is the folder a process's program is in, and the one above
// it: none when the program's path cannot be told.
func programDirs(pid uint32) []string {
	exe := sysproxy.ProcessPath(pid)
	if exe == "" {
		return nil
	}
	dir := filepath.Dir(exe)
	return []string{dir, filepath.Dir(dir)}
}

// ---- GUI.for.Clash and GUI.for.SingBox: subscribes.yaml ----

// guiSubscribes reads the subscribes.yaml of GUI.for.Clash or
// GUI.for.SingBox: a list of subscriptions, each with the four numbers of
// its plan among its own keys, the expiry in milliseconds. Every one that is
// not disabled is in use, as a profile of the client may take several.
func guiSubscribes(path string) []clientProfile {
	raw, ok := readClientFile(path)
	if !ok {
		return nil
	}
	var out []clientProfile
	dash, key := -1, -1
	var item *clientProfile
	disabled := false
	done := func() {
		if item != nil && !disabled && item.reports() {
			if item.expire > 1e11 {
				item.expire /= 1000
			}
			out = append(out, *item)
		}
		item, disabled = nil, false
	}
	for _, line := range strings.Split(strings.TrimPrefix(string(raw), utf8BOM), "\n") {
		l, ok := yamlLineOf(strings.TrimRight(line, "\r"))
		if !ok {
			continue
		}
		switch {
		case l.dash >= 0 && (dash < 0 || l.dash == dash):
			done()
			item, dash, key = &clientProfile{}, l.dash, l.indent
		case item == nil || l.dash >= 0 || l.indent != key:
			// A key of another level: of a list or a mapping inside the
			// subscription, as its proxies.
			continue
		}
		if !l.keyed {
			continue
		}
		switch value := yamlScalar(l.value); l.key {
		case "id":
			item.id = value
		case "name":
			item.name = value
		case "disabled":
			disabled = value == "true"
		default:
			item.usage(l.key, value)
		}
	}
	done()
	return out
}

// ---- Karing: karing_subscribe.json ----

// karingFile reads Karing's karing_subscribe.json: its subscriptions, each
// with what its server said of its plan as Karing shows it ("4.1 GB", in
// units of 1024, and the day it expires). Every one that is enabled is in
// use.
func karingFile(path string) []clientProfile {
	raw, ok := readClientFile(path)
	if !ok {
		return nil
	}
	var file struct {
		Items []struct {
			Remark  jsonScalar `json:"remark"`
			Enable  *bool      `json:"enable"`
			Traffic *struct {
				Upload   jsonScalar `json:"upload"`
				Download jsonScalar `json:"download"`
				Total    jsonScalar `json:"total"`
				Expire   jsonScalar `json:"expire"`
			} `json:"traffic"`
		} `json:"items"`
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(string(raw), utf8BOM)), &file) != nil {
		return nil
	}
	var out []clientProfile
	for _, it := range file.Items {
		if (it.Enable != nil && !*it.Enable) || it.Traffic == nil {
			continue
		}
		p := clientProfile{name: string(it.Remark)}
		p.upload = shownBytes(string(it.Traffic.Upload))
		p.download = shownBytes(string(it.Traffic.Download))
		p.total = shownBytes(string(it.Traffic.Total))
		p.expire = expiryOf(string(it.Traffic.Expire))
		if p.reports() {
			out = append(out, p)
		}
	}
	return out
}

// shownBytes is an amount as a client shows it, "4.1 GB" or "512MB", in
// units of 1024, or a number of bytes: 0 when it is neither.
func shownBytes(s string) int64 {
	s = strings.TrimSpace(s)
	if n, ok := userinfoNumber(s); ok {
		return n
	}
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || f < 0 {
		return 0
	}
	unit := strings.ToUpper(strings.TrimSpace(s[i:]))
	unit = strings.TrimSuffix(strings.TrimSuffix(unit, "B"), "I")
	power := strings.Index("KMGTP", unit) + 1
	if unit == "" {
		power = 0
	} else if power == 0 || len(unit) != 1 {
		return 0
	}
	f *= math.Pow(1024, float64(power))
	if f >= math.MaxInt64 {
		return 0
	}
	return int64(f)
}

// expiryOf is when a plan expires, as a client writes it: seconds or
// milliseconds since 1970, a time, or a day (the start of it, here): 0 when
// it is none of these.
func expiryOf(s string) int64 {
	s = strings.TrimSpace(s)
	if n, ok := userinfoNumber(s); ok {
		if n > 1e11 {
			n /= 1000
		}
		return n
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000 -07:00", "2006-01-02T15:04:05 -07:00", "2006-01-02 15:04:05.000 -07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix()
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05.000", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.Unix()
		}
	}
	return 0
}

// ---- The clients that keep a SQLite database ----

// queryClientDatabase asks a client's SQLite database a question and hands
// each row to scan. The database is opened to be read alone, and none of it
// is written: where the client left its journal so that it cannot be read
// so, it is read as it stands in its file.
func queryClientDatabase(path, query string, scan func(*sql.Rows) error) bool {
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	uri := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(path))
	for _, mode := range []string{"mode=ro", "mode=ro&immutable=1"} {
		if queryDatabase("file:"+uri+"?"+mode+"&_pragma=busy_timeout(1000)", query, scan) {
			return true
		}
	}
	return false
}

func queryDatabase(dsn, query string, scan func(*sql.Rows) error) bool {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.Query(query)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		if scan(rows) != nil {
			return false
		}
	}
	return rows.Err() == nil
}

// hiddifyDatabase reads Hiddify's db.sqlite: the profile that is active,
// with the four numbers of its plan, the expiry a time.
func hiddifyDatabase(path string) []clientProfile {
	var out []clientProfile
	queryClientDatabase(path, "SELECT name, upload, download, total, expire FROM profile_entries WHERE active", func(rows *sql.Rows) error {
		var name, up, down, total, expire sql.NullString
		if err := rows.Scan(&name, &up, &down, &total, &expire); err != nil {
			return err
		}
		p := clientProfile{name: name.String}
		p.usage("upload", up.String)
		p.usage("download", down.String)
		p.usage("total", total.String)
		p.expire = expiryOf(expire.String)
		if p.reports() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// flclashDatabase reads FlClash's database.sqlite: its profiles, each with
// what its subscription said of its plan, and the one in use, which FlClash
// names in its shared_preferences.json beside it.
func flclashDatabase(path string) []clientProfile {
	var profiles []clientProfile
	ok := queryClientDatabase(path, "SELECT id, label, subscription_info FROM profiles", func(rows *sql.Rows) error {
		var id, label, info sql.NullString
		if err := rows.Scan(&id, &label, &info); err != nil {
			return err
		}
		p := clientProfile{id: id.String, name: label.String}
		var u struct {
			Upload   jsonScalar `json:"upload"`
			Download jsonScalar `json:"download"`
			Total    jsonScalar `json:"total"`
			Expire   jsonScalar `json:"expire"`
		}
		if info.Valid && json.Unmarshal([]byte(info.String), &u) == nil {
			p.usage("upload", string(u.Upload))
			p.usage("download", string(u.Download))
			p.usage("total", string(u.Total))
			p.expire = expiryOf(string(u.Expire))
		}
		profiles = append(profiles, p)
		return nil
	})
	if !ok {
		return nil
	}
	var current []string
	if raw, ok := readClientFile(filepath.Join(filepath.Dir(path), "shared_preferences.json")); ok {
		if id := flclashCurrent(raw); id != "" {
			current = []string{id}
		}
	}
	return activeProfiles(current, profiles)
}

// flclashCurrent is the profile in use, as FlClash's shared_preferences.json
// names it: under the key currentProfileId of its config, kept as a text of
// JSON.
func flclashCurrent(raw []byte) string {
	var prefs map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimPrefix(string(raw), utf8BOM)), &prefs) != nil {
		return ""
	}
	var config string
	if json.Unmarshal(prefs["flutter.config"], &config) != nil {
		return ""
	}
	var c struct {
		Current jsonScalar `json:"currentProfileId"`
	}
	if json.Unmarshal([]byte(config), &c) != nil {
		return ""
	}
	return string(c.Current)
}

// ---- The clients that keep no plan: v2rayN and Throne ----

// ClientLink is a subscription a client that runs on this computer holds,
// one whose plan the client keeps nothing of: its address may be asked
// (FetchUserinfo). The address holds the subscription's token: it is the
// user's to choose to use, and is neither shown, logged nor kept before.
type ClientLink struct {
	Client string // v2rayN, Throne
	Name   string // the subscription's, as the client calls it: "" for none
	URL    string
}

// linkClient is a client whose subscriptions' addresses are read: what the
// names of its programs hold (clientFile.programs), and the database beside
// its program that lists them, with what it is asked for name and address.
type linkClient struct {
	client   string
	programs []string
	path     string
	query    string
}

var linkClients = []linkClient{
	{"v2rayN", []string{"v2rayn"}, "guiConfigs/guiNDB.db",
		"SELECT Remarks, Url FROM SubItem WHERE COALESCE(Enabled, 1) <> 0"},
	{"Throne", []string{"throne"}, "config/throne.db",
		"SELECT name, url FROM groups WHERE COALESCE(archive, 0) = 0"},
}

// DiscoverClientLinks lists the subscriptions of the clients that run on
// this computer and keep nothing of their plans, v2rayN and Throne, from
// the databases beside their programs. A client that does not run is not
// looked at. Nothing is written.
func DiscoverClientLinks() []ClientLink {
	snap := sysproxy.TakeSnapshot()
	dirs := map[int][]string{}
	for pid := range snap.PIDs(func(name string) bool { return linkClientOf(name) >= 0 }) {
		i := linkClientOf(snap.ProcessName(pid))
		dirs[i] = append(dirs[i], programDirs(pid)...)
	}
	return discoverClientLinks(dirs)
}

// linkClientOf is the index in linkClients of the client a program is one
// of, by its name: -1 for none.
func linkClientOf(name string) int {
	key := programKey(name)
	for i, c := range linkClients {
		for _, p := range c.programs {
			if strings.Contains(key, p) {
				return i
			}
		}
	}
	return -1
}

// discoverClientLinks is DiscoverClientLinks of the clients that run, by
// their index in linkClients, each with the folders its programs are in.
func discoverClientLinks(dirs map[int][]string) []ClientLink {
	var out []ClientLink
	seen := map[string]bool{}
	for i, c := range linkClients {
		list := slices.Clone(dirs[i])
		slices.Sort(list)
		for _, dir := range slices.Compact(list) {
			queryClientDatabase(filepath.Join(dir, filepath.FromSlash(c.path)), c.query, func(rows *sql.Rows) error {
				var name, address sql.NullString
				if err := rows.Scan(&name, &address); err != nil {
					return err
				}
				u := strings.TrimSpace(address.String)
				if seen[u] || !subscriptionAddress(u) {
					return nil
				}
				seen[u] = true
				out = append(out, ClientLink{Client: c.client, Name: profileName(name.String), URL: u})
				return nil
			})
		}
	}
	return out
}

// subscriptionAddress reports whether an address is one a subscription is
// asked at: http or https, with a host.
func subscriptionAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
