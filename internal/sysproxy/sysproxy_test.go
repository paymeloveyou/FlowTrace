package sysproxy

import (
	"net"
	"os"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

func TestParseProxyServer(t *testing.T) {
	type want struct {
		addr     string
		port     uint16
		loopback bool
	}
	for raw, w := range map[string]want{
		// One server for everything.
		"127.0.0.1:7890":          {"127.0.0.1:7890", 7890, true},
		" 127.0.0.1:7890 ":        {"127.0.0.1:7890", 7890, true},
		"localhost:28191":         {"localhost:28191", 28191, true},
		"LocalHost:28191":         {"LocalHost:28191", 28191, true},
		"127.0.0.2:8080":          {"127.0.0.2:8080", 8080, true},
		"http://127.0.0.1:7890":   {"127.0.0.1:7890", 7890, true},
		"http://127.0.0.1:7890/":  {"127.0.0.1:7890", 7890, true},
		"socks5://127.0.0.1:1080": {"127.0.0.1:1080", 1080, true},
		"[::1]:7890":              {"[::1]:7890", 7890, true},
		"http://[::1]:7890":       {"[::1]:7890", 7890, true},
		// On another computer.
		"192.168.1.1:8080":         {"192.168.1.1:8080", 8080, false},
		"proxy.example.com:3128":   {"proxy.example.com:3128", 3128, false},
		"[2001:db8::1]:8080":       {"[2001:db8::1]:8080", 8080, false},
		"https://proxy.corp:8443/": {"proxy.corp:8443", 8443, false},
		// Without a port.
		"proxy.corp": {"proxy.corp", 0, false},
		"127.0.0.1":  {"127.0.0.1", 0, true},
		"[::1]":      {"[::1]", 0, true},
		"::1":        {"[::1]", 0, true},
		// One server for each protocol: the one for HTTP, then the one for
		// HTTPS, then the first.
		"http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:7892": {"127.0.0.1:7890", 7890, true},
		"socks=127.0.0.1:7892;https=127.0.0.1:7891;http=127.0.0.1:7890": {"127.0.0.1:7890", 7890, true},
		"socks=127.0.0.1:7892;https=10.0.0.1:7891":                      {"10.0.0.1:7891", 7891, false},
		"socks=127.0.0.1:7892;ftp=10.0.0.1:21":                          {"127.0.0.1:7892", 7892, true},
		"socks=127.0.0.1:7892":                                          {"127.0.0.1:7892", 7892, true},
		"HTTP=127.0.0.1:7890":                                           {"127.0.0.1:7890", 7890, true},
		"http=http://127.0.0.1:7890;https=http://127.0.0.1:7890":        {"127.0.0.1:7890", 7890, true},
		"http=127.0.0.1:7890 https=127.0.0.1:7890":                      {"127.0.0.1:7890", 7890, true},
		"http=[::1]:7890;https=[::1]:7890":                              {"[::1]:7890", 7890, true},
		// The one for HTTP is no server: the next that is one.
		"http=;https=127.0.0.1:7891": {"127.0.0.1:7891", 7891, true},
		// No server at all.
		"":                 {},
		"   ":              {},
		";":                {},
		"=":                {},
		"http=":            {},
		"http=;https=":     {},
		":7890":            {},
		"127.0.0.1:":       {},
		"127.0.0.1:0":      {},
		"127.0.0.1:99999":  {},
		"127.0.0.1:http":   {},
		"127.0.0.1:78:90":  {},
		"http://":          {},
		"[::1":             {},
		"[::1]:":           {},
		"http=127.0.0.1:x": {},
	} {
		addr, port, loopback := ParseProxyServer(raw)
		if got := (want{addr, port, loopback}); got != w {
			t.Errorf("ParseProxyServer(%q) = %+v, want %+v", raw, got, w)
		}
	}
}

func TestIsProxyTUN(t *testing.T) {
	for name, want := range map[string]bool{
		// The adapters of proxy kernels and of their clients.
		"mihomo": true, "Mihomo": true, "sing-tun": true, "sing-box": true, "singbox_tun": true,
		"Clash": true, "Meta": true, "Meta Tunnel": true, "FlClash": true, "clash-verge": true,
		"nekoray-tun": true, "hiddify-tun": true, "xray0": true, "utun3": true, "utun0": true, "tun0": true,
		// VPNs, virtual machines and the computer's own.
		"Tailscale": false, "aTrustVNIC": false, "aTrust Tunnel": false, "WireGuard": false, "wg0": false,
		"VMware Network Adapter VMnet8": false, "vEthernet (Default Switch)": false, "vEthernet (WSL)": false,
		"vEthernet (WSL (Hyper-V firewall))": false, "vEthernet (mihomo)": false,
		"以太网": false, "以太网 4": false, "WLAN": false, "Wi-Fi": false, "Ethernet": false, "本地连接* 1": false,
		"Loopback Pseudo-Interface 1": false, "蓝牙网络连接": false, "Bluetooth Network Connection": false,
		"ZeroTier One [abc]": false, "OpenVPN TAP-Windows6": false, "docker0": false, "eth0": false, "lo": false,
		"en0": false, "tunnel": false, "utun": false, "tun": false, "utunx": false, "Metadata": false, "": false,
	} {
		if IsProxyTUN(name) != want {
			t.Errorf("IsProxyTUN(%q) = %v", name, !want)
		}
	}
}

func TestClassifyMode(t *testing.T) {
	tun := []string{"mihomo"}
	const pac = "http://127.0.0.1:7890/pac"
	for _, tc := range []struct {
		proxy bool
		pac   string
		tuns  []string
		want  Mode
	}{
		{false, "", nil, ModeNone},
		{false, "", []string{}, ModeNone},
		{true, "", nil, ModeSystemProxy},
		{true, pac, nil, ModeSystemProxy},
		{false, pac, nil, ModePAC},
		{false, "", tun, ModeTUN},
		{true, "", tun, ModeBoth},
		{false, pac, tun, ModeBoth},
		{true, pac, tun, ModeBoth},
	} {
		if got := ClassifyMode(tc.proxy, tc.pac, tc.tuns); got != tc.want {
			t.Errorf("ClassifyMode(%v, %q, %q) = %v, want %v", tc.proxy, tc.pac, tc.tuns, got, tc.want)
		}
	}
	for m, want := range map[Mode]string{ModeNone: "none", ModeSystemProxy: "system-proxy", ModePAC: "pac", ModeTUN: "tun", ModeBoth: "both"} {
		if m.String() != want {
			t.Errorf("mode %d is %q, want %q", m, m, want)
		}
	}
}

// The settings as Windows keeps them. A proxy that is off leaves its
// server behind, which is none then.
func TestStateOfTheSettings(t *testing.T) {
	const bypass = "localhost;127.*;<local>"
	for _, tc := range []struct {
		enabled               bool
		server, override, pac string
		want                  State
	}{
		{true, "127.0.0.1:7890", bypass, "",
			State{ProxyEnabled: true, ProxyServer: "127.0.0.1:7890", ProxyOverride: bypass, Loopback: true, Port: 7890}},
		// The computer in TUN mode: the proxy is off, its server still there.
		{false, "127.0.0.1:7890", bypass, "", State{}},
		{true, "", bypass, "", State{}},
		{true, "  ", "", "", State{}},
		{true, "http=127.0.0.1:28191;https=127.0.0.1:28191", "", "",
			State{ProxyEnabled: true, ProxyServer: "127.0.0.1:28191", Loopback: true, Port: 28191}},
		{true, "10.0.0.2:8080", "", "",
			State{ProxyEnabled: true, ProxyServer: "10.0.0.2:8080", Port: 8080}},
		{false, "127.0.0.1:7890", "", " http://127.0.0.1:7890/pac ", State{PACURL: "http://127.0.0.1:7890/pac"}},
		// A server not understood is shown as it is written.
		{true, "127.0.0.1:port", "", "", State{ProxyEnabled: true, ProxyServer: "127.0.0.1:port"}},
	} {
		if got := stateOf(tc.enabled, tc.server, tc.override, tc.pac); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("stateOf(%v, %q, %q, %q)\n %+v\nwant\n %+v", tc.enabled, tc.server, tc.override, tc.pac, got, tc.want)
		}
	}
}

