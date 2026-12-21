package collector

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"flowtrace/internal/sysproxy"
)

// The program the system proxy points to may serve its API with a secret:
// the search for local controllers finds none then, as it has no secret to
// give, and the user is left to add the controller by hand, without knowing
// its address. authHint finds that address: a port of the program, other
// than the proxy's own, that refuses a request for want of a secret.

const (
	// authProbeTimeout is how long a port has to answer: one that is no
	// HTTP server says nothing.
	authProbeTimeout = 300 * time.Millisecond
	// authProbeAgain is when a port is asked again. The sources are looked
	// at every few seconds, and a request each time would fill the log of a
	// kernel's other ports with errors.
	authProbeAgain = time.Minute
)

// authPort is a port of a process, by the loopback address that reaches it.
type authPort struct {
	pid  uint32
	addr string
}

// authAnswer is what a port answered, and when it was asked.
type authAnswer struct {
	at     time.Time
	secret bool // it refused the request for want of a secret
}

// authHint is the address of a controller the program the system proxy
// points to serves with a secret, and the kernel that program is by its
// name: KernelSingBox for a sing-box, and KernelMihomo for any other, as
// the API is mihomo's. It is none while the program is read already, for a
// controller the user has added, whether it answers or not, and for a v2ray
// or an Xray, whose API takes no secret.
//
// The ports of the program are those of the snapshot the sources are
// looked for in. Each port is asked once a minute at the most. Nothing is asked before the
// sources have been looked at once: a kernel that is read through its pipe
// has not been connected to yet.
func (c *Collector) authHint(ctx context.Context, snap *sysproxy.Snapshot, proxy sysproxy.State) (addr, kern string) {
	owner := processKernel(proxy.OwnerProcess)
	if !proxy.ProxyEnabled || proxy.OwnerPID == 0 || owner == KernelV2Ray {
		c.auth = nil
		return "", ""
	}
	listening := c.listeners(snap, proxy.OwnerPID)
	on := map[string]bool{}
	for _, at := range listening {
		on[at] = true
	}

	// What is read already, and what the user added.
	c.mu.Lock()
	scanned := c.scanned
	taken := map[string]bool{}
	read := false
	for key, w := range c.workers {
		at, tcp := controllerAddr(key)
		switch {
		case tcp:
			// One found here that no longer answers may have been given a
			// secret since: only what the user added is theirs to see to.
			taken[at] = taken[at] || !w.local
			read = read || (w.status.Connected && on[at])
		case w.status.Connected && (owner == "" || kernelFamily(w.status.Kernel) == owner):
			// A pipe does not tell whose it is: a kernel of the kind the
			// program is named after, read through one, is taken for it.
			read = true
		}
	}
	for _, m := range c.set.Manual {
		if at, tcp := controllerAddr(ManualKey(m)); tcp {
			taken[at] = true
		}
	}
	c.mu.Unlock()

	// Only the ports the program still listens on are remembered.
	now := time.Now()
	kept := map[authPort]authAnswer{}
	var ask []string
	for _, at := range listening {
		port := authPort{proxy.OwnerPID, at}
		if was, ok := c.auth[port]; ok && now.Sub(was.at) < authProbeAgain {
			kept[port] = was
			continue
		}
		// The proxy's own port is no API, and a controller added by hand is
		// the user's to give the secret of.
		if !scanned || read || taken[at] || portOf(at) == proxy.Port {
			continue
		}
		ask = append(ask, at)
	}
	answers := make([]bool, len(ask))
	var wg sync.WaitGroup
	for i, at := range ask {
		wg.Go(func() { answers[i] = wantsSecret(ctx, at) })
	}
	wg.Wait()
	for i, at := range ask {
		kept[authPort{proxy.OwnerPID, at}] = authAnswer{at: now, secret: answers[i]}
	}
	c.auth = kept
	if !scanned || read {
		return "", ""
	}
	for _, at := range listening {
		if kept[authPort{proxy.OwnerPID, at}].secret && !taken[at] && portOf(at) != proxy.Port {
			if owner == KernelSingBox {
				return at, KernelSingBox
			}
			return at, KernelMihomo
		}
	}
	return "", ""
}

// kernelFamily is the kernel a source's name for itself stands for, as
// processKernel names it: a source that names none is a mihomo, and a v2ray
// and an Xray are one.
func kernelFamily(kernel string) string {
	switch kernel {
	case "", KernelMihomo:
		return KernelMihomo
	case KernelV2Ray, KernelXray:
		return KernelV2Ray
	}
	return kernel
}

// controllerAddr is the address of the controller a source's key names,
// one on this computer as 127.0.0.1:port, as the ports of a process are
// listed. tcp is false for a source that is reached otherwise, as a pipe.
func controllerAddr(key string) (addr string, tcp bool) {
	kind, rest, ok := strings.Cut(key, ":")
	if !ok || kind == "pipe" {
		return "", false
	}
	host, port, err := net.SplitHostPort(rest)
	if err != nil {
		return rest, true
	}
	if ip, err := netip.ParseAddr(host); strings.EqualFold(host, "localhost") || (err == nil && ip.Unmap().IsLoopback()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), true
}

// portOf is the port of an address, 0 when it names none.
func portOf(addr string) uint16 {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return 0
	}
	return uint16(n)
}

// wantsSecret reports whether what listens at addr refuses a request for
// the API's version for want of a secret, as the API of a mihomo or a
// sing-box does. It is asked directly, never through a proxy, and without
// a secret.
func wantsSecret(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, authProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/version", nil)
	if err != nil {
		return false
	}
	client := &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
		// An API answers itself: what sends elsewhere is none.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden
}
