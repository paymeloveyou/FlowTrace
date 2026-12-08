package quota

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flowtrace/internal/kernel"
	"flowtrace/internal/tally"
)

// The rate a node is billed at is read from its name, as providers write
// it, and from nothing that only looks like one.
func TestParseMultiplier(t *testing.T) {
	for _, tc := range []struct {
		node string
		want float64
		ok   bool
	}{
		// A number before its mark.
		{"香港 01 [2x]", 2, true},
		{"日本 0.5X", 0.5, true},
		{"香港 IPLC 3x 01", 3, true},
		{"2x 香港", 2, true},
		{"HK-01-0.8X", 0.8, true},
		{"(1.5X) Tokyo", 1.5, true},
		{"【0.1x】新加坡", 0.1, true},
		{"{10x} 专线", 10, true},
		{"🇭🇰 香港 01 | 2x", 2, true},
		{"香港01(0.5x)", 0.5, true},
		{"香港_2x_IPLC", 2, true},
		{"香港/1.5x/深港", 1.5, true},
		{"香港·3x", 3, true},
		{"香港2x", 2, true}, // after a word that is not of ASCII
		{"🇯🇵2X", 2, true},
		{"香港 2×", 2, true},
		{"香港 2倍", 2, true},
		{"香港 1.5 倍", 1.5, true},
		{"【2倍】东京", 2, true},
		{"香港3倍率", 3, true},
		{"首尔 2 x", 2, true},
		{"100x 实验", 100, true},
		{"0.01x 体验", 0.01, true},
		{"1x 标准", 1, true},
		// A mark before its number.
		{"美国 x3", 3, true},
		{"美国 X0.5", 0.5, true},
		{"新加坡 *1.5", 1.5, true},
		{"台湾 ×0.1", 0.1, true},
		{"[x2] Seoul", 2, true},
		{"IPLC-x2-HK", 2, true},
		{"Premium|HK|01|x2.0", 2, true},
		{"香港x2", 2, true},
		{"HK 01 x2", 2, true}, // the node's number is no rate
		// After the word for it.
		{"香港 倍率:1.5", 1.5, true},
		{"香港 倍率：0.5", 0.5, true},
		{"倍率 2 香港", 2, true},
		{"[倍率=3] 香港", 3, true},
		{"香港 倍率2x", 2, true},
		{"流量倍率0.2 日本", 0.2, true},
		{"香港 倍率:1.5 [9x]", 1.5, true}, // the word goes first
		{"香港 3x 再 5x", 3, true},       // then the first

		// What is no rate.
		{"", 1, false},
		{"香港", 1, false},
		{"HK 01", 1, false},
		{"HK 01x", 1, false}, // a number that starts with a zero is a node's
		{"HK 007 x", 1, false},
		{"IEPL-02", 1, false},
		{"v2ray", 1, false},
		{"v2", 1, false},
		{"node-x64", 1, false},
		{"server-x86", 1, false},
		{"win x32 build", 1, false},
		{"x264 stream", 1, false},
		{"h.x265", 1, false},
		{"5G-HK", 1, false},
		{"100Mbps", 1, false},
		{"0x10", 1, false},
		{"0x", 1, false},
		{"0倍", 1, false},
		{"999x", 1, false},
		{"100.5x", 1, false},
		{"x999", 1, false},
		{"倍率:0", 1, false},
		{"倍率:500", 1, false},
		{"高倍率", 1, false},
		{"HK2x", 1, false}, // glued to a word
		{"HKx2", 1, false},
		{"2xlarge", 1, false},
		{"2x4", 1, false},
		{"2×3 矩阵", 1, false},
		{"1.2.3x", 1, false},
		{"5*2", 1, false},
		{"x", 1, false},
		{"*", 1, false},
		{"倍", 1, false},
		{"Netflix 4K", 1, false},
		{"IPv6 Only", 1, false},
		{"Xbox 360", 1, false},
		{"香港 x", 1, false},
		{"香港 x.5", 1, false},
	} {
		got, ok := ParseMultiplier(tc.node)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseMultiplier(%q) = %v, %v; want %v, %v", tc.node, got, ok, tc.want, tc.ok)
		}
	}
}

// A rule of the user's goes before what the name tells, the first of them
// that fits, in any case of letters; what did not go through a proxy costs
// nothing, whatever its node is called.
func TestMultiplierOf(t *testing.T) {
	rules := []Rule{
		{Pattern: "  IEPL ", Multiplier: 3},
		{Pattern: "香港", Multiplier: 1.5},
		{Pattern: "iepl-hk", Multiplier: 9}, // never reached: the first fits
		{Pattern: "", Multiplier: 7},        // fits nothing
		{Pattern: "   ", Multiplier: 7},
		{Pattern: "broken", Multiplier: -1}, // no rate
		{Pattern: "free", Multiplier: 0},
	}
	for _, tc := range []struct {
		kind  tally.Kind
		node  string
		rules []Rule
		want  float64
	}{
		{tally.Proxy, "香港 01 [2x]", nil, 2},
		{tally.Proxy, "美国 02", nil, 1},
		{tally.Proxy, "", nil, 1},
		{tally.Proxy, "香港 01 [2x]", rules, 1.5}, // the rule, not the name
		{tally.Proxy, "iepl-hk 01 [2x]", rules, 3},
		{tally.Proxy, "Tokyo IePl", rules, 3},
		{tally.Proxy, "FREE 节点 [5x]", rules, 0},
		{tally.Proxy, "Broken 0.5x", rules, 0.5}, // a rule without a rate is none
		{tally.Proxy, "日本 0.5X", rules, 0.5},
		{tally.Proxy, "日本 03", rules, 1},
		{tally.Direct, "DIRECT", rules, 0},
		{tally.Direct, "香港 01 [2x]", rules, 0},
		{tally.Reject, "REJECT", nil, 0},
		{tally.Reject, "iepl 3x", rules, 0},
		{tally.Unattributed, "", nil, 0},
		{tally.Unattributed, "香港 01 [2x]", rules, 0},
	} {
		if got := MultiplierOf(tc.kind, tc.node, tc.rules); got != tc.want {
			t.Errorf("MultiplierOf(%v, %q) = %v, want %v", tc.kind, tc.node, got, tc.want)
		}
	}
}

func TestFormatMultiplier(t *testing.T) {
	for m, want := range map[float64]string{
		2: "2x", 0.5: "0.5x", 1.5: "1.5x", 0.1: "0.1x", 1: "1x", 0: "0x", 10: "10x", 0.01: "0.01x",
		0.1 + 0.2: "0.3x", 2.0004: "2x", 1.2345: "1.235x",
	} {
		if got := FormatMultiplier(m); got != want {
			t.Errorf("FormatMultiplier(%v) = %q, want %q", m, got, want)
		}
	}
}

