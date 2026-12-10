package quota

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"flowtrace/internal/kernel"
)

// database makes a client's SQLite database where the client keeps it,
// path with slashes under the directory, by the statements given.
func (c clients) database(path string, statements ...string) string {
	c.t.Helper()
	c.write(path, "")
	full := filepath.Join(c.dir, filepath.FromSlash(path))
	db, err := sql.Open("sqlite", full)
	if err != nil {
		c.t.Fatal(err)
	}
	defer db.Close()
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			c.t.Fatalf("%s: %v", s, err)
		}
	}
	return full
}

func clientIndex(t *testing.T, name string) int {
	t.Helper()
	for i, f := range clientFiles {
		if f.client == name {
			return i
		}
	}
	t.Fatalf("no client %s", name)
	return -1
}

// What Clash Nyanpasu writes now: the plan deeper in each profile, under
// config, source, subscription.
func TestClientSubsOfNyanpasuNow(t *testing.T) {
	c := newClients(t)
	c.write("clash-nyanpasu/profiles.yaml", `current:
- cQ-IZr_BZG88
items:
- uid: cQ-IZr_BZG88
  name: 宝可梦
  type: config
  config:
    type: file
    source:
      type: remote
      url: https://nyan.example.com/sub?token=s3cret-1
      subscription:
        upload: 4350857680
        download: 37105851874
        total: 64424509440
        expire: 1798616290
    option:
      update_interval: 1440
  updated: 1733650000
- uid: other
  name: 其他
  config:
    source:
      subscription: {upload: 1, download: 2, total: 3}
`)
	c.want("Nyanpasu as it writes now", kernel.SubscriptionInfo{Provider: "Clash Nyanpasu · 宝可梦", Upload: 4350857680, Download: 37105851874, Total: 64424509440, Expire: 1798616290})
}

// What GUI.for.Clash and GUI.for.SingBox write: a list of subscriptions,
// each with its plan among its keys and its expiry in milliseconds; every
// one that is not disabled is in use.
func TestClientSubsOfGUIFor(t *testing.T) {
	c := newClients(t)
	c.write("GUI.for.Clash/subscribes.yaml", `- id: ID_zsvk9woe
  name: 宝可梦
  upload: 4350947510
  download: 37106204583
  total: 64424509440
  expire: 1798616290000
  updateTime: 1733650000000
  type: Http
  url: https://gui.example.com/sub?token=s3cret-2
  website: ""
  disabled: false
  proxies:
    - id: a
      name: HK 01
      upload: 99
- id: ID_off
  name: 停用
  upload: 1
  total: 2
  disabled: true
  url: https://off.example.com/sub?token=s3cret-3
- id: ID_none
  name: 没有用量
  url: https://none.example.com/sub?token=s3cret-4
`)
	c.write("GUI.for.SingBox/subscribes.yaml", "- {id: x}\n- id: ID_sb\n  name: SB\n  upload: 5\n  download: 6\n  total: 70\n  expire: 0\n")
	c.want("GUI.for.Clash and GUI.for.SingBox",
		kernel.SubscriptionInfo{Provider: "GUI.for.Clash · 宝可梦", Upload: 4350947510, Download: 37106204583, Total: 64424509440, Expire: 1798616290},
		kernel.SubscriptionInfo{Provider: "GUI.for.SingBox · SB", Upload: 5, Download: 6, Total: 70})
}

// What Karing writes: its plan as it shows it, in units of 1024, and the
// day it expires.
func TestClientSubsOfKaring(t *testing.T) {
	c := newClients(t)
	c.write("karing/karing/karing_subscribe.json", `{"items":[
 {"groupid":"g1","remark":"宝可梦","urlOrPath":"https://k.example.com/sub?token=s3cret-5","enable":true,
  "traffic":{"updateTime":"2026-12-11 10:00:00","upload":"4.1 GB","download":"34.6 GB","total":"60.0 GB","expire":"2026-12-30","over_quota":false}},
 {"groupid":"g2","remark":"停用","urlOrPath":"https://k2.example.com/sub?token=s3cret-6","enable":false,
  "traffic":{"upload":"1 GB","download":"1 GB","total":"2 GB"}},
 {"groupid":"g3","remark":"本地","urlOrPath":"C:\\local.yaml","enable":true,"traffic":null}
]}`)
	day, _ := time.ParseInLocation("2006-01-02", "2026-12-30", time.Local)
	c.want("Karing", kernel.SubscriptionInfo{Provider: "Karing · 宝可梦",
		Upload: gib(4.1), Download: gib(34.6), Total: 60 << 30, Expire: day.Unix()})
}

