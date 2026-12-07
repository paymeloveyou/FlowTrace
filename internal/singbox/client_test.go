package singbox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"flowtrace/internal/kernel"
)

// What the sing-box 1.14.8 of the lab, in Docker, answered, byte for byte.
const (
	versionJSON = `{"meta":true,"premium":true,"version":"sing-box 1.14.8"}`

	// A download through its mixed inbound, which a rule routes to a group
	// whose choice is the direct outbound. No process: route.find_process
	// is off.
	routedConnsJSON = `{"connections":[{"chains":["direct","PROXY"],"download":1048837,"id":"bc346190-d79f-47c4-9c26-6809a94de0ed","metadata":{"destinationIP":"","destinationPort":"80","dnsMode":"normal","host":"target","network":"tcp","processPath":"","sourceIP":"172.22.0.1","sourcePort":"46922","type":"mixed/mixed-in"},"rule":"domain=target =\u003e route(PROXY)","rulePayload":"","start":"2026-12-07T15:37:02.346282431Z","upload":76}],"downloadTotal":7341859,"memory":5824512,"uploadTotal":570}`

	// The same download asked for by its address: no rule matches.
	finalConnsJSON = `{"connections":[{"chains":["direct"],"download":1048837,"id":"1217ff43-22e4-4545-83cd-d9c0be8a7381","metadata":{"destinationIP":"172.22.0.2","destinationPort":"80","dnsMode":"normal","host":"","network":"tcp","processPath":"","sourceIP":"172.22.0.1","sourcePort":"50060","type":"mixed/mixed-in"},"rule":"final","rulePayload":"","start":"2026-12-07T15:37:29.198305265Z","upload":80}],"downloadTotal":8390696,"memory":5873664,"uploadTotal":650}`

	proxiesJSON = `{"proxies": {"GLOBAL":{"all":["PROXY"],"history":[],"name":"GLOBAL","now":"direct","type":"Fallback","udp":true},"PROXY":{"type":"Selector","name":"PROXY","udp":true,"history":[],"now":"direct","all":["direct"]},"direct":{"type":"Direct","name":"direct","udp":true,"history":[]}}}`
)

// Written here in the shape sing-box writes, for what that kernel does not
// show.
const (
	// On Windows, with route.find_process: the path of the process, and no
	// name of it.
	windowsConnsJSON = `{"connections":[
	{"chains":["hk-01","auto","PROXY"],"download":16384,"id":"c1","metadata":{"destinationIP":"","destinationPort":"443","dnsMode":"normal","host":"api.example.com","network":"tcp","processPath":"C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe","sourceIP":"127.0.0.1","sourcePort":"50112","type":"mixed/mixed-in"},"rule":"final","rulePayload":"","start":"2026-12-07T15:40:11.001Z","upload":2048},
	{"chains":["direct"],"download":4096,"id":"c2","metadata":{"destinationIP":"203.0.113.9","destinationPort":"80","dnsMode":"normal","host":"","network":"tcp","processPath":"C:\\Windows\\System32\\curl.exe","sourceIP":"127.0.0.1","sourcePort":"50113","type":"mixed/mixed-in"},"rule":"ip_cidr=203.0.113.0/24 =\u003e route(direct)","rulePayload":"","start":"2026-12-07T15:40:12.330Z","upload":2048}],"downloadTotal":20480,"memory":11534336,"uploadTotal":4096}`

	// Outbounds of every type that leaves without a proxy or drops traffic,
	// among those that do neither.
	manyProxiesJSON = `{"proxies": {
	"GLOBAL":{"type":"Fallback","name":"GLOBAL","udp":true,"history":[],"now":"PROXY","all":["PROXY","direct","block"]},
	"PROXY":{"type":"Selector","name":"PROXY","udp":true,"history":[],"now":"direct","all":["direct","hk-01"]},
	"auto":{"type":"URLTest","name":"auto","udp":true,"history":[],"now":"hk-01","all":["hk-01"]},
	"hk-01":{"type":"Shadowsocks","name":"hk-01","udp":true,"history":[]},
	"direct":{"type":"Direct","name":"direct","udp":true,"history":[]},
	"wan":{"type":"Direct","name":"wan","udp":true,"history":[]},
	"block":{"type":"Block","name":"block","udp":true,"history":[]},
	"drop":{"type":"Reject","name":"drop","udp":true,"history":[]}}}`
)

// serve is a controller that answers each path with what the test says,
// and refuses a request without its secret when it has one.
func serve(t *testing.T, secret string, answers map[string]string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secret != "" && r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"message":"Unauthorized"}`))
			return
		}
		body, ok := answers[r.URL.Path]
		if !ok || r.Method != http.MethodGet {
			http.Error(w, `{"message":"Body invalid"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := NewTCP(srv.URL, secret)
	t.Cleanup(c.Close)
	return c
}

