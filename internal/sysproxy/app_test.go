package sysproxy

import (
	"path/filepath"
	"testing"
)

// fakeProcs is appProc of processes made up: each by its ID, with its
// program, the one that started it, and its product's name by program.
type fakeProcs struct {
	paths    map[uint32]string
	parents  map[uint32]uint32
	products map[string]string
}

func (f fakeProcs) path(pid uint32) string     { return f.paths[pid] }
func (f fakeProcs) parent(pid uint32) uint32   { return f.parents[pid] }
func (f fakeProcs) product(path string) string { return f.products[path] }

func p(parts ...string) string { return filepath.Join(parts...) }

func TestAppName(t *testing.T) {
	party := p("D:", "Software", "Clash Party")
	verge := p("C:", "Program Files", "Clash Verge")
	v2rayn := p("E:", "v2rayN")
	win := p("C:", "Windows", "System32")
	procs := fakeProcs{
		paths: map[uint32]string{
			// Clash Party starts the mihomo it ships.
			10: p(party, "resources", "sidecar", "mihomo.exe"), 11: p(party, "Clash Party.exe"), 12: p(win, "svchost.exe"),
			// Clash Verge's service starts it for the client: the service is
			// passed over, and services.exe is no client's.
			20: p(verge, "verge-mihomo.exe"), 21: p(verge, "clash-verge-service.exe"), 22: p(win, "services.exe"),
			// v2rayN keeps its kernels a folder down.
			30: p(v2rayn, "bin", "xray", "xray.exe"), 31: p(v2rayn, "v2rayN.exe"),
			// A sing-box started by hand from a terminal elsewhere.
			40: p("D:", "tools", "sing-box.exe"), 41: p("C:", "Program Files", "PowerShell", "7", "pwsh.exe"),
			// A program in the kernel's own folder whose file names nothing,
			// started by the client above it.
			50: p("F:", "App", "core", "mihomo.exe"), 51: p("F:", "App", "core", "launcher.exe"), 52: p("F:", "App", "App.exe"),
			// FlClash's file names its product as its project, "clash".
			70: p("D:", "FlClash", "FlClashCore.exe"), 71: p("D:", "FlClash", "FlClash.exe"),
			// A lower-case name that is not its program's stays as it is.
			80: p("D:", "x", "mihomo.exe"), 81: p("D:", "x", "launch.exe"),
		},
		parents: map[uint32]uint32{10: 11, 11: 12, 20: 21, 21: 22, 30: 31, 40: 41, 50: 51, 51: 52, 60: 61, 70: 71, 80: 81},
		products: map[string]string{
			p(party, "Clash Party.exe"):                             "Clash Party",
			p(win, "svchost.exe"):                                   "Microsoft® Windows® Operating System",
			p(verge, "clash-verge-service.exe"):                     "Clash Verge Service",
			p(v2rayn, "v2rayN.exe"):                                 "v2rayN",
			p("C:", "Program Files", "PowerShell", "7", "pwsh.exe"): "PowerShell",
			p("F:", "App", "App.exe"):                               "  App  ",
			p("D:", "FlClash", "FlClash.exe"):                       "clash",
			p("D:", "x", "launch.exe"):                              "nekobox",
		},
	}
	for pid, want := range map[uint32]string{10: "Clash Party", 20: "", 30: "v2rayN", 40: "", 50: "App", 60: "", 70: "FlClash", 80: "nekobox", 0: ""} {
		if got := appName(procs, pid); got != want {
			t.Errorf("appName(%d) = %q, want %q", pid, got, want)
		}
	}
}

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		path, dir string
		want      bool
	}{
		{p("D:", "A", "b", "k.exe"), p("D:", "A"), true},
		{p("D:", "a", "K.EXE"), p("d:", "A"), true},
		{p("D:", "A"), p("D:", "A"), false},
		{p("D:", "AB", "k.exe"), p("D:", "A"), false},
		{p("D:", "k.exe"), p("D:", "A"), false},
	} {
		if got := within(c.path, c.dir); got != c.want {
			t.Errorf("within(%q, %q) = %v, want %v", c.path, c.dir, got, c.want)
		}
	}
}
