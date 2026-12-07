package v2ray

import "strings"

// looksLikeV2RayCore reports whether a program is, by its name, a v2ray or
// an Xray kernel: v2ray.exe, xray.exe, their windowless builds (wv2ray.exe,
// wxray.exe) and the names the releases have (xray-windows-64.exe). The
// clients that run a kernel are not one: v2rayN.exe serves no API.
func looksLikeV2RayCore(exe string) bool {
	n := strings.ToLower(exe)
	switch n {
	case "v2ray.exe", "xray.exe", "wv2ray.exe", "wxray.exe":
		return true
	}
	return strings.HasPrefix(n, "v2ray-") || strings.HasPrefix(n, "xray-")
}
