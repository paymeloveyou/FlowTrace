# v2ray / xray Kernel Adapter & Windows System Proxy Detection Spec

> Author: Neon 4 (Architecture & Spec)  
> Target Executor: Opus 5.5 High  
> Branch: `feat/v2ray-sysproxy` (stacked on `feat/sing-box-adapter`)  
> Verified Against: Live `v2ray v5.53.0` & `xray v26.11.9` (Docker + Windows Native on Win10 Lab `D:\FlowTallyLab`), real Win10 System Proxy (`127.0.0.1:7890`), and real dev PC TUN (`mihomo`)

---

## 1. Goals & Scope

Deliver two cohesive capabilities cleanly integrated into FlowTrace:

1. **`internal/v2ray` — v2ray-core & Xray-core gRPC `StatsService` Adapter**
   - Zero new `go.mod` dependencies: use `golang.org/x/net/http2` (already in `go.mod`) over cleartext HTTP/2 (h2c) + minimal standard-library protobuf wire encoding/decoding for `StatsService/QueryStats`.
   - Auto-detects `xray` (`/xray.app.stats.command.StatsService/QueryStats`) vs `v2ray` (`/v2ray.core.app.stats.command.StatsService/QueryStats`) seamlessly on first connect.
   - Maps per-outbound traffic counters (`outbound>>><tag>>>>traffic>>>(uplink|downlink)`) into FlowTrace's `kernel.Snapshot` (with `Aggregate: true` so UI & Live Flows know it is outbound-level rather than per-connection).
   - Automatic local Windows discovery for running `v2ray` / `xray` processes (and system-proxy-owned processes) via `CreateToolhelp32Snapshot` + `GetExtendedTcpTable` + fast h2c probe caching.

2. **`internal/sysproxy` — Windows System Proxy & TUN Mode Detection**
   - Reads Windows System Proxy from `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings` (`ProxyEnable`, `ProxyServer`, `ProxyOverride`, `AutoConfigURL`) via `golang.org/x/sys/windows/registry` (already in `go.mod`).
   - Parses all Windows `ProxyServer` formats (`127.0.0.1:7890`, `http=127.0.0.1:7890;https=...`, `http://...`, `[::1]:7890`, remote host).
   - Resolves the owning local Windows process (`OwnerPID`, `OwnerProcess`) when System Proxy points to a loopback port via `GetExtendedTcpTable` + `CreateToolhelp32Snapshot`, AND inspects active proxy-kernel TUN interfaces (`mihomo`, `sing-tun`, `clash`, etc., strictly excluding non-proxy VPNs like `Tailscale`, `aTrustVNIC`, `vEthernet`, `VMware`, `WireGuard`).
   - Integrates with `collector` (exposing `Proxy() sysproxy.State` and feeding `OwnerPID` loopback ports into local discovery so renamed/custom proxy-kernel binaries in System Proxy mode can also be discovered!) and renders a concise, clean **本机代理模式** status line in Settings (`settings.go`).

---

## 2. Live-Verified Wire Formats & OS Observations

### 2.1 v2ray (`v5.53.0`) & xray (`v26.11.9`) gRPC `StatsService`
Observed directly on Win10 Docker (`:29092`, `:29093`) and Native Windows (`:28092`, `:28093`):

- **gRPC Service Paths**:
  - Xray-core: `/xray.app.stats.command.StatsService/QueryStats`
  - v2ray-core: `/v2ray.core.app.stats.command.StatsService/QueryStats`
- **gRPC Framing (cleartext HTTP/2 h2c)**:
  - Method: `POST`
  - Headers: `Content-Type: application/grpc`, `TE: trailers`
  - Request body: 5-byte gRPC frame `[0x00, 0x00, 0x00, 0x00, 0x00]` (empty proto3 `QueryStatsRequest{pattern: "", reset: false}`).
  - Response status: HTTP `200 OK` AND gRPC status header/trailer `Grpc-Status: 0`.
    - `Grpc-Status: 12` (`UNIMPLEMENTED`) means the server is gRPC, just the other flavor (`xray` vs `v2ray`).
    - Response body: 5-byte gRPC frame header (`compressed = 0`, 4-byte big-endian length `N`) followed by `N` bytes of proto3 `QueryStatsResponse`.