func TestParseUserinfo(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   SubInfo
		ok     bool
	}{
		// As the panels write it.
		{"upload=1234; download=2234; total=1024000; expire=2218532293",
			SubInfo{Upload: 1234, Download: 2234, Total: 1024000, Expire: 2218532293}, true},
		{"upload=0;download=53687091200;total=214748364800;expire=1798732800",
			SubInfo{Download: 50 << 30, Total: 200 << 30, Expire: 1798732800}, true},
		// In any case of letters, with spaces, and a field it does not know.
		{" Upload = 10 ;DOWNLOAD=20;  Total=1000 ; plan=pro; Expire=5 ;", SubInfo{Upload: 10, Download: 20, Total: 1000, Expire: 5}, true},
		// A plan without an end, and one that names none.
		{"upload=1; download=2; total=3; expire=", SubInfo{Upload: 1, Download: 2, Total: 3}, true},
		{"upload=1; download=2; total=3", SubInfo{Upload: 1, Download: 2, Total: 3}, true},
		{"upload=1; download=2; total=3; expire=0", SubInfo{Upload: 1, Download: 2, Total: 3}, true},
		// Numbers with a fraction or an exponent.
		{"upload=1234.0; download=5.5e3; total=1.0E9; expire=1798732800.0",
			SubInfo{Upload: 1234, Download: 5500, Total: 1000000000, Expire: 1798732800}, true},
		// A quota alone, and traffic alone.
		{"total=1000", SubInfo{Total: 1000}, true},
		{"upload=5; download=6", SubInfo{Upload: 5, Download: 6}, true},
		{"download=6; total=0", SubInfo{Download: 6}, true},

		// What says nothing.
		{"", SubInfo{}, false},
		{"hello", SubInfo{}, false},
		{";;;", SubInfo{}, false},
		{"upload=0; download=0; total=0; expire=0", SubInfo{}, false},
		{"upload=abc; download=; total=NaN", SubInfo{}, false},
		{"total=-5; upload=-1", SubInfo{}, false},
		{"total=1e400", SubInfo{}, false},
		{"expire=1798732800", SubInfo{Expire: 1798732800}, false},
		// What is read of a header that is partly wrong.
		{"upload=x; download=7; total=100", SubInfo{Download: 7, Total: 100}, true},
	} {
		got, ok := ParseUserinfo(tc.header)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseUserinfo(%q) = %+v, %v; want %+v, %v", tc.header, got, ok, tc.want, tc.ok)
		}
	}
	info := SubInfo{Upload: 10, Download: 20, Total: 100}
	if info.Used() != 30 || !info.Valid() || (SubInfo{Upload: 1}).Valid() {
		t.Errorf("used %d, valid %v", info.Used(), info.Valid())
	}
}

// subscription is a provider's server: what it answers to each method, and
// what it was asked.
type subscription struct {
	t   *testing.T
	srv *httptest.Server

	mu     sync.Mutex
	asked  []string // the methods, in order
	agents []string
	// head and get are the status and the header each method answers with;
	// a status of 0 is 200.
	head, get struct {
		status int
		header string
	}
	// The nodes of the subscription, which no one is to read: so many
	// bytes, and how many of them the server got rid of.
	body    int
	written atomic.Int64
	cut     atomic.Bool // a write failed: the client hung up
}

func newSubscription(t *testing.T) *subscription {
	s := &subscription{t: t}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.asked = append(s.asked, r.Method)
		s.agents = append(s.agents, r.Header.Get("User-Agent"))
		answer, body := s.get, s.body
		if r.Method == http.MethodHead {
			answer = s.head
		}
		s.mu.Unlock()
		if answer.header != "" {
			w.Header().Set("Subscription-Userinfo", answer.header)
		}
		if answer.status != 0 {
			w.WriteHeader(answer.status)
		}
		if r.Method == http.MethodHead {
			return
		}
		// The headers go out, then the nodes, piece by piece, for as long as
		// someone takes them.
		w.(http.Flusher).Flush()
		piece := []byte(strings.Repeat("vmess://c2VjcmV0LW5vZGU=\n", 2048))
		for sent := 0; sent < body; sent += len(piece) {
			n, err := w.Write(piece)
			s.written.Add(int64(n))
			if err != nil {
				s.cut.Store(true)
				return
			}
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *subscription) methods() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

const testUserinfo = "upload=1073741824; download=53687091200; total=214748364800; expire=1798732800"

var wantUserinfo = SubInfo{Source: SourceSubscription, Upload: 1 << 30, Download: 50 << 30, Total: 200 << 30, Expire: 1798732800}

// fetched checks what FetchUserinfo read against what the server said.
func fetched(t *testing.T, got SubInfo, err error, before time.Time) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if got.UpdatedAt.Before(before) || got.UpdatedAt.After(time.Now()) {
		t.Errorf("read at %s, asked after %s", got.UpdatedAt, before)
	}
	got.UpdatedAt = time.Time{}
	if got != wantUserinfo {
		t.Errorf("read %+v, want %+v", got, wantUserinfo)
	}
}

// A server that tells what is left of the plan in answer to HEAD is asked
// nothing more.
func TestFetchUserinfoByHead(t *testing.T) {
	s := newSubscription(t)
	s.head.header, s.get.header, s.body = testUserinfo, testUserinfo, 1<<20
	before := time.Now()
	got, err := FetchUserinfo(context.Background(), " "+s.srv.URL+"/api/v1/client/subscribe?token=s3cret ")
	fetched(t, got, err, before)
	if m := s.methods(); !reflect.DeepEqual(m, []string{"HEAD"}) {
		t.Errorf("asked %q, want HEAD alone", m)
	}
	if s.agents[0] != "clash.meta" {
		t.Errorf("asked as %q", s.agents[0])
	}
	if n := s.written.Load(); n != 0 {
		t.Errorf("%d bytes of the nodes were sent", n)
	}
}

// A server that refuses HEAD, or answers it without the header, is asked
// for the subscription, of which the headers alone are read: the nodes are
// far more than a connection holds unread, and the server is cut off
// sending them.
func TestFetchUserinfoFallsBackToGetAndReadsNoBody(t *testing.T) {
	const nodes = 64 << 20
	for name, head := range map[string]int{"HEAD refused": http.StatusMethodNotAllowed, "HEAD without the header": 0} {
		t.Run(name, func(t *testing.T) {
			s := newSubscription(t)
			s.head.status, s.get.header, s.body = head, testUserinfo, nodes
			before := time.Now()
			got, err := FetchUserinfo(context.Background(), s.srv.URL+"/sub?token=s3cret")
			fetched(t, got, err, before)
			if took := time.Since(before); took > 10*time.Second {
				t.Errorf("took %s: the nodes were waited for", took)
			}
			if m := s.methods(); !reflect.DeepEqual(m, []string{"HEAD", "GET"}) {
				t.Errorf("asked %q, want HEAD then GET", m)
			}
			for _, agent := range s.agents {
				if agent != "clash.meta" {
					t.Errorf("asked as %q", agent)
				}
			}
			// The server stops once it finds no one reads.
			s.srv.Close()
			if n := s.written.Load(); !s.cut.Load() || n >= nodes {
				t.Errorf("the server sent %d of %d bytes of the nodes, cut off: %v", n, nodes, s.cut.Load())
			}
			// Nothing of the nodes is in what was read.
			raw, _ := json.Marshal(got)
			if strings.Contains(string(raw), "vmess") || strings.Contains(string(raw), "s3cret") {
				t.Errorf("kept %s", raw)
			}
		})
	}
}

func TestFetchUserinfoErrors(t *testing.T) {
	// A subscription that tells nothing of its plan.
	s := newSubscription(t)
	s.body = 1024
	if got, err := FetchUserinfo(context.Background(), s.srv.URL); !errors.Is(err, ErrNoUserinfo) {
		t.Errorf("without the header: %+v, %v", got, err)
	}
	if m := s.methods(); !reflect.DeepEqual(m, []string{"HEAD", "GET"}) {
		t.Errorf("asked %q, want HEAD then GET", m)
	}
	// A header that says nothing is none.
	s.head.header, s.get.header = "plan=pro", "upload=0; download=0; total=0"
	if _, err := FetchUserinfo(context.Background(), s.srv.URL); !errors.Is(err, ErrNoUserinfo) {
		t.Errorf("with a header that says nothing: %v", err)
	}

	// A server that refuses: the status is told, the address is not.
	s.head.status, s.get.status = http.StatusForbidden, http.StatusForbidden
	_, err := FetchUserinfo(context.Background(), s.srv.URL+"/sub?token=s3cret")
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("refused: %v", err)
	}
	// It may still tell what is left of the plan.
	s.get.header = testUserinfo
	before := time.Now()
	got, err := FetchUserinfo(context.Background(), s.srv.URL)
	fetched(t, got, err, before)

	// What is no address of a subscription is not asked at all.
	asked := len(s.methods())
	for _, bad := range []string{"", "   ", "example.com/sub", "ftp://example.com/sub", "file:///C:/sub.yaml", "http://", "https:///sub",
		"vmess://c2VjcmV0", "://", "http://exa mple.com/%zz"} {
		if got, err := FetchUserinfo(context.Background(), bad); !errors.Is(err, ErrBadURL) {
			t.Errorf("FetchUserinfo(%q) = %+v, %v", bad, got, err)
		}
	}
	if n := len(s.methods()); n != asked {
		t.Errorf("%d requests for addresses that are none", n-asked)
	}

	// No one listens there: said without the address and its token, and
	// asked once.
	gone := httptest.NewServer(http.NotFoundHandler())
	addr := gone.URL
	gone.Close()
	_, err = FetchUserinfo(context.Background(), addr+"/sub?token=s3cret")
	if err == nil || errors.Is(err, ErrNoUserinfo) || errors.Is(err, ErrBadURL) ||
		strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "/sub") {
		t.Errorf("no server: %v", err)
	}

	// Given up on.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FetchUserinfo(ctx, s.srv.URL+"/sub?token=s3cret"); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("given up on: %v", err)
	}
}