// What Hiddify keeps: a database, with the profile in use marked active.
func TestClientSubsOfHiddify(t *testing.T) {
	c := newClients(t)
	c.database("Hiddify/hiddify/db.sqlite",
		`CREATE TABLE profile_entries (id TEXT PRIMARY KEY, type TEXT, active INTEGER, name TEXT, url TEXT, last_update TEXT, update_interval INTEGER, upload INTEGER, download INTEGER, total INTEGER, expire TEXT)`,
		`INSERT INTO profile_entries VALUES ('a', 'remote', 1, '宝可梦', 'https://h.example.com/sub?token=s3cret-7', '', 0, 4350857680, 37105851874, 64424509440, '2026-12-30T15:38:10.000 +08:00')`,
		`INSERT INTO profile_entries VALUES ('b', 'remote', 0, '其他', 'https://h2.example.com/sub?token=s3cret-8', '', 0, 1, 2, 3, NULL)`)
	c.want("Hiddify", kernel.SubscriptionInfo{Provider: "Hiddify · 宝可梦", Upload: 4350857680, Download: 37105851874, Total: 64424509440, Expire: 1798616290})
}

// What FlClash keeps now: a database of profiles, and the one in use named
// in its preferences.
func TestClientSubsOfFlClashDatabase(t *testing.T) {
	c := newClients(t)
	c.database("com.follow/clash/database.sqlite",
		`CREATE TABLE profiles (id INTEGER PRIMARY KEY, type TEXT, label TEXT, url TEXT, subscription_info TEXT)`,
		`INSERT INTO profiles VALUES (1733650000000, 'url', '机场 F', 'https://fl.example.com/sub?token=s3cret-9', '{"upload":1048576,"download":2097152,"total":107374182400,"expire":1798732800}')`,
		`INSERT INTO profiles VALUES (42, 'url', 'second', 'https://two.example.com/sub?token=s3cret-a', '{"upload":5,"download":6,"total":7000,"expire":0}')`)
	c.write("com.follow/clash/shared_preferences.json", `{"flutter.config":"{\"currentProfileId\":42,\"appSetting\":{}}"}`)
	c.want("FlClash's database", kernel.SubscriptionInfo{Provider: "FlClash · second", Upload: 5, Download: 6, Total: 7000})
}

// Of the clients that run, only those are read, and where a portable one
// keeps its data beside its program.
func TestClientSubsOfClientsThatRun(t *testing.T) {
	c := newClients(t)
	c.write("sparkle/profile.yaml", "current: a\nitems:\n  - id: a\n    name: S\n    extra:\n      upload: 1\n      download: 2\n      total: 3\n")
	portable := filepath.Join(c.dir, "Hiddify-portable")
	c.database("Hiddify-portable/hiddify_portable_data/db.sqlite",
		`CREATE TABLE profile_entries (name TEXT, active INTEGER, upload INTEGER, download INTEGER, total INTEGER, expire TEXT)`,
		`INSERT INTO profile_entries VALUES ('便携', 1, 10, 20, 300, '')`)
	sparkle := kernel.SubscriptionInfo{Provider: "Sparkle · S", Upload: 1, Download: 2, Total: 3}
	hiddify := kernel.SubscriptionInfo{Provider: "Hiddify · 便携", Upload: 10, Download: 20, Total: 300}

	at := func(programs map[int][]string, running bool) []kernel.SubscriptionInfo {
		return discoverClientSubs(clientPlaces{config: c.dir, local: c.dir, programs: programs, running: running})
	}
	if got := at(nil, false); !reflect.DeepEqual(got, []kernel.SubscriptionInfo{sparkle}) {
		t.Errorf("none running: %+v", got)
	}
	h := clientIndex(t, "Hiddify")
	if got := at(map[int][]string{h: {portable}}, true); !reflect.DeepEqual(got, []kernel.SubscriptionInfo{hiddify}) {
		t.Errorf("Hiddify running: %+v", got)
	}
	s := clientIndex(t, "Sparkle")
	if got := at(map[int][]string{h: {portable}, s: nil}, true); !reflect.DeepEqual(got, []kernel.SubscriptionInfo{sparkle, hiddify}) {
		t.Errorf("both running: %+v", got)
	}
}