- **Protobuf Wire Schema**:
  - `QueryStatsResponse`: repeated field `1` (wire type `2`, tag `0x0a`) -> embedded `Stat` message.
  - `Stat`:
    - field `1` (wire type `2`, tag `0x0a`): `string name`
    - field `2` (wire type `0`, tag `0x10`): `int64 value` (varint; omitted on wire when 0!)
  - Unknown fields must be skipped cleanly according to protobuf wire types (`0`=varint, `1`=64-bit, `2`=length-delimited, `5`=32-bit) for forward compatibility.
- **Stat Name Format**:
  - `outbound>>><tag>>>>traffic>>>uplink`
  - `outbound>>><tag>>>>traffic>>>downlink`
  - `inbound>>><tag>>>>traffic>>>uplink` (note: `inbound>>>api>>>...` is our own polling traffic and MUST be ignored!)
  - `inbound>>><tag>>>>traffic>>>downlink`
  - `user>>><email>>>>traffic>>>(uplink|downlink)` (ignore when aggregating outbounds to avoid double-counting!)

### 2.2 Windows Network Adapters & System Proxy Observations
Observed live on both machines:
- **Dev PC (TUN mode)**:
  - `ProxyEnable = 0`, leftover `ProxyServer = "127.0.0.1:7890"` (MUST ignore `ProxyServer` when `ProxyEnable == 0`!).
  - Active UP adapters: `mihomo`, `Tailscale`, `VMware Network Adapter VMnet8`, `vEthernet (Default Switch)`, `vEthernet (WSL ...)`, `以太网 4`.
  - Expected `sysproxy.Detect()`: `Mode = ModeTUN`, `ProxyEnabled = false`, `TUNs = ["mihomo"]`.
- **Win10 (System Proxy mode)**:
  - `ProxyEnable = 1`, `ProxyServer = "127.0.0.1:7890"`, owned by `mihomo.exe` (Clash Party).
  - Active UP adapters: `aTrustVNIC` (`aTrust Tunnel`), `vEthernet (Default Switch)`, `vEthernet (WSL)`, `以太网`.
  - Expected `sysproxy.Detect()`: `Mode = ModeSystemProxy`, `ProxyEnabled = true`, `ProxyServer = "127.0.0.1:7890"`, `OwnerProcess = "mihomo.exe"`, `TUNs = []` (`aTrustVNIC` MUST NOT be misclassified as proxy TUN!).
- **Win10 switched via `sysproxy.ps1 use sing-box` / `v2ray` / `xray`**:
  - `ProxyEnable = 1`, `ProxyServer = "127.0.0.1:28191"` (or `28192`/`28193`), `OwnerProcess = "sing-box.exe"` (or `v2ray.exe`/`xray.exe`).

---

## 3. Detailed Design & File-by-File Plan

### 3.1 `internal/kernel/kernel.go`
- Add `Aggregate bool` field to `Snapshot`:
  ```go
  type Snapshot struct {
      UploadTotal   int64
      DownloadTotal int64
      Conns         []Conn
      // Aggregate is true when Conns are per-outbound traffic counters
      // rather than individual open connections (as in v2ray/xray StatsService).
      Aggregate bool
  }
  ```
- Keep `Source`, `NamedKernel`, `ProcessFinder`, and `ErrUnauthorized` unchanged.

### 3.2 New Package: `internal/v2ray`