func TestVersion(t *testing.T) {
	for raw, want := range map[string]string{
		"sing-box 1.14.8":        "v1.14.8",
		"sing-box v1.14.8":       "v1.14.8",
		" Sing-Box 1.13.0-rc.2 ": "v1.13.0-rc.2",
		"sing-box unknown":       "unknown",
		"sing-box":               "unknown",
	} {
		c := serve(t, "", map[string]string{"/version": `{"meta":true,"premium":true,"version":"` + raw + `"}`})
		if got, err := c.Version(context.Background()); err != nil || got != want {
			t.Errorf("version %q read as %q, %v; want %q", raw, got, err, want)
		}
	}
	// The answer as it was recorded.
	c := serve(t, "", map[string]string{"/version": versionJSON})
	if got, err := c.Version(context.Background()); err != nil || got != "v1.14.8" {
		t.Errorf("Version = %q, %v", got, err)
	}
}

func TestVersionRefusesWhatIsNotSingBox(t *testing.T) {
	for _, body := range []string{
		`{"meta":true,"version":"v1.19.34"}`, // mihomo
		`{"version":""}`,
		`{}`,
	} {
		c := serve(t, "", map[string]string{"/version": body})
		got, err := c.Version(context.Background())
		if err == nil || !strings.Contains(err.Error(), "not a sing-box controller") {
			t.Errorf("%s read as %q, %v", body, got, err)
		}
	}
	// A proxy port answers a request that is not a proxy's with 400.
	c := serve(t, "", nil)
	if _, err := c.Version(context.Background()); err == nil || errors.Is(err, kernel.ErrUnauthorized) {
		t.Errorf("a port that is no controller: %v", err)
	}
}

func TestSecret(t *testing.T) {
	answers := map[string]string{"/version": versionJSON, "/connections": routedConnsJSON, "/proxies": proxiesJSON}
	ctx := context.Background()
	if _, err := serve(t, "flowtally-test", answers).Version(ctx); err != nil {
		t.Errorf("with the secret: %v", err)
	}
	for _, secret := range []string{"", "wrong"} {
		c := NewTCP(serve(t, "flowtally-test", answers).base, secret)
		defer c.Close()
		if _, err := c.Version(ctx); !errors.Is(err, kernel.ErrUnauthorized) {
			t.Errorf("Version with the secret %q: %v", secret, err)
		}
		if _, err := c.Snapshot(ctx); !errors.Is(err, kernel.ErrUnauthorized) {
			t.Errorf("Snapshot with the secret %q: %v", secret, err)
		}
		if _, _, err := c.Outbounds(ctx); !errors.Is(err, kernel.ErrUnauthorized) {
			t.Errorf("Outbounds with the secret %q: %v", secret, err)
		}
	}
}

func TestSnapshotInDocker(t *testing.T) {
	for _, tc := range []struct {
		body string
		want kernel.Snapshot
	}{
		{routedConnsJSON, kernel.Snapshot{UploadTotal: 570, DownloadTotal: 7341859, Conns: []kernel.Conn{
			{ID: "bc346190-d79f-47c4-9c26-6809a94de0ed", Upload: 76, Download: 1048837,
				Host: "target", Node: "direct", Group: "PROXY", Rule: "domain=target"}}}},
		{finalConnsJSON, kernel.Snapshot{UploadTotal: 650, DownloadTotal: 8390696, Conns: []kernel.Conn{
			{ID: "1217ff43-22e4-4545-83cd-d9c0be8a7381", Upload: 80, Download: 1048837,
				DestIP: "172.22.0.2", Node: "direct", Group: "direct", Rule: "final"}}}},
	} {
		c := serve(t, "", map[string]string{"/connections": tc.body})
		s, err := c.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(*s, tc.want) {
			t.Errorf("snapshot\n %+v\nwant\n %+v", *s, tc.want)
		}
	}
}

func TestSnapshotOnWindows(t *testing.T) {
	c := serve(t, "", map[string]string{"/connections": windowsConnsJSON})
	s, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := &kernel.Snapshot{UploadTotal: 4096, DownloadTotal: 20480, Conns: []kernel.Conn{
		{ID: "c1", Upload: 2048, Download: 16384, Host: "api.example.com",
			Node: "hk-01", Group: "PROXY", Rule: "final", Process: "powershell.exe"},
		{ID: "c2", Upload: 2048, Download: 4096, DestIP: "203.0.113.9",
			Node: "direct", Group: "direct", Rule: "ip_cidr=203.0.113.0/24", Process: "curl.exe"},
	}}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("snapshot\n %+v\nwant\n %+v", s, want)
	}
}

