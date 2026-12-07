# sing-box Kernel Adapter Design & Implementation Spec

> Author: Neon 4 (Architecture & Spec)  
> Target Executor: Opus 5.5 High  
> Branch: `feat/sing-box-adapter`  
> Verified Against: Real `sing-box 1.14.8` (Docker Linux + Native Windows x64) and `mihomo v1.19.34` on Win10 Lab (`D:\FlowTallyLab`)

---

## 1. Goal & Scope

Add first-class **sing-box** kernel support to **FlowTrace**, matching the quality, architecture, and idiomatic style of the existing `internal/mihomo` adapter:

1. New adapter package `internal/singbox` implementing `kernel.Source` over sing-box's Clash API (`experimental.clash_api`), supporting both TCP and Windows Named Pipe transport.
2. Live-verified sing-box API compatibility (version parsing, `processPath` -> process name extraction, rule normalization, outbound classification, absence of runtime `find-process-mode`).
3. Multi-kernel support in `internal/kernel`, `internal/collector`, `internal/tally`, and `cmd/flowtrace-collect` — while staying **100% backwards-compatible** with existing SQLite databases, settings JSON, source keys, and existing unit tests.
4. Automatic local discovery of running `sing-box` instances on Windows (Named Pipes + loopback Clash API listeners owned by local `sing-box` processes) without port-scanning unrelated processes.
5. Settings UI updates (`settings.go`, `app.go`, `format.go`, `main.go`) allowing users to manually add either `mihomo` or `sing-box` controllers, displaying accurate kernel brand & version (`sing-box v1.14.8` instead of hardcoded `mihomo ...`), and preserving all MyGo UI rules.
6. Comprehensive unit tests (with real recorded `sing-box 1.14.8` JSON fixtures) plus opt-in real-kernel integration test (`//go:build integration`) runnable against Win10 Lab (`.\scripts\win10-lab.ps1`).

Out of scope for this branch (reserved for subsequent branches):
- v2ray / xray gRPC `StatsService` adapter
- Windows System Proxy active detection / diagnostics UI

---

## 2. Live-Verified Differences: `sing-box 1.14.8` vs `mihomo v1.19.34`

Every difference below was directly observed against live `sing-box 1.14.8` (Docker + Windows Native) on Win10:

| Behavior | `mihomo v1.19.34` | `sing-box 1.14.8` | Required Handling |
| :--- | :--- | :--- | :--- |
| `GET /version` | `{"meta":true,"version":"v1.19.34"}` | `{"meta":true,"premium":true,"version":"sing-box 1.14.8"}` | Validate version identifies sing-box; normalize displayed version by stripping `"sing-box "` prefix and ensuring `"v"` prefix (`"v1.14.8"`), while reporting kernel brand `"sing-box"`. |
| `GET /connections` process field | `metadata.process` = `"chrome.exe"`, `metadata.processPath` = `"C:\\...\\chrome.exe"` | **Omits `metadata.process` completely!** Only emits `metadata.processPath` = `"C:\\Windows\\System32\\...\\powershell.exe"` (when `route.find_process: true`) | Read `metadata.process`; if empty, extract basename from `metadata.processPath` handling **both `\` and `/`** path separators (remote Linux or local Windows). |
| `GET /connections` `chains` order | `["DIRECT", "PROXY"]` (`chains[0]`=Node, `chains[n-1]`=Group) | `["direct", "PROXY"]` (**identical order!**) | Same mapping: `Node = chains[0]`, `Group = chains[n-1]`. |
| `GET /connections` `rule` / `rulePayload` | `rule: "Domain"`, `rulePayload: "target"` | `rule: "domain=target => route(PROXY)"`, `rulePayload: ""`; fallback `rule: "final"` | Strip trailing `" => ..."` action suffix from `rule` (Node/Group are already separate dimensions in FlowTrace), trim spaces; if `rulePayload != ""`, append `"(" + rulePayload + ")"` as before. E.g. `"domain=target => route(PROXY)"` -> `"domain=target"`, `"final"` -> `"final"`. |
| `GET /connections` `host` / `sniffHost` | `host`, `sniffHost`, `destinationIP` | `host` (also holds sniffed domain), `destinationIP` (`sniffHost` absent) | Decode `host`, `sniffHost`, `destinationIP` cleanly; `tally` already falls back `Host -> Sniffed -> DestIP`. |
| `GET /proxies` types | `"Direct"`, `"Reject"`, `"RejectDrop"`, `"Reject-Drop"` | `"Direct"`, `"Block"`, `"Selector"`, `"URLTest"`, `"Fallback"`, etc. | In `singbox.Client.Outbounds()`, treat `"direct"` as direct and `"block"`, `"reject"`, `"rejectdrop"`, `"reject-drop"` as reject. Also add lowercase `"direct"`, `"block"`, `"reject"` to `tally.Tracker.SetOutbounds` defaults. |
| `GET /configs` & `PATCH /configs` | Supports `find-process-mode` (`strict`/`always`/`off`) | `GET /configs` omits `find-process-mode`; `PATCH /configs {"find-process-mode":"always"}` returns **HTTP 400 `{"message":"Body invalid"}`** | `singbox.Client` must **NOT** implement `kernel.ProcessFinder`. `collector.processMode` already checks `w.src.(kernel.ProcessFinder)` and skips gracefully. |
| Unauthenticated Clash API vs Proxy Port | Clash API w/ secret returns `401`; proxy returns `400` | Clash API w/ secret returns `401` (`{"message":"Unauthorized"}`); mixed proxy port returns `400` (`Bad Request`, `text/plain`) | Local TCP discovery probes `GET /version` with a short timeout (300ms) and only accepts `200 OK` whose JSON `version` identifies `sing-box`. |

---

## 3. Detailed Design & File-by-File Plan

### 3.1 `internal/kernel/kernel.go`
- Keep `Source` and `ProcessFinder` unchanged so existing implementations and test fakes keep compiling without breakage.
- Add an optional interface:
  ```go
  // NamedKernel is optionally implemented by a Source to report its kernel
  // family name (for example "mihomo" or "sing-box").
  type NamedKernel interface {
      Kernel() string
  }
  ```

### 3.2 `internal/mihomo/client.go`
- Add `func (c *Client) Kernel() string { return "mihomo" }` (compile-time check `var _ kernel.NamedKernel = (*Client)(nil)`).
- Keep all existing behavior unchanged.
- (Optional safeguard in `Version()`): if `v.Version` starts with `"sing-box"` (case-insensitive), return a clear error like `fmt.Errorf("controller is sing-box (%s), not mihomo", v.Version)`?
  - **Decision**: YES! That prevents a user who accidentally selects `mihomo` for a `sing-box` port from getting silent `PATCH /configs` 400 errors and wrong `processPath` parsing; instead the Settings page immediately shows a helpful error message telling them it is a `sing-box` controller.
  - Double-check: existing `mihomo` versions (`v1.19.34`, `v-test`, etc.) do NOT start with `"sing-box"`, so zero regressions.

### 3.3 New Package: `internal/singbox`

Files to create:
1. **`internal/singbox/client.go`**
   - `type Client struct` implementing `kernel.Source` and `kernel.NamedKernel` (explicitly **NOT** `kernel.ProcessFinder` — assert with comment).
   - `NewTCP(addr, secret string) *Client`:
     - Normalizes `addr` identically to `mihomo.NewTCP` (`http://` default, trim trailing `/`).
     - `key`: `"singbox:" + host`
     - `name`: `host`
     - Dedicated `http.Client` with `DialContext` timeout 3s, `MaxIdleConns: 1`, `MaxIdleConnsPerHost: 1`, `IdleConnTimeout: 30s`.
   - `newDialed(key, name string, dial func(ctx context.Context) (net.Conn, error)) *Client`:
     - For local Named Pipe (or future Unix socket), `base: "http://sing-box"`.
   - `Kernel() string` -> `"sing-box"`.
   - `Version(ctx context.Context) (string, error)`:
     - `GET /version`.
     - Reject empty `v.Version` or non-sing-box controller (require `strings.HasPrefix(strings.ToLower(strings.TrimSpace(v.Version)), "sing-box")`, returning `fmt.Errorf("not a sing-box controller (version %q)", v.Version)` otherwise).
     - Normalize returned version string: strip leading `"sing-box"` + whitespace; if remaining string is non-empty and does not start with `"v"` or `"V"`, prepend `"v"` (so `"sing-box 1.14.8"` -> `"v1.14.8"`, `"sing-box v1.14.8"` -> `"v1.14.8"`).
   - `Snapshot(ctx context.Context) (*kernel.Snapshot, error)`:
     - `GET /connections`.
     - Map `UploadTotal`, `DownloadTotal`, and each `Connection`:
       - `ID`, `Upload`, `Download`
       - `Host = wc.Metadata.Host`, `Sniffed = wc.Metadata.SniffHost`, `DestIP = wc.Metadata.DestinationIP`
       - `Process = processName(wc.Metadata.Process, wc.Metadata.ProcessPath)`:
         - If `strings.TrimSpace(process) != ""` return it.
         - Otherwise split `processPath` on both `\` and `/` (trimming trailing slashes) and return the final non-empty path component (e.g. `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` -> `powershell.exe`, `/usr/bin/curl` -> `curl`).
       - `chains`: if `len > 0`, `Node = chains[0]`, `Group = chains[len-1]`.
       - `Rule = normalizeRule(wc.Rule, wc.RulePayload)`:
         - Strip `" => "` and anything after it (`if before, _, ok := strings.Cut(rule, " => "); ok { rule = before }`).
         - Trim whitespace.
         - If `rulePayload != ""`, append `"(" + rulePayload + ")"`.
   - `Outbounds(ctx context.Context) (direct, reject []string, err error)`:
     - `GET /proxies`.
     - Map `strings.ToLower(px.Type)`:
       - `"direct"` -> `direct`
       - `"block"`, `"reject"`, `"rejectdrop"`, `"reject-drop"` -> `reject`
     - Sort `direct` and `reject` slices for deterministic behavior in tests.

2. **`internal/singbox/name.go`**
   - `localName(pipe string) string`: extracts client name from pipe path by skipping segments matching `"sing-box"` or `"singbox"` (case-insensitive), mirroring `internal/mihomo/name.go`.
   - `processName(process, processPath string) string` & `normalizeRule(rule, payload string) string` (clean, unit-testable pure helpers).

3. **`internal/singbox/discover_windows.go`** (`//go:build windows`)
   - Two clean, low-overhead local discovery mechanisms (zero shelling out, pure Go + `golang.org/x/sys/windows` + `go-winio`):
     1. **Named Pipes**: Read `\\.\pipe\` and match pipe names containing `"sing-box"` or `"singbox"` (case-insensitive). Return descriptor `"pipe:" + pipeName`.
     2. **Local `sing-box` Process Loopback Listeners**:
        - Enumerate running processes via `windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)` and collect PIDs whose exe name (lowercased) matches `sing-box` (e.g. `sing-box.exe`, `sing-box-windows.exe` — `strings.Contains(exe, "sing-box") || strings.Contains(exe, "singbox")`).
        - If **no** matching PIDs exist, return immediately (zero network sockets opened, <1ms!).
        - If matching PIDs exist, query `iphlpapi.dll` `GetExtendedTcpTable` (`AF_INET`, `TCP_TABLE_OWNER_PID_LISTENER`) to find TCP listening endpoints owned by those PIDs on loopback (`127.0.0.1`) or wildcard (`0.0.0.0`, normalized to `127.0.0.1:<port>`).
        - Deduplicate `127.0.0.1:<port>` candidates, and probe each with a fast `NewTCP(addr, "").Version(ctx)` (timeout 300ms). Only include addresses where `Version()` succeeds (i.e. unauthenticated local sing-box Clash API). Return descriptor `"tcp:" + addr`.
        - Note: authenticated local sing-box controllers (`401`) are NOT auto-added without credentials (to avoid noisy errors / duplicate entries when the user adds them manually with their secret).
   - `NewLocal(desc string) *Client`:
     - If `strings.HasPrefix(desc, "pipe:")`: dial `\\.\pipe\<name>` via `winio.DialPipeContext`, with `key = "pipe:" + name`, `name = localName(name)`.
     - If `strings.HasPrefix(desc, "tcp:")`: `addr := strings.TrimPrefix(desc, "tcp:")`, return `NewTCP(addr, "")`.
     - Fallback (bare pipe name): treat as pipe.

4. **`internal/singbox/discover_other.go`** (`//go:build !windows`)
   - `Discover() []string { return nil }`
   - `NewLocal(string) *Client { return nil }`