Files to create:
1. **`internal/v2ray/proto.go`**
   - Pure Go protobuf wire decoder/encoder for `QueryStats`:
     - `type stat struct { Name string; Value int64 }`
     - `encodeQueryStatsRequest(pattern string, reset bool) []byte` (returns empty slice for `"", false`)
     - `decodeQueryStatsResponse(b []byte) ([]stat, error)` (handles repeated field 1, unknown fields, truncated varints/lengths cleanly without panicking)
     - `frameGRPC(msg []byte) []byte` and `unframeGRPC(b []byte) ([]byte, error)` (5-byte gRPC frame; reject compressed flag != 0 with clear error).

2. **`internal/v2ray/client.go`**
   - `type Client struct` implementing `kernel.Source` and `kernel.NamedKernel` (NOT `kernel.ProcessFinder`).
   - Flavor tracking (protected by mutex): `flavor` starts empty (`""`), locks to `"xray"` or `"v2ray"` once `Version()` succeeds.
   - `NewTCP(addr string) *Client`:
     - Normalizes `addr` (trims spaces, strips optional `http://`/`grpc://` scheme and trailing `/`).
     - `key`: `"v2ray:" + host` (stable across restarts and identical whether the underlying binary turns out to be v2ray-core or xray-core, so DB records are never split).
     - `name`: `host`.
     - Dedicated `*http.Client` using `&http2.Transport{AllowHTTP: true, DialTLSContext: func(ctx, network, addr, _ *tls.Config) (net.Conn, error) { return dialer.DialContext(ctx, network, addr) }}` with 3s dial timeout.
   - `Key() string` -> `c.key`
   - `Name() string` -> `c.name`
   - `Kernel() string`: returns detected flavor (`"xray"` or `"v2ray"`), defaulting to `"v2ray"` before first connect.
   - `Close()`: calls `c.http.CloseIdleConnections()`.
   - `queryStats(ctx context.Context, servicePath string) ([]stat, int, error)`:
     - Performs HTTP/2 `POST http://<host><servicePath>` with `Content-Type: application/grpc`, `TE: trailers`, body `frameGRPC(nil)`.
     - Reads response body AND checks `Grpc-Status` in `resp.Trailer` (falling back to `resp.Header`, since Trailers-Only responses put `Grpc-Status` in `resp.Header`!).
     - Returns decoded `[]stat`, parsed `grpcStatus` int, and error.
   - `Version(ctx context.Context) (string, error)`:
     - Probes `/xray.app.stats.command.StatsService/QueryStats` first; if `grpcStatus == 0`, sets `flavor = "xray"` and returns `"gRPC", nil`.
     - If `grpcStatus == 12` (Unimplemented) or non-zero gRPC status, tries `/v2ray.core.app.stats.command.StatsService/QueryStats`; if `grpcStatus == 0`, sets `flavor = "v2ray"` and returns `"gRPC", nil`.
     - Otherwise returns a descriptive error (preserving `syscall.ECONNREFUSED` when wrapped so `collector` knows the kernel is down!).
   - `Snapshot(ctx context.Context) (*kernel.Snapshot, error)`:
     - Ensures flavor is known (if empty, calls `Version(ctx)` first).
     - Calls `queryStats` on the detected service path.
     - Parses stats:
       - Collects `outbound>>><tag>>>>traffic>>>(uplink|downlink)` into `outbounds[tag] = [2]int64{up, down}`.
       - Also collects non-`"api"` `inbound>>><tag>>>>traffic>>>(uplink|downlink)` as fallback ONLY when `len(outbounds) == 0` (so configs with only inbound stats still record total traffic cleanly).
       - Builds `Snapshot{Aggregate: true}`:
         - For each outbound tag (sorted by tag for determinism): emits `kernel.Conn{ID: "outbound:" + tag, Node: tag, Upload: up, Download: down}` and adds `up`/`down` to `UploadTotal`/`DownloadTotal`.
         - Fallback (only if `len(outbounds) == 0`): sets `UploadTotal`/`DownloadTotal` to the sum of non-`api` inbound stats with `Conns: nil` (so `tally` records total traffic without inventing fake outbound names).
   - `Outbounds(ctx context.Context) (direct, reject []string, err error)`:
     - Queries current stats and inspects all discovered outbound tags (case-insensitively):
       - Tags matching `"direct"`, `"freedom"` (or containing `"direct"`) -> `direct`
       - Tags matching `"block"`, `"blackhole"`, `"reject"`, `"reject-drop"` -> `reject`
     - Sorted for determinism.

