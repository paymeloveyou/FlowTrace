package clashjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"unicode"
	"unsafe"

	"flowtrace/internal/kernel"
)

// What a mihomo writes, in all its fields: a connection through a proxy
// with its process looked up, one that leaves directly, one to an address
// alone, and one whose names are written with escapes.
const mihomoJSON = `{"downloadTotal":1844674407,"uploadTotal":98765432,"connections":[
{"id":"6f1c2c1e-7a36-4c1d-9a3b-2a64a0b5d3e1","metadata":{"network":"tcp","type":"HTTPS","sourceIP":"198.18.0.1","destinationIP":"142.250.66.78","sourceGeoIP":null,"destinationGeoIP":["US"],"sourceIPASN":"","destinationIPASN":"AS15169 Google LLC","sourcePort":"52344","destinationPort":"443","inboundIP":"127.0.0.1","inboundPort":"7890","inboundName":"DEFAULT-MIXED","inboundUser":"","host":"www.google.com","dnsMode":"fake-ip","uid":0,"process":"chrome.exe","processPath":"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe","specialProxy":"","specialRules":"","remoteDestination":"142.250.66.78","dscp":0,"sniffHost":"www.google.com"},"upload":18432,"download":734003,"start":"2026-12-08T09:12:33.1234567+08:00","chains":["🇭🇰 香港 01 [2x]","🚀 节点选择"],"providerChains":["机场A"],"rule":"RuleSet","rulePayload":"proxy"},
{"id":"0b9e0b44-1a8c-4f9e-8d55-1f1b0b6f5d2a","metadata":{"network":"udp","type":"Tun","sourceIP":"198.18.0.1","destinationIP":"223.5.5.5","sourceGeoIP":null,"destinationGeoIP":null,"sourceIPASN":"","destinationIPASN":"","sourcePort":"61000","destinationPort":"53","inboundIP":"","inboundPort":"0","inboundName":"DEFAULT-TUN","inboundUser":"","host":"","dnsMode":"normal","uid":0,"process":"","processPath":"","specialProxy":"","specialRules":"","remoteDestination":"","dscp":0,"sniffHost":""},"upload":64,"download":128,"start":"2026-12-08T09:12:34Z","chains":["DIRECT"],"providerChains":[],"rule":"Match","rulePayload":""},
{"id":"a","metadata":{"host":"API.Example.COM.","destinationIP":"2606:4700::6810:84e5","process":"\u5fae\u4fe1.exe","sniffHost":"","nested":{"deep":[1,2,{"x":[true,false,null]}],"s":"\"\\/\b\f\n\r\t\u0000"}},"upload":0,"download":-0,"chains":["a","b","c","d"],"rule":"GeoSite","rulePayload":"geolocation-!cn"},
{"id":"esc\"aped\\id","metadata":{"host":"\ud83d\ude80.example","sniffHost":"x\u00e9y","process":"C:\\Tools\\a\u0020b.exe"},"upload":9223372036854775807,"download":0,"chains":["\ud83d\ude80 \u8282\u70b9"],"rule":"DOMAIN-SUFFIX","rulePayload":"example"}
],"memory":123456789}`

// What the sing-box 1.14.8 of the lab answered, and what it writes on
// Windows with route.find_process.
const (
	singboxDockerJSON = `{"connections":[{"chains":["direct","PROXY"],"download":1048837,"id":"bc346190-d79f-47c4-9c26-6809a94de0ed","metadata":{"destinationIP":"","destinationPort":"80","dnsMode":"normal","host":"target","network":"tcp","processPath":"","sourceIP":"172.22.0.1","sourcePort":"46922","type":"mixed/mixed-in"},"rule":"domain=target =\u003e route(PROXY)","rulePayload":"","start":"2026-12-07T15:37:02.346282431Z","upload":76}],"downloadTotal":7341859,"memory":5824512,"uploadTotal":570}`

	singboxWindowsJSON = `{"connections":[
	{"chains":["hk-01","auto","PROXY"],"download":16384,"id":"c1","metadata":{"destinationIP":"","destinationPort":"443","dnsMode":"normal","host":"api.example.com","network":"tcp","processPath":"C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe","sourceIP":"127.0.0.1","sourcePort":"50112","type":"mixed/mixed-in"},"rule":"final","rulePayload":"","start":"2026-12-07T15:40:11.001Z","upload":2048},
	{"chains":["direct"],"download":4096,"id":"c2","metadata":{"destinationIP":"203.0.113.9","destinationPort":"80","dnsMode":"normal","host":"","network":"tcp","processPath":"C:\\Windows\\System32\\curl.exe","sourceIP":"127.0.0.1","sourcePort":"50113","type":"mixed/mixed-in"},"rule":"ip_cidr=203.0.113.0/24 =\u003e route(direct)","rulePayload":"","start":"2026-12-07T15:40:12.330Z","upload":2048},
	{"chains":[],"download":1,"id":"c3","metadata":{"process":" ","processPath":"/usr/bin/curl/"},"rule":" domain_suffix=.cn  =>  route(direct) ","rulePayload":"cn","upload":1}],"downloadTotal":20480,"memory":11534336,"uploadTotal":4096}`
)