func TestCycleSpan(t *testing.T) {
	day := func(s string) time.Time {
		at, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	for _, tc := range []struct {
		now      string
		resetDay int
		from, to string
	}{
		// The calendar month, also for a day that is none.
		{"2026-12-07 15:30", 1, "2026-12-01 00:00", "2027-01-01 00:00"},
		{"2026-12-07 15:30", 0, "2026-12-01 00:00", "2027-01-01 00:00"},
		{"2026-12-07 15:30", -3, "2026-12-01 00:00", "2027-01-01 00:00"},
		{"2026-12-01 00:00", 1, "2026-12-01 00:00", "2027-01-01 00:00"},
		{"2026-11-30 23:59", 1, "2026-11-01 00:00", "2026-12-01 00:00"},
		{"2026-01-01 00:00", 1, "2026-01-01 00:00", "2026-02-01 00:00"},
		// The 15th: before it, on it and after it, and over the year's end.
		{"2026-12-07 15:30", 15, "2026-11-15 00:00", "2026-12-15 00:00"},
		{"2026-12-14 23:59", 15, "2026-11-15 00:00", "2026-12-15 00:00"},
		{"2026-12-15 00:00", 15, "2026-12-15 00:00", "2027-01-15 00:00"},
		{"2026-12-20 08:00", 15, "2026-12-15 00:00", "2027-01-15 00:00"},
		{"2027-01-03 08:00", 15, "2026-12-15 00:00", "2027-01-15 00:00"},
		// The 31st, in months that have none: their last day.
		{"2026-01-31 12:00", 31, "2026-01-31 00:00", "2026-02-28 00:00"},
		{"2026-02-10 12:00", 31, "2026-01-31 00:00", "2026-02-28 00:00"},
		{"2026-02-27 23:59", 31, "2026-01-31 00:00", "2026-02-28 00:00"},
		{"2026-02-28 00:00", 31, "2026-02-28 00:00", "2026-03-31 00:00"},
		{"2026-03-15 12:00", 31, "2026-02-28 00:00", "2026-03-31 00:00"},
		{"2026-03-31 09:00", 31, "2026-03-31 00:00", "2026-04-30 00:00"},
		{"2026-04-30 09:00", 31, "2026-04-30 00:00", "2026-05-31 00:00"},
		{"2026-12-31 09:00", 31, "2026-12-31 00:00", "2027-01-31 00:00"},
		{"2026-12-07 15:30", 99, "2026-11-30 00:00", "2026-12-31 00:00"}, // as the 31st
		// A leap year: the 29th of February.
		{"2028-02-10 12:00", 31, "2028-01-31 00:00", "2028-02-29 00:00"},
		{"2028-02-28 12:00", 31, "2028-01-31 00:00", "2028-02-29 00:00"},
		{"2028-02-29 00:00", 31, "2028-02-29 00:00", "2028-03-31 00:00"},
		{"2028-03-01 12:00", 31, "2028-02-29 00:00", "2028-03-31 00:00"},
		// The 30th and the 29th, in a February of 28 days.
		{"2026-02-15 12:00", 30, "2026-01-30 00:00", "2026-02-28 00:00"},
		{"2026-03-01 12:00", 30, "2026-02-28 00:00", "2026-03-30 00:00"},
		{"2026-03-01 12:00", 29, "2026-02-28 00:00", "2026-03-29 00:00"},
		{"2028-03-01 12:00", 29, "2028-02-29 00:00", "2028-03-29 00:00"},
	} {
		from, to := CycleSpan(day(tc.now), tc.resetDay)
		if !from.Equal(day(tc.from)) || !to.Equal(day(tc.to)) {
			t.Errorf("CycleSpan(%s, %d) = %s to %s, want %s to %s", tc.now, tc.resetDay,
				from.Format("2006-01-02 15:04"), to.Format("2006-01-02 15:04"), tc.from, tc.to)
		}
		if now := day(tc.now); now.Before(from) || !now.Before(to) {
			t.Errorf("CycleSpan(%s, %d): %s is not in it", tc.now, tc.resetDay, tc.now)
		}
	}
	// A cycle ends where the next starts, the year round, on every day.
	for resetDay := 1; resetDay <= 31; resetDay++ {
		at := day("2027-01-01 00:00")
		_, end := CycleSpan(at, resetDay)
		for range 14 {
			from, to := CycleSpan(end, resetDay)
			if !from.Equal(end) || !to.After(from) || to.Sub(from) > 32*24*time.Hour || to.Sub(from) < 27*24*time.Hour {
				t.Fatalf("with the %d: the cycle after one that ends on %s is %s to %s", resetDay, end.Format("2006-01-02"),
					from.Format("2006-01-02"), to.Format("2006-01-02"))
			}
			end = to
		}
	}
	// In the zone of now, at its midnight.
	tokyo := time.FixedZone("JST", 9*3600)
	from, to := CycleSpan(time.Date(2026, 12, 7, 1, 0, 0, 0, tokyo), 7)
	if from != time.Date(2026, 12, 7, 0, 0, 0, 0, tokyo) || to != time.Date(2027, 1, 7, 0, 0, 0, 0, tokyo) {
		t.Errorf("in another zone: %s to %s", from, to)
	}
}

const gb = int64(1) << 30

func TestEvaluate(t *testing.T) {
	// A week into December: the cycle is the month, of 31 days.
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.Local)
	nodes := []NodeUsage{
		{Node: "香港 01 [2x]", Bytes: 20 * gb},
		{Node: "美国 02 [0.5x]", Bytes: 10 * gb},
		{Node: "日本 03", Bytes: 5 * gb},
		{Node: "台湾 04 x3", Bytes: 0}, // carried nothing
		{Node: "gone", Bytes: -4},    // nor this
	}
	r := Evaluate(Config{Enabled: true, TotalBytes: 200 * gb}, nil, nodes, now)
	if !r.Active || r.TotalBytes != 200*gb || r.RawProxyBytes != 35*gb || r.BilledBytes != 50*gb || !r.HasMultipliers {
		t.Errorf("billed: %+v", r)
	}
	wantNodes := []NodeBilled{
		{Node: "香港 01 [2x]", RawBytes: 20 * gb, Multiplier: 2, BilledBytes: 40 * gb},
		{Node: "日本 03", RawBytes: 5 * gb, Multiplier: 1, BilledBytes: 5 * gb},
		{Node: "美国 02 [0.5x]", RawBytes: 10 * gb, Multiplier: 0.5, BilledBytes: 5 * gb},
	}
	if !reflect.DeepEqual(r.TopNodes, wantNodes) {
		t.Errorf("nodes %+v, want %+v", r.TopNodes, wantNodes)
	}
	if r.EffectiveUsed != 50*gb || r.Remaining != 150*gb || r.Ratio != 0.25 || r.Sub.Valid() {
		t.Errorf("used: %+v", r)
	}
	if !r.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)) || !r.To.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local)) || r.DaysLeft != 24 {
		t.Errorf("cycle %s to %s, %d days left", r.From, r.To, r.DaysLeft)
	}
	// 50 GB in 7 of 31 days.
	if want := 50 * gb * 31 / 7; r.ProjectedBytes < want-1 || r.ProjectedBytes > want+1 || !r.OverrunLikely {
		t.Errorf("projected %d, want %d, overrun %v", r.ProjectedBytes, want, r.OverrunLikely)
	}

	// A larger plan is not overrun; the day now is in counts among those
	// left.
	r = Evaluate(Config{Enabled: true, TotalBytes: 500 * gb}, nil, nodes, now.Add(15*time.Hour+30*time.Minute))
	if r.OverrunLikely || r.ProjectedBytes <= 50*gb || r.DaysLeft != 24 || r.Remaining != 450*gb || r.Ratio != 0.1 {
		t.Errorf("a larger plan: %+v", r)
	}

	// The user's rules go before the names.
	r = Evaluate(Config{Enabled: true, TotalBytes: 200 * gb, Rules: []Rule{{Pattern: "香港", Multiplier: 1}, {Pattern: "日本", Multiplier: 4}}}, nil, nodes, now)
	if r.RawProxyBytes != 35*gb || r.BilledBytes != (20+5+20)*gb || r.TopNodes[0].Node != "日本 03" || r.TopNodes[1].Node != "香港 01 [2x]" {
		t.Errorf("with rules: %+v", r)
	}
	// With every node at 1, there are no rates to speak of.
	r = Evaluate(Config{Enabled: true, TotalBytes: 200 * gb}, nil, []NodeUsage{{"日本 03", 5 * gb}, {"美国 02 1x", 3 * gb}}, now)
	if r.HasMultipliers || r.BilledBytes != 8*gb || r.RawProxyBytes != 8*gb {
		t.Errorf("without rates: %+v", r)
	}

	// The first hours of a cycle say nothing of where it is heading.
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	for after, projects := range map[time.Duration]bool{
		0: false, time.Hour: false, 6*time.Hour - time.Second: false, 6 * time.Hour: true, 7 * time.Hour: true, 20 * 24 * time.Hour: true,
	} {
		r = Evaluate(Config{Enabled: true, TotalBytes: 200 * gb}, nil, nodes, start.Add(after))
		if (r.ProjectedBytes > 0) != projects {
			t.Errorf("%s into the cycle: projected %d", after, r.ProjectedBytes)
		}
		if !projects && r.OverrunLikely {
			t.Errorf("%s into the cycle: overrun without a projection", after)
		}
	}
	// Nothing used is heading nowhere.
	if r = Evaluate(Config{Enabled: true, TotalBytes: 200 * gb}, nil, nil, now); r.ProjectedBytes != 0 || r.OverrunLikely || r.Remaining != 200*gb || r.Ratio != 0 {
		t.Errorf("nothing used: %+v", r)
	}
	// More used than the plan has: nothing left, never less.
	r = Evaluate(Config{Enabled: true, TotalBytes: 40 * gb}, nil, nodes, now)
	if r.Remaining != 0 || r.Ratio != 1.25 || !r.OverrunLikely {
		t.Errorf("overrun: %+v", r)
	}
	// Without a quota there is nothing to be left of, nor to overrun.
	r = Evaluate(Config{Enabled: true}, nil, nodes, now)
	if !r.Active || r.TotalBytes != 0 || r.Remaining != 0 || r.Ratio != 0 || r.OverrunLikely || r.ProjectedBytes == 0 || r.BilledBytes != 50*gb {
		t.Errorf("without a quota: %+v", r)
	}
	// Nothing said, and nothing reported: there is no plan.
	if r = Evaluate(Config{}, nil, nodes, now); r.Active {
		t.Errorf("no plan: %+v", r)
	}
}