3. **`internal/v2ray/discover_windows.go`** (`//go:build windows`)
   - Mirror the clean, cached design of `internal/singbox/discover_windows.go`:
     - Enumerate running processes via `windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)` matching `v2ray` or `xray` executable names:
       - `looksLikeV2RayCore(exe string) bool`: lowercased exe equals `"v2ray.exe"`, `"xray.exe"`, `"wv2ray.exe"`, `"wxray.exe"`, or starts with `"v2ray-"` / `"xray-"` (explicitly NOT matching GUI wrappers like `"v2rayn.exe"`!).
     - Query `iphlpapi.dll!GetExtendedTcpTable` (`AF_INET`, `TCP_TABLE_OWNER_PID_LISTENER`) for loopback (`127.0.0.1` or `0.0.0.0` -> `127.0.0.1`) TCP listeners owned by those PIDs.
     - Probe each `(pid, addr)` with `probeTimeout = 300ms` (cached per `(pid, addr)` with `probeAgain = time.Minute` for failures, identical to `singbox/discover_windows.go`) using `NewTCP(addr).Version(ctx)`.
     - Export `Discover() []string` (returns `"tcp:" + addr` list) and `DiscoverPIDs(pids map[uint32]bool) []string` (so `collector` can also probe an active system-proxy owner PID even if renamed!) and `NewLocal(desc string) *Client`.

4. **`internal/v2ray/discover_other.go`** (`//go:build !windows`)
   - `Discover() []string { return nil }`
   - `DiscoverPIDs(map[uint32]bool) []string { return nil }`
   - `NewLocal(string) *Client { return nil }`

5. **`internal/v2ray/client_test.go`**
   - Unit tests using a real in-process HTTP/2 cleartext (`http2.Server` + `h2c` / `http.Protocols` with `SetUnencryptedHTTP2(true)` — Go 1.27 standard library supports `http.Protocols` h2c natively!) mock gRPC server!
   - Tests:
     - Protobuf encode/decode round-trip, zero-value omitted field handling, unknown field skipping, malformed frame errors.
     - Xray flavor detection (`/xray.app.stats.command.StatsService/QueryStats` -> `Kernel() == "xray"`, `Version() == "gRPC"`).
     - v2ray flavor detection (returns `Grpc-Status: 12` on xray path, `0` on v2ray path -> `Kernel() == "v2ray"`, `Version() == "gRPC"`).
     - `Snapshot()` outbound aggregation, `inbound>>>api` exclusion, `Aggregate: true`, fallback to non-api inbounds when no outbound stats exist, `Outbounds()` classification (`direct`/`freedom` vs `block`/`blackhole`/`reject`).
     - Non-gRPC HTTP/1.1 server rejected cleanly with error.
     - Compile-time check for `kernel.Source` + `kernel.NamedKernel` and runtime check `!kernel.ProcessFinder`.
     - Windows discovery helper tests (`looksLikeV2RayCore`: accepts `v2ray.exe`, `xray.exe`, `wxray.exe`, `xray-windows-64.exe`; rejects `v2rayN.exe`, `chrome.exe`).