// mihomoWire and singboxWire are /connections as encoding/json read it,
// and the clients made their snapshots of before there was a Parser.
type mihomoWire struct {
	DownloadTotal int64 `json:"downloadTotal"`
	UploadTotal   int64 `json:"uploadTotal"`
	Connections   []struct {
		ID       string `json:"id"`
		Upload   int64  `json:"upload"`
		Download int64  `json:"download"`
		Metadata struct {
			Host          string `json:"host"`
			SniffHost     string `json:"sniffHost"`
			DestinationIP string `json:"destinationIP"`
			Process       string `json:"process"`
		} `json:"metadata"`
		Chains      []string `json:"chains"`
		Rule        string   `json:"rule"`
		RulePayload string   `json:"rulePayload"`
	} `json:"connections"`
}

type singboxWire struct {
	DownloadTotal int64 `json:"downloadTotal"`
	UploadTotal   int64 `json:"uploadTotal"`
	Connections   []struct {
		ID       string `json:"id"`
		Upload   int64  `json:"upload"`
		Download int64  `json:"download"`
		Metadata struct {
			Host          string `json:"host"`
			SniffHost     string `json:"sniffHost"`
			DestinationIP string `json:"destinationIP"`
			Process       string `json:"process"`
			ProcessPath   string `json:"processPath"`
		} `json:"metadata"`
		Chains      []string `json:"chains"`
		Rule        string   `json:"rule"`
		RulePayload string   `json:"rulePayload"`
	} `json:"connections"`
}

// reference is the snapshot the clients made of an answer with
// encoding/json, as they read it: one value from the body.
func reference(d Dialect, data []byte) (*kernel.Snapshot, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if d == SingBox {
		var w singboxWire
		if err := dec.Decode(&w); err != nil {
			return nil, err
		}
		s := &kernel.Snapshot{UploadTotal: w.UploadTotal, DownloadTotal: w.DownloadTotal, Conns: make([]kernel.Conn, len(w.Connections))}
		for i := range w.Connections {
			wc, k := &w.Connections[i], &s.Conns[i]
			k.ID, k.Upload, k.Download = wc.ID, wc.Upload, wc.Download
			k.Host, k.Sniffed, k.DestIP = wc.Metadata.Host, wc.Metadata.SniffHost, wc.Metadata.DestinationIP
			k.Process = refProcessName(wc.Metadata.Process, wc.Metadata.ProcessPath)
			if n := len(wc.Chains); n > 0 {
				k.Node, k.Group = wc.Chains[0], wc.Chains[n-1]
			}
			k.Rule = refNormalizeRule(wc.Rule, wc.RulePayload)
		}
		return s, nil
	}
	var w mihomoWire
	if err := dec.Decode(&w); err != nil {
		return nil, err
	}
	s := &kernel.Snapshot{UploadTotal: w.UploadTotal, DownloadTotal: w.DownloadTotal, Conns: make([]kernel.Conn, len(w.Connections))}
	for i := range w.Connections {
		wc, k := &w.Connections[i], &s.Conns[i]
		k.ID, k.Upload, k.Download = wc.ID, wc.Upload, wc.Download
		k.Host, k.Sniffed, k.DestIP = wc.Metadata.Host, wc.Metadata.SniffHost, wc.Metadata.DestinationIP
		k.Process = wc.Metadata.Process
		if n := len(wc.Chains); n > 0 {
			k.Node, k.Group = wc.Chains[0], wc.Chains[n-1]
		}
		k.Rule = wc.Rule
		if wc.RulePayload != "" {
			k.Rule += "(" + wc.RulePayload + ")"
		}
	}
	return s, nil
}

func refIsSlash(r rune) bool { return r == '\\' || r == '/' }

func refProcessName(process, processPath string) string {
	if p := strings.TrimSpace(process); p != "" {
		return p
	}
	path := strings.TrimRightFunc(strings.TrimSpace(processPath), refIsSlash)
	if i := strings.LastIndexFunc(path, refIsSlash); i >= 0 {
		path = path[i+1:]
	}
	return path
}