func TestSummary(t *testing.T) {
	for want, s := range map[string]State{
		"未检测到系统代理或虚拟网卡": {},
		"系统代理 · 127.0.0.1:7890 (mihomo.exe)": {Mode: ModeSystemProxy, ProxyEnabled: true, ProxyServer: "127.0.0.1:7890",
			Loopback: true, Port: 7890, OwnerPID: 4242, OwnerProcess: "mihomo.exe"},
		// Its program was not found, or it is on another computer.
		"系统代理 · 127.0.0.1:28191":  {Mode: ModeSystemProxy, ProxyEnabled: true, ProxyServer: "127.0.0.1:28191", Loopback: true, Port: 28191},
		"系统代理 · 10.0.0.2:8080":    {Mode: ModeSystemProxy, ProxyEnabled: true, ProxyServer: "10.0.0.2:8080", Port: 8080},
		"自动配置脚本 (PAC)":            {Mode: ModePAC, PACURL: "http://127.0.0.1:7890/pac"},
		"虚拟网卡 (TUN) · mihomo":     {Mode: ModeTUN, TUNs: []string{"mihomo"}},
		"虚拟网卡 (TUN) · Meta、utun3": {Mode: ModeTUN, TUNs: []string{"Meta", "utun3"}},
		"系统代理 (127.0.0.1:7890) + 虚拟网卡 (mihomo)": {Mode: ModeBoth, ProxyEnabled: true, ProxyServer: "127.0.0.1:7890",
			OwnerProcess: "mihomo.exe", TUNs: []string{"mihomo"}},
		"自动配置脚本 (PAC) + 虚拟网卡 (sing-tun)": {Mode: ModeBoth, PACURL: "http://127.0.0.1:7890/pac", TUNs: []string{"sing-tun"}},
	} {
		if got := s.Summary(); got != want {
			t.Errorf("%+v\n says %q, want %q", s, got, want)
		}
	}
}