6. **`internal/v2ray/integration_test.go`** (`//go:build integration`)
   - Opt-in real-kernel test controlled by env vars:
     - `V2RAY_API` (default `127.0.0.1:29092`), `V2RAY_EXPECT_KERNEL` (e.g. `"v2ray"` or `"xray"`), `V2RAY_PROXY` (e.g. `127.0.0.1:29192`), `V2RAY_TARGET` (e.g. `http://target/1m.bin`), `V2RAY_DISCOVER_ADDR` (for `TestDiscoverRealKernel`).
     - Verifies `Version()`, `Kernel()`, `Outbounds()`, `Snapshot()` delta >= downloaded bytes, and `Aggregate == true`.

### 3.3 New Package: `internal/sysproxy`

Files to create:
1. **`internal/sysproxy/sysproxy.go`**
   - Types `Mode` (`ModeNone`, `ModeSystemProxy`, `ModePAC`, `ModeTUN`, `ModeBoth`) and `State` as designed above.
   - Pure helpers:
     - `ParseProxyServer(raw string) (addr string, port uint16, loopback bool)`
     - `IsProxyTUN(name string) bool`
     - `ClassifyMode(proxyEnabled bool, pacURL string, tuns []string) Mode`
     - `detectTUNs() []string` (reads `net.Interfaces()`, keeps `FlagUp` & `!FlagLoopback` matching `IsProxyTUN`, sorted).
     - `(s State) Summary() string` (concise Chinese summary for the UI, e.g. `"系统代理 · 127.0.0.1:7890 (mihomo.exe)"`, `"虚拟网卡 (TUN) · mihomo"`, `"系统代理 (127.0.0.1:7890) + 虚拟网卡 (mihomo)"`, `"自动配置脚本 (PAC)"`, `"未检测到系统代理或虚拟网卡"`).

2. **`internal/sysproxy/detect_windows.go`** (`//go:build windows`)
   - `Detect() State`:
     - Reads `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings` via `golang.org/x/sys/windows/registry`.
     - If `ProxyEnabled && loopback && port != 0`, resolves `OwnerPID` & `OwnerProcess` using `iphlpapi.dll!GetExtendedTcpTable` (`AF_INET`, `TCP_TABLE_OWNER_PID_LISTENER`) + `CreateToolhelp32Snapshot`.
     - Calls `detectTUNs()` and `ClassifyMode(...)`.
   - `ProcessListeners(pid uint32) []string`: returns loopback TCP `host:port` addresses owned by `pid` (used by `collector` to probe system-proxy owner PIDs).

3. **`internal/sysproxy/detect_other.go`** (`//go:build !windows`)
   - `Detect() State`: calls `detectTUNs()` and returns `State{Mode: ClassifyMode(false, "", tuns), TUNs: tuns}`.
   - `ProcessListeners(uint32) []string { return nil }`.

4. **`internal/sysproxy/sysproxy_test.go`**
   - Thorough unit tests for `ParseProxyServer` (simple `127.0.0.1:7890`, `localhost:28191`, `http://...`, per-protocol `http=...;https=...;socks=...`, IPv6 `[::1]:7890`, remote IP, malformed/empty), `IsProxyTUN` (positive: `mihomo`, `sing-tun`, `Clash`, `Meta`, `FlClash`, `utun3`; negative: `Tailscale`, `aTrustVNIC`, `VMware Network Adapter VMnet8`, `vEthernet (Default Switch)`, `以太网 4`, `WireGuard`), `ClassifyMode`, and `Summary()`.
   - On Windows: test `Detect()` does not error/panic and test `ProcessListeners(uint32(os.Getpid()))` finds a test `net.Listen("tcp4", "127.0.0.1:0")` listener!

### 3.4 `internal/tally/tally.go`
- In `SetOutbounds`, also include `"freedom": true` in `t.direct` and `"blackhole": true` in `t.reject` (standard v2ray/xray outbound tag names).