func refNormalizeRule(rule, payload string) string {
	if before, _, ok := strings.Cut(rule, " => "); ok {
		rule = before
	}
	rule = strings.TrimSpace(rule)
	if payload != "" {
		rule += "(" + payload + ")"
	}
	return rule
}

var dialects = []Dialect{Mihomo, SingBox}

func (d Dialect) String() string {
	if d == SingBox {
		return "sing-box"
	}
	return "mihomo"
}

// same reports how a Parser's reading of data differs from encoding/json's,
// "" when it does not: an error for an error, and else the same snapshot.
// Values are compared only when no object has a name twice, where the two
// may keep different parts of it.
func same(p *Parser, data []byte) string {
	want, wantErr := reference(p.Dialect, data)
	got, err := p.Parse(data)
	switch {
	case (err == nil) != (wantErr == nil):
		return fmt.Sprintf("error %v, encoding/json's %v", err, wantErr)
	case err != nil:
		if got != nil {
			return fmt.Sprintf("a snapshot %+v with the error %v", got, err)
		}
		return ""
	case twice(data):
		return ""
	case !reflect.DeepEqual(got, want):
		return fmt.Sprintf("snapshot\n %+v\nencoding/json's\n %+v", got, want)
	}
	return ""
}

// twice reports whether an object of the JSON value data starts with has
// a name twice, in any case of its letters, as encoding/json matches them.
func twice(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	type level struct {
		object bool
		names  map[string]bool
		key    bool // the next token of an object is a name
	}
	var stack []*level
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		var top *level
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if top != nil && top.object && top.key {
			if name, ok := tok.(string); ok {
				f := fold(name)
				if top.names[f] {
					return true
				}
				top.names[f] = true
				top.key = false
				continue
			}
		}
		switch tok {
		case json.Delim('{'):
			if top != nil && top.object {
				top.key = true
			}
			stack = append(stack, &level{object: true, names: map[string]bool{}, key: true})
		case json.Delim('['):
			if top != nil && top.object {
				top.key = true
			}
			stack = append(stack, &level{})
		case json.Delim('}'), json.Delim(']'):
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return false
			}
		default:
			if top != nil && top.object {
				top.key = true
			}
		}
	}
}

// fold is a name as all names bytes.EqualFold takes for it are: each
// letter the least of those it folds with.
func fold(s string) string {
	var b strings.Builder
	for _, r := range s {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		b.WriteRune(least)
	}
	return b.String()
}

