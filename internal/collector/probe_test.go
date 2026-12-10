package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"flowtrace/internal/sysproxy"
)

// What answers a request for the API's version is the kernel the answer
// names, and what answers otherwise is none.
func TestAskVersion(t *testing.T) {
	serve := func(status int, body, secret string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if secret != "" && r.Header.Get("Authorization") != "Bearer "+secret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Path != "/version" {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(status)
			w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv.Listener.Addr().String()
	}
	for _, tc := range []struct {
		name, addr, secret string
		kernel             string
		locked             bool
	}{
		{"mihomo", serve(200, `{"meta":true,"version":"v1.19.33"}`, ""), "", KernelMihomo, false},
		{"clash premium", serve(200, `{"premium":true,"version":"2023.08.17"}`, ""), "", KernelMihomo, false},
		{"sing-box", serve(200, `{"meta":true,"premium":true,"version":"sing-box 1.14.4.2934"}`, ""), "", KernelSingBox, false},
		{"locked", serve(200, `{"version":"sing-box 1.12.0"}`, "s3"), "", "", true},
		{"unlocked", serve(200, `{"version":"sing-box 1.12.0"}`, "s3"), "s3", KernelSingBox, false},
		{"another app's version", serve(200, `{"version":"1.0.2"}`, ""), "", "", false},
		{"no json", serve(200, `ok`, ""), "", "", false},
		{"a proxy port", serve(400, `bad request`, ""), "", "", false},
		{"nothing there", "127.0.0.1:1", "", "", false},
	} {
		kernel, locked := askVersion(context.Background(), &http.Transport{DisableKeepAlives: true}, tc.addr, tc.secret)
		if kernel != tc.kernel || locked != tc.locked {
			t.Errorf("%s: %q locked %v, want %q locked %v", tc.name, kernel, locked, tc.kernel, tc.locked)
		}
	}
}

// fakeSystem is the processes of a system, by their IDs.
type fakeSystem struct {
	names map[uint32]string
	ports map[uint32][]string
}

func (f fakeSystem) ListeningPIDs(match func(string) bool) map[uint32]bool {
	pids := map[uint32]bool{}
	for pid, name := range f.names {
		if match(name) && len(f.ports[pid]) > 0 {
			pids[pid] = true
		}
	}
	return pids
}
func (f fakeSystem) ProcessName(pid uint32) string        { return f.names[pid] }
func (f fakeSystem) ProcessListeners(pid uint32) []string { return f.ports[pid] }

// The pipes and the programs that may be a kernel's are asked what they
// are, and each listed as the kernel it answered as: a client's own pipe,
// the ports of a kernel read through its pipe, the proxy's own port and the
// programs of no kernel are not.
func TestProberFindsKernelsByWhatTheyAnswer(t *testing.T) {
	pipes := []string{`Sparkle\mihomo`, "moe.elaina.clash.nyanpasu", "nyanpasu-abc-core-1", `Hiddify\sing-box`, "docker_engine"}
	pipeKernels := map[string]string{`Sparkle\mihomo`: KernelMihomo, "nyanpasu-abc-core-1": KernelMihomo, `Hiddify\sing-box`: KernelSingBox}
	portKernels := map[string]string{"127.0.0.1:9090": KernelMihomo, "127.0.0.1:16756": KernelSingBox, "127.0.0.1:9097": KernelMihomo}
	sys := fakeSystem{
		names: map[uint32]string{10: "verge-mihomo.exe", 20: "HiddifyCoreEngine.exe", 30: "my-proxy.exe", 40: "notepad.exe"},
		ports: map[uint32][]string{
			10: {"127.0.0.1:9097"},
			20: {"127.0.0.1:12334", "127.0.0.1:16756"},
			30: {"127.0.0.1:7890", "127.0.0.1:9090"},
			40: {"127.0.0.1:5000"},
		},
	}
	var mu sync.Mutex
	asked := map[string]int{}
	ask := func(what string) {
		mu.Lock()
		defer mu.Unlock()
		asked[what]++
	}
	p := newProber()
	p.listPipes = func() []string { return pipes }
	p.askPipe = func(_ context.Context, pipe string) (string, bool) {
		ask(pipe)
		return pipeKernels[pipe], false
	}
	p.askPort = func(_ context.Context, addr, secret string) (string, bool) {
		ask(addr + "#" + secret)
		if addr == "127.0.0.1:16756" && secret != "s3" {
			return "", true
		}
		return portKernels[addr], false
	}
	p.serverOf = func(pipe string) uint32 {
		if pipe == "nyanpasu-abc-core-1" {
			return 10
		}
		return 0
	}
	p.secretFor = func(pid uint32, addr string) string {
		if pid == 20 && addr == "127.0.0.1:16756" {
			return "s3"
		}
		return ""
	}
	proxy := sysproxy.State{ProxyEnabled: true, Port: 7890, OwnerPID: 30, OwnerProcess: "my-proxy.exe"}

	want := []string{
		`mihomo:Sparkle\mihomo`, "mihomo:nyanpasu-abc-core-1", "mihomo:tcp:127.0.0.1:9090",
		`sing-box:pipe:Hiddify\sing-box`, "sing-box:tcp:127.0.0.1:16756",
	}
	if got := p.find(context.Background(), sys, proxy); !reflect.DeepEqual(got, want) {
		t.Fatalf("found %q, want %q", got, want)
	}
	if got := p.secret("sing-box:tcp:127.0.0.1:16756"); got != "s3" {
		t.Errorf("the secret found for Hiddify's port: %q", got)
	}
	for _, never := range []string{"docker_engine", "127.0.0.1:9097#", "127.0.0.1:7890#", "127.0.0.1:5000#"} {
		if asked[never] != 0 {
			t.Errorf("%s was asked", never)
		}
	}
	if asked["127.0.0.1:16756#s3"] != 1 || asked["moe.elaina.clash.nyanpasu"] != 1 {
		t.Errorf("asked %v", asked)
	}

	// At once again, nothing is asked: what answered is there still, and
	// what did not is asked a while later.
	before := len(asked)
	total := func() (n int) {
		for _, c := range asked {
			n += c
		}
		return n
	}
	n := total()
	if got := p.find(context.Background(), sys, proxy); !reflect.DeepEqual(got, want) || total() != n || len(asked) != before {
		t.Errorf("the second time: found %q, %d questions more", got, total()-n)
	}

	// A pipe that goes and comes back is asked again.
	pipes = pipes[1:]
	p.find(context.Background(), sys, proxy)
	pipes = append(pipes, `Sparkle\mihomo`)
	p.find(context.Background(), sys, proxy)
	if asked[`Sparkle\mihomo`] != 2 {
		t.Errorf("a pipe that came back was asked %d times", asked[`Sparkle\mihomo`])
	}

	// Without the system proxy, the program of no kernel's name is not
	// asked; nor a v2ray's, whose API is gRPC.
	for _, proxy := range []sysproxy.State{{}, {ProxyEnabled: true, OwnerPID: 30, OwnerProcess: "xray.exe"}} {
		q := newProber()
		q.listPipes = func() []string { return nil }
		q.askPort = p.askPort
		q.secretFor = p.secretFor
		before := asked["127.0.0.1:9090#"]
		q.find(context.Background(), sys, proxy)
		if asked["127.0.0.1:9090#"] != before {
			t.Errorf("with %+v the port of my-proxy.exe was asked", proxy)
		}
	}
}

// The secret of a kernel's API is read from the config it runs with: a
// sing-box's JSON, or a mihomo's YAML.
func TestParseController(t *testing.T) {
	for _, tc := range []struct {
		path, body, addr, secret string
	}{
		{`C:\karing\service_core.json`, `{"log":{},"experimental":{"clash_api":{"external_controller":"127.0.0.1:3057","secret":"abc"}}}`, "127.0.0.1:3057", "abc"},
		{"current-config.json", `{"experimental":{"cache_file":{}}}`, "", ""},
		{"config.yaml", "mixed-port: 7890\r\nexternal-controller: 127.0.0.1:9090 # api\r\nsecret: \"s e\"\r\nproxies:\r\n  - name: a\r\n    secret: nope\r\n", "127.0.0.1:9090", "s e"},
		{"config.yaml", "external-controller: ':9097'\nsecret: plain # comment\n", ":9097", "plain"},
		{"config.json", `not json`, "", ""},
		{`C:\Users\a\AppData\Roaming\com.follow\clash\shared_preferences.json`,
			`{"flutter.version":1,"flutter.config":"{\"appSetting\":{},\"patchClashConfig\":{\"mixed-port\":7890,\"external-controller\":\"127.0.0.1:9090\",\"secret\":\"k3y\"}}"}`,
			"127.0.0.1:9090", "k3y"},
		{"shared_preferences.json", `{"flutter.config":"{\"patchClashConfig\":{\"external-controller\":\"\",\"secret\":\"k3y\"}}"}`, "", "k3y"},
		{"shared_preferences.json", `{"flutter.version":1}`, "", ""},
	} {
		addr, secret := parseController(tc.path, []byte(tc.body))
		if addr != tc.addr || secret != tc.secret {
			t.Errorf("%s %q: %q %q, want %q %q", tc.path, tc.body, addr, secret, tc.addr, tc.secret)
		}
	}
}