### 3.5 `internal/collector` Updates
1. **`collector.go`**:
   - Add kernel constants:
     - `KernelV2Ray = "v2ray"`
     - `KernelXray = "xray"`
   - Add `Aggregate bool` to `Status`.
   - Add `Proxy func() sysproxy.State` to `Options` (defaults to `sysproxy.Detect`).
   - Store `proxy sysproxy.State` on `Collector` (protected by `c.mu`), updated in `sync(ctx)` and exposed via `func (c *Collector) Proxy() sysproxy.State`.
   - Update `DiscoverLocal()`:
     - Collects `mihomo.Discover()`, `singbox.Discover()`, `v2ray.Discover()`.
     - **System-proxy owner PID discovery**: also calls `sysproxy.Detect()`; if `ProxyEnabled && OwnerPID != 0`, probes `OwnerPID` via `v2ray.DiscoverPIDs(pids)` (and `singbox.DiscoverPIDs(pids)` — add tiny exported `DiscoverPIDs` helper to `internal/singbox` too!) so even a renamed binary serving Windows System Proxy gets auto-discovered!
   - Update `OpenLocal(id)`: dispatch `KernelV2Ray + ":"` -> `v2ray.NewLocal(desc)`.
   - Update `DialManual(m)`: dispatch `KernelV2Ray` / `KernelXray` -> `v2ray.NewTCP(m.Addr)`.
   - In `read()`:
     - After `Version()` succeeds, refresh `w.status.Kernel = kernelOf(src)` (important! Because `v2ray.Client` starts as `"v2ray"` and refines to `"xray"` once `Version()` detects Xray!).
     - After `Snapshot()`:
       - `w.status.Aggregate = snap.Aggregate`
       - `if snap.Aggregate { w.status.Open = 0 } else { w.status.Open = len(snap.Conns) }`
2. **`flows.go`**:
   - On line 88: `if !w.status.Aggregate { w.tracker.Conns(func(d tally.Dims) { at(d).Open++ }) }` so aggregate outbound counters don't appear as idle open connections in Live Flows.
3. **`collector_test.go`**:
   - Test `Aggregate: true` snapshot (verifies `Status.Aggregate == true`, `Status.Open == 0`, traffic booked accurately by `Node` and `Kind`, `Flows()` does not emit idle outbound counters, and dynamic `Kernel()` refinement from `"v2ray"` to `"xray"` updates `Status.Kernel`).
   - Test `DialManual` / `ManualKey` / JSON persistence for `KernelV2Ray`.
   - Test `Collector.Proxy()` returns injected `Options.Proxy()` state.

### 3.6 UI & CLI Integration (`app.go`, `settings.go`, `format.go`, `cmd/flowtrace-collect/main.go`, `main_test.go`)

Follow `.agents/skills/mygo-maintenance/SKILL.md` strictly! **DO NOT launch any native GUI window on the local desktop during verification — verify UI exclusively with `ui.NewTester` and `go tool mygo vet .`.**

1. **`format.go`**:
   - Update `sourceLabel(key)`:
     - `case "v2ray": return collector.KernelV2Ray + " " + rest`
     - Keep `pipe:`, `singbox:`, `tcp:` behavior unchanged.
   - Update `kernelVersion(s)`: works automatically (`"v2ray gRPC"`, `"xray gRPC"`, `"mihomo v1.19.34"`, `"sing-box v1.14.8"`).

2. **`app.go`**:
   - Add `Proxy() sysproxy.State` to `backend` interface.
   - Add `proxy sysproxy.State` to `data` struct, populated in `request.run()` (`d.proxy = r.col.Proxy()`).