// What the subscription says is taken from the user's own subscription
// first, then from the kernels' providers, the largest of them.
func TestEvaluateSubscriptions(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.Local)
	nodes := []NodeUsage{{Node: "香港 01 [2x]", Bytes: 20 * gb}}
	providers := []kernel.SubscriptionInfo{
		{Provider: "备用", Upload: gb, Download: 2 * gb, Total: 50 * gb},
		{Provider: "机场 A", Upload: 4 * gb, Download: 108 * gb, Total: 200 * gb, Expire: 1798732800},
		{Provider: "机场 B", Upload: 1, Download: 1, Total: 200 * gb}, // as large: the first stays
		{Provider: "none", Total: 0},
	}
	cached := SubInfo{Source: SourceSubscription, Upload: 2 * gb, Download: 58 * gb, Total: 300 * gb, Expire: 1800000000,
		UpdatedAt: now.Add(-time.Hour)}

	// A provider alone shows the plan without the user saying anything, and
	// its quota is the plan's.
	r := Evaluate(Config{}, providers, nodes, now)
	wantSub := SubInfo{Source: "机场 A", Upload: 4 * gb, Download: 108 * gb, Total: 200 * gb, Expire: 1798732800}
	if !r.Active || r.Sub != wantSub || r.TotalBytes != 200*gb {
		t.Errorf("a provider: %+v", r)
	}
	// The server has counted more than this computer: every device's.
	if r.BilledBytes != 40*gb || r.EffectiveUsed != 112*gb || r.Remaining != 88*gb || r.Ratio != 0.56 {
		t.Errorf("a provider, used: %+v", r)
	}
	// This computer alone has counted more than the server says.
	r = Evaluate(Config{}, providers, []NodeUsage{{Node: "香港 01 [2x]", Bytes: 80 * gb}}, now)
	if r.EffectiveUsed != 160*gb || r.Remaining != 40*gb {
		t.Errorf("more counted here: %+v", r)
	}
	// The user's own quota goes before the subscription's.
	r = Evaluate(Config{Enabled: true, TotalBytes: 150 * gb}, providers, nodes, now)
	if r.TotalBytes != 150*gb || r.Sub != wantSub || r.Remaining != 38*gb {
		t.Errorf("the user's quota: %+v", r)
	}

	// The subscription the user named goes before the providers.
	cfg := Config{Enabled: true, SubURL: "https://example.com/sub?token=s3cret", CachedSub: cached}
	r = Evaluate(cfg, providers, nodes, now)
	if r.Sub != cached || r.TotalBytes != 300*gb || r.EffectiveUsed != 60*gb || r.Remaining != 240*gb || r.Ratio != 0.2 {
		t.Errorf("the user's subscription: %+v", r)
	}
	// Without its address, what it once answered is of no use.
	cfg.SubURL = ""
	if r = Evaluate(cfg, providers, nodes, now); r.Sub != wantSub {
		t.Errorf("without the address: %+v", r.Sub)
	}
	// And one that answered nothing yet leaves the provider.
	if r = Evaluate(Config{Enabled: true, SubURL: "https://example.com/sub"}, providers, nodes, now); r.Sub != wantSub {
		t.Errorf("not answered yet: %+v", r.Sub)
	}
	// The user's subscription alone shows no plan the user does not count.
	if r = Evaluate(Config{SubURL: "https://example.com/sub", CachedSub: cached}, nil, nodes, now); r.Active || r.Sub != cached {
		t.Errorf("not counted: %+v", r)
	}
	// Providers that report no quota are none.
	if r = Evaluate(Config{}, []kernel.SubscriptionInfo{{Provider: "none"}, {Provider: "neg", Total: -1}}, nodes, now); r.Active || r.Sub.Valid() {
		t.Errorf("providers without a quota: %+v", r)
	}
}

// A plan that never starts over has no cycle, and is heading nowhere.
func TestEvaluateNoReset(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	nodes := []NodeUsage{{Node: "香港 01 [2x]", Bytes: 30 * gb}, {Node: "日本 03", Bytes: 10 * gb}}
	r := Evaluate(Config{Enabled: true, TotalBytes: 100 * gb, NoReset: true, ResetDay: 15}, nil, nodes, now)
	if !r.From.IsZero() || !r.To.IsZero() || r.DaysLeft != 0 || r.ProjectedBytes != 0 || r.OverrunLikely {
		t.Errorf("a cycle: %+v", r)
	}
	if !r.Active || r.BilledBytes != 70*gb || r.RawProxyBytes != 40*gb || r.EffectiveUsed != 70*gb || r.Remaining != 30*gb || r.Ratio != 0.7 {
		t.Errorf("used: %+v", r)
	}
	// Used up, it stays so.
	r = Evaluate(Config{Enabled: true, TotalBytes: 50 * gb, NoReset: true}, nil, nodes, now)
	if r.Remaining != 0 || r.Ratio != 1.4 || r.OverrunLikely {
		t.Errorf("used up: %+v", r)
	}
}

