package quota

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// proxy is an HTTP proxy a test asks through: it passes on what it is
// asked to the server named, and keeps what that was.
type proxy struct {
	srv *httptest.Server

	mu    sync.Mutex
	asked []string // the method and the address, in order
	// status is what it answers everything with itself, when not 0, as a
	// proxy that cannot reach the server, or is no proxy; hang is whether
	// it answers nothing until whoever asked gives up.
	status int
	hang   bool
}

func newProxy(t *testing.T) *proxy {
	p := &proxy{}
	// Each request on a connection of its own, as none is of further use.
	onward := &http.Transport{DisableKeepAlives: true}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.asked = append(p.asked, r.Method+" "+r.URL.String())
		status, hang := p.status, p.hang
		p.mu.Unlock()
		switch {
		case hang:
			<-r.Context().Done()
			return
		case status != 0:
			w.WriteHeader(status)
			return
		case !r.URL.IsAbs():
			http.Error(w, "asked as a server, not as a proxy", http.StatusBadRequest)
			return
		}
		out, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), nil)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		out.Header = r.Header.Clone()
		resp, err := onward.RoundTrip(out)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for name, values := range resp.Header {
			w.Header()[name] = values
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// addr is the proxy as the system names one: host:port.
func (p *proxy) addr() string { return strings.TrimPrefix(p.srv.URL, "http://") }

func (p *proxy) requests() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...)
}

func (p *proxy) answer(status int, hang bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status, p.hang, p.asked = status, hang, nil
}

// noServer is an address no one listens at.
func noServer(t *testing.T) string {
	t.Helper()
	gone := httptest.NewServer(http.NotFoundHandler())
	defer gone.Close()
	return gone.URL
}

// tellsNoAddress checks that an error says nothing of the address asked,
// which the tests write with the token s3cret and the path /sub.
func tellsNoAddress(t *testing.T, when string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error", when)
		return
	}
	if s := err.Error(); strings.Contains(s, "s3cret") || strings.Contains(s, "/sub") || strings.Contains(s, "token") {
		t.Errorf("%s: the error says the address: %q", when, s)
	}
}

// A computer that is told of a proxy asks the subscription through it,
// however the proxy is written, and the server once.
func TestFetchUserinfoViaProxy(t *testing.T) {
	s := newSubscription(t)
	s.head.header, s.get.header, s.body = testUserinfo, testUserinfo, 1024
	p := newProxy(t)
	address := s.srv.URL + "/sub?token=s3cret"
	for _, server := range []string{p.addr(), "  " + p.addr() + " ", "http://" + p.addr(), "http://" + p.addr() + "/", "HTTP://" + p.addr()} {
		p.answer(0, false)
		at := len(s.methods())
		before := time.Now()
		got, err := FetchUserinfoVia(context.Background(), address, server)
		fetched(t, got, err, before)
		if asked := p.requests(); !reflect.DeepEqual(asked, []string{"HEAD " + address}) {
			t.Errorf("through %q: the proxy was asked %q", server, asked)
		}
		if m := s.methods()[at:]; !reflect.DeepEqual(m, []string{"HEAD"}) {
			t.Errorf("through %q: the server was asked %q, want HEAD alone", server, m)
		}
	}
	// As a client the panels know, through the proxy too.
	for _, agent := range s.agents {
		if agent != "clash.meta" {
			t.Errorf("asked as %q", agent)
		}
	}

	// A server that refuses HEAD is asked for the subscription, through the
	// proxy as well, and no other way.
	s.head.status, s.head.header = http.StatusMethodNotAllowed, ""
	p.answer(0, false)
	at := len(s.methods())
	before := time.Now()
	got, err := FetchUserinfoVia(context.Background(), address, p.addr())
	fetched(t, got, err, before)
	if asked := p.requests(); !reflect.DeepEqual(asked, []string{"HEAD " + address, "GET " + address}) {
		t.Errorf("HEAD refused: the proxy was asked %q", asked)
	}
	if m := s.methods()[at:]; !reflect.DeepEqual(m, []string{"HEAD", "GET"}) {
		t.Errorf("HEAD refused: the server was asked %q", m)
	}

	// Without a proxy, and with what names none, it is asked as before.
	for _, server := range []string{"", "   ", "http=127.0.0.1:1;https=127.0.0.1:1", "ftp://127.0.0.1:1", "://", "127.0.0.1:1/pac?x=1"} {
		p.answer(0, false)
		at := len(s.methods())
		before := time.Now()
		got, err := FetchUserinfoVia(context.Background(), address, server)
		fetched(t, got, err, before)
		if asked := p.requests(); len(asked) != 0 {
			t.Errorf("with %q for a proxy: the proxy was asked %q", server, asked)
		}
		if m := s.methods()[at:]; !reflect.DeepEqual(m, []string{"HEAD", "GET"}) {
			t.Errorf("with %q for a proxy: the server was asked %q", server, m)
		}
	}
}