3. **`settings.go`**:
   - In `"来源"` card:
     - Update subtitle: `"本机的 mihomo、sing-box 与 v2ray/xray 内核会被自动发现，不需要改动任何客户端的配置。"`
     - Add a clean, compact **本机代理环境** row (`a.proxyRow(c, d.proxy, d.status)`) showing:
       - Indicator dot (`l.good` when system proxy / TUN detected, `l.mute` when none)
       - Concise summary from `d.proxy.Summary()` (e.g. `系统代理 · 127.0.0.1:7890 (mihomo.exe)` or `虚拟网卡 (TUN) · mihomo`)
       - If `d.proxy.ProxyEnabled && d.proxy.OwnerProcess != ""` and no source is currently connected, a calm muted hint line: `"检测到系统代理但尚未连上内核：请确认客户端已开启外部控制或 gRPC 统计接口，或在下方手动添加。"`
   - In `"手动添加"` card:
     - Expand `manualKernels` to 3 choices:
       - Display labels: `[]string{"mihomo", "sing-box", "v2ray / xray"}`
       - Stored kernel values: `[]string{collector.KernelMihomo, collector.KernelSingBox, collector.KernelV2Ray}`
     - When `v2ray / xray` is selected:
       - Addr placeholder becomes `"127.0.0.1:10085"` (otherwise `"192.168.1.1:9090"`).
       - Secret input shows placeholder `"gRPC 无需密钥"` and `.Disabled(true)` (and `addManual()` leaves `Secret: ""` for v2ray).
   - In `sourceRow()`:
     - When `s.Connected`:
       - If `s.Aggregate`: `state = "已连接，按出站统计"`
       - Else: `state = fmt.Sprintf("已连接，%d 条连接", s.Open)`
   - In `"按进程统计"` description: briefly note it applies to mihomo (and sing-box via `route.find_process`; v2ray/xray only reports outbound totals).

4. **`cmd/flowtrace-collect/main.go`**:
   - Support `-kernel v2ray` (or `xray`) alongside `mihomo` and `sing-box`, and print `sysproxy.Detect().Summary()` at startup for easy CLI diagnostics!

5. **`main_test.go`**:
   - Implement `Proxy() sysproxy.State` on `fakeBackend`.
   - Extend `TestFormat` for `sourceLabel("v2ray:127.0.0.1:10085")` -> `"v2ray 127.0.0.1:10085"`.
   - Extend Settings UI tests with `ui.NewTester`:
     - Verify `xray gRPC` row renders `"已连接，按出站统计"`.
     - Verify System Proxy status row renders `"系统代理 · 127.0.0.1:7890 (mihomo.exe)"` and TUN status renders `"虚拟网卡 (TUN) · mihomo"`.
     - Verify selecting `"v2ray / xray"` in manual add, entering `"127.0.0.1:10085"`, clicking `"添加"` creates `Manual{Kernel: "v2ray", Addr: "127.0.0.1:10085"}` and can be removed cleanly.

---

## 4. Verification Checklist

1. `CGO_ENABLED=0 go test -v ./internal/v2ray ./internal/sysproxy ./internal/singbox ./internal/mihomo ./internal/tally ./internal/collector`
2. `go test -race -count=1 ./internal/v2ray ./internal/sysproxy ./internal/singbox ./internal/collector ./internal/tally`
3. `go tool mygo vet .`
4. `CGO_ENABLED=0 go test ./...`
5. `CGO_ENABLED=0 go build ./...`
6. Confirm `go.mod` has **zero** unnecessary new dependencies added!
7. **Coordinator (Neon 4) Win10 Real-Machine Verification**:
   - Run `internal/v2ray` `-tags=integration` against Win10 Docker `v2ray`, Docker `xray`, Native Windows `v2ray.exe`, Native Windows `xray.exe`, AND real `v2ray.Discover()` on Win10!
   - Run `internal/sysproxy` test binary directly on Win10 under:
     - Default Clash Party (`127.0.0.1:7890` -> `mihomo.exe`),
     - `sysproxy use sing-box` (`127.0.0.1:28191` -> `sing-box.exe`),
     - `sysproxy use v2ray` (`127.0.0.1:28192` -> `v2ray.exe`),
     - `sysproxy disable` -> `ModeNone`,
     - `sysproxy restore` -> back to `127.0.0.1:7890`!
   - Verify `sysproxy.Detect()` on local dev PC reports `ModeTUN` with `TUNs: ["mihomo"]`!
