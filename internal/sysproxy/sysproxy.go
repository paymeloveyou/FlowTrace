// Package sysproxy tells how this computer sends its traffic to a proxy:
// through the system proxy Windows is set to, through a virtual network
// adapter a proxy kernel made (TUN), through both, or through neither. It
// reads what the system says, and changes nothing.
package sysproxy

import (
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// Mode is how traffic gets to a proxy.
type Mode int

const (
	ModeNone        Mode = iota // neither a system proxy nor a virtual adapter
	ModeSystemProxy             // programs are told of a proxy server
	ModePAC                     // programs are told of a script that names one
	ModeTUN                     // a virtual adapter takes the traffic
	ModeBoth                    // a system proxy or a script, and a virtual adapter
)

func (m Mode) String() string {
	switch m {
	case ModeSystemProxy:
		return "system-proxy"
	case ModePAC:
		return "pac"
	case ModeTUN:
		return "tun"
	case ModeBoth:
		return "both"
	}
	return "none"
}

// State is what Detect found.
type State struct {
	Mode Mode
	// ProxyEnabled is whether the system proxy is on and names a server.
	// ProxyServer is that server, as host:port; ProxyOverride what bypasses
	// it. Both are empty while it is off: Windows keeps the server of a
	// proxy that was turned off, which is of no use then.
	ProxyEnabled  bool
	ProxyServer   string
	ProxyOverride string
	// PACURL is the script the system is set to ask for a proxy.
	PACURL string
	// Loopback is whether the server is on this computer, and Port its port.
	Loopback bool
	Port     uint16
	// OwnerPID and OwnerProcess are the program that listens on that port,
	// when the server is on this computer and the program was found.
	OwnerPID     uint32
	OwnerProcess string
	// TUNs are the virtual adapters of proxy kernels that are up, by name.
	TUNs []string
	// AuthAddr is a local loopback controller address owned by OwnerPID that
	// answered 401/403 (requires a secret) and therefore could not be opened
	// automatically, together with the inferred kernel ("mihomo" or
	// "sing-box"). Detect does not look for it: whoever reads the kernels
	// does, as it knows which controllers are read already.
	AuthAddr   string
	AuthKernel string
}

// stateOf is the State of the system's settings, as they are read: whether
// the proxy is on, its server, what bypasses it, and the script. The owner
// of the server, the adapters and the mode are not in it yet.
func stateOf(enabled bool, server, override, pac string) State {
	s := State{PACURL: strings.TrimSpace(pac)}
	server = strings.TrimSpace(server)
	if !enabled || server == "" {
		return s
	}
	s.ProxyEnabled = true
	s.ProxyOverride = strings.TrimSpace(override)
	s.ProxyServer, s.Port, s.Loopback = ParseProxyServer(server)
	if s.ProxyServer == "" {
		// Not understood here: shown as it is written.
		s.ProxyServer = server
	}
	return s
}

// ParseProxyServer reads the server of Windows's ProxyServer setting, in
// every form it is written in: host:port, with or without a scheme, and
// one server for each protocol (http=host:port;https=host:port), of which
// the one for HTTP is taken, then the one for HTTPS, then the first. addr
// is the server as host:port, an IPv6 address in brackets; a server
// written without a port has port 0. loopback is whether it is on this
// computer. What is no server gives "", 0, false.
func ParseProxyServer(raw string) (addr string, port uint16, loopback bool) {
	var servers [3]string // for http, for https, and the first of any other
	for _, entry := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ' ' || r == '\t' }) {
		proto, server, each := strings.Cut(entry, "=")
		if !each {
			// One server for everything.
			servers = [3]string{entry}
			break
		}
		i := 2
		switch strings.ToLower(strings.TrimSpace(proto)) {
		case "http":
			i = 0
		case "https":
			i = 1
		}
		if servers[i] == "" {
			servers[i] = server
		}
	}
	for _, server := range servers {
		if host, port, ok := splitServer(server); ok {
			addr = host
			if strings.Contains(host, ":") {
				addr = "[" + host + "]"
			}
			if port != 0 {
				addr += ":" + strconv.Itoa(int(port))
			}
			return addr, port, isLoopback(host)
		}
	}
	return "", 0, false
}