// Where asking through the proxy tells nothing of the plan, the
// subscription is asked without: the proxy is gone, cannot reach the
// server, is refused by it, or does not answer in its share of the time.
func TestFetchUserinfoViaFallsBackToDirect(t *testing.T) {
	s := newSubscription(t)
	s.head.header, s.get.header, s.body = testUserinfo, testUserinfo, 1024
	address := s.srv.URL + "/sub?token=s3cret"
	p := newProxy(t)
	direct := func(when, server string, viaProxy ...string) {
		t.Helper()
		at := len(s.methods())
		before := time.Now()
		got, err := FetchUserinfoVia(context.Background(), address, server)
		fetched(t, got, err, before)
		if m := s.methods()[at:]; !reflect.DeepEqual(m, []string{"HEAD"}) {
			t.Errorf("%s: the server was asked %q, want HEAD alone, without the proxy", when, m)
		}
		if asked := p.requests(); !reflect.DeepEqual(asked, viaProxy) && (len(asked) != 0 || len(viaProxy) != 0) {
			t.Errorf("%s: the proxy was asked %q, want %q", when, asked, viaProxy)
		}
	}

	// No one listens where the proxy should be: it is asked once, and the
	// server without it.
	p.answer(0, false)
	direct("a proxy that is gone", strings.TrimPrefix(noServer(t), "http://"))
	// The proxy cannot reach the server, or the server refuses whoever asks
	// from there: both ways of asking are tried through it first.
	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusForbidden, http.StatusProxyAuthRequired} {
		p.answer(status, false)
		direct(http.StatusText(status)+" through the proxy", p.addr(), "HEAD "+address, "GET "+address)
	}

	// A proxy that does not answer has half of the time there is.
	p.answer(0, true)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	at := len(s.methods())
	before := time.Now()
	got, err := FetchUserinfoVia(ctx, address, p.addr())
	cancel()
	fetched(t, got, err, before)
	if took := time.Since(before); took < time.Second || took > 3500*time.Millisecond {
		t.Errorf("a proxy that does not answer took %s of 4s", took)
	}
	if m := s.methods()[at:]; !reflect.DeepEqual(m, []string{"HEAD"}) {
		t.Errorf("a proxy that does not answer: the server was asked %q", m)
	}
	if asked := p.requests(); !reflect.DeepEqual(asked, []string{"HEAD " + address}) {
		t.Errorf("a proxy that does not answer was asked %q", asked)
	}
}

// What asking again would not change is not asked again: a server that
// answered through the proxy without the header, an address that is none,
// and a question given up on.
func TestFetchUserinfoViaDoesNotFallBack(t *testing.T) {
	s := newSubscription(t)
	s.body = 1024
	address := s.srv.URL + "/sub?token=s3cret"
	p := newProxy(t)

	got, err := FetchUserinfoVia(context.Background(), address, p.addr())
	if !errors.Is(err, ErrNoUserinfo) || got != (SubInfo{}) {
		t.Errorf("without the header: %+v, %v", got, err)
	}
	var both *ViaError
	if errors.As(err, &both) {
		t.Errorf("without the header: asked both ways: %v", err)
	}
	if m := s.methods(); !reflect.DeepEqual(m, []string{"HEAD", "GET"}) {
		t.Errorf("without the header: the server was asked %q, want HEAD then GET, once", m)
	}
	if asked := p.requests(); !reflect.DeepEqual(asked, []string{"HEAD " + address, "GET " + address}) {
		t.Errorf("without the header: the proxy was asked %q", asked)
	}
	tellsNoAddress(t, "without the header", err)

	// An address that is none is asked neither way.
	p.answer(0, false)
	for _, bad := range []string{"", "example.com/sub", "ftp://example.com/sub", "vmess://c2VjcmV0", "http://"} {
		if _, err := FetchUserinfoVia(context.Background(), bad, p.addr()); !errors.Is(err, ErrBadURL) {
			t.Errorf("FetchUserinfoVia(%q): %v", bad, err)
		}
	}
	if asked := p.requests(); len(asked) != 0 {
		t.Errorf("addresses that are none: the proxy was asked %q", asked)
	}

	// Given up on before it was asked, and while the proxy does not answer.
	at := len(s.methods())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = FetchUserinfoVia(ctx, address, p.addr())
	if !errors.Is(err, context.Canceled) {
		t.Errorf("given up on: %v", err)
	}
	tellsNoAddress(t, "given up on", err)
	p.answer(0, true)
	ctx, cancel = context.WithCancel(context.Background())
	stop := time.AfterFunc(100*time.Millisecond, cancel)
	_, err = FetchUserinfoVia(ctx, address, p.addr())
	stop.Stop()
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Errorf("given up on while the proxy was asked: %v", err)
	}
	tellsNoAddress(t, "given up on while the proxy was asked", err)
	if m := s.methods()[at:]; len(m) != 0 {
		t.Errorf("given up on: the server was asked %q", m)
	}
}

