//go:build windows

package sysproxy

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The program a system proxy on this computer points to is the one that
// listens on its port: at a loopback address of either family, or at
// every address.
func TestPortOwner(t *testing.T) {
	self := uint32(os.Getpid())
	for _, at := range []struct{ network, addr string }{
		{"tcp4", "127.0.0.1:0"}, {"tcp4", "0.0.0.0:0"}, {"tcp6", "[::1]:0"}, {"tcp", ":0"},
	} {
		l, err := net.Listen(at.network, at.addr)
		if err != nil {
			t.Logf("no listener at %s: %v", at.addr, err)
			continue
		}
		port := uint16(l.Addr().(*net.TCPAddr).Port)
		if got := TakeSnapshot().portOwner(port); got != self {
			t.Errorf("the port %d listened on at %s is process %d's, want this one's (%d)", port, at.addr, got, self)
		}
		l.Close()
		if got := TakeSnapshot().portOwner(port); got == self {
			t.Errorf("the port %d is still this process's once closed", port)
		}
	}
	if got := TakeSnapshot().portOwner(0); got != 0 {
		t.Errorf("port 0 is process %d's", got)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got := TakeSnapshot().ProcessName(self); !strings.EqualFold(got, filepath.Base(exe)) {
		t.Errorf("this process is %q, want %q", got, filepath.Base(exe))
	}
	if got := TakeSnapshot().ProcessName(0xfffffffc); got != "" {
		t.Errorf("a process that is none is %q", got)
	}
}

// The adapters that are up are those net.Interfaces says are, by the same
// names, the loopback left out.
func TestUpAdapters(t *testing.T) {
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, i := range ifaces {
		if i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 {
			want = append(want, i.Name)
		}
	}
	got := upAdapters()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("up: %q, net.Interfaces says %q", got, want)
	}
}

func BenchmarkDetectTUNs(b *testing.B) {
	for b.Loop() {
		detectTUNs()
	}
}