func TestClientOfProgram(t *testing.T) {
	for name, want := range map[string]string{
		"Sparkle.exe": "Sparkle", "Clash Party.exe": "Clash Party", "Mihomo Party.exe": "Clash Party",
		"clash-verge.exe": "Clash Verge Rev", "verge-mihomo.exe": "Clash Verge Rev", "clash-nyanpasu.exe": "Clash Nyanpasu",
		"FlClash.exe": "FlClash", "GUI.for.Clash.exe": "GUI.for.Clash", "GUI.for.SingBox.exe": "GUI.for.SingBox",
		"Hiddify.exe": "Hiddify", "HiddifyCli.exe": "Hiddify", "karing.exe": "Karing", "karingService.exe": "Karing",
		"mihomo.exe": "", "v2rayN.exe": "", "explorer.exe": "",
	} {
		got := ""
		if i := clientOfProgram(name); i >= 0 {
			got = clientFiles[i].client
		}
		if got != want {
			t.Errorf("clientOfProgram(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestShownBytesAndExpiry(t *testing.T) {
	for s, want := range map[string]int64{
		"4.1 GB": gib(4.1), "512MB": 512 << 20, "1 KiB": 1024, "2 TB": 2 << 40, "100": 100, "100 B": 100,
		"": 0, "abc": 0, "1 XB": 0, "-1 GB": 0,
	} {
		if got := shownBytes(s); got != want {
			t.Errorf("shownBytes(%q) = %d, want %d", s, got, want)
		}
	}
	day, _ := time.ParseInLocation("2006-01-02", "2026-12-30", time.Local)
	for s, want := range map[string]int64{
		"1798616290": 1798616290, "1798616290000": 1798616290, "2026-12-30T15:38:10.000 +08:00": 1798616290,
		"2026-12-30T07:38:10Z": 1798616290, "2026-12-30": day.Unix(), "": 0, "长期": 0,
	} {
		if got := expiryOf(s); got != want {
			t.Errorf("expiryOf(%q) = %d, want %d", s, got, want)
		}
	}
}

// The subscriptions of v2rayN and Throne are read from the databases beside
// their programs, those enabled and not archived, by http or https alone.
func TestDiscoverClientLinks(t *testing.T) {
	c := newClients(t)
	c.database("v2rayN/guiConfigs/guiNDB.db",
		`CREATE TABLE SubItem (Id TEXT, Remarks TEXT, Url TEXT, Enabled INTEGER)`,
		`INSERT INTO SubItem VALUES ('1', 'import_sub', 'https://v.example.com/sub?token=s3cret-b', 1)`,
		`INSERT INTO SubItem VALUES ('2', 'off', 'https://off.example.com/sub', 0)`,
		`INSERT INTO SubItem VALUES ('3', 'empty', '', 1)`)
	c.database("Throne/config/throne.db",
		`CREATE TABLE groups (id INTEGER, archive INTEGER, name TEXT, url TEXT, info TEXT)`,
		`INSERT INTO groups VALUES (0, 0, 'Default', '', '')`,
		`INSERT INTO groups VALUES (1, 0, '宝可梦', 'https://t.example.com/sub?token=s3cret-c', '')`,
		`INSERT INTO groups VALUES (2, 1, 'old', 'https://old.example.com/sub', '')`,
		`INSERT INTO groups VALUES (3, 0, 'dup', 'https://v.example.com/sub?token=s3cret-b', '')`,
		`INSERT INTO groups VALUES (4, 0, 'file', 'file:///C:/x.txt', '')`)
	got := discoverClientLinks(map[int][]string{
		0: {filepath.Join(c.dir, "v2rayN"), c.dir},
		1: {filepath.Join(c.dir, "Throne")},
	})
	want := []ClientLink{
		{Client: "v2rayN", Name: "import_sub", URL: "https://v.example.com/sub?token=s3cret-b"},
		{Client: "Throne", Name: "宝可梦", URL: "https://t.example.com/sub?token=s3cret-c"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("links %+v, want %+v", got, want)
	}
	if got := discoverClientLinks(nil); got != nil {
		t.Errorf("of no client that runs: %+v", got)
	}
	for name, want := range map[string]int{"v2rayN.exe": 0, "Throne.exe": 1, "Sparkle.exe": -1} {
		if got := linkClientOf(name); got != want {
			t.Errorf("linkClientOf(%q) = %d", name, got)
		}
	}
}

// gib is so many GiB, in bytes, as a client that shows it rounded says.
func gib(n float64) int64 { return int64(n * (1 << 30)) }
