//go:build windows

package v2ray

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"testing"

	"flowtrace/internal/sysproxy"
)

func TestNewLocal(t *testing.T) {
	for _, desc := range []string{"tcp:127.0.0.1:10085", "127.0.0.1:10085"} {
		c := NewLocal(desc)
		if c.Key() != "v2ray:127.0.0.1:10085" || c.Name() != "127.0.0.1:10085" {
			t.Errorf("NewLocal(%q): key %q, name %q", desc, c.Key(), c.Name())
		}
		c.Close()
	}
}

// The ports this process listens on, taken for a kernel's: those that
// answer as the StatsService of either kernel are its API, and none of
// the others.
func TestControllersAmongThePortsOfAProcess(t *testing.T) {
	xray := serve(t, flavorXray)
	v2ray := serve(t, flavorV2Ray)
	other := serve(t, "") // a gRPC server without the service
	h1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"version":"sing-box 1.14.8"}`))
	}))
	defer h1.Close()
	silent, err := net.Listen("tcp4", "127.0.0.1:0") // says nothing
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()

	self := map[uint32]bool{uint32(os.Getpid()): true}
	var heard []string
	for _, l := range listening(sysproxy.TakeSnapshot(), self) {
		heard = append(heard, l.addr)
	}
	for _, addr := range []string{xray.addr, v2ray.addr, other.addr, h1.Listener.Addr().String(), silent.Addr().String()} {
		if !slices.Contains(heard, addr) {
			t.Errorf("%s is not among the ports listened on: %q", addr, heard)
		}
	}
	if got := listening(sysproxy.TakeSnapshot(), map[uint32]bool{}); len(got) != 0 {
		t.Errorf("ports of no process: %v", got)
	}

	want := []string{xray.addr, v2ray.addr}
	slices.Sort(want)
	var cache probes
	if got := cache.controllers(sysproxy.TakeSnapshot(), self); !reflect.DeepEqual(got, want) {
		t.Fatalf("controllers %q, want %q", got, want)
	}
	// Asked again at once, no port is.
	asked := func() int32 { return xray.calls.Load() + v2ray.calls.Load() + other.calls.Load() }
	before := asked()
	if got := cache.controllers(sysproxy.TakeSnapshot(), self); !reflect.DeepEqual(got, want) || asked() != before {
		t.Errorf("the second time: controllers %q, %d calls more", got, asked()-before)
	}
	// Without a process, nothing is opened, and nothing remembered.
	if got := cache.controllers(sysproxy.TakeSnapshot(), nil); got != nil || asked() != before {
		t.Errorf("without a process: %q", got)
	}
	if got := cache.controllers(sysproxy.TakeSnapshot(), self); !reflect.DeepEqual(got, want) || asked() == before {
		t.Errorf("after the process came back: controllers %q, %d calls more", got, asked()-before)
	}

	// This process is not named as a kernel: Discover leaves it alone, and
	// DiscoverPIDs, told of it, finds its APIs.
	for _, desc := range Discover() {
		if desc == "tcp:"+xray.addr || desc == "tcp:"+v2ray.addr {
			t.Errorf("Discover found %s in a process named after no kernel", desc)
		}
	}
	found := DiscoverPIDs(self)
	if want := []string{"tcp:" + want[0], "tcp:" + want[1]}; !reflect.DeepEqual(found, want) {
		t.Errorf("DiscoverPIDs %q, want %q", found, want)
	}
	if got := DiscoverPIDs(nil); got != nil {
		t.Errorf("DiscoverPIDs of no process: %q", got)
	}
}
