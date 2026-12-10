package quota

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"flowtrace/internal/kernel"
)

// clients is a directory of settings, as the user's is, with the files
// of clients a test writes into it.
type clients struct {
	t   *testing.T
	dir string
}

func newClients(t *testing.T) clients {
	t.Helper()
	return clients{t: t, dir: t.TempDir()}
}

// write puts a file of a client where the client keeps it, path with
// slashes under the directory.
func (c clients) write(path, content string) {
	c.t.Helper()
	full := filepath.Join(c.dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

// found is what is read of the directory, checked to hold nothing of a
// profile's address: the tests write every address with the word s3cret in
// it.
func (c clients) found() []kernel.SubscriptionInfo {
	c.t.Helper()
	subs := discoverClientSubsIn(c.dir)
	if raw := fmt.Sprintf("%+v", subs); strings.Contains(raw, "s3cret") || strings.Contains(raw, "://") {
		c.t.Errorf("an address among what was read: %s", raw)
	}
	return subs
}

func (c clients) want(when string, want ...kernel.SubscriptionInfo) {
	c.t.Helper()
	if got := c.found(); !reflect.DeepEqual(got, want) {
		c.t.Errorf("%s: read %+v, want %+v", when, got, want)
	}
}

// What Sparkle and Clash Party (once Mihomo Party) write: a list of profiles indented under
// items, each with what its subscription said under extra, and the one in
// use named by current, wherever in the file it stands.
func TestClientSubsOfSparkleAndClashParty(t *testing.T) {
	c := newClients(t)
	c.want("no client at all")
	if got := discoverClientSubsIn(""); got != nil {
		t.Errorf("no directory: %+v", got)
	}
	if got := discoverClientSubsIn(filepath.Join(c.dir, "none", "there")); got != nil {
		t.Errorf("a directory that is not there: %+v", got)
	}

	// A mapping in a block, with the line ends of Windows, comments, and a
	// name in quotes; the profile in use is the second.
	c.write("sparkle/profile.yaml", strings.ReplaceAll(`# written by Sparkle
items:
  - id: 18c0e1a2b3c
    type: remote
    name: 备用机场
    url: https://backup.example.com/sub?token=s3cret-1
    interval: 0
    extra:
      upload: 1
      download: 2
      total: 3
      expire: 4
    updated: 1733650000000
  - id: 19d4f00aa11
    type: remote
    name: "机场 A: \"Pro\"" # the one in use
    url: 'https://a.example.com/api/v1/client/subscribe?token=s3cret-2'
    interval: 1440
    override:
      - name: not the profile's
        extra:
          total: 999
    extra:
      upload: 1073741824   # 1 GB
      download: 53687091200
      total: 214748364800
      expire: 1798732800
    useProxy: false
  - id: local1
    type: local
    name: 本地配置
current: 19d4f00aa11
`, "\n", "\r\n"))
	airport := kernel.SubscriptionInfo{Provider: `Sparkle · 机场 A: "Pro"`, Upload: 1 << 30, Download: 50 << 30, Total: 200 << 30, Expire: 1798732800}
	c.want("Sparkle", airport)

	// The same of Clash Party, with current first and the plan on one
	// line, its numbers as a client may write them.
	c.write("mihomo-party/profile.yaml", `current: 'p2'
items:
  - id: p1
    name: one
    url: https://one.example.com/sub?token=s3cret-3
    extra: { upload: 5, download: 6, total: 7, expire: 8 }
  - id: p2
    name: 'It''s mine'
    url: https://two.example.com/sub?token=s3cret-4
    extra: {upload: 1.0E9, "download": '2000000000', total: 100000000000.0, expire: 0, plan: pro}
`)
	party := kernel.SubscriptionInfo{Provider: "Clash Party · It's mine", Upload: 1e9, Download: 2e9, Total: 1e11}
	c.want("Sparkle and Clash Party", airport, party)

	// Without a profile in use, the one profile that says something is it.
	c.write("sparkle/profile.yaml", `items:
  - id: a
    name: 只有一个
    url: https://a.example.com/sub?token=s3cret
    extra:
      upload: 10
      download: 20
      total: 1000
  - id: b
    name: 本地
    type: local
`)
	only := kernel.SubscriptionInfo{Provider: "Sparkle · 只有一个", Upload: 10, Download: 20, Total: 1000}
	c.want("no profile in use, one that says something", only, party)
	// Of several, none is.
	c.write("sparkle/profile.yaml", `items:
  - id: a
    name: one
    extra: {upload: 10, download: 20, total: 1000}
  - id: b
    name: two
    extra: {upload: 1, download: 2, total: 3}
`)
	c.want("no profile in use, two that say something", party)
	// The profile in use says nothing of a plan: a local file, or a
	// subscription without the header.
	c.write("sparkle/profile.yaml", `current: b
items:
  - id: a
    name: one
    extra: {upload: 10, download: 20, total: 1000}
  - id: b
    name: two
    extra:
      upload: 0
      download: 0
      total: 0
      expire: 1798732800
`)
	c.want("the profile in use says nothing", party)
	// Traffic used without a quota is something said; a name that is an
	// address is no name, and a profile without one is called by its client.
	c.write("sparkle/profile.yaml", `current: b
items:
  - id: b
    name: https://b.example.com/sub?token=s3cret
    extra:
      upload: 5
      download: 6
`)
	c.write("mihomo-party/profile.yaml", "current: x\nitems:\n  - id: x\n    extra: {total: 9}\n")
	c.want("used without a quota, and no names",
		kernel.SubscriptionInfo{Provider: "Sparkle", Upload: 5, Download: 6}, kernel.SubscriptionInfo{Provider: "Clash Party", Total: 9})
}

// What Clash Verge Rev and Clash Nyanpasu write: the entries of items at
// the margin, known by uid, among entries that are no subscriptions, with
// lists of their own inside them.
func TestClientSubsOfClashVergeAndNyanpasu(t *testing.T) {
	c := newClients(t)
	c.write("io.github.clash-verge-rev.clash-verge-rev/profiles.yaml", `current: RaBcD123
chain: []
valid:
- dns
items:
- uid: Merge
  type: merge
  name: null
  file: Merge.yaml
- uid: RaBcD123
  type: remote
  name: My Airport
  file: RaBcD123.yaml
  desc: null
  url: https://verge.example.com/sub?token=s3cret-5
  selected:
  - name: Proxy
    now: HK 01
  - name: Auto
    now: JP 02
  extra:
    upload: 100
    download: 200
    total: 1000
    expire: 1798732800
  updated: 1733650000
  option:
    with_proxy: false
    update_interval: 1440
- uid: Rother999
  type: remote
  name: Other
  url: https://other.example.com/sub?token=s3cret-6
  extra:
    upload: 7
    download: 8
    total: 9
    expire: 0
`)
	verge := kernel.SubscriptionInfo{Provider: "Clash Verge Rev · My Airport", Upload: 100, Download: 200, Total: 1000, Expire: 1798732800}
	c.want("Clash Verge Rev", verge)

	// Nyanpasu names the profiles in use as a list.
	c.write("clash-nyanpasu/profiles.yaml", `current:
- rNyan0001
chain: []
items:
- uid: rNyan0000
  type: remote
  name: unused
  url: https://unused.example.com/sub?token=s3cret-7
  extra:
    upload: 1
    download: 1
    total: 1
- uid: rNyan0001
  type: remote
  name: 喵喵
  url: https://nyan.example.com/sub?token=s3cret-8
  extra:
    upload: 11
    download: 22
    total: 3300
    expire: 1798732800
`)
	nyan := kernel.SubscriptionInfo{Provider: "Clash Nyanpasu · 喵喵", Upload: 11, Download: 22, Total: 3300, Expire: 1798732800}
	c.want("Clash Verge Rev and Clash Nyanpasu", verge, nyan)

	// As a list on one line, and where the client keeps its files on
	// Windows: the first place that has the profile goes before the other.
	c.write("Clash Nyanpasu/config/profiles.yaml", "current: [ rNyan0001, rWin ]\nitems:\n"+
		"- {uid: rNyan0001, name: 喵喵, extra: {upload: 999, total: 999}}\n"+
		"- { uid: rWin, name: \"win, dows\", url: \"https://win.example.com/sub?token=s3cret-9\", extra: { upload: 1, download: 2, total: 30 } }\n")
	c.want("Nyanpasu in both places", verge, nyan, kernel.SubscriptionInfo{Provider: "Clash Nyanpasu · win, dows", Upload: 1, Download: 2, Total: 30})
}

// What FlClash writes: JSON, the profile in use named by its id, a text or
// a number.
func TestClientSubsOfFlClash(t *testing.T) {
	c := newClients(t)
	file := func(current any, profiles ...map[string]any) string {
		raw, err := json.Marshal(map[string]any{"appSetting": map[string]any{"locale": "zh_CN"}, "profiles": profiles, "currentProfileId": current})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	one := map[string]any{"id": "1733650000000", "label": "机场 F", "url": "https://fl.example.com/sub?token=s3cret-a",
		"autoUpdate": true, "subscriptionInfo": map[string]any{"upload": 1 << 20, "download": 2 << 20, "total": 100 << 30, "expire": 1798732800}}
	two := map[string]any{"id": 42, "label": "second", "url": "https://two.example.com/sub?token=s3cret-b",
		"userInfo": map[string]any{"upload": "5", "download": 6.0, "total": 7e3, "expire": nil}}
	local := map[string]any{"id": "local", "label": "本地", "subscriptionInfo": nil}

	c.write("com.follow.clash/config.json", file("1733650000000", one, two, local))
	first := kernel.SubscriptionInfo{Provider: "FlClash · 机场 F", Upload: 1 << 20, Download: 2 << 20, Total: 100 << 30, Expire: 1798732800}
	c.want("the first profile in use", first)
	// The other, known by a number, with its plan as FlClash wrote it before.
	c.write("com.follow.clash/config.json", file(42, one, two, local))
	c.want("the second profile in use", kernel.SubscriptionInfo{Provider: "FlClash · second", Upload: 5, Download: 6, Total: 7000})
	// None in use: of two that say something, none is taken; of one, that one.
	c.write("com.follow.clash/config.json", file(nil, one, two, local))
	c.want("no profile in use, of two")
	c.write("com.follow.clash/config.json", "\xef\xbb\xbf"+file(nil, one, local))
	c.want("no profile in use, of one", first)
	// A profile in use that is not there, or says nothing.
	c.write("com.follow.clash/config.json", file("gone", one, two))
	c.want("a profile in use that is gone")
	c.write("com.follow.clash/config.json", file("local", one, local))
	c.want("a profile in use without a plan")
	// Where FlClash keeps its file on Windows.
	c.write("com.follow.clash/config.json", `{"profiles": "none"}`)
	c.write("com.follow/clash/config.json", file("1733650000000", one))
	c.want("on Windows", first)
}

// A file that is not what it should be tells nothing, and breaks nothing:
// cut short, no YAML at all, no file, or larger than is read.
func TestClientSubsOfBrokenFiles(t *testing.T) {
	c := newClients(t)
	whole := "current: a\nitems:\n  - id: a\n    name: whole\n    url: https://a.example.com/sub?token=s3cret\n    extra:\n      upload: 1\n      download: 2\n      total: 3\n"
	for name, content := range map[string]string{
		"empty":                "",
		"spaces":               " \r\n\t\r\n",
		"binary":               "\x00\x01\x02\xff\xfe items: \x00\n- id",
		"no list":              "current: a\nitems: 5\n",
		"an empty list":        "current: a\nitems: []\n",
		"a list never closed":  "current: a\nitems: [ {id: a, extra: {total: 5}\n",
		"a plan never closed":  "current: a\nitems:\n  - id: a\n    extra: { total: 5\n",
		"a quote never closed": "current: \"a\nitems:\n  - id: \"a\n    extra:\n      total: \"5\n",
		"numbers that are not": "current: a\nitems:\n  - id: a\n    extra:\n      upload: abc\n      download: -5\n      total: NaN\n      expire: 1e400\n",
		"a plan that is null":  "current: a\nitems:\n  - id: a\n    extra: null\n    name: x\n",
		"keys alone":           "current:\nitems:\n  -\n  - \n  - id:\n    extra:\n",
		"deeper than it reads": "current: a\nitems:\n  - id: a\n    option:\n      extra:\n        total: 5\n",
		"JSON":                 `{"current": "a", "items": [{"id": "a", "extra": {"total": 5}}]`,
	} {
		c.write("sparkle/profile.yaml", content)
		c.want(name)
	}
	for name, content := range map[string]string{
		"empty":            "",
		"not JSON":         "current: a\nitems: []\n",
		"cut short":        `{"currentProfileId": "a", "profiles": [{"id": "a", "subscriptionInfo": {"total": 5`,
		"of another shape": `{"currentProfileId": {"id": "a"}, "profiles": {"a": {"total": 5}}}`,
		"a list":           `[1, 2, 3]`,
		"numbers as lists": `{"currentProfileId": "a", "profiles": [{"id": "a", "label": ["x"], "subscriptionInfo": {"total": [5], "upload": {"n": 1}}}]}`,
	} {
		c.write("com.follow.clash/config.json", content)
		c.want("FlClash, " + name)
	}

	// A directory where the file should be.
	if err := os.MkdirAll(filepath.Join(c.dir, "mihomo-party", "profile.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	c.want("a directory for a file")

	// A file is read whole up to the most that is read, and not at all past
	// it: what stands at its start is not taken for all of it.
	c.write("sparkle/profile.yaml", whole)
	read := kernel.SubscriptionInfo{Provider: "Sparkle · whole", Upload: 1, Download: 2, Total: 3}
	c.want("a whole file", read)
	padding := strings.Repeat("# "+strings.Repeat("x", 61)+"\n", 1<<14) // 1 MiB of comments
	c.write("sparkle/profile.yaml", whole+padding+padding[:len(padding)-len(whole)])
	if fi, err := os.Stat(filepath.Join(c.dir, "sparkle", "profile.yaml")); err != nil || fi.Size() != clientFileMost {
		t.Fatalf("the file is of %d bytes, want %d: %v", fi.Size(), clientFileMost, err)
	}
	c.want("a file as large as is read", read)
	c.write("sparkle/profile.yaml", whole+padding+padding)
	c.want("a file larger than is read")
}

// The lines of a profile that are not looked for are passed over, whatever
// they hold: a key of the same name deeper in, a text over several lines, a
// list of the profile's own.
func TestYAMLProfiles(t *testing.T) {
	current, profiles := yamlProfiles([]byte(`%YAML 1.2
---
"current": [ 'b' , "c d" ]   # two in use
other:
  current: wrong
  items:
    - id: wrong
      extra: {total: 1}
items:
    -   id: a
        name: plain # not part of the name
        desc: |
          id: wrong
          extra:
            total: 111
        extra:
            upload: 1
            # a comment among them
            download: 2

            total: 3
            nested:
              total: 999
            expire: 4
        id2: wrong
    - name: "tab\there é 中 \x41 \U0001F680 \"q\" \\"
      uid: b
      extra: {
        upload: 10,
        download: 20,
        total: 30
      }
      extra2: {total: 5}
    -
      id: "c d"
      name: 'a # that is no comment'
      rules:
        - id: wrong
          name: wrong
      extra: {"upload":7,"download":8,"total":9,"expire":"10"}
    - id: d
      name: Bob's {airport}, [1]
      extra: {total: 77, note: Bob's, other: [1, {a: b}], expire: 5}
tail: 1
`))
	if !reflect.DeepEqual(current, []string{"b", "c d"}) {
		t.Errorf("in use: %q", current)
	}
	want := []clientProfile{
		{id: "a", name: "plain", upload: 1, download: 2, total: 3, expire: 4},
		{uid: "b", name: "tab\there é 中 A 🚀 \"q\" \\", upload: 10, download: 20, total: 30},
		{id: "c d", name: "a # that is no comment", upload: 7, download: 8, total: 9, expire: 10},
		{id: "d", name: "Bob's {airport}, [1]", total: 77, expire: 5},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Errorf("profiles:\n%+v\nwant\n%+v", profiles, want)
	}
	if got := activeProfiles(current, profiles); !reflect.DeepEqual(got, want[1:3]) {
		t.Errorf("in use: %+v", got)
	}

	// The values of a line, as they are written.
	for value, want := range map[string]string{
		"": "", "  ": "", "plain": "plain", " a b  ": "a b", "a#b": "a#b", "a # b": "a", "a\t# b": "a", "'a # b' # c": "a # b",
		`"a \" b" # c`: `a " b`, "''": "", `""`: "", "'it''s'": "it's", "null": "", "~": "", "Null": "", "nullable": "nullable",
		"|": "", ">-": "", `"open`: "", "'open": "", `"\x4`: "", `"a\`: "", `"\x41中"`: "A中", "123": "123", "#x": "#x",
	} {
		if got := yamlScalar(value); got != want {
			t.Errorf("yamlScalar(%q) = %q, want %q", value, got, want)
		}
	}
	// A profile's name is shown on one line, and not at any length.
	long := strings.Repeat("名", 80)
	for name, want := range map[string]string{
		"  机场 A  ": "机场 A", "two\nlines\tand\x00more": "two lines and more", "https://x.example.com/sub?token=s3cret": "",
		"see vmess://c2VjcmV0": "", long: strings.Repeat("名", profileNameMost-1) + "…", "": "",
	} {
		if got := profileName(name); got != want {
			t.Errorf("profileName(%q) = %q, want %q", name, got, want)
		}
	}
	// What a subscription read from a client's file is called.
	for source, client := range map[string]bool{
		"Sparkle": true, "Sparkle · 机场": true, "Mihomo Party · x": true, "Clash Party · x": true, "Clash Party": true, "Clash Verge Rev · x": true, "Clash Nyanpasu": true, "FlClash · 1": true,
		"": false, "机场A": false, "Sparkle2": false, "Sparkle Pro · x": false, "subscription": false, "sparkle · x": false,
	} {
		if got := ClientSource(source); got != client {
			t.Errorf("ClientSource(%q) = %v, want %v", source, got, client)
		}
	}
}