// What is kept of the plan is read back as it was, and what is empty takes
// no room.
func TestConfigIsKept(t *testing.T) {
	if raw, _ := json.Marshal(Config{}); string(raw) != "{}" {
		t.Errorf("nothing kept as %s", raw)
	}
	cfg := Config{
		Enabled: true, TotalBytes: 200 * gb, ResetDay: 15, SubURL: "https://example.com/sub?token=s3cret",
		CachedSub: SubInfo{Source: SourceSubscription, Upload: 1, Download: 2, Total: 3, Expire: 4,
			UpdatedAt: time.Date(2026, 12, 7, 15, 30, 0, 0, time.UTC)},
		Rules: []Rule{{Pattern: "IEPL", Multiplier: 2}, {Pattern: "免费", Multiplier: 0}},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var back Config
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, cfg) {
		t.Errorf("kept as %s, read back as %+v", raw, back)
	}
	raw, _ = json.Marshal(Config{Enabled: true, NoReset: true})
	if string(raw) != `{"enabled":true,"noReset":true}` {
		t.Errorf("kept as %s", raw)
	}
}

// The nodes of a pool are those whose names hold one of its words, in any
// case of letters; a pool that names none takes them all.
func TestMatchNode(t *testing.T) {
	for _, tc := range []struct {
		pattern, node string
		want          bool
	}{
		// No word: every node.
		{"", "香港 01", true},
		{"", "", true},
		{"   ", "香港 01", true},
		{" \n ", "香港 01", true},
		{",", "香港 01", true},
		{" , ; ，\n；", "香港 01", true},
		// One word, in any case of letters, the spaces around it of no matter.
		{"zgo", "ZGO 香港 01 [2x]", true},
		{"ZGO", "zgo-日本", true},
		{"  zgo  ", "🇭🇰 Zgo", true},
		{"zgo", "RN 美国", false},
		{"zgo", "", false},
		{"香港", "ZGO 香港 01", true},
		{"香 港", "ZGO 香港 01", false}, // a word is as it is written
		// Several, by every mark that parts them.
		{"zgo,rn", "RN 美国", true},
		{"zgo, rn", "ZGO 香港", true},
		{"zgo，rn", "RN 美国", true},
		{"zgo;rn", "RN 美国", true},
		{"zgo；rn", "RN 美国", true},
		{"zgo\nrn", "RN 美国", true},
		{"zgo\r\nrn\r\n", "RN 美国", true},
		{" zgo , , rn ;", "RN 美国", true},
		{"zgo, rn", "其他", false},
		{"zgo,,", "其他", false},
		{"a b, c", "x a b y", true},
		{"a b, c", "a  b", false},
		// What is no mark of them is of the word.
		{"zgo|rn", "RN 美国", false},
		{"zgo rn", "RN 美国", false},
		{"zgo|rn", "x zgo|rn y", true},
	} {
		if got := MatchNode(tc.pattern, tc.node); got != tc.want {
			t.Errorf("MatchNode(%q, %q) = %v, want %v", tc.pattern, tc.node, got, tc.want)
		}
	}
}

// What the user said was used at a moment of the cycle is where the plan
// is counted from: what this computer has counted since is added to it, to
// the byte, and the plan is heading where a cycle used so much is.
func TestEvaluateBaseline(t *testing.T) {
	// A week into December: the cycle is the month, of 31 days.
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.Local)
	said := time.Date(2026, 12, 5, 10, 30, 0, 0, time.Local)
	nodes := []NodeUsage{{Node: "香港 01 [2x]", Bytes: 20 * gb}, {Node: "美国 02 [0.5x]", Bytes: 10 * gb}, {Node: "日本 03", Bytes: 5 * gb}} // 50 GB
	cfg := Config{Enabled: true, TotalBytes: 200 * gb, Baseline: Baseline{UsedBytes: 120 * gb, LocalAtBaseline: 30 * gb, RecordedAt: said}}

	// 120 GB when it was said, and the 20 GB counted since.
	r := Evaluate(cfg, nil, nodes, now)
	if !r.Active || !r.Calibrated || !r.BaselineAt.Equal(said) || r.BaselineUsed != 120*gb {
		t.Fatalf("calibrated: %+v", r)
	}
	if r.BilledBytes != 50*gb || r.RawProxyBytes != 35*gb || r.EffectiveUsed != 140*gb || r.Remaining != 60*gb || r.Ratio != 0.7 {
		t.Errorf("used: %+v", r)
	}
	// 140 GB in 7 of 31 days: the pace of the whole cycle, though this
	// computer counted a part of it.
	if want := 140 * gb * 31 / 7; r.ProjectedBytes < want-1 || r.ProjectedBytes > want+1 || !r.OverrunLikely {
		t.Errorf("projected %d, want %d, overrun %v", r.ProjectedBytes, want, r.OverrunLikely)
	}
	// To the byte: one more carried is one more used, at its node's rate.
	for _, more := range []int64{0, 1, 2, 1023, gb + 1} {
		grown := append([]NodeUsage(nil), nodes...)
		grown[0].Bytes += more
		if r := Evaluate(cfg, nil, grown, now); r.EffectiveUsed != 140*gb+2*more || r.BilledBytes != 50*gb+2*more {
			t.Errorf("%d bytes more: used %d, counted %d", more, r.EffectiveUsed, r.BilledBytes)
		}
	}
	// Nothing counted since, or less than was counted then, as when a rate
	// was lowered: what was said stands, and never less.
	for _, counted := range []int64{30 * gb, 29 * gb, 1, 0} {
		r := Evaluate(cfg, nil, []NodeUsage{{Node: "日本 03", Bytes: counted}}, now)
		if !r.Calibrated || r.EffectiveUsed != 120*gb || r.Remaining != 80*gb {
			t.Errorf("%d counted of 30 GB then: %+v", counted, r)
		}
	}
	// Said at the very moment of now, with all that is counted counted then.
	exact := cfg
	exact.Baseline = Baseline{UsedBytes: 77 * gb, LocalAtBaseline: 50 * gb, RecordedAt: now}
	if r := Evaluate(exact, nil, nodes, now); !r.Calibrated || r.EffectiveUsed != 77*gb {
		t.Errorf("said now: %+v", r)
	}
	// Past the quota, nothing is left of it.
	over := cfg
	over.Baseline.UsedBytes = 195 * gb
	if r := Evaluate(over, nil, nodes, now); r.EffectiveUsed != 215*gb || r.Remaining != 0 || r.Ratio != 1.075 {
		t.Errorf("past the quota: %+v", r)
	}
	// The first hours of a cycle say nothing of where it is heading, said
	// or counted.
	early := cfg
	early.Baseline.RecordedAt = time.Date(2026, 12, 1, 1, 0, 0, 0, time.Local)
	if r := Evaluate(early, nil, nodes, time.Date(2026, 12, 1, 5, 0, 0, 0, time.Local)); !r.Calibrated || r.ProjectedBytes != 0 || r.OverrunLikely {
		t.Errorf("early in the cycle: %+v", r)
	}

	// What says nothing: no moment, or nothing used.
	for name, b := range map[string]Baseline{
		"none":       {},
		"no moment":  {UsedBytes: 120 * gb, LocalAtBaseline: 30 * gb},
		"nothing":    {LocalAtBaseline: 30 * gb, RecordedAt: said},
		"below zero": {UsedBytes: -gb, LocalAtBaseline: 30 * gb, RecordedAt: said},
	} {
		plain := cfg
		plain.Baseline = b
		if r := Evaluate(plain, nil, nodes, now); r.Calibrated || !r.BaselineAt.IsZero() || r.BaselineUsed != 0 || r.EffectiveUsed != 50*gb {
			t.Errorf("a baseline with %s: %+v", name, r)
		}
	}

	// What the subscription's server says goes before what the user said
	// once: it counts every device, and is asked again and again.
	providers := []kernel.SubscriptionInfo{{Provider: "机场 A", Upload: 4 * gb, Download: 56 * gb, Total: 300 * gb}}
	if r := Evaluate(cfg, providers, nodes, now); r.Calibrated || r.EffectiveUsed != 60*gb || r.TotalBytes != 200*gb {
		t.Errorf("with a provider: %+v", r)
	}
	synced := cfg
	synced.SubURL, synced.CachedSub = "https://example.com/sub", SubInfo{Source: SourceSubscription, Download: 10 * gb, Total: 300 * gb}
	if r := Evaluate(synced, nil, nodes, now); r.Calibrated || r.EffectiveUsed != 50*gb {
		t.Errorf("with the user's subscription: %+v", r)
	}
	// A subscription that names no quota says nothing to go before it.
	synced.CachedSub = SubInfo{Source: SourceSubscription, Download: 10 * gb}
	if r := Evaluate(synced, []kernel.SubscriptionInfo{{Provider: "none"}}, nodes, now); !r.Calibrated || r.EffectiveUsed != 140*gb {
		t.Errorf("with a subscription without a quota: %+v", r)
	}
	// A plan the user does not count is none, said or not.
	off := cfg
	off.Enabled = false
	if r := Evaluate(off, nil, nodes, now); r.Active {
		t.Errorf("not counted: %+v", r)
	}
}