// The answers of both kernels are read as encoding/json reads them, by one
// Parser after another and by one Parser again and again.
func TestParseAsEncodingJSON(t *testing.T) {
	cases := map[string]string{
		"mihomo":          mihomoJSON,
		"sing-box docker": singboxDockerJSON,
		"sing-box win":    singboxWindowsJSON,

		"empty object":         `{}`,
		"null":                 `null`,
		"null with space":      " \t\r\n null \n",
		"connections null":     `{"downloadTotal":7,"uploadTotal":5,"connections":null}`,
		"connections empty":    `{"downloadTotal":7,"uploadTotal":5,"connections":[]}`,
		"connections spaced":   `{ "connections" : [ ] , "uploadTotal" : 1 }`,
		"no connections":       `{"downloadTotal":7,"uploadTotal":5,"memory":1}`,
		"totals null":          `{"downloadTotal":null,"uploadTotal":null,"connections":[{}]}`,
		"empty connection":     `{"connections":[{}]}`,
		"null connection":      `{"connections":[null,{"id":"x"},null]}`,
		"null fields":          `{"connections":[{"id":null,"upload":null,"download":null,"metadata":null,"chains":null,"rule":null,"rulePayload":null}]}`,
		"null metadata fields": `{"connections":[{"metadata":{"host":null,"sniffHost":null,"destinationIP":null,"process":null,"processPath":null}}]}`,
		"chains":               `{"connections":[{"chains":[]},{"chains":["one"]},{"chains":["a","b"]},{"chains":["a",null]},{"chains":[null,"b"]},{"chains":["","x",""]}]}`,
		"numbers": `{"downloadTotal":-9223372036854775808,"uploadTotal":9223372036854775807,"connections":[
			{"upload":0,"download":-0},{"upload":-1,"download":1234567890123}]}`,
		"unknown everywhere": `{"a":{"b":[{"c":{}},[],[[]],"s",1.5e-3,-0.0,true,false,null]},"connections":[
			{"x":[{"y":{"z":"w"}}],"metadata":{"q":{"r":[1,{"s":null}]},"host":"h","t":[]},"id":"i","u":{}}],"z":"\u00e9"}`,
		"escapes":       `{"connections":[{"id":"\"\\\/\b\f\n\r\t","metadata":{"host":"\u0041\u00e9\u4e2d\ud83d\ude80","sniffHost":"\ud800","destinationIP":"\udc00x","process":"\ud800\u0041"},"rule":"\ud83d\ud83d","rulePayload":"\udbff\udfff","chains":["\u0000","\u001f\u007f"]}]}`,
		"windows paths": `{"connections":[{"metadata":{"process":"C:\\Program Files\\App\\app.exe","processPath":"C:\\Windows\\System32\\curl.exe"}}]}`,
		"raw utf8":      `{"connections":[{"id":"连接","metadata":{"host":"例子.中国","process":"🚀.exe"},"chains":["🇭🇰 香港 01 [2x]","🚀 节点选择"]}]}`,
		"invalid utf8":  "{\"connections\":[{\"id\":\"a\xffb\",\"metadata\":{\"host\":\"\xc3\x28\",\"process\":\"\xed\xa0\x80\"},\"rule\":\"\xef\xbf\xbd\xff\"}]}",
		"folded names":  `{"DownloadTotal":1,"UPLOADTOTAL":2,"Connections":[{"ID":"i","UPLOAD":3,"Download":4,"MetaData":{"HOST":"h","sniffhost":"s","DestinationIp":"d","PROCESS":"p","processpath":"/x/y"},"Chains":["n"],"RULE":"r","RulePayLoad":"q"}]}`,
		"unicode folds": `{"connections":[{"metadata":{"hoſt":"long s","proceſs":"p","ſniffHoſt":"s"},"chainſ":["k"]}]}`,
		"escaped names": `{"\u0063onnections":[{"\u0069d":"i","m\u0065tadata":{"h\u006fst":"h"},"rul\u0065":"r"}]}`,
		"almost names":  `{"connection":[1],"connectionss":2,"conns":[{}],"connections":[{"i":1,"ids":2,"metadat":3,"host":4,"chain":5,"rules":6}]}`,
		"trailing":      `{"connections":[{"id":"a"}]} trailing garbage {`,
		"trailing null": `nullx`,
		"long name":     `{"connections":[{"id":"` + strings.Repeat("x", 300) + `","metadata":{"host":"` + strings.Repeat("h", 1000) + `"}}]}`,
		"rule arrows":   `{"connections":[{"rule":"a => b => c"},{"rule":"=>"},{"rule":" => "},{"rule":"x =>"},{"rule":"","rulePayload":"p"}]}`,

		"empty":           ``,
		"space":           "  \n",
		"array":           `[]`,
		"string":          `"connections"`,
		"number":          `12`,
		"true":            `true`,
		"truncated":       `{"connections":[{"id":"a"`,
		"trailing comma":  `{"connections":[{"id":"a",}]}`,
		"trailing comma2": `{"connections":[{"id":"a"},]}`,
		"missing colon":   `{"connections" []}`,
		"missing comma":   `{"connections":[] "uploadTotal":1}`,
		"single quotes":   `{'connections':[]}`,
		"bad escape":      `{"connections":[{"id":"\x"}]}`,
		"bad unicode":     `{"connections":[{"id":"\u12g4"}]}`,
		"short unicode":   `{"connections":[{"id":"\u12"}]}`,
		"control char":    "{\"connections\":[{\"id\":\"a\tb\"}]}",
		"control in skip": "{\"memory\":\"a\nb\",\"connections\":[]}",
		"bad in skip":     `{"memory":[1,2,],"connections":[]}`,
		"bad number skip": `{"memory":01,"connections":[]}`,
		"number 1.":       `{"memory":1.,"connections":[]}`,
		"number .5":       `{"memory":.5,"connections":[]}`,
		"number -":        `{"memory":-,"connections":[]}`,
		"number 1e":       `{"memory":1e,"connections":[]}`,
		"number +1":       `{"memory":+1,"connections":[]}`,
		"good numbers":    `{"memory":[0,-0,1.5,-1.5e10,1E+2,2e-2,0.0],"connections":[]}`,
		"float total":     `{"uploadTotal":1.5}`,
		"exp total":       `{"uploadTotal":1e3}`,
		"big total":       `{"uploadTotal":9223372036854775808}`,
		"small total":     `{"uploadTotal":-9223372036854775809}`,
		"huge total":      `{"uploadTotal":184467440737095516160}`,
		"string total":    `{"uploadTotal":"1"}`,
		"bool total":      `{"uploadTotal":true}`,
		"leading zero":    `{"uploadTotal":01}`,
		"number id":       `{"connections":[{"id":1}]}`,
		"object id":       `{"connections":[{"id":{}}]}`,
		"array metadata":  `{"connections":[{"metadata":[]}]}`,
		"string chains":   `{"connections":[{"chains":"a"}]}`,
		"number in chain": `{"connections":[{"chains":["a",1]}]}`,
		"object conns":    `{"connections":{}}`,
		"string conns":    `{"connections":"x"}`,
		"number conn":     `{"connections":[1]}`,
		"bad literal":     `{"connections":nul}`,
		"bad literal2":    `{"connections":[{"metadata":nulL}]}`,
		"true host":       `{"connections":[{"metadata":{"host":true}}]}`,
		"number path":     `{"connections":[{"metadata":{"processPath":1}}]}`,
		"object path":     `{"connections":[{"metadata":{"processPath":{"a":[1]}}}]}`,
		"unclosed object": `{"connections":[{"metadata":{"host":"h"}]}`,
		"name not string": `{connections:[]}`,
		"number name":     `{1:[]}`,
	}
	reused := map[Dialect]*Parser{Mihomo: {Dialect: Mihomo}, SingBox: {Dialect: SingBox}}
	for name, data := range cases {
		for _, d := range dialects {
			if diff := same(&Parser{Dialect: d}, []byte(data)); diff != "" {
				t.Errorf("%s, %s: %s", name, d, diff)
			}
			if diff := same(reused[d], []byte(data)); diff != "" {
				t.Errorf("%s, %s, by a Parser that read others: %s", name, d, diff)
			}
		}
	}
}