// Detect reads this computer as it is, and changes nothing: what it finds
// agrees with itself.
func TestDetect(t *testing.T) {
	s := Detect()
	t.Logf("%+v: %s", s, s.Summary())
	if s.Mode != ClassifyMode(s.ProxyEnabled, s.PACURL, s.TUNs) {
		t.Errorf("mode %v of %+v", s.Mode, s)
	}
	if s.Summary() == "" {
		t.Error("nothing to say of it")
	}
	if !s.ProxyEnabled && (s.ProxyServer != "" || s.ProxyOverride != "" || s.Port != 0 || s.Loopback || s.OwnerPID != 0) {
		t.Errorf("a server of a proxy that is off: %+v", s)
	}
	if s.ProxyEnabled && s.ProxyServer == "" {
		t.Errorf("a proxy that is on without a server: %+v", s)
	}
	if s.OwnerPID == 0 && s.OwnerProcess != "" {
		t.Errorf("a program without a process: %+v", s)
	}
	if s.OwnerPID != 0 && !(s.Loopback && s.Port != 0) {
		t.Errorf("the program of a server that is not on this computer: %+v", s)
	}
	for _, name := range s.TUNs {
		if !IsProxyTUN(name) {
			t.Errorf("%q is among the virtual adapters", name)
		}
	}
	if !slices.IsSorted(s.TUNs) {
		t.Errorf("the adapters are in no order: %q", s.TUNs)
	}
	if runtime.GOOS != "windows" && (s.ProxyEnabled || s.PACURL != "") {
		t.Errorf("a system proxy where none is read: %+v", s)
	}
}

func TestProcessListeners(t *testing.T) {
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	every, err := net.Listen("tcp4", "0.0.0.0:0") // on every address
	if err != nil {
		t.Fatal(err)
	}
	defer every.Close()
	_, port, _ := net.SplitHostPort(every.Addr().String())
	want := []string{local.Addr().String(), "127.0.0.1:" + port}

	got := ProcessListeners(uint32(os.Getpid()))
	if runtime.GOOS != "windows" {
		if got != nil {
			t.Errorf("listeners where none are asked for: %q", got)
		}
		return
	}
	for _, addr := range want {
		if !slices.Contains(got, addr) {
			t.Errorf("%s is not among the ports listened on: %q", addr, got)
		}
	}
	if !slices.IsSorted(got) {
		t.Errorf("in no order: %q", got)
	}
	if got := ProcessListeners(0); got != nil {
		t.Errorf("the ports of no process: %q", got)
	}
	local.Close()
	if got := ProcessListeners(uint32(os.Getpid())); slices.Contains(got, want[0]) {
		t.Errorf("%s is still listened on once closed: %q", want[0], got)
	}
}