// What was said is of the cycle it was said in: once the plan starts over
// it says nothing, and before its cycle it said nothing yet.
func TestEvaluateBaselineExpires(t *testing.T) {
	at := func(s string) time.Time {
		at, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	nodes := []NodeUsage{{Node: "日本 03", Bytes: 5 * gb}}
	for _, tc := range []struct {
		resetDay   int
		said, now  string
		calibrated bool
	}{
		// The calendar month.
		{1, "2026-12-05 10:30", "2026-12-05 10:30", true},
		{1, "2026-12-05 10:30", "2026-12-31 23:59", true},
		{1, "2026-12-05 10:30", "2027-01-01 00:00", false}, // the plan started over
		{1, "2026-12-05 10:30", "2027-01-05 10:30", false},
		{1, "2026-12-05 10:30", "2027-12-05 10:30", false}, // a December, but another
		{1, "2026-12-01 00:00", "2026-12-08 00:00", true},  // said as the cycle began
		{1, "2026-11-30 23:59", "2026-12-08 00:00", false}, // said a minute before it
		{0, "2026-12-05 10:30", "2026-12-08 00:00", true},  // no day is the 1st
		{0, "2026-12-05 10:30", "2027-01-01 00:00", false},
		// From the 15th to the 15th, over the month's end.
		{15, "2026-11-20 08:00", "2026-11-20 09:00", true},
		{15, "2026-11-20 08:00", "2026-12-08 00:00", true},
		{15, "2026-11-20 08:00", "2026-12-14 23:59", true},
		{15, "2026-11-20 08:00", "2026-12-15 00:00", false},
		{15, "2026-12-20 08:00", "2027-01-03 00:00", true}, // over the year's end
		{15, "2026-12-20 08:00", "2027-01-15 00:00", false},
		// The 31st, in months that have none: their last day.
		{31, "2026-02-10 12:00", "2026-02-27 23:59", true},
		{31, "2026-02-10 12:00", "2026-02-28 00:00", false},
		// The clock was set back past the moment it was said at: still of
		// this cycle.
		{1, "2026-12-05 10:30", "2026-12-03 00:00", true},
		{1, "2026-12-05 10:30", "2026-11-30 12:00", false},
	} {
		cfg := Config{Enabled: true, TotalBytes: 200 * gb, ResetDay: tc.resetDay,
			Baseline: Baseline{UsedBytes: 120 * gb, LocalAtBaseline: 2 * gb, RecordedAt: at(tc.said)}}
		r := Evaluate(cfg, nil, nodes, at(tc.now))
		want := 5 * gb
		if tc.calibrated {
			want = 123 * gb
		}
		if r.Calibrated != tc.calibrated || r.EffectiveUsed != want || r.BaselineAt.IsZero() == tc.calibrated {
			t.Errorf("reset on the %d, said %s, at %s: calibrated %v, used %d GB; want %v, %d GB",
				tc.resetDay, tc.said, tc.now, r.Calibrated, r.EffectiveUsed/gb, tc.calibrated, want/gb)
		}
	}

	// A plan that never starts over is counted from what was said for good.
	cfg := Config{Enabled: true, TotalBytes: 500 * gb, NoReset: true, ResetDay: 15,
		Baseline: Baseline{UsedBytes: 300 * gb, LocalAtBaseline: 2 * gb, RecordedAt: at("2026-12-05 10:30")}}
	for _, now := range []string{"2026-12-05 10:30", "2026-12-15 00:00", "2027-01-01 00:00", "2029-06-30 12:00", "2026-01-01 00:00"} {
		r := Evaluate(cfg, nil, nodes, at(now))
		if !r.Calibrated || r.EffectiveUsed != 303*gb || r.Remaining != 197*gb || !r.From.IsZero() || r.ProjectedBytes != 0 || r.OverrunLikely {
			t.Errorf("never starts over, at %s: %+v", now, r)
		}
	}
}

// A pool is a plan of its own nodes: those its words take, at the rates of
// all, beside the subscription that is its own.
func TestEvaluatePool(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.Local)
	nodes := []NodeUsage{
		{Node: "ZGO 香港 01 [2x]", Bytes: 10 * gb},
		{Node: "zgo-日本 02", Bytes: 5 * gb},
		{Node: "RN 美国 03", Bytes: 8 * gb},
		{Node: "备用 04", Bytes: 2 * gb},
		{Node: "其他 05", Bytes: gb},
	}
	rules := []Rule{{Pattern: "日本", Multiplier: 3}}
	providers := []kernel.SubscriptionInfo{
		{Provider: "Sparkle · ZGO Cloud", Upload: gb, Download: 39 * gb, Total: 500 * gb, Expire: 1798732800},
		{Provider: "zgo-small", Download: gb, Total: 50 * gb},
		{Provider: "RN-backup", Download: 12 * gb, Total: 100 * gb},
		{Provider: "大机场", Download: 3 * gb, Total: 1000 * gb},
	}
	before := append([]NodeUsage(nil), nodes...)

	// The nodes of its words, at the rates of the rules and of the names:
	// 10 × 2 + 5 × 3.
	zgo := Pool{ID: "p1", Name: "ZGO", Match: "zgo", TotalBytes: 200 * gb}
	r := EvaluatePool(zgo, rules, nil, nodes, now)
	if !r.Active || r.PoolID != "p1" || r.Name != "ZGO" || r.Match != "zgo" {
		t.Errorf("the pool's own: %+v", r)
	}
	if r.RawProxyBytes != 15*gb || r.BilledBytes != 35*gb || !r.HasMultipliers || r.EffectiveUsed != 35*gb || r.Remaining != 165*gb || r.Sub.Valid() {
		t.Errorf("a pool of some nodes: %+v", r)
	}
	if len(r.TopNodes) != 2 || r.TopNodes[0].Node != "ZGO 香港 01 [2x]" || r.TopNodes[1].Node != "zgo-日本 02" {
		t.Errorf("its nodes: %+v", r.TopNodes)
	}
	if !r.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)) || r.DaysLeft != 24 || r.ProjectedBytes == 0 {
		t.Errorf("its cycle: %+v", r)
	}
	// Several words, and a pool that names none: every node.
	if r := EvaluatePool(Pool{Match: "rn, 备用"}, rules, nil, nodes, now); r.RawProxyBytes != 10*gb || r.BilledBytes != 10*gb || r.HasMultipliers {
		t.Errorf("a pool of two words: %+v", r)
	}
	if r := EvaluatePool(Pool{}, rules, nil, nodes, now); r.RawProxyBytes != 26*gb || r.BilledBytes != 46*gb || !r.Active || r.PoolID != "" {
		t.Errorf("a pool of every node: %+v", r)
	}
	if r := EvaluatePool(Pool{Match: "none of them"}, rules, nil, nodes, now); r.RawProxyBytes != 0 || r.BilledBytes != 0 || len(r.TopNodes) != 0 || !r.Active {
		t.Errorf("a pool of no node: %+v", r)
	}
	if !reflect.DeepEqual(nodes, before) {
		t.Errorf("the nodes were changed: %+v", nodes)
	}

	// The provider its words take is its subscription, the largest of them,
	// and never one that is another pool's.
	r = EvaluatePool(zgo, rules, providers, nodes, now)
	wantSub := SubInfo{Source: "Sparkle · ZGO Cloud", Upload: gb, Download: 39 * gb, Total: 500 * gb, Expire: 1798732800}
	if r.Sub != wantSub || r.TotalBytes != 200*gb || r.EffectiveUsed != 40*gb || r.Remaining != 160*gb {
		t.Errorf("a pool with its provider: %+v", r)
	}
	r = EvaluatePool(Pool{Name: "RN", Match: "rn"}, rules, providers, nodes, now)
	if r.Sub.Source != "RN-backup" || r.TotalBytes != 100*gb || r.EffectiveUsed != 12*gb || r.BilledBytes != 8*gb {
		t.Errorf("the other pool with its provider: %+v", r)
	}
	if r := EvaluatePool(Pool{Match: "vps"}, rules, providers, nodes, now); r.Sub.Valid() || r.TotalBytes != 0 || r.EffectiveUsed != 0 {
		t.Errorf("a pool no provider is of: %+v", r)
	}
	// A pool of every node takes the largest of all, as the one plan does.
	if r := EvaluatePool(Pool{}, rules, providers, nodes, now); r.Sub.Source != "大机场" || r.TotalBytes != 1000*gb || r.EffectiveUsed != 46*gb {
		t.Errorf("a pool of every node with providers: %+v", r)
	}
	// Its own subscription, asked on purpose, goes before any provider; one
	// that answered nothing, or without its address, does not.
	cached := SubInfo{Source: SourceSubscription, Upload: 2 * gb, Download: 58 * gb, Total: 300 * gb, UpdatedAt: now.Add(-time.Hour)}
	own := zgo
	own.TotalBytes, own.SubURL, own.CachedSub = 0, "https://zgo.example.com/sub?token=s3cret", cached
	if r := EvaluatePool(own, rules, providers, nodes, now); r.Sub != cached || r.TotalBytes != 300*gb || r.EffectiveUsed != 60*gb {
		t.Errorf("a pool with its own subscription: %+v", r)
	}
	own.SubURL = ""
	if r := EvaluatePool(own, rules, providers, nodes, now); r.Sub != wantSub {
		t.Errorf("a pool without the address: %+v", r.Sub)
	}
	own.SubURL, own.CachedSub = "https://zgo.example.com/sub", SubInfo{}
	if r := EvaluatePool(own, rules, providers, nodes, now); r.Sub != wantSub {
		t.Errorf("a pool whose subscription answered nothing yet: %+v", r.Sub)
	}

	// What the user said was used of the pool, and what its nodes carried
	// since: 80 + (35 − 15); the server's count goes before it.
	said := time.Date(2026, 12, 4, 9, 0, 0, 0, time.Local)
	zgo.Baseline = Baseline{UsedBytes: 80 * gb, LocalAtBaseline: 15 * gb, RecordedAt: said}
	r = EvaluatePool(zgo, rules, nil, nodes, now)
	if !r.Calibrated || r.EffectiveUsed != 100*gb || r.Remaining != 100*gb || r.Ratio != 0.5 || !r.BaselineAt.Equal(said) || r.BaselineUsed != 80*gb {
		t.Errorf("a pool calibrated: %+v", r)
	}
	if r := EvaluatePool(zgo, rules, providers, nodes, now); r.Calibrated || r.EffectiveUsed != 40*gb {
		t.Errorf("a pool calibrated, with its provider: %+v", r)
	}
	// It is of its cycle, as the one plan's: a pool from the 5th to the
	// 5th was last said something in the cycle before.
	zgo.ResetDay = 5
	if r := EvaluatePool(zgo, rules, nil, nodes, now); r.Calibrated || r.EffectiveUsed != 35*gb || r.DaysLeft != 28 {
		t.Errorf("a pool calibrated in the cycle before: %+v", r)
	}
	zgo.NoReset = true
	if r := EvaluatePool(zgo, rules, nil, nodes, now); !r.Calibrated || r.EffectiveUsed != 100*gb || !r.To.IsZero() || r.ProjectedBytes != 0 {
		t.Errorf("a pool that never starts over, calibrated: %+v", r)
	}
}

