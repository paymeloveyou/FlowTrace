//go:build windows

package singbox

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"

	"flowtrace/internal/sysproxy"
)

func TestNewLocal(t *testing.T) {
	for desc, want := range map[string][2]string{
		`pipe:Hiddify\sing-box`: {`pipe:Hiddify\sing-box`, "Hiddify"},
		"pipe:sing-box":         {"pipe:sing-box", "sing-box"},
		`Hiddify\sing-box`:      {`pipe:Hiddify\sing-box`, "Hiddify"},
		"tcp:127.0.0.1:9090":    {"singbox:127.0.0.1:9090", "127.0.0.1:9090"},
	} {
		c := NewLocal(desc)
		if got := [2]string{c.Key(), c.Name()}; got != want {
			t.Errorf("NewLocal(%q): %q, want %q", desc, got, want)
		}
		c.Close()
	}
	for name, want := range map[string]bool{
		"sing-box.exe": true, "Sing-Box-windows-amd64.exe": true, "singbox": true,
		`Hiddify\sing-box`: true, "mihomo.exe": false, `Sparkle\mihomo`: false, "": false,
	} {
		if looksLikeSingBox(name) != want {
			t.Errorf("looksLikeSingBox(%q) = %v", name, !want)
		}
	}
}

// The ports this process listens on, taken for a sing-box's: the one that
// answers as its API without a secret is a controller, and none of the
// others.
func TestControllersAmongThePortsOfAProcess(t *testing.T) {
	var asked atomic.Int32
	version := func(body string, secret string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			if secret != "" && r.Header.Get("Authorization") != "Bearer "+secret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	api := version(versionJSON, "")
	version(versionJSON, "secret")                    // asks for a secret
	version(`{"meta":true,"version":"v1.19.34"}`, "") // a mihomo
	silent, err := net.Listen("tcp4", "127.0.0.1:0")  // says nothing
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	every, err := net.Listen("tcp4", "0.0.0.0:0") // on every address
	if err != nil {
		t.Fatal(err)
	}
	defer every.Close()

	self := map[uint32]bool{uint32(os.Getpid()): true}
	var heard []string
	for _, l := range listening(sysproxy.TakeSnapshot(), self) {
		heard = append(heard, l.addr)
	}
	_, port, _ := net.SplitHostPort(every.Addr().String())
	for _, addr := range []string{api.Listener.Addr().String(), silent.Addr().String(), "127.0.0.1:" + port} {
		if !slices.Contains(heard, addr) {
			t.Errorf("%s is not among the ports listened on: %q", addr, heard)
		}
	}
	if got := listening(sysproxy.TakeSnapshot(), map[uint32]bool{}); len(got) != 0 {
		t.Errorf("ports of no process: %v", got)
	}

	want := []string{api.Listener.Addr().String()}
	if got := controllers(sysproxy.TakeSnapshot(), self); !reflect.DeepEqual(got, want) {
		t.Fatalf("controllers %q, want %q", got, want)
	}
	// Asked again at once, no port is.
	before := asked.Load()
	if got := controllers(sysproxy.TakeSnapshot(), self); !reflect.DeepEqual(got, want) || asked.Load() != before {
		t.Errorf("the second time: controllers %q, %d requests more", got, asked.Load()-before)
	}
	// Without a process, nothing is opened, and nothing remembered.
	if got := controllers(sysproxy.TakeSnapshot(), nil); got != nil || asked.Load() != before {
		t.Errorf("without a process: %q", got)
	}
	if got := controllers(sysproxy.TakeSnapshot(), self); !reflect.DeepEqual(got, want) || asked.Load() == before {
		t.Errorf("after the process came back: controllers %q, %d requests more", got, asked.Load()-before)
	}
}