// What another build may write: a process by its name, a sniffed host, a
// rule with its payload apart, a connection with no chain.
func TestSnapshotOfOtherShapes(t *testing.T) {
	c := serve(t, "", map[string]string{"/connections": `{"downloadTotal":3,"uploadTotal":2,"connections":[
	{"id":"a","upload":1,"download":2,"chains":["DIRECT"],"rule":"GeoSite","rulePayload":"cn",
	 "metadata":{"host":"","sniffHost":"example.cn","destinationIP":"1.2.3.4","process":"chrome.exe","processPath":"C:\\Program Files\\Google\\chrome-launcher.exe"}},
	{"id":"b","upload":1,"download":1,"chains":[],"rule":"","rulePayload":"","metadata":{"processPath":"/usr/bin/curl"}}]}`})
	s, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []kernel.Conn{
		{ID: "a", Upload: 1, Download: 2, Sniffed: "example.cn", DestIP: "1.2.3.4",
			Node: "DIRECT", Group: "DIRECT", Rule: "GeoSite(cn)", Process: "chrome.exe"},
		{ID: "b", Upload: 1, Download: 1, Process: "curl"},
	}
	if !reflect.DeepEqual(s.Conns, want) {
		t.Errorf("connections\n %+v\nwant\n %+v", s.Conns, want)
	}

	// No connection is a snapshot of none.
	c = serve(t, "", map[string]string{"/connections": `{"downloadTotal":7,"uploadTotal":5,"connections":null}`})
	if s, err := c.Snapshot(context.Background()); err != nil || len(s.Conns) != 0 || s.UploadTotal != 5 || s.DownloadTotal != 7 {
		t.Errorf("an idle kernel: %+v, %v", s, err)
	}
}

func TestOutbounds(t *testing.T) {
	for _, tc := range []struct {
		body           string
		direct, reject []string
	}{
		{proxiesJSON, []string{"direct"}, nil},
		{manyProxiesJSON, []string{"direct", "wan"}, []string{"block", "drop"}},
	} {
		c := serve(t, "", map[string]string{"/proxies": tc.body})
		direct, reject, err := c.Outbounds(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(direct, tc.direct) || !reflect.DeepEqual(reject, tc.reject) {
			t.Errorf("direct %q, reject %q; want %q and %q", direct, reject, tc.direct, tc.reject)
		}
	}
}

func TestProcessName(t *testing.T) {
	for _, tc := range []struct{ process, path, want string }{
		{"", `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "powershell.exe"},
		{"", "/usr/bin/curl", "curl"},
		{"", `C:\Program Files\App/bin\app.exe`, "app.exe"},
		{"", `C:\Tools\`, "Tools"},
		{"", "curl.exe", "curl.exe"},
		{"", "", ""},
		{"", "  ", ""},
		{"", "/", ""},
		{"chrome.exe", `C:\other.exe`, "chrome.exe"},
		{" ", "/bin/sh", "sh"},
	} {
		if got := processName(tc.process, tc.path); got != tc.want {
			t.Errorf("processName(%q, %q) = %q, want %q", tc.process, tc.path, got, tc.want)
		}
	}
}

func TestNormalizeRule(t *testing.T) {
	for _, tc := range []struct{ rule, payload, want string }{
		{"domain=target => route(PROXY)", "", "domain=target"},
		{"final", "", "final"},
		{"rule_set=[geosite-cn geoip-cn] => route(direct)", "", "rule_set=[geosite-cn geoip-cn]"},
		{"protocol=dns => hijack-dns", "", "protocol=dns"},
		{" domain_suffix=.cn  =>  route(direct) ", "", "domain_suffix=.cn"},
		{"Domain", "target", "Domain(target)"},
		{"", "", ""},
	} {
		if got := normalizeRule(tc.rule, tc.payload); got != tc.want {
			t.Errorf("normalizeRule(%q, %q) = %q, want %q", tc.rule, tc.payload, got, tc.want)
		}
	}
}

func TestKeysAndNames(t *testing.T) {
	for addr, want := range map[string][3]string{
		"127.0.0.1:29091":          {"singbox:127.0.0.1:29091", "127.0.0.1:29091", "http://127.0.0.1:29091"},
		"http://127.0.0.1:29091/":  {"singbox:127.0.0.1:29091", "127.0.0.1:29091", "http://127.0.0.1:29091"},
		" 127.0.0.1:29091 ":        {"singbox:127.0.0.1:29091", "127.0.0.1:29091", "http://127.0.0.1:29091"},
		"https://router.lan:9090/": {"singbox:router.lan:9090", "router.lan:9090", "https://router.lan:9090"},
	} {
		c := NewTCP(addr, "s")
		if got := [3]string{c.Key(), c.Name(), c.base}; got != want {
			t.Errorf("NewTCP(%q): %q, want %q", addr, got, want)
		}
		if c.Kernel() != "sing-box" {
			t.Errorf("kernel %q", c.Kernel())
		}
		c.Close()
	}
	for pipe, want := range map[string]string{
		`Hiddify\sing-box`: "Hiddify",
		`sing-box\Karing`:  "Karing",
		"singbox/NekoBox":  "NekoBox",
		"sing-box":         "sing-box",
		"my-sing-box-api":  "my-sing-box-api",
	} {
		if got := localName(pipe); got != want {
			t.Errorf("localName(%q) = %q, want %q", pipe, got, want)
		}
	}
}

// sing-box cannot be told to look processes up while it runs, so the
// collector must not find a way to ask it.
func TestIsNoProcessFinder(t *testing.T) {
	var src kernel.Source = NewTCP("127.0.0.1:29091", "")
	defer src.Close()
	if _, ok := src.(kernel.ProcessFinder); ok {
		t.Error("the client claims it can set find-process-mode")
	}
	if nk, ok := src.(kernel.NamedKernel); !ok || nk.Kernel() != "sing-box" {
		t.Error("the client does not say it is sing-box")
	}
}