// Every plan there is: the pools, each over a cycle of its own, or the one
// plan of a Config that names none, as it always was.
func TestEvaluateAll(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.Local)
	type cycle struct {
		day     int
		noReset bool
	}
	// What the nodes carried, by the cycle asked for: more the longer ago
	// it began.
	var asked []cycle
	carried := map[cycle][]NodeUsage{
		{1, false}:  {{Node: "ZGO 香港 [2x]", Bytes: 10 * gb}, {Node: "RN 美国", Bytes: 8 * gb}, {Node: "其他", Bytes: gb}},
		{0, false}:  {{Node: "ZGO 香港 [2x]", Bytes: 10 * gb}, {Node: "RN 美国", Bytes: 8 * gb}, {Node: "其他", Bytes: gb}},
		{15, false}: {{Node: "ZGO 香港 [2x]", Bytes: 30 * gb}, {Node: "RN 美国", Bytes: 20 * gb}, {Node: "其他", Bytes: 2 * gb}},
		{15, true}:  {{Node: "ZGO 香港 [2x]", Bytes: 100 * gb}, {Node: "RN 美国", Bytes: 70 * gb}, {Node: "其他", Bytes: 9 * gb}},
		{0, true}:   {{Node: "ZGO 香港 [2x]", Bytes: 100 * gb}, {Node: "RN 美国", Bytes: 70 * gb}, {Node: "其他", Bytes: 9 * gb}},
	}
	nodesFor := func(resetDay int, noReset bool) []NodeUsage {
		asked = append(asked, cycle{resetDay, noReset})
		return carried[cycle{resetDay, noReset}]
	}
	all := func(cfg Config, providers []kernel.SubscriptionInfo) []Report {
		asked = nil
		return EvaluateAll(cfg, providers, nodesFor, now)
	}
	providers := []kernel.SubscriptionInfo{
		{Provider: "small", Download: gb, Total: 50 * gb},
		{Provider: "Sparkle · RN Cloud", Upload: gb, Download: 59 * gb, Total: 500 * gb},
	}
	rules := []Rule{{Pattern: "其他", Multiplier: 0}}

	// A Config as it was kept before there were pools: its one plan, as
	// Evaluate reports it.
	legacy := Config{Enabled: true, TotalBytes: 200 * gb, ResetDay: 15, Rules: rules}
	got := all(legacy, nil)
	want := Evaluate(legacy, nil, carried[cycle{15, false}], now)
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) || !got[0].Active || got[0].BilledBytes != 80*gb || got[0].PoolID != "" {
		t.Errorf("the one plan: %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(asked, []cycle{{15, false}}) {
		t.Errorf("the one plan asked for %+v", asked)
	}
	// With what the user said was used of it.
	legacy.Baseline = Baseline{UsedBytes: 100 * gb, LocalAtBaseline: 70 * gb, RecordedAt: now.Add(-48 * time.Hour)}
	if got := all(legacy, nil); len(got) != 1 || !got[0].Calibrated || got[0].EffectiveUsed != 110*gb {
		t.Errorf("the one plan calibrated: %+v", got)
	}
	// Neither counted nor reported: no plan, and nothing asked of the store.
	if got := all(Config{TotalBytes: 200 * gb, ResetDay: 15}, nil); got != nil || asked != nil {
		t.Errorf("no plan: %+v, asked for %+v", got, asked)
	}
	if got := all(Config{}, []kernel.SubscriptionInfo{{Provider: "none"}, {Provider: "neg", Total: -1}}); got != nil || asked != nil {
		t.Errorf("providers without a quota: %+v, asked for %+v", got, asked)
	}
	// Reported alone, it shows without the user saying anything.
	got = all(Config{ResetDay: 1}, providers)
	if len(got) != 1 || !got[0].Active || got[0].Sub.Source != "Sparkle · RN Cloud" || got[0].TotalBytes != 500*gb || got[0].EffectiveUsed != 60*gb {
		t.Errorf("a provider alone: %+v", got)
	}
	if !reflect.DeepEqual(asked, []cycle{{1, false}}) {
		t.Errorf("a provider alone asked for %+v", asked)
	}

	// Pools, each over its own cycle and of its own nodes: from the 1st,
	// from the 15th, and one that never starts over.
	said := now.Add(-24 * time.Hour)
	pooled := Config{Enabled: true, Rules: rules,
		// The one plan above them is not counted while there are pools.
		TotalBytes: 999 * gb, ResetDay: 20,
		Pools: []Pool{
			{ID: "p1", Name: "ZGO", Match: "zgo", TotalBytes: 100 * gb, ResetDay: 1},
			{ID: "p2", Name: "RN", Match: "rn", ResetDay: 15, Baseline: Baseline{UsedBytes: 40 * gb, LocalAtBaseline: 15 * gb, RecordedAt: said}},
			{ID: "p3", Name: "流量包", Match: "zgo；其他", TotalBytes: 300 * gb, NoReset: true, ResetDay: 15},
			{ID: "p4", TotalBytes: 50 * gb},
		}}
	got = all(pooled, nil)
	if len(got) != 4 {
		t.Fatalf("%d pools reported, want 4: %+v", len(got), got)
	}
	if !reflect.DeepEqual(asked, []cycle{{1, false}, {15, false}, {15, true}, {0, false}}) {
		t.Errorf("the pools asked for %+v", asked)
	}
	for i, p := range pooled.Pools {
		if r := got[i]; !r.Active || r.PoolID != p.ID || r.Name != p.Name || r.Match != p.Match {
			t.Errorf("pool %d is reported as %+v", i, r)
		}
		alone := EvaluatePool(p, rules, nil, carried[cycle{p.ResetDay, p.NoReset}], now)
		if !reflect.DeepEqual(got[i], alone) {
			t.Errorf("pool %d: %+v, alone %+v", i, got[i], alone)
		}
	}
	// 10 × 2 of the month.
	if r := got[0]; r.RawProxyBytes != 10*gb || r.BilledBytes != 20*gb || r.Remaining != 80*gb || r.DaysLeft != 24 || r.Calibrated {
		t.Errorf("the pool of the 1st: %+v", r)
	}
	// 20 since the 15th, of which 15 before the user said 40 were used.
	if r := got[1]; r.RawProxyBytes != 20*gb || !r.Calibrated || r.EffectiveUsed != 45*gb || r.TotalBytes != 0 || r.DaysLeft != 7 ||
		!r.From.Equal(time.Date(2026, 11, 15, 0, 0, 0, 0, time.Local)) {
		t.Errorf("the pool of the 15th: %+v", r)
	}
	// All there ever was of two kinds of nodes, one of them at no rate.
	if r := got[2]; r.RawProxyBytes != 109*gb || r.BilledBytes != 200*gb || r.Remaining != 100*gb || !r.To.IsZero() || r.ProjectedBytes != 0 {
		t.Errorf("the pool that never starts over: %+v", r)
	}
	// A pool of every node counts them all, those of the other pools too.
	if r := got[3]; r.RawProxyBytes != 19*gb || r.BilledBytes != 28*gb || r.Ratio != 0.56 {
		t.Errorf("the pool of every node: %+v", r)
	}

	// Each pool is given the provider that is its own, and no other's.
	got = all(pooled, providers)
	if got[0].Sub.Valid() || got[0].EffectiveUsed != 20*gb {
		t.Errorf("the pool no provider is of: %+v", got[0])
	}
	if r := got[1]; r.Sub.Source != "Sparkle · RN Cloud" || r.TotalBytes != 500*gb || r.EffectiveUsed != 60*gb || r.Calibrated {
		t.Errorf("the pool with a provider: %+v", r)
	}
	if got[2].Sub.Valid() || got[3].Sub.Source != "Sparkle · RN Cloud" {
		t.Errorf("the other pools: %+v, %+v", got[2].Sub, got[3].Sub)
	}

	// Pools the user does not count are none; what is reported still shows,
	// as the one plan.
	pooled.Enabled = false
	if got := all(pooled, nil); got != nil || asked != nil {
		t.Errorf("pools not counted: %+v, asked for %+v", got, asked)
	}
	got = all(pooled, providers)
	if len(got) != 1 || !got[0].Active || got[0].PoolID != "" || got[0].Name != "" || got[0].Sub.Source != "Sparkle · RN Cloud" || got[0].TotalBytes != 999*gb {
		t.Errorf("pools not counted, with a provider: %+v", got)
	}
	if !reflect.DeepEqual(asked, []cycle{{20, false}}) {
		t.Errorf("pools not counted asked for %+v", asked)
	}
}