// What the two keep apart: mihomo's process is its name, and sing-box's
// its path; mihomo's rule is the rule and its payload, and sing-box's the
// rule without what it did.
func TestDialects(t *testing.T) {
	data := []byte(`{"connections":[{"id":"a","metadata":{"process":"","processPath":"C:\\Apps\\curl.exe"},"rule":"domain=x => route(p)","rulePayload":""},{"id":"b","rule":"RuleSet","rulePayload":"ai"}]}`)
	for _, tc := range []struct {
		d               Dialect
		process, r0, r1 string
	}{
		{Mihomo, "", "domain=x => route(p)", "RuleSet(ai)"},
		{SingBox, "curl.exe", "domain=x", "RuleSet(ai)"},
	} {
		p := &Parser{Dialect: tc.d}
		s, err := p.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if s.Conns[0].Process != tc.process || s.Conns[0].Rule != tc.r0 || s.Conns[1].Rule != tc.r1 {
			t.Errorf("%s: %+v", tc.d, s.Conns)
		}
	}
	// The zero Parser reads mihomo's.
	var p Parser
	if s, err := p.Parse(data); err != nil || s.Conns[0].Process != "" {
		t.Errorf("the zero Parser: %+v, %v", s, err)
	}
}

// Every answer that breaks off is an error, as it is to encoding/json.
func TestTruncated(t *testing.T) {
	for _, data := range []string{mihomoJSON, singboxWindowsJSON} {
		for _, d := range dialects {
			p := &Parser{Dialect: d}
			for n := 0; n < len(data); n++ {
				if diff := same(p, []byte(data[:n])); diff != "" {
					t.Fatalf("%s, the first %d bytes: %s", d, n, diff)
				}
				if _, err := p.Parse([]byte(data[:n])); err == nil && strings.TrimSpace(data[:n]) != "" {
					t.Fatalf("%s, the first %d bytes are no error", d, n)
				}
			}
		}
	}
}

// An answer with any of its bytes changed is read as encoding/json reads
// it: the same snapshot, or an error where it has one.
func TestMutated(t *testing.T) {
	marks := []byte{'"', '\\', '{', '}', '[', ']', ',', ':', ' ', 'x', 'n', '0', '-', '.', 'e', 'u', 0x01, 0x7f, 0xff}
	for _, src := range []string{mihomoJSON, singboxWindowsJSON, singboxDockerJSON} {
		for _, d := range dialects {
			p := &Parser{Dialect: d}
			data := []byte(src)
			for i := range data {
				was := data[i]
				for _, c := range marks {
					if c == was {
						continue
					}
					data[i] = c
					if diff := same(p, data); diff != "" {
						t.Fatalf("%s, byte %d made %q:\n%s\nin %s", d, i, c, diff, data)
					}
				}
				data[i] = was
			}
		}
	}
}