5. **`internal/singbox/client_test.go`**
   - Comprehensive unit tests using `httptest.NewServer` and **real recorded `sing-box 1.14.8` JSON payloads** (both Docker and Native Windows payloads from Section 2):
     - `Version()` parses `"sing-box 1.14.8"` -> `"v1.14.8"`, checks Bearer Authorization header, returns `kernel.ErrUnauthorized` on 401, rejects mihomo `"v1.19.34"` / empty version.
     - `Snapshot()` parses active connections, `UploadTotal`/`DownloadTotal`, `chains` (`Node`/`Group`), `metadata.processPath` (Windows `\` and Unix `/` paths) when `metadata.process` is empty, `metadata.process` precedence when present, `normalizeRule` (`"domain=target => route(PROXY)"` -> `"domain=target"`, `"final"` -> `"final"`, legacy `rule + rulePayload`).
     - `Outbounds()` classifies `"Direct"` -> direct, `"Block"` / `"Reject"` -> reject, ignores `"Selector"` / `"Fallback"`.
     - Compile-time verification that `*Client` implements `kernel.Source` and `kernel.NamedKernel` and runtime assertion that `any(client).(kernel.ProcessFinder)` is `false`.
     - `Key()` and `Name()` normalization (`127.0.0.1:29091`, `http://127.0.0.1:29091/`, `https://...`).

6. **`internal/singbox/integration_test.go`** (`//go:build integration`)
   - Opt-in integration test controlled by env vars (so `go test ./...` never touches the network, while `go test -tags=integration ./internal/singbox` runs against Win10 Lab or an SSH tunnel):
     - `SINGBOX_API` (default `127.0.0.1:29091`), `SINGBOX_SECRET` (default `flowtally-test`), `SINGBOX_PROXY` (optional, e.g. `127.0.0.1:29191`), `SINGBOX_TARGET` (optional, e.g. `http://target/1m.bin` or `http://127.0.0.1:29080/1m.bin`).
     - Verifies `Version()`, `Outbounds()` (contains `"direct"`), and `Snapshot()` (and if `SINGBOX_PROXY` + `SINGBOX_TARGET` are set, opens a held/real proxied request and verifies `Snapshot()` observes non-zero traffic growth and expected `Node`/`Group`/`Host`!).

### 3.4 `internal/tally/tally.go`
- In `SetOutbounds(direct, reject []string)`:
  - Keep existing built-ins `"DIRECT"`, `"REJECT"`, `"REJECT-DROP"` and add sing-box standard lowercase defaults `"direct"` (to `t.direct`) and `"block"`, `"reject"` (to `t.reject`).
  - Add a unit test in `internal/tally/tally_test.go` verifying lowercase `"direct"` and `"block"` classify as `Direct` and `Reject` even before `SetOutbounds` supplies custom lists.

### 3.5 `internal/collector/collector.go`
- Add exported kernel constants:
  ```go
  const (
      KernelMihomo  = "mihomo"
      KernelSingBox = "sing-box"
  )
  ```
- Extend `Manual` (100% backwards-compatible JSON):
  ```go
  type Manual struct {
      Kernel string `json:"kernel,omitempty"` // "" or "mihomo" -> mihomo; "sing-box" -> sing-box
      Addr   string `json:"addr"`
      Secret string `json:"secret,omitempty"`
  }
  ```
- Extend `Status`:
  ```go
  type Status struct {
      Key, Name        string
      Kernel           string // "mihomo", "sing-box", etc.
      Local            bool
      Version          string
      Connected        bool
      Err              string
      Open             int
      UpRate, DownRate float64
      ProcessMode      string
  }
  ```
- Export helper functions so `main.go`, `settings.go`, and `cmd/flowtrace-collect` share one source of truth:
  - `DiscoverLocal() []string`: merges `mihomo.Discover()` (prefixed `"mihomo:"`) and `singbox.Discover()` (prefixed `"sing-box:"`).
  - `OpenLocal(id string) kernel.Source`: dispatches `"sing-box:<desc>"` -> `singbox.NewLocal(desc)`, `"mihomo:<pipe>"` -> `mihomo.NewLocal(pipe)`, bare `<pipe>` -> `mihomo.NewLocal(pipe)` (backwards compatible).
  - `DialManual(m Manual) kernel.Source`: dispatches `KernelSingBox` -> `singbox.NewTCP(m.Addr, m.Secret)`, else `mihomo.NewTCP(m.Addr, m.Secret)`.
  - `ManualKey(m Manual) string`: returns `DialManual(m).Key()` (avoiding resource leak by not creating long-lived HTTP clients or closing it immediately; or using a tiny pure key helper).
- In `collector.New(opt)`:
  - When `opt.Local == nil && opt.Open == nil`: default to `DiscoverLocal` + `OpenLocal`.
  - When only `opt.Local == nil` (e.g. `cmd/flowtrace-collect` overriding `Open`): default `Local` to `mihomo.Discover` so existing callers don't receive unexpected prefixes — AND also update `cmd/flowtrace-collect/main.go` to use `collector.DiscoverLocal` + `collector.OpenLocal`!
  - When `opt.Dial == nil`: default to `DialManual`.
- In `sync(ctx)`:
  - Populate `w.status.Kernel` from `if nk, ok := src.(kernel.NamedKernel); ok { w.status.Kernel = nk.Kernel() }`.
  - **Important edge case**: What if the same `singbox:<addr>` was discovered locally AND also exists in `c.set.Manual` (or vice versa)?
    - In `sync(ctx)`, process `c.set.Manual` **or** let manual override local if the same `key` appears in both? Since local discovery only emits unauthenticated `200 OK` endpoints, a manual entry with the same key wouldn't normally collide, and if it does, checking `if want[key] { src.Close(); continue }` prevents duplicate workers cleanly.
- Add unit tests in `internal/collector/collector_test.go`:
  - A source that does NOT implement `kernel.ProcessFinder` (like `singbox.Client`): verify `SetProcessTracking(true)` works without error, leaves `ProcessMode == ""`, collects snapshots normally, and `Status().Kernel` reports `"sing-box"`.
  - `DialManual` + `ManualKey` for both `mihomo` (including empty legacy `Kernel: ""`) and `sing-box`.
  - Round-trip JSON persistence of `Manual{Kernel: "sing-box", Addr: "...", Secret: "..."}` in `store`.

### 3.6 UI & App Integration (`app.go`, `settings.go`, `format.go`, `main.go`, `cmd/flowtrace-collect/main.go`)

Follow all rules in `.agents/skills/mygo-maintenance/SKILL.md` (stable `c.Key(...)`, bind persistent fields directly on `*app`, no stored `ui.Element`, verify with `go tool mygo vet .` and `ui.NewTester`):

1. **`format.go`**:
   - Update `sourceLabel(key string) string`:
     - `pipe:<rest>`: skip segments matching `"mihomo"`, `"sing-box"`, `"singbox"` (case-insensitive) to extract the client name (`pipe:Sparkle\mihomo` -> `"Sparkle"`, `pipe:Hiddify\sing-box` -> `"Hiddify"`).
     - `singbox:<rest>`: return `"sing-box " + rest` (prevents collision with `tcp:<rest>` in Rank's source dropdown and clearly labels sing-box sources).
     - `tcp:<rest>`: return `rest` (unchanged!).
   - Update `TestFormat` in `main_test.go` to cover `pipe:Hiddify\sing-box` and `singbox:127.0.0.1:29091`.

2. **`main.go`**:
   - Replace `func manualKey(m collector.Manual) string { return mihomo.NewTCP(m.Addr, "").Key() }` with `collector.ManualKey(m)` (and remove unused `flowtrace/internal/mihomo` import from `main.go`!).

3. **`app.go`**:
   - Add persistent field `newKernel int` on `app` (`0` = `mihomo`, `1` = `sing-box`) for the Settings manual-add kernel segmented control.

4. **`settings.go`**:
   - Update "来源" card description:
     `"本机的 mihomo 和 sing-box 内核会被自动发现，不需要改动任何客户端的配置。"`
   - Update "手动添加" card:
     - Description: `"只开了端口的客户端、路由器或另一台电脑上的内核：选择内核类型，填好外部控制地址和密钥。"`
     - Add kernel segmented selector `segmented(c, "manual-kernel", &a.newKernel, rowHeight, "mihomo", "sing-box").Label("内核类型")` in the manual-add form (clean layout that doesn't cramp the addr/secret inputs — either in a neat row above the inputs or compactly beside them; verify layout visually/via `ui.NewTester` at 1060x740!).
     - Update `addManual()` to construct `collector.Manual{Kernel: manualKernelOf(a.newKernel), Addr: addr, Secret: a.newSecret}` and check duplicates using `collector.ManualKey(...)`!
     - Keep `removeManual(key)` using `collector.ManualKey(m) != key`.
   - Update `sourceRow()`:
     - Display kernel label + version cleanly:
       ```go
       if s.Version != "" {
           brand := s.Kernel
           if brand == "" {
               brand = collector.KernelMihomo
           }
           note(c, brand+" "+s.Version).FontSize(11).NoWrap()
       }
       ```
     - For mihomo: `"mihomo v1.19.34"`; for sing-box: `"sing-box v1.14.8"`.
   - Update "按进程统计" help text to mention it dynamically toggles `find-process-mode` on mihomo, while sing-box reports process names when its own config enables `route.find_process`.

5. **`cmd/flowtrace-collect/main.go`**:
   - Use `collector.DiscoverLocal` and `collector.OpenLocal` so the CLI audit tool also works with local sing-box, and optionally accept `-addr` + `-secret` + `-kernel` flags so it can audit a remote/tunneled sing-box or mihomo directly.

6. **UI Tests in `main_test.go`**:
   - Add a test exercising Settings page with both a `mihomo` source and a `sing-box` source in `fakeBackend`:
     - Verifies `"mihomo v1.19.34"` and `"sing-box v1.14.8"` both render (and NOT `"mihomo sing-box ..."`).
     - Verifies switching the manual-add kernel selector to `sing-box`, entering an address + secret, clicking `"添加"`, adds `collector.Manual{Kernel: "sing-box", Addr: ..., Secret: ...}` and clicking remove deletes it cleanly.

---

## 4. Verification Checklist (Must All Pass Before Completion)

1. `CGO_ENABLED=0 go test -v ./internal/singbox ./internal/mihomo ./internal/tally ./internal/collector`
2. `CGO_ENABLED=0 go test -race ./internal/singbox ./internal/collector ./internal/tally` (or without `-race` if CGO is required for `-race` on Windows — note `go test -race` requires CGO, so run `CGO_ENABLED=0 go test ./...` as primary check!)
3. `go tool mygo vet .` (MyGo UI static checks — zero warnings/errors!)
4. `CGO_ENABLED=0 go test ./...` (full suite including UI tests with `ui.NewTester`)
5. **Real Win10 `sing-box 1.14.8` Integration Test**:
   - Run `.\scripts\win10-lab.ps1 test-pkg ./internal/singbox "-test.v"` (or with `-tags=integration`) against live Docker `sing-box 1.14.8` (`127.0.0.1:29091`) and Native Windows `sing-box 1.14.8` (`127.0.0.1:28091`) on Win10!
   - Confirm real `Version()`, `Outbounds()`, `Snapshot()` (including real `processPath` -> `powershell.exe` / `curl.exe` extraction on Windows!), and local discovery (`singbox.Discover()` on Win10)!

---

## 5. Git Commit Plan (on `feat/sing-box-adapter`)

1. `docs: add sing-box kernel adapter design spec` (this document)
2. `feat(singbox): add sing-box Clash API client and Windows local discovery`
3. `feat(collector,tally): support multi-kernel sources and sing-box defaults`
4. `feat(ui): support sing-box kernel display and manual configuration in settings`
5. (Any follow-up fixes from review/integration verification)
