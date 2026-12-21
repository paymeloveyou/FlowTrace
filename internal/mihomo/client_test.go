package mihomo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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