// Arrays and objects may be as deep in one another as encoding/json lets
// them, and no deeper.
func TestDepth(t *testing.T) {
	for _, depth := range []int{9995, 9996, 9997, 10000, 10001} {
		// Two levels are the answer's and the connections'; a third the
		// connection's, a fourth its metadata's.
		for _, at := range []struct {
			name           string
			prefix, suffix string
			levels         int
		}{
			{"top", `{"memory":`, `}`, 1},
			{"conn", `{"connections":[{"x":`, `}]}`, 3},
			{"metadata", `{"connections":[{"metadata":{"x":`, `}}]}`, 4},
		} {
			n := depth - at.levels
			data := at.prefix + strings.Repeat("[", n) + strings.Repeat("]", n) + at.suffix
			for _, d := range dialects {
				if diff := same(&Parser{Dialect: d}, []byte(data)); diff != "" {
					t.Errorf("%d levels in %s, %s: %s", depth, at.name, d, diff)
				}
			}
		}
	}
}

// The strings of a snapshot are its own: the answer it was read from may
// be read over.
func TestSnapshotOwnsItsStrings(t *testing.T) {
	data := []byte(mihomoJSON)
	p := &Parser{}
	s, err := p.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := reference(Mihomo, []byte(mihomoJSON))
	for i := range data {
		data[i] = 'Z'
	}
	if _, err := p.Parse([]byte(singboxWindowsJSON)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("snapshot after its answer was written over\n %+v\nwant\n %+v", s, want)
	}
}

// A name read again is the string it was the first time, until there are
// more names than are kept: they are then forgotten, and kept anew.
func TestNamesAreKept(t *testing.T) {
	p := &Parser{}
	a, err := p.Parse([]byte(mihomoJSON))
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Parse([]byte(mihomoJSON))
	if err != nil {
		t.Fatal(err)
	}
	for i := range a.Conns {
		ka, kb := &a.Conns[i], &b.Conns[i]
		for j, pair := range [][2]string{{ka.ID, kb.ID}, {ka.Host, kb.Host}, {ka.Node, kb.Node}, {ka.Group, kb.Group}, {ka.Rule, kb.Rule}, {ka.Process, kb.Process}} {
			if pair[0] != "" && unsafe.StringData(pair[0]) != unsafe.StringData(pair[1]) {
				t.Errorf("connection %d, name %d: %q read again is another string", i, j, pair[0])
			}
		}
	}
	// A name too long to keep is read each time.
	long := strings.Repeat("h", maxKept+1)
	data := []byte(`{"connections":[{"metadata":{"host":"` + long + `"}}]}`)
	before := len(p.names.m)
	s, err := p.Parse(data)
	if err != nil || s.Conns[0].Host != long {
		t.Fatalf("a long name: %+v, %v", s, err)
	}
	if len(p.names.m) != before {
		t.Errorf("a name of %d bytes was kept", len(long))
	}
}

func TestNamesAreForgotten(t *testing.T) {
	p := &Parser{}
	most := 0
	for round := range 5 {
		var sb strings.Builder
		sb.WriteString(`{"connections":[`)
		const n = 1000
		for i := range n {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, `{"id":"r%d-%d","metadata":{"host":"h%d-%d.example.com"},"chains":["node"]}`, round, i, round, i)
		}
		sb.WriteString(`]}`)
		s, err := p.Parse([]byte(sb.String()))
		if err != nil {
			t.Fatal(err)
		}
		for i, k := range s.Conns {
			if k.ID != fmt.Sprintf("r%d-%d", round, i) || k.Host != fmt.Sprintf("h%d-%d.example.com", round, i) || k.Node != "node" {
				t.Fatalf("round %d, connection %d: %+v", round, i, k)
			}
		}
		most = max(most, len(p.names.m))
		if len(p.names.m) > maxNames || len(p.ids.m) > p.ids.max {
			t.Fatalf("round %d: %d names and %d ids kept, at most %d and %d", round, len(p.names.m), len(p.ids.m), maxNames, p.ids.max)
		}
	}
	if most < maxNames/2 {
		t.Errorf("at most %d names were kept", most)
	}
	// As many ids as four snapshots of the last one's size have.
	if p.ids.max != 4*1000 {
		t.Errorf("ids kept for snapshots of 1000: %d, want %d", p.ids.max, 4*1000)
	}
}