// splitServer takes a server apart: its host, without brackets, and its
// port, 0 when it names none.
func splitServer(server string) (host string, port uint16, ok bool) {
	server = strings.TrimSpace(server)
	if i := strings.Index(server, "://"); i >= 0 {
		server = server[i+3:]
	}
	server = strings.TrimRight(server, "/")
	if server == "" {
		return "", 0, false
	}
	host = server
	if h, p, err := net.SplitHostPort(server); err == nil {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return "", 0, false
		}
		host, port = h, uint16(n)
	} else if strings.HasPrefix(server, "[") && strings.HasSuffix(server, "]") {
		host = server[1 : len(server)-1] // an IPv6 address without a port
	} else if strings.Contains(server, ":") {
		// More than one colon and no brackets is an IPv6 address alone;
		// anything else with a colon is a port that is none.
		if _, err := netip.ParseAddr(server); err != nil {
			return "", 0, false
		}
	}
	if host == "" || strings.ContainsAny(host, "=;/ ") {
		return "", 0, false
	}
	return host, port, true
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// The adapters that are not a proxy kernel's, though some are tunnels:
// VPNs and the virtual networks of virtual machines.
var notProxyTUN = []string{
	"tailscale", "wireguard", "zerotier", "openvpn", "atrust", "vethernet", "vmware", "virtualbox",
	"hyper-v", "docker", "wsl", "bluetooth", "loopback", "npcap", "tap-windows",
}

// The names proxy kernels and their clients give the adapters they make.
var proxyTUN = []string{
	"mihomo", "clash", "sing-box", "singbox", "sing-tun", "v2ray", "xray", "nekoray", "nekobox", "hiddify", "tun2socks",
}

// IsProxyTUN reports whether a network adapter is, by its name, the
// virtual adapter of a proxy kernel: one named after a kernel or a client
// (mihomo, sing-tun, FlClash), mihomo's own name for it (Meta), or a
// tunnel that has a number alone (utun3, tun0), as kernels name theirs
// where the system names them. The adapters of VPNs and of virtual
// machines are not.
func IsProxyTUN(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, not := range notProxyTUN {
		if strings.Contains(n, not) {
			return false
		}
	}
	for _, part := range proxyTUN {
		if strings.Contains(n, part) {
			return true
		}
	}
	for _, word := range strings.FieldsFunc(n, func(r rune) bool { return r == ' ' || r == '-' || r == '_' || r == '(' || r == ')' }) {
		if word == "meta" {
			return true
		}
	}
	for _, prefix := range []string{"utun", "tun"} {
		if rest, ok := strings.CutPrefix(n, prefix); ok && rest != "" && strings.Trim(rest, "0123456789") == "" {
			return true
		}
	}
	return false
}

// ClassifyMode is the mode of a system proxy that is on or off, a script,
// and the virtual adapters found.
func ClassifyMode(proxyEnabled bool, pacURL string, tuns []string) Mode {
	told := proxyEnabled || pacURL != ""
	switch {
	case told && len(tuns) > 0:
		return ModeBoth
	case len(tuns) > 0:
		return ModeTUN
	case proxyEnabled:
		return ModeSystemProxy
	case pacURL != "":
		return ModePAC
	}
	return ModeNone
}

// detectTUNs is the virtual adapters of proxy kernels that are up, in the
// order of their names.
func detectTUNs() []string {
	var tuns []string
	for _, name := range upAdapters() {
		if IsProxyTUN(name) {
			tuns = append(tuns, name)
		}
	}
	sort.Strings(tuns)
	return tuns
}

// Summary says the state in a line, for the settings to show, in Chinese.
func (s State) Summary() string { return s.SummaryIn(false) }

// SummaryIn says the state in a line, in English or in Chinese.
func (s State) SummaryIn(english bool) string {
	tr := func(zh, en string) string {
		if english {
			return en
		}
		return zh
	}
	tuns := strings.Join(s.TUNs, tr("、", ", "))
	switch s.Mode {
	case ModeSystemProxy:
		if s.OwnerProcess != "" {
			return tr("系统代理 · ", "System proxy · ") + s.ProxyServer + " (" + s.OwnerProcess + ")"
		}
		return tr("系统代理 · ", "System proxy · ") + s.ProxyServer
	case ModePAC:
		return tr("自动配置脚本 (PAC)", "Auto-config script (PAC)")
	case ModeTUN:
		return tr("虚拟网卡 (TUN) · ", "Virtual adapter (TUN) · ") + tuns
	case ModeBoth:
		if !s.ProxyEnabled {
			return tr("自动配置脚本 (PAC) + 虚拟网卡 (", "Auto-config script (PAC) + virtual adapter (") + tuns + ")"
		}
		return tr("系统代理 (", "System proxy (") + s.ProxyServer + tr(") + 虚拟网卡 (", ") + virtual adapter (") + tuns + ")"
	}
	return tr("未检测到系统代理或虚拟网卡", "No system proxy or virtual adapter found")
}
