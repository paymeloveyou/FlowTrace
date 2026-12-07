package mihomo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"flowtrace/internal/kernel"
)

func version(t *testing.T, body string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(body))
	}))
	defer srv.Close()
	c := NewTCP(srv.URL, "")
	defer c.Close()
	return c.Version(context.Background())
}

func TestVersion(t *testing.T) {
	for body, want := range map[string]string{
		`{"meta":true,"version":"v1.19.34"}`:      "v1.19.34",
		`{"meta":true,"version":"alpha-9f1e2c3"}`: "alpha-9f1e2c3",
		`{"premium":true,"version":"2023.08.17"}`: "2023.08.17",
	} {
		if got, err := version(t, body); err != nil || got != want {
			t.Errorf("%s read as %q, %v", body, got, err)
		}
	}
	if _, err := version(t, `{}`); err == nil {
		t.Error("a controller without a version is taken for mihomo")
	}
}

// sing-box answers /version too, and is another kernel: its connections
// and its configuration are not mihomo's.
func TestVersionRefusesSingBox(t *testing.T) {
	for _, body := range []string{
		`{"meta":true,"premium":true,"version":"sing-box 1.14.8"}`,
		`{"version":" Sing-Box v1.13.0"}`,
	} {
		got, err := version(t, body)
		if err == nil || !strings.Contains(err.Error(), "sing-box") || !strings.Contains(err.Error(), "not mihomo") {
			t.Errorf("%s read as %q, %v", body, got, err)
		}
	}
}

// The subscriptions of the proxy providers that name a quota are read, in
// the order of their names; a provider without one, or with a quota of
// nothing, is none.
func TestSubscriptions(t *testing.T) {
	var mu sync.Mutex
	body := `{"providers":{}}`
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()
	answer := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		body = s
	}
	c := NewTCP(srv.URL, "s3cret")
	defer c.Close()
	var reader kernel.SubscriptionReader = c

	// The providers as mihomo writes them: the kernel's own, a file of
	// nodes, and subscriptions.
	answer(`{"providers":{
		"default":{"name":"default","type":"Proxy","vehicleType":"Compatible","proxies":[{"name":"DIRECT"}]},
		"local":{"name":"local","type":"Proxy","vehicleType":"File","proxies":[{"name":"香港 01"}]},
		"机场 B":{"name":"机场 B","type":"Proxy","vehicleType":"HTTP","updatedAt":"2026-12-07T10:00:00Z",
			"subscriptionInfo":{"Upload":1073741824,"Download":53687091200,"Total":214748364800,"Expire":1798732800},
			"proxies":[{"name":"香港 01 [2x]"},{"name":"美国 02"}]},
		"airport-a":{"name":"","type":"Proxy","vehicleType":"HTTP",
			"subscriptionInfo":{"Upload":10,"Download":20,"Total":1000,"Expire":0}},
		"empty":{"name":"empty","vehicleType":"HTTP","subscriptionInfo":{"Upload":0,"Download":0,"Total":0,"Expire":0}},
		"negative":{"name":"negative","vehicleType":"HTTP","subscriptionInfo":{"Upload":5,"Download":5,"Total":-1,"Expire":0}}
	}}`)
	got, err := reader.Subscriptions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []kernel.SubscriptionInfo{
		// A provider that names itself nothing is named by its key.
		{Provider: "airport-a", Upload: 10, Download: 20, Total: 1000},
		{Provider: "机场 B", Upload: 1 << 30, Download: 50 << 30, Total: 200 << 30, Expire: 1798732800},
	}
	if len(got) != len(want) {
		t.Fatalf("subscriptions %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("subscription %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	mu.Lock()
	if len(asked) != 1 || asked[0] != "GET /providers/proxies Bearer s3cret" {
		t.Errorf("asked %q", asked)
	}
	mu.Unlock()

	// None that names a quota, and no providers at all.
	for _, none := range []string{
		`{"providers":{"default":{"name":"default","vehicleType":"Compatible"},"local":{"name":"local","vehicleType":"File"}}}`,
		`{"providers":{}}`, `{}`,
	} {
		answer(none)
		if got, err := c.Subscriptions(context.Background()); err != nil || len(got) != 0 {
			t.Errorf("%s read as %+v, %v", none, got, err)
		}
	}

	// A kernel that refuses the secret, and one that answers something else.
	refused := NewTCP(srv.URL, "wrong")
	defer refused.Close()
	if _, err := refused.Subscriptions(context.Background()); err != kernel.ErrUnauthorized {
		t.Errorf("with the wrong secret: %v", err)
	}
	answer(`not json`)
	if got, err := c.Subscriptions(context.Background()); err == nil {
		t.Errorf("what is no JSON read as %+v", got)
	}
}

func TestKernel(t *testing.T) {
	var src kernel.Source = NewTCP("192.168.1.1:9090", "")
	defer src.Close()
	if nk, ok := src.(kernel.NamedKernel); !ok || nk.Kernel() != "mihomo" {
		t.Error("the client does not say it is mihomo")
	}
	if src.Key() != "tcp:192.168.1.1:9090" || src.Name() != "192.168.1.1:9090" {
		t.Errorf("key %q, name %q", src.Key(), src.Name())
	}
}