// What is read of the body: all of it, in pieces of any size; what was
// there when the body broke off, if all of the answer was; and the
// error of the body otherwise.
func TestRead(t *testing.T) {
	want, _ := reference(Mihomo, []byte(mihomoJSON))
	p := &Parser{}
	for name, r := range map[string]io.Reader{
		"whole":    strings.NewReader(mihomoJSON),
		"bytes":    iotest.OneByteReader(strings.NewReader(mihomoJSON)),
		"halves":   iotest.HalfReader(strings.NewReader(mihomoJSON)),
		"with eof": iotest.DataErrReader(strings.NewReader(mihomoJSON)),
		"then err": io.MultiReader(strings.NewReader(mihomoJSON), iotest.ErrReader(errors.New("reset"))),
	} {
		s, err := p.Read(r)
		if err != nil || !reflect.DeepEqual(s, want) {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
	}
	broken := errors.New("connection reset")
	if _, err := p.Read(io.MultiReader(strings.NewReader(mihomoJSON[:100]), iotest.ErrReader(broken))); err != broken {
		t.Errorf("an answer that broke off: %v, want %v", err, broken)
	}
	if _, err := p.Read(strings.NewReader(mihomoJSON[:100])); err != io.ErrUnexpectedEOF {
		t.Errorf("an answer that ended early: %v", err)
	}
	if _, err := p.Read(strings.NewReader("")); err != io.EOF {
		t.Errorf("no answer: %v", err)
	}
	// Still reads after all that.
	if s, err := p.Read(strings.NewReader(mihomoJSON)); err != nil || !reflect.DeepEqual(s, want) {
		t.Errorf("after errors: %+v, %v", s, err)
	}
}

// The buffer is kept from one answer to the next, and given up for a
// smaller one after an answer far larger than those after it.
func TestBufferIsKept(t *testing.T) {
	p := &Parser{}
	small := payload(10)
	if _, err := p.Read(bytes.NewReader(small)); err != nil {
		t.Fatal(err)
	}
	if cap(p.buf) != minBuffer {
		t.Errorf("the buffer for a small answer holds %d, want %d", cap(p.buf), minBuffer)
	}
	kept := unsafe.SliceData(p.buf)
	if _, err := p.Read(bytes.NewReader(small)); err != nil {
		t.Fatal(err)
	}
	if unsafe.SliceData(p.buf) != kept {
		t.Error("the buffer was not kept for the next answer")
	}
	big := payload(5000)
	if _, err := p.Read(bytes.NewReader(big)); err != nil {
		t.Fatal(err)
	}
	if cap(p.buf) < len(big) {
		t.Fatalf("the buffer holds %d after an answer of %d", cap(p.buf), len(big))
	}
	s, err := p.Read(bytes.NewReader(small))
	if err != nil || len(s.Conns) != 10 {
		t.Fatalf("a small answer after a large one: %v", err)
	}
	if cap(p.buf) > maxBuffer {
		t.Errorf("the buffer still holds %d after a small answer", cap(p.buf))
	}
	if s, err := p.Read(bytes.NewReader(small)); err != nil || len(s.Conns) != 10 || cap(p.buf) != minBuffer {
		t.Errorf("after the buffer was given up: %v, %d", err, cap(p.buf))
	}
}

// Read again, an answer makes nothing but the snapshot and its connections.
func TestAllocations(t *testing.T) {
	for _, d := range dialects {
		p := &Parser{Dialect: d}
		data := payload(500)
		if d == SingBox {
			data = singboxPayload(500)
		}
		if _, err := p.Parse(data); err != nil {
			t.Fatal(err)
		}
		allocs := testing.AllocsPerRun(20, func() {
			if _, err := p.Parse(data); err != nil {
				t.Fatal(err)
			}
		})
		if allocs > 2 {
			t.Errorf("%s: %v allocations to read an answer again, want 2", d, allocs)
		}
	}
}

func TestSingBoxProcess(t *testing.T) {
	for _, tc := range []struct{ process, path, want string }{
		{"", `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "powershell.exe"},
		{"", "/usr/bin/curl", "curl"},
		{"", `C:\Program Files\App/bin\app.exe`, "app.exe"},
		{"", `C:\Tools\`, "Tools"},
		{"", "curl.exe", "curl.exe"},
		{"", "", ""},
		{"", "  ", ""},
		{"", "/", ""},
		{"", "\u00a0/opt/x\u00a0", "x"},
		{"chrome.exe", `C:\other.exe`, "chrome.exe"},
		{" chrome.exe\t", "", "chrome.exe"},
		{" ", "/bin/sh", "sh"},
	} {
		got := string(SingBoxProcess([]byte(tc.process), []byte(tc.path)))
		if got != tc.want || got != refProcessName(tc.process, tc.path) {
			t.Errorf("SingBoxProcess(%q, %q) = %q, want %q", tc.process, tc.path, got, tc.want)
		}
	}
}

func TestAppendSingBoxRule(t *testing.T) {
	for _, tc := range []struct{ rule, payload, want string }{
		{"domain=target => route(PROXY)", "", "domain=target"},
		{"final", "", "final"},
		{"rule_set=[geosite-cn geoip-cn] => route(direct)", "", "rule_set=[geosite-cn geoip-cn]"},
		{"protocol=dns => hijack-dns", "", "protocol=dns"},
		{" domain_suffix=.cn  =>  route(direct) ", "", "domain_suffix=.cn"},
		{"Domain", "target", "Domain(target)"},
		{"a => b => c", "p", "a(p)"},
		{"", "", ""},
	} {
		got := string(AppendSingBoxRule([]byte("kept:"), []byte(tc.rule), []byte(tc.payload)))
		if got != "kept:"+tc.want || tc.want != refNormalizeRule(tc.rule, tc.payload) {
			t.Errorf("AppendSingBoxRule(%q, %q) = %q, want %q", tc.rule, tc.payload, got, tc.want)
		}
	}
}

// payload is an answer of mihomo's with n connections, as the benchmarks
// of the clients have it.
func payload(n int) []byte {
	var sb strings.Builder
	sb.WriteString(`{"downloadTotal":9876543210,"uploadTotal":1234567890,"connections":[`)
	for i := range n {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"id":"conn-%06d","metadata":{"network":"tcp","type":"HTTPS","sourceIP":"198.18.0.1","destinationIP":"104.21.%d.%d","sourcePort":"%d","destinationPort":"443","host":"api%d.site-%03d.example.com","dnsMode":"fake-ip","process":"chrome.exe","processPath":"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe","sniffHost":"api%d.site-%03d.example.com"},"upload":%d,"download":%d,"start":"2026-12-07T15:00:00Z","chains":["香港 01 [2x]","🚀 节点选择"],"rule":"RuleSet","rulePayload":"proxy"}`,
			i, i%250, (i*7)%250, 20000+i, i%4, i%80, i%4, i%80, 1024+i*13, 65536+i*257)
	}
	sb.WriteString(`],"memory":12345678}`)
	return []byte(sb.String())
}

// singboxPayload is an answer of sing-box's with n connections.
func singboxPayload(n int) []byte {
	var sb strings.Builder
	sb.WriteString(`{"downloadTotal":9876543210,"uploadTotal":1234567890,"connections":[`)
	for i := range n {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"id":"sb-%06d","metadata":{"network":"tcp","type":"mixed/mixed-in","sourceIP":"127.0.0.1","destinationIP":"104.21.%d.%d","sourcePort":"%d","destinationPort":"443","host":"api%d.site-%03d.example.com","dnsMode":"normal","processPath":"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe"},"upload":%d,"download":%d,"start":"2026-12-07T15:00:00Z","chains":["香港 01 [2x]","PROXY"],"rule":"domain=site-%03d.example.com => route(PROXY)","rulePayload":""}`,
			i, i%250, (i*7)%250, 20000+i, i%4, i%80, 1024+i*13, 65536+i*257, i%80)
	}
	sb.WriteString(`],"memory":5447680}`)
	return []byte(sb.String())
}

func TestLargePayloads(t *testing.T) {
	for _, n := range []int{0, 1, 500, 3000} {
		for _, d := range dialects {
			data := payload(n)
			if d == SingBox {
				data = singboxPayload(n)
			}
			if diff := same(&Parser{Dialect: d}, data); diff != "" {
				t.Errorf("%d connections, %s: %s", n, d, diff)
			}
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		mihomoJSON, singboxDockerJSON, singboxWindowsJSON, `{}`, `null`, `{"connections":null}`, `{"connections":[]}`,
		`{"connections":[{"id":"\ud83d\ude80","chains":["a",null],"metadata":{"hoſt":"x"}}]}`,
		`{"connections":[{"metadata":{"processPath":"C:\\a\\b.exe","process":" "},"rule":"x => y","rulePayload":"p"}]}`,
		string(payload(3)), string(singboxPayload(3)),
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, d := range dialects {
			if diff := same(&Parser{Dialect: d}, data); diff != "" {
				t.Fatalf("%s: %s", d, diff)
			}
		}
	})
}

func BenchmarkParse500(b *testing.B) {
	for _, d := range dialects {
		b.Run(d.String(), func(b *testing.B) {
			data := payload(500)
			if d == SingBox {
				data = singboxPayload(500)
			}
			p := &Parser{Dialect: d}
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := p.Parse(data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkEncodingJSON500(b *testing.B) {
	for _, d := range dialects {
		b.Run(d.String(), func(b *testing.B) {
			data := payload(500)
			if d == SingBox {
				data = singboxPayload(500)
			}
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := reference(d, data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