// A plan kept before there were pools is read as it was, and kept again as
// it was, byte for byte; pools and what was said of a plan are kept too.
func TestConfigWithPoolsIsKept(t *testing.T) {
	const kept = `{"enabled":true,"totalBytes":214748364800,"resetDay":15,"subURL":"https://example.com/sub?token=s3cret",` +
		`"cachedSub":{"source":"subscription","upload":1,"download":2,"total":3,"expire":4,"updatedAt":"2026-12-07T15:30:00Z"},` +
		`"rules":[{"pattern":"IEPL","multiplier":2},{"pattern":"免费","multiplier":0}]}`
	var cfg Config
	if err := json.Unmarshal([]byte(kept), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Pools != nil || cfg.Baseline != (Baseline{}) || !cfg.Enabled || cfg.TotalBytes != 200*gb || cfg.ResetDay != 15 || len(cfg.Rules) != 2 || !cfg.CachedSub.Valid() {
		t.Errorf("read as %+v", cfg)
	}
	if raw, err := json.Marshal(cfg); err != nil || string(raw) != kept {
		t.Errorf("kept again as %s, %v", raw, err)
	}
	if got := cfg.DefaultPool(); got != (Pool{TotalBytes: 200 * gb, ResetDay: 15, SubURL: cfg.SubURL, CachedSub: cfg.CachedSub}) {
		t.Errorf("the one plan as a pool: %+v", got)
	}

	said := time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)
	cfg.Baseline = Baseline{UsedBytes: 120 * gb, LocalAtBaseline: 30 * gb, RecordedAt: said}
	cfg.Pools = []Pool{
		{ID: "p1", Name: "ZGO", Match: "zgo, 香港", TotalBytes: 100 * gb, ResetDay: 5, SubURL: "https://zgo.example.com/sub",
			CachedSub: SubInfo{Source: SourceSubscription, Download: 7, Total: 8, UpdatedAt: said},
			Baseline:  Baseline{UsedBytes: 1, RecordedAt: said}},
		{ID: "p2", Name: "流量包", NoReset: true},
		{},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var back Config
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, cfg) {
		t.Errorf("kept as %s, read back as %+v", raw, back)
	}
	if !strings.Contains(string(raw), `"baseline":{"usedBytes":128849018880,"localAtBaseline":32212254720,"recordedAt":"2026-12-05T10:30:00Z"}`) ||
		!strings.HasSuffix(string(raw), `{"id":"p2","name":"流量包","noReset":true},{}]}`) {
		t.Errorf("kept as %s", raw)
	}
	// What is empty takes no room: nothing said, and no pools.
	if raw, _ := json.Marshal(Config{Enabled: true, Baseline: Baseline{}, Pools: []Pool{}}); string(raw) != `{"enabled":true}` {
		t.Errorf("nothing said kept as %s", raw)
	}
}
