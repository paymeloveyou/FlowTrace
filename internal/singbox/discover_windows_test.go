//go:build windows

package singbox

import "testing"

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
}
