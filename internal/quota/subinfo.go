package quota

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// SubInfo is what a subscription says of its plan: the traffic used of it,
// each way, of how much, and when it ends. It is what the provider's server
// counted, on every device of the subscription.
type SubInfo struct {
	// Source is where it is from: SourceSubscription for the subscription's
	// own address, or the name of a kernel's proxy provider.
	Source    string    `json:"source,omitempty"`
	Upload    int64     `json:"upload,omitempty"`
	Download  int64     `json:"download,omitempty"`
	Total     int64     `json:"total,omitempty"`
	Expire    int64     `json:"expire,omitempty"` // Unix time, 0 when the plan names no end
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// SourceSubscription is the Source of what FetchUserinfo read.
const SourceSubscription = "subscription"

// Used is the traffic used of the plan, both ways together.
func (s SubInfo) Used() int64 { return s.Upload + s.Download }

// Valid reports whether it names a quota.
func (s SubInfo) Valid() bool { return s.Total > 0 }

// userinfoHeader is the header a subscription answers with to say what is
// left of its plan, as the panels of providers do (SSPanel, V2Board,
// Xboard).
const userinfoHeader = "Subscription-Userinfo"

// ParseUserinfo reads a Subscription-Userinfo header:
//
//	upload=1234; download=2234; total=1024000; expire=2218532293
//
// The names are read in any case of letters, the spaces around them are of
// no matter, and a number may be written with a fraction or an exponent.
// What it does not know it leaves out. ok is false when the header names
// neither a quota nor traffic used.
func ParseUserinfo(header string) (info SubInfo, ok bool) {
	for _, field := range strings.Split(header, ";") {
		name, value, found := strings.Cut(field, "=")
		if !found {
			continue
		}
		n, isNumber := userinfoNumber(value)
		if !isNumber {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "upload":
			info.Upload = n
		case "download":
			info.Download = n
		case "total":
			info.Total = n
		case "expire":
			info.Expire = n
		}
	}
	return info, info.Total > 0 || info.Used() > 0
}

// userinfoNumber reads a count of bytes, or a time: a whole number, or one
// written as 1234.0 or 1.0E9. A number below nothing is none.
func userinfoNumber(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n, n >= 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || f < 0 || f >= math.MaxInt64 {
		return 0, false
	}
	return int64(f), true
}

// What FetchUserinfo could not do.
var (
	// ErrBadURL is an address that is none of a subscription: not http or
	// https, or without a host.
	ErrBadURL = errors.New("not an http or https address")
	// ErrNoUserinfo is a subscription that answered without saying what is
	// left of its plan.
	ErrNoUserinfo = errors.New("the subscription answered without a " + userinfoHeader + " header")
)

// userAgent is who FetchUserinfo says it is: a client the panels of
// providers know to answer with what is left of the plan.
const userAgent = "clash.meta"

// fetchTimeout is how long a subscription has to answer, each time it is
// asked.
const fetchTimeout = 15 * time.Second

// FetchUserinfo asks the subscription at rawURL what is left of its plan.
// It reads the Subscription-Userinfo header of the answer and nothing
// else: it asks for the headers alone (HEAD), and where the server tells
// nothing that way asks for the subscription (GET) and closes the answer
// once its headers are in, without reading the nodes in it. Nothing of them
// is read, kept or handed on.
//
// The address holds the subscription's token: an error says what went
// wrong, and not the address.
func FetchUserinfo(ctx context.Context, rawURL string) (SubInfo, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return SubInfo{}, ErrBadURL
	}
	// As any program asks: through the proxy the environment names, if any.
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if std, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = std.Clone()
	}
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	// Each answer is closed unread: its connection is of no further use.
	transport.DisableKeepAlives = true
	client := &http.Client{Transport: transport, Timeout: fetchTimeout}
	defer client.CloseIdleConnections()

	var last error
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
		if err != nil {
			return SubInfo{}, ErrBadURL
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := client.Do(req)
		if err != nil {
			last = withoutURL(err)
			// A server that cannot be reached is not asked a second time.
			if method == http.MethodHead && ctx.Err() == nil && !unreachable(err) {
				continue
			}
			return SubInfo{}, last
		}
		// The headers are all that is read of it.
		header, status := resp.Header.Get(userinfoHeader), resp.StatusCode
		resp.Body.Close()
		if info, ok := ParseUserinfo(header); ok {
			info.Source, info.UpdatedAt = SourceSubscription, time.Now()
			return info, nil
		}
		last = ErrNoUserinfo
		if status < 200 || status > 299 {
			last = fmt.Errorf("the subscription answered HTTP %d", status)
		}
	}
	return SubInfo{}, last
}

// withoutURL is what went wrong asking a server, without the address asked.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}

// unreachable reports whether a request failed before the server was
// reached: its name is unknown, or nothing listens there.
func unreachable(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	return errors.As(err, &dns) || (errors.As(err, &op) && op.Op == "dial")
}
