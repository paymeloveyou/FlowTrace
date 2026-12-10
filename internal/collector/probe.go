package collector

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"flowtrace/internal/sysproxy"
)

// The kernels on this computer are found by what they answer, not by what
// they are called: a client names its pipe and its program as it likes
// (verge-mihomo-sidecar, nyanpasu-...-core, HiddifyCoreEngine), and runs a
// mihomo or a sing-box under that name. So the pipes and the programs whose
// names carry a kernel's or a client's are asked for the API's version, as
// is the program the system proxy points to, and each is taken for the
// kernel its answer names. One that answers as neither, as a client's own
// pipe, is left alone.
//
// A client may serve the API at a port with a secret, written in the config
// it runs the kernel with: the secret is looked for there, by the port.

// coreWords are what the name of a pipe, or of a program, carries when it may
// be a kernel's: the kernels' names, and the clients' that run them.
var coreWords = []string{
	"mihomo", "clash", "sing-box", "singbox",
	"verge", "nyanpasu", "hiddify", "karing", "throne", "nekobox", "nekoray", "flclash",
}

// mayBeCore reports whether a name carries one of coreWords.
func mayBeCore(name string) bool {
	n := strings.ToLower(name)
	for _, w := range coreWords {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

const (
	// portProbeTimeout is how long a port has to answer: one that is no HTTP
	// server, as a DNS server, says nothing.
	portProbeTimeout = 300 * time.Millisecond
	// portProbeAgain is when a port that did not answer as an API is asked
	// again. Ports are looked at every few seconds, and a request each time
	// would fill the log of a proxy port with errors.
	portProbeAgain = time.Minute
	// pipeProbeTimeout and pipeProbeAgain are the same of a pipe, whose name
	// already says it is a client's: one may be the kernel's, just started.
	pipeProbeTimeout = time.Second
	pipeProbeAgain   = 15 * time.Second
)

// answer is what a pipe or a port answered, and when it was asked.
type answer struct {
	at     time.Time
	kernel string // KernelMihomo or KernelSingBox; none for what is no API
	secret string // the secret it took
	server uint32 // of a pipe, the process that serves it, once asked
}

// probing is the processes of a system as the search reads them:
// *sysproxy.Snapshot.
type probing interface {
	ListeningPIDs(match func(name string) bool) map[uint32]bool
	ProcessName(pid uint32) string
	ProcessListeners(pid uint32) []string
}

// prober finds the kernels, and remembers what each pipe and port answered:
// one that answered as an API is not asked again while it is there, and one
// that did not is asked again now and then.
type prober struct {
	mu      sync.Mutex
	pipes   map[string]answer
	ports   map[authPort]answer
	secrets map[string]string // the secret of each controller found, by its address

	// What the prober asks of the system, replaced in tests.
	listPipes func() []string
	askPipe   func(ctx context.Context, pipe string) (kernel string, locked bool)
	askPort   func(ctx context.Context, addr, secret string) (kernel string, locked bool)
	serverOf  func(pipe string) uint32
	secretFor func(pid uint32, addr string) string
}

func newProber() *prober {
	return &prober{
		listPipes: listPipes,
		askPipe: func(ctx context.Context, pipe string) (string, bool) {
			ctx, cancel := context.WithTimeout(ctx, pipeProbeTimeout)
			defer cancel()
			t := pipeTransport(pipe)
			if t == nil {
				return "", false
			}
			return askVersion(ctx, t, "kernel", "")
		},
		askPort: func(ctx context.Context, addr, secret string) (string, bool) {
			ctx, cancel := context.WithTimeout(ctx, portProbeTimeout)
			defer cancel()
			return askVersion(ctx, &http.Transport{DisableKeepAlives: true}, addr, secret)
		},
		serverOf:  pipeServer,
		secretFor: configSecret,
	}
}

// local is the search of DiscoverLocal, whose secrets OpenLocal takes.
var local = newProber()

// find lists the controllers of the kernels found, each as OpenLocal takes
// it: "mihomo:" and a pipe's name, "sing-box:pipe:" and one, or either
// kernel, ":tcp:" and a loopback address. The ports of the processes that
// serve a kernel's pipe are not asked: the kernel is read through the pipe
// already.
func (p *prober) find(ctx context.Context, sys probing, proxy sysproxy.State) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	due := func(was answer, ok bool, again time.Duration) bool {
		return !ok || (was.kernel == "" && now.Sub(was.at) >= again)
	}

	pipes := map[string]answer{}
	var askPipes []string
	for _, name := range p.listPipes() {
		if !mayBeCore(name) {
			continue
		}
		if was, ok := p.pipes[name]; !due(was, ok, pipeProbeAgain) {
			pipes[name] = was
			continue
		}
		askPipes = append(askPipes, name)
	}

	pids := sys.ListeningPIDs(mayBeCore)
	if proxy.ProxyEnabled && proxy.OwnerPID != 0 && processKernel(proxy.OwnerProcess) != KernelV2Ray {
		// The program the system proxy points to, whatever its name; but the
		// ports of a v2ray or an Xray are asked by package v2ray, as gRPC.
		pids[proxy.OwnerPID] = true
	}

	// The pipes first, to know whose ports to leave.
	var wg sync.WaitGroup
	pipeAnswers := make([]answer, len(askPipes))
	for i, name := range askPipes {
		wg.Go(func() {
			kern, _ := p.askPipe(ctx, name)
			pipeAnswers[i] = answer{at: now, kernel: kern}
		})
	}
	wg.Wait()
	for i, name := range askPipes {
		pipes[name] = pipeAnswers[i]
	}
	for name, a := range pipes {
		if a.kernel == "" {
			continue
		}
		if a.server == 0 || sys.ProcessName(a.server) == "" {
			a.server = p.serverOf(name)
			pipes[name] = a
		}
		delete(pids, a.server)
	}
	p.pipes = pipes

	ports := map[authPort]answer{}
	var askPorts []authPort
	for pid := range pids {
		for _, addr := range sys.ProcessListeners(pid) {
			if proxy.Port != 0 && portOf(addr) == proxy.Port {
				// The proxy's own port is no API.
				continue
			}
			at := authPort{pid, addr}
			if was, ok := p.ports[at]; !due(was, ok, portProbeAgain) {
				ports[at] = was
				continue
			}
			askPorts = append(askPorts, at)
		}
	}
	portAnswers := make([]answer, len(askPorts))
	for i, at := range askPorts {
		wg.Go(func() {
			kern, locked := p.askPort(ctx, at.addr, "")
			if locked {
				if secret := p.secretFor(at.pid, at.addr); secret != "" {
					if kern, _ = p.askPort(ctx, at.addr, secret); kern != "" {
						portAnswers[i] = answer{at: now, kernel: kern, secret: secret}
						return
					}
				}
			}
			portAnswers[i] = answer{at: now, kernel: kern}
		})
	}
	wg.Wait()
	for i, at := range askPorts {
		ports[at] = portAnswers[i]
	}
	p.ports = ports

	var found []string
	for name, a := range pipes {
		switch a.kernel {
		case KernelMihomo:
			found = append(found, KernelMihomo+":"+name)
		case KernelSingBox:
			found = append(found, KernelSingBox+":pipe:"+name)
		}
	}
	secrets := map[string]string{}
	for at, a := range ports {
		if a.kernel == "" {
			continue
		}
		id := a.kernel + ":tcp:" + at.addr
		if _, dup := secrets[id]; dup {
			continue
		}
		secrets[id] = a.secret
		found = append(found, id)
	}
	p.secrets = secrets
	sort.Strings(found)
	return found
}

// secret is the secret a controller find listed took.
func (p *prober) secret(id string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.secrets[id]
}

// askVersion asks what answers at host, through t, for the API's version:
// it is a sing-box when the version names it, a mihomo (or a Clash) when it
// says it is one, and no API otherwise. locked is whether it refused for
// want of the secret given.
func askVersion(ctx context.Context, t http.RoundTripper, host, secret string) (kernel string, locked bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/version", nil)
	if err != nil {
		return "", false
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	client := &http.Client{
		Transport: t,
		// An API answers itself: what sends elsewhere is none.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", true
	default:
		return "", false
	}
	var v struct {
		Version string `json:"version"`
		Meta    bool   `json:"meta"`
		Premium bool   `json:"premium"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&v) != nil {
		return "", false
	}
	ver := strings.ToLower(strings.TrimSpace(v.Version))
	switch {
	case strings.HasPrefix(ver, "sing-box"):
		return KernelSingBox, false
	case ver != "" && (v.Meta || v.Premium || strings.HasPrefix(ver, "v")):
		return KernelMihomo, false
	}
	return "", false
}

// configFiles are where a client keeps the config its kernel runs with,
// which holds the API's address and secret: by a folder of the system's,
// named by an environment variable, or by a folder ("") the kernel's
// program is in, or one or two above it, as a portable client keeps its
// data beside it. Only a secret written for the very port that asked for
// one is given to it.
var configFiles = []struct{ env, rel string }{
	{"", "config.yaml"},
	{"", "config.json"},
	{"", "data/current-config.json"},
	{"", "hiddify_portable_data/data/current-config.json"},
	{"", "data/mihomo/config.yaml"},
	{"", "data/sing-box/config.json"},
	{"APPDATA", "karing/karing/service_core.json"},
	{"APPDATA", "Hiddify/hiddify/data/current-config.json"},
	// FlClash's settings hold what it last set, and the config its kernel
	// was started with only what it was started with.
	{"APPDATA", "com.follow/clash/shared_preferences.json"},
	{"APPDATA", "com.follow/clash/config.yaml"},
}

// configSecret is the secret written for a port of a process in the config
// files of configFiles: "" when none is.
func configSecret(pid uint32, addr string) string {
	port := portOf(addr)
	if port == 0 {
		return ""
	}
	var dirs []string
	if exe := sysproxy.ProcessPath(pid); exe != "" {
		for dir, i := filepath.Dir(exe), 0; i < 3; dir, i = filepath.Dir(dir), i+1 {
			dirs = append(dirs, dir)
		}
	}
	for _, f := range configFiles {
		var paths []string
		if f.env == "" {
			for _, dir := range dirs {
				paths = append(paths, filepath.Join(dir, filepath.FromSlash(f.rel)))
			}
		} else if base := os.Getenv(f.env); base != "" {
			paths = append(paths, filepath.Join(base, filepath.FromSlash(f.rel)))
		}
		for _, path := range paths {
			if at, secret := readController(path); secret != "" && portOf(at) == port {
				return secret
			}
		}
	}
	return ""
}

// readController reads the API's address and secret from a kernel's config:
// a sing-box's JSON (experimental.clash_api), or a mihomo's YAML
// (external-controller and secret, at the top). The file is only read.
func readController(path string) (addr, secret string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return "", ""
	}
	return parseController(path, b)
}

// parseController is readController of what a file holds.
func parseController(path string, b []byte) (addr, secret string) {
	if strings.EqualFold(filepath.Base(path), "shared_preferences.json") {
		return flclashController(b)
	}
	if strings.EqualFold(filepath.Ext(path), ".json") {
		var c struct {
			Experimental struct {
				ClashAPI struct {
					Controller string `json:"external_controller"`
					Secret     string `json:"secret"`
				} `json:"clash_api"`
			} `json:"experimental"`
		}
		if json.Unmarshal(b, &c) != nil {
			return "", ""
		}
		return c.Experimental.ClashAPI.Controller, c.Experimental.ClashAPI.Secret
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = yamlScalar(value)
		switch strings.TrimSpace(key) {
		case "external-controller":
			addr = value
		case "secret":
			secret = value
		}
	}
	return addr, secret
}

// flclashController is the API's address and secret in FlClash's settings:
// a JSON string under "flutter.config", in which they are the
// "external-controller" and "secret" of the config it gives its kernel.
func flclashController(b []byte) (addr, secret string) {
	var prefs struct {
		Config string `json:"flutter.config"`
	}
	var config any
	if json.Unmarshal(b, &prefs) != nil || json.Unmarshal([]byte(prefs.Config), &config) != nil {
		return "", ""
	}
	var walk func(v any) bool
	walk = func(v any) bool {
		switch v := v.(type) {
		case map[string]any:
			if a, ok := v["external-controller"].(string); ok {
				addr = a
				secret, _ = v["secret"].(string)
				return true
			}
			for _, e := range v {
				if walk(e) {
					return true
				}
			}
		case []any:
			for _, e := range v {
				if walk(e) {
					return true
				}
			}
		}
		return false
	}
	walk(config)
	return addr, secret
}

// yamlScalar is a YAML scalar as written on a line: unquoted, without a
// comment after it.
func yamlScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') {
		if end := strings.IndexByte(s[1:], s[0]); end >= 0 {
			return s[1 : 1+end]
		}
	}
	if i := strings.Index(s, " #"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