// Asked both ways for nothing, the error is of both, and says the address
// and its token of neither.
func TestFetchUserinfoViaErrors(t *testing.T) {
	gone := noServer(t)
	p := newProxy(t)

	// Neither the proxy nor the server is there.
	_, err := FetchUserinfoVia(context.Background(), gone+"/sub?token=s3cret", strings.TrimPrefix(noServer(t), "http://"))
	var both *ViaError
	if !errors.As(err, &both) || both.Proxy == nil || both.Direct == nil || errors.Is(err, ErrNoUserinfo) || errors.Is(err, ErrBadURL) {
		t.Fatalf("nothing there: %v", err)
	}
	tellsNoAddress(t, "nothing there", err)
	tellsNoAddress(t, "nothing there, through the proxy", both.Proxy)
	tellsNoAddress(t, "nothing there, without", both.Direct)

	// The server refuses, whichever way it is asked: the status is told.
	s := newSubscription(t)
	s.head.status, s.get.status, s.body = http.StatusForbidden, http.StatusForbidden, 64
	address := s.srv.URL + "/sub?token=s3cret"
	_, err = FetchUserinfoVia(context.Background(), address, p.addr())
	var status *StatusError
	if !errors.As(err, &both) || !errors.As(err, &status) || status.Code != http.StatusForbidden || !strings.Contains(err.Error(), "403") {
		t.Fatalf("refused both ways: %v", err)
	}
	if !errors.As(both.Proxy, &status) || status.Code != http.StatusForbidden || !errors.As(both.Direct, &status) || status.Code != http.StatusForbidden {
		t.Errorf("refused both ways: through the proxy %v, without %v", both.Proxy, both.Direct)
	}
	tellsNoAddress(t, "refused both ways", err)
	if m := s.methods(); !reflect.DeepEqual(m, []string{"HEAD", "GET", "HEAD", "GET"}) {
		t.Errorf("refused both ways: the server was asked %q", m)
	}

	// The proxy fails, and the server answers without the header: that is
	// what the server says, and all there is to say.
	s.head.status, s.get.status = 0, 0
	p.answer(http.StatusBadGateway, false)
	_, err = FetchUserinfoVia(context.Background(), address, p.addr())
	if !errors.Is(err, ErrNoUserinfo) || errors.As(err, &both) {
		t.Errorf("the proxy failed, the server says nothing: %v", err)
	}
	// The proxy fails, and no one listens at the server.
	_, err = FetchUserinfoVia(context.Background(), gone+"/sub?token=s3cret", p.addr())
	if !errors.As(err, &both) || !errors.As(both.Proxy, &status) || status.Code != http.StatusBadGateway || errors.As(both.Direct, &status) {
		t.Errorf("the proxy failed, the server is gone: %v", err)
	}
	tellsNoAddress(t, "the proxy failed, the server is gone", err)
}

// A server that answers HEAD with a refusal of any kind was reached: it is
// asked for the subscription, whose headers tell the plan.
func TestFetchUserinfoHeadRefusedInAnyWay(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusInternalServerError, http.StatusNotImplemented} {
		s := newSubscription(t)
		s.head.status, s.get.header, s.body = status, testUserinfo, 1<<20
		before := time.Now()
		got, err := FetchUserinfo(context.Background(), s.srv.URL+"/sub?token=s3cret")
		fetched(t, got, err, before)
		if m := s.methods(); !reflect.DeepEqual(m, []string{"HEAD", "GET"}) {
			t.Errorf("HEAD answered %d: asked %q, want HEAD then GET", status, m)
		}
		// And where the subscription itself is refused, that is what is said.
		s.get.status, s.get.header = status, ""
		_, err = FetchUserinfo(context.Background(), s.srv.URL+"/sub?token=s3cret")
		var refused *StatusError
		if !errors.As(err, &refused) || refused.Code != status || errors.Is(err, ErrNoUserinfo) {
			t.Errorf("answered %d to both: %v", status, err)
		}
		tellsNoAddress(t, "refused", err)
	}
}

func TestProxyURL(t *testing.T) {
	for server, want := range map[string]string{
		"127.0.0.1:7890":          "http://127.0.0.1:7890",
		" 127.0.0.1:7890 ":        "http://127.0.0.1:7890",
		"localhost:7890":          "http://localhost:7890",
		"[::1]:7890":              "http://[::1]:7890",
		"proxy.example.com":       "http://proxy.example.com",
		"http://127.0.0.1:7890":   "http://127.0.0.1:7890",
		"http://127.0.0.1:7890/":  "http://127.0.0.1:7890/",
		"https://proxy.lan:8443":  "https://proxy.lan:8443",
		"socks5://127.0.0.1:1080": "socks5://127.0.0.1:1080",
		"socks5h://10.0.0.1:1080": "socks5h://10.0.0.1:1080",
		// What names no proxy to ask through.
		"": "", "   ": "", "://": "", "http://": "", "ftp://127.0.0.1:21": "", "socks4://127.0.0.1:1080": "",
		"http=127.0.0.1:7890;https=127.0.0.1:7890": "", "127.0.0.1:7890/proxy.pac": "", "http://127.0.0.1:7890/?a=b": "",
		"127.0.0.1:port": "", "exa mple:1": "",
	} {
		got := ""
		if u := proxyURL(server); u != nil {
			got = u.String()
		}
		if !strings.EqualFold(got, want) {
			t.Errorf("proxyURL(%q) = %q, want %q", server, got, want)
		}
	}
}
