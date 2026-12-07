# Tier 1: Multi-Kernel UI Polish & Subscription Quota / Node Multiplier Spec

> Author: Neon 4 (Architecture & Spec)  
> Target Executor: Opus 5.5 High  
> Branch: `feat/ui-polish-and-quota`  
> Base: `master` (`e22b238`)

---

## 1. Goals & Scope

Deliver two high-value product upgrades with **zero new `go.mod` dependencies** and strict adherence to FlowTrace's calm glass aesthetic and MyGo UI rules (`.agents/skills/mygo-maintenance/SKILL.md`):

### Part A — Multi-Kernel UI Polish & System Proxy Auth-Hint Prefill
1. **Smart Process Hint in Rank (`rank.go`)**: Adapt the `"按进程统计"` hint card to the actual connected kernels instead of assuming every kernel supports mihomo's runtime `find-process-mode` toggle.
2. **Aggregate Kernel Polish in Live Flows (`live.go`)**: Adapt header counts, empty text, and busy-row rendering when only aggregate (outbound-only) kernels like `v2ray` / `xray` are connected (or mixed with mihomo/sing-box).
3. **System Proxy `401` Controller Prefill (`internal/sysproxy` + `internal/collector` + `settings.go`)**: When Windows System Proxy points to a local process (`OwnerPID`) that exposes a secret-protected Clash API (`GET /version` returns `401`/`403`) not yet added/connected in FlowTrace, detect that address (cached, zero log spam!) and offer a one-click `"填入地址"` action in Settings that pre-fills `a.newAddr`, selects the inferred kernel (`sing-box` or `mihomo`), and focuses the secret input!

### Part B — Subscription Traffic Quota & Node Multiplier Accounting
1. **New package `internal/quota`**:
   - Automatic node billing multiplier parsing from node names (`2x`, `0.5x`, `1.5X`, `[2x]`, `x3`, `×2`, `*1.5`, `2倍`, `倍率:2`, etc.) with strict guardrails against false positives (`HK 01`, `v2`, `x86`, `x64`, `x264`, `5G`, `100M`), plus user-defined manual override rules (`Pattern -> Multiplier`). Direct/Reject/Unattributed traffic always counts as `0x` against proxy quota.
   - Billing cycle calculation (`CycleSpan` handling reset days `1..31`, month-end clamping e.g. 31st -> Feb 28/29, and `resetDay == 0` for non-resetting / one-time plans).
   - Standard `Subscription-Userinfo` header parser (`upload=...; download=...; total=...; expire=...`) and read-only HTTP fetcher (`FetchUserinfo`) that **never parses or stores node configs** — only reads the response header.
   - Full `Evaluate` report: cycle dates, days left, raw proxy bytes on this PC, multiplier-adjusted billed bytes on this PC, per-node breakdown, synced server-side used & total bytes (when available), remaining quota, and linear end-of-cycle projection (once >= 6 hours elapsed in cycle).
2. **Zero-Config `proxy-providers` Subscription Info (`internal/kernel` + `internal/mihomo` + `internal/collector`)**:
   - Read mihomo's `GET /providers/proxies` for `subscriptionInfo` (`Upload`, `Download`, `Total`, `Expire`) automatically without asking the user for any subscription URL!
3. **UI Integration (`overview.go`, `settings.go`, `rank.go`, `app.go`)**:
   - **Settings**: Clean `"套餐与倍率"` card (enable switch, quota GB + reset day, optional read-only subscription URL + async `"立即同步"` button, synced provider/subscription info line, and manual multiplier override rule list with add/remove).
   - **Overview**: Sleek **套餐配额** glass card (shown whenever quota is enabled OR a mihomo provider reports `Total > 0`), displaying progress bar (proxy indigo / amber warning / danger red), this PC's billed proxy traffic (with raw proxy bytes alongside when multiplier != 1), server-side used/total (when synced), remaining quota & days left, and cycle-end projection.
   - **Rank**: When viewing by `store.DimNode` (`节点`) and quota/multiplier is active, show a compact multiplier tag (e.g. `2x`, `0.1x`) next to proxy nodes whose effective multiplier != `1.0`.

---

## 2. Detailed File-by-File Design

### Part A: Multi-Kernel UI Polish

#### 2.1 `rank.go` — Smart Process Hint
Inspect connected sources in `a.data.status` when `d.by == store.DimProcess`:
- Helper `processHintKind(status []collector.Status, tracking bool, hasRows bool) (msg string, canEnable bool)`:
  - Count connected kernels:
    - `hasMihomo`: any `s.Connected && (s.Kernel == "" || s.Kernel == collector.KernelMihomo)`
    - `hasSingBox`: any `s.Connected && s.Kernel == collector.KernelSingBox`
    - `hasAggregateOnly`: connected > 0 && every connected source has `s.Aggregate == true`
  - Rules:
    1. If `hasMihomo && !tracking` (or no connected sources and `!tracking` — preserving existing behavior when offline): return `("按进程统计尚未开启，内核不会报告连接属于哪个进程。", true)` (exact text preserved so `main_test.go:374` keeps passing!).
    2. Else if `hasAggregateOnly`: return `("当前连接的 v2ray / xray 仅提供按出站统计，不报告连接所属进程。", false)`.
    3. Else if `hasSingBox && !hasMihomo && !hasRows`: return `("sing-box 需要在自身配置中开启 route.find_process 才会报告连接所属进程。", false)`.
    4. Else (e.g. `tracking == true`, or `sing-box` with no mihomo and `hasRows == true`): return `("", false)` — show NO hint card!
- Render `processHint` only when `msg != ""`; show the `"去开启"` button only when `canEnable == true`.

#### 2.2 `live.go` — Aggregate Kernel Adaptation
- In `a.liveFlow(c)` (around lines 401–421):
  - Compute both `connected` and `listed` (`listed = listed || !st.Aggregate` across connected `a.data.status`, matching `overview.go:68-79`).
  - Header kicker & right counter:
    - If `connected && !listed`:
      - Kicker: `"实时 · 按出站统计"`
      - Right counter: if `s.active > 0` -> `fmt.Sprintf("按出站统计，%d 个出站在传输", s.active)`, else `"按出站统计"` (no more `"0 条连接，1 条在传输"`!).
    - Otherwise keep existing `"实时 · 域名 → 策略组 → 节点"` and `fmt.Sprintf("%d 条连接，%d 条在传输", s.open, s.active)`.
- In `a.liveList(c, connected)` (pass `listed` as well):
  - Card title/label: `"此刻最忙的出站"` when `connected && !listed`, else `"此刻最忙的连接"`.
  - Empty text: `"没有正在传输的出站"` when `connected && !listed`, else `"没有正在传输的连接"`.
  - Per row (`f collector.Flow`):
    - If `f.Host == "" && f.Group == "" && f.Node != ""` (an aggregate outbound flow):
      - Primary text: `displayName(store.DimNode, f.Node)`
      - Subtitle: `"按出站统计"` (no `"（未知）"` / `"（无策略组） → ..."`!).
    - Otherwise keep existing host + process + group → node rendering.

#### 2.3 System Proxy `401` Controller Auth Hint (`internal/sysproxy` + `internal/collector` + `settings.go`)
- In `internal/sysproxy/sysproxy.go`:
  - Add fields on `State`:
    ```go
    // AuthAddr is a local loopback controller address owned by OwnerPID that
    // answered 401/403 (requires a secret) and therefore could not be opened
    // automatically, together with the inferred kernel ("mihomo" or "sing-box").
    AuthAddr   string
    AuthKernel string
    ```
- In `internal/collector/collector.go`:
  - Keep a small cached probe helper `probeAuthHint(proxy sysproxy.State, connectedKeys map[string]bool) (addr, kernel string)` (runs only when `proxy.ProxyEnabled && proxy.OwnerPID != 0`, skips if any source is already connected on that PID's ports or if `processKernel(proxy.OwnerProcess) == KernelV2Ray` since v2ray gRPC has no secret):
    - Uses `sysproxy.ProcessListeners(proxy.OwnerPID)`, skips `proxy.Port` (the proxy inbound itself).
    - Caches results per `(pid, addr)` with 1-minute TTL (so no repeated probing every 5s!).
    - Sends a 300ms `GET http://<addr>/version` (no Authorization header); if HTTP status is `401` or `403` (Clash API requiring secret!), infers kernel from `proxy.OwnerProcess` (`"sing-box"` if `sing-box`/`singbox`, else `"mihomo"`), and populates `proxy.AuthAddr` & `proxy.AuthKernel` before storing `c.proxy`!
    - Note: only probe when `!alreadyAdded(addr)` (if user already added that address manually, don't nag!).
- In `settings.go` (`proxyRow`):
  - Keep `proxyRow` clean: if `p.AuthAddr != ""` and no source with that host is already connected/added:
    - Show concise note: `fmt.Sprintf("发现设了密钥的本地控制接口 %s，填入地址并输入密钥即可接入。", p.AuthAddr)`
    - Show compact button `"填入地址"` (bound to callback): sets `a.newAddr = p.AuthAddr`, sets `a.newKernel` to `sing-box` or `mihomo` matching `p.AuthKernel`, clears `a.settingsErr`, and focuses the secret text input via a persistent `a.secretInput ui.Handle` (`.Bind(&a.secretInput)` on the secret `ui.TextInput`, calling `a.secretInput.Focus(c)` — strictly following MyGo `.Bind(&handle)` rules!).

---

### Part B: Subscription Quota & Node Multiplier Accounting

#### 2.4 `internal/kernel/kernel.go` & `internal/mihomo/client.go`
- In `internal/kernel/kernel.go`:
  ```go
  // SubscriptionInfo is quota metadata reported by a kernel's proxy provider.
  type SubscriptionInfo struct {
      Provider string
      Upload   int64
      Download int64
      Total    int64
      Expire   int64 // Unix timestamp, 0 when unset
  }

  // SubscriptionReader is optionally implemented by a Source that can report
  // proxy-provider subscription quotas (such as mihomo /providers/proxies).
  type SubscriptionReader interface {
      Subscriptions(ctx context.Context) ([]SubscriptionInfo, error)
  }
  ```
- In `internal/mihomo/client.go`:
  - Compile-time check `var _ kernel.SubscriptionReader = (*Client)(nil)`.
  - Implement `Subscriptions(ctx context.Context) ([]kernel.SubscriptionInfo, error)`:
    - `GET /providers/proxies`
    - Decode:
      ```go
      var p struct {
          Providers map[string]struct {
              Name             string `json:"name"`
              SubscriptionInfo *struct {
                  Upload   int64 `json:"Upload"`
                  Download int64 `json:"Download"`
                  Total    int64 `json:"Total"`
                  Expire   int64 `json:"Expire"`
              } `json:"subscriptionInfo"`
          } `json:"providers"`
      }
      ```
    - Collect every provider where `SubscriptionInfo != nil && SubscriptionInfo.Total > 0` (using `name` if `prov.Name == ""`), sort by `Provider` name, return slice.
  - Add unit test in `internal/mihomo/client_test.go` covering `/providers/proxies` with and without `subscriptionInfo`.

#### 2.5 New Package: `internal/quota`

Files to create:
1. **`internal/quota/multiplier.go`**
   - `type Rule struct { Pattern string \`json:"pattern"\`; Multiplier float64 \`json:"multiplier"\` }`
   - `ParseMultiplier(node string) (float64, bool)`:
     - Extracts billing multiplier from node names safely.
     - Supported patterns (case-insensitive):
       1. Explicit label: `倍率[:：\s]*(\d+(?:\.\d+)?)`
       2. Number + suffix: `(?:^|[\s\[\(\{【（|_\-/·•])(\d+(?:\.\d+)?)\s*(?:x|×|倍)(?:$|[\s\]\)\}】）|_\-/·•])` (also handles `0.1x` / `2x` at start or end of string or inside `[2x]` / `(1.5X)` / `【2倍】`)
       3. Prefix + number: `(?:^|[\s\[\(\{【（|_\-/·•])(?:x|×|\*)(\d+(?:\.\d+)?)(?:$|[\s\]\)\}】）|_\-/·•])`
     - Guardrails:
       - Must NOT match `x86`, `x64`, `x264`, `x265`, `v2`, `5G`, `100M`, `HK 01`, `IEPL-02`, `0x10` (hex!).
       - Value must satisfy `val > 0 && val <= 100` (e.g. `0.01x` .. `100x`).
       - Return `(val, true)` on first valid match, else `(1.0, false)`.
   - `MultiplierOf(kind tally.Kind, node string, rules []Rule) float64`:
     - If `kind != tally.Proxy`: return `0`.
     - Iterate `rules` in order: if `strings.TrimSpace(r.Pattern) != ""` && `r.Multiplier >= 0` && `strings.Contains(strings.ToLower(node), strings.ToLower(strings.TrimSpace(r.Pattern)))` -> return `r.Multiplier`.
     - Else `m, _ := ParseMultiplier(node); return m`.
   - `FormatMultiplier(m float64) string`: clean compact formatting (`2x`, `0.5x`, `1.5x`, `0.1x`, `1x` via `strconv.FormatFloat(m, 'f', -1, 64) + "x"`).

2. **`internal/quota/subinfo.go`**
   - `type SubInfo struct`:
     ```go
     type SubInfo struct {
         Source    string    `json:"source,omitempty"`
         Upload    int64     `json:"upload,omitempty"`
         Download  int64     `json:"download,omitempty"`
         Total     int64     `json:"total,omitempty"`
         Expire    int64     `json:"expire,omitempty"`
         UpdatedAt time.Time `json:"updatedAt,omitempty"`
     }
     ```
   - `func (s SubInfo) Used() int64 { return s.Upload + s.Download }`
   - `func (s SubInfo) Valid() bool { return s.Total > 0 }`
   - `ParseUserinfo(header string) (SubInfo, bool)`:
     - Splits by `;`, parses `key=value` pairs (case-insensitive keys: `upload`, `download`, `total`, `expire`), tolerating whitespace and decimal values (e.g. `1234.0` or scientific notation -> `int64` via `strconv.ParseInt` fallback `strconv.ParseFloat`).
     - Valid if at least one of `total`, `upload`, `download` was parsed and `total > 0` (or `upload+download > 0`).
   - `FetchUserinfo(ctx context.Context, rawURL string) (SubInfo, error)`:
     - Validates `http://` or `https://` scheme.
     - Dedicated `http.Client` with 15s timeout (respects OS/env proxy automatically via `http.ProxyFromEnvironment`? Better: uses default `http.Transport` clone with 10s dial timeout; note user may be on TUN or system proxy).
     - Sends `GET` (or `HEAD` first, fallback to `GET` when `Subscription-Userinfo` missing on `HEAD` — actually `HEAD` first, if `Subscription-Userinfo` header is present return immediately without body; otherwise `GET` and **close `resp.Body` immediately after reading headers without reading or storing body**!).
     - Uses `User-Agent: clash.meta` (widely recognized by SSPanel/V2Board/Xboard panels to emit `Subscription-Userinfo`).
     - Returns `SubInfo{Source: "subscription", ..., UpdatedAt: time.Now()}` or clear error if header absent / HTTP error.

3. **`internal/quota/quota.go`**
   - `const SettingKey = "quota"`
   - `type Config struct`:
     ```go
     type Config struct {
         Enabled     bool      `json:"enabled,omitempty"`
         TotalBytes  int64     `json:"totalBytes,omitempty"`  // manual plan quota (bytes), 0 = use SubInfo.Total
         ResetDay    int       `json:"resetDay,omitempty"`    // 1..31; 0 = calendar month (1st) when manual, or no reset if one-time
         NoReset     bool      `json:"noReset,omitempty"`     // true = lifetime/one-time quota (count from first record / SubInfo)
         SubURL      string    `json:"subURL,omitempty"`      // optional read-only subscription URL
         CachedSub   SubInfo   `json:"cachedSub,omitempty"`   // last synced Subscription-Userinfo from SubURL
         Rules       []Rule    `json:"rules,omitempty"`       // manual multiplier overrides
     }
     ```
   - `CycleSpan(now time.Time, resetDay int) (from, to time.Time)`:
     - Normalizes `resetDay`: if `resetDay <= 0`, treat as `1` (calendar month).
     - Clamps day to month length (`daysInMonth(y, m)`), so `resetDay = 31` in February becomes Feb 28 (or 29 in leap year) at `00:00:00` local time.
     - If `now` is on or after this month's reset midnight -> `[thisMonthReset, nextMonthReset)`.
     - Else -> `[prevMonthReset, thisMonthReset)`.
   - `type NodeUsage struct { Node string; Bytes int64 }`
   - `type NodeBilled struct { Node string; RawBytes int64; Multiplier float64; BilledBytes int64 }`
   - `type Report struct`:
     ```go
     type Report struct {
         Active         bool         // true when user enabled quota OR provider SubInfo has Total > 0
         From, To       time.Time    // current billing cycle (zero if NoReset)
         DaysLeft       int          // days until To (0 if NoReset)
         TotalBytes     int64        // effective quota total (Config.TotalBytes if > 0, else Sub.Total)
         RawProxyBytes  int64        // raw proxy traffic on this PC during cycle
         BilledBytes    int64        // multiplier-adjusted proxy traffic on this PC during cycle
         HasMultipliers bool         // true if any proxy node had multiplier != 1.0
         Sub            SubInfo      // best available SubInfo (mihomo provider or CachedSub)
         EffectiveUsed  int64        // Sub.Used() when Sub.Valid() && Sub.Used() > BilledBytes, else BilledBytes
         Remaining      int64        // max(0, TotalBytes - EffectiveUsed)
         Ratio          float64      // EffectiveUsed / TotalBytes (0 when TotalBytes == 0)
         ProjectedBytes int64        // linear forecast to end of cycle (0 if elapsed < 6h or NoReset)
         OverrunLikely  bool         // ProjectedBytes > TotalBytes && TotalBytes > 0
         TopNodes       []NodeBilled // sorted by BilledBytes desc
     }
     ```
   - `Evaluate(cfg Config, providerSubs []kernel.SubscriptionInfo, nodes []NodeUsage, now time.Time) Report`:
     - Picks `Sub`: if `cfg.CachedSub.Valid()` and `cfg.SubURL != ""` use `cfg.CachedSub`; else if `len(providerSubs) > 0` pick the first (or summed if multiple? Pick primary / sum if multiple providers with `Total > 0` — picking the largest `Total` or summing cleanly; picking the one with largest `Total` and setting `Source = provider` is cleanest and unambiguous!).
     - `Active = cfg.Enabled || (Sub.Valid() && Sub.Total > 0)` (Wait: if user explicitly disables quota? Keep `cfg.Enabled` controlling manual/UI display, OR auto-show when `providerSubs` has `Total > 0` unless user explicitly turned it off — simplest and least surprising: `Active = cfg.Enabled || len(providerSubs) > 0 && bestProvider.Total > 0`, and in Settings the toggle controls `cfg.Enabled`!).
     - Computes `RawProxyBytes`, `BilledBytes`, `TopNodes`, `EffectiveUsed`, `Remaining`, `Ratio`, `ProjectedBytes`, `OverrunLikely`.

4. **`internal/quota/quota_test.go`**
   - Comprehensive unit tests:
     - `ParseMultiplier`: 20+ cases (`"香港 01 [2x]"`, `"日本 0.5X"`, `"美国 x3"`, `"新加坡 *1.5"`, `"台湾 ×0.1"`, `"香港 2倍"`, `"香港 倍率:1.5"`, `"HK 01"`, `"v2ray"`, `"node-x64"`, `"server-x86"`, `"5G-HK"`, `"100Mbps"`, `"0x10"`, `""`, `"0x"`, `"999x"`).
     - `MultiplierOf`: manual rule priority, case-insensitive match, `Direct`/`Reject`/`Unattributed` always return `0`.
     - `ParseUserinfo`: standard SSPanel/V2Board headers, missing fields, float values, invalid strings.
     - `FetchUserinfo`: `httptest.NewServer` testing `HEAD` success, `HEAD` 405 -> `GET` fallback (verifying body is NOT read/saved!), missing header error, invalid URL error.
     - `CycleSpan`: resetDay 1, 15, 31 in Feb (non-leap & leap year), before vs after resetDay.
     - `Evaluate`: billed vs raw math, provider vs cached sub selection, projection before 6h (=0) vs after 6h, `OverrunLikely`, `NoReset` mode.

#### 2.6 `internal/collector/collector.go` Integration
- Periodically refresh `SubscriptionReader` on connected workers (every 1200 ticks alongside `outbounds`, ~10 minutes, and on first connect tick 0) and store `w.subs []kernel.SubscriptionInfo`.
- Export `func (c *Collector) Subscriptions() []kernel.SubscriptionInfo` (flattened across connected workers, sorted by provider name).
- Also run `probeAuthHint` during `sync()` so `c.proxy.AuthAddr` and `c.proxy.AuthKernel` are populated when a secret-protected local Clash API owns the Windows System Proxy!

#### 2.7 App & UI Integration (`app.go`, `overview.go`, `settings.go`, `rank.go`, `main_test.go`)
1. **`app.go`**:
   - Add `Subscriptions() []kernel.SubscriptionInfo` to `backend` interface.
   - Load `quota.Config` from `st.Setting(quota.SettingKey)` in `newApp`; store `quotaCfg quota.Config` and persistent UI form fields on `app` (`quotaTotalGB string`, `quotaResetDay string`, `quotaSubURL string`, `quotaRulePat string`, `quotaRuleMult string`, `quotaSyncing bool`, `quotaSyncErr string`, `secretInput ui.Handle`).
   - Add `quotaReport quota.Report` to `overviewData` (and `quotaCfg` / `providerSubs` to `data` / `request`):
     - In `request.overview()`: when `r.quota.Enabled || len(subs) > 0`, compute cycle span via `quota.CycleSpan(now, r.quota.ResetDay)` (or full span if `NoReset`), query `r.st.Top(store.Filter{From: from, To: to, Kinds: []tally.Kind{tally.Proxy}}, store.DimNode, 0)`, convert to `[]quota.NodeUsage`, and call `quota.Evaluate(...)`!
   - Include `quotaCfg` revision/fingerprint in `a.question()` so editing quota settings immediately refreshes Overview & Rank!
2. **`overview.go`**:
   - Right after the 3-card row (`todayCard`, `monthCard`, `ringCard`) — or right above `clockCard`/`domainsCard` — render `a.quotaCard(c)` when `d.ov.quota.Active`:
     - Clean glass card matching FlowTrace's visual grammar:
       - Header row: kicker `"套餐配额"` + right-side cycle label (e.g. `"本周期剩 12 天 · 12/15 重置"` or `"一次性套餐"`) + optional expire date if `Sub.Expire > 0`.
       - Main figures: large billed/used figure vs total (`"已折算 48.2 GB / 200 GB"` or `"服务端已用 112 GB / 200 GB"` when synced), plus compact secondary fact comparing本机折算 vs 原始代理流量 (e.g. `"本机代理 31.0 GB → 折算 48.2 GB"` when `HasMultipliers`, and `"本机占比 43%"` when `Sub.Valid() && Sub.Used() > 0`).
       - Sleek horizontal progress capsule (height 8, radius 4): proxy indigo normally, amber above 80%, danger red when >= 100% or `OverrunLikely`.
       - Projection footer (when `ProjectedBytes > 0`): `"按当前速率预计周期末约 185 GB"` (or red warning `"预计超额：约 235 GB"` when `OverrunLikely`).
3. **`settings.go`**:
   - Add `"套餐与倍率"` card (between `"选项"` and `"数据"`):
     - Toggle `option(c, "启用套餐配额与倍率折算", ...)`
     - Row for `"套餐总量 (GB)"` + `"每月重置日 (1-31，0 为不重置)"` + `"保存"` button (validates cleanly, shows error in `a.quotaSyncErr` if invalid).
     - Row for `"订阅链接（可选，仅读流量头）"` + `"同步"` button (runs `quota.FetchUserinfo` in background goroutine, publishes back via `a.update(...)` — strictly off UI thread per MyGo rules!).
     - Compact status line showing synced info (from mihomo `proxy-providers` or `CachedSub`), if available.
     - Compact multiplier override rule editor: `"关键词"` + `"倍率"` + `"添加"` button, listing current `cfg.Rules` with trash remove buttons, plus note `"节点名中的 2x、0.5x、x3、2倍 会自动识别，此处仅用于覆盖未标注或特殊节点。"`
   - In `proxyRow`: show `"填入地址"` button when `p.AuthAddr != ""` and not yet added/connected; clicking it sets `a.newAddr`, `a.newKernel`, and calls `a.secretInput.Focus(c)`.
   - Bind `.Bind(&a.secretInput)` on the secret `ui.TextInput`.
4. **`rank.go`**:
   - Implement the smart `processHintKind` logic in `ranking()`.
   - When `d.by == store.DimNode` and `a.quotaCfg.Enabled` (or any row has parsed multiplier != 1.0): in `rowsTable` / node name display, append a subtle muted multiplier tag (e.g. `2x`, `0.1x`) when `row.Kind == tally.Proxy` and `mult != 1.0` (keep table layout clean and aligned!).
5. **`main_test.go`**:
   - Implement `Subscriptions() []kernel.SubscriptionInfo` on `fakeBackend`.
   - Add `ui.NewTester` tests covering:
     1. Smart `processHint` in Rank: mihomo (shows `"去开启"`), sing-box without rows (shows sing-box note, no `"去开启"`), sing-box with rows (no hint), v2ray/xray only (shows v2ray note, no `"去开启"`).
     2. Live Flows page (`pageFlow`, `flowLive`) with aggregate-only `xray` source (verifies `"按出站统计"` and no `"0 条连接"` / no `"（未知）"`).
     3. Settings `proxyRow` with `AuthAddr: "127.0.0.1:28091"`, `AuthKernel: "sing-box"`: clicking `"填入地址"` populates `a.newAddr == "127.0.0.1:28091"` and `a.manualKernel() == collector.KernelSingBox`!
     4. Quota card on Overview (with node multipliers e.g. `"香港 01 [2x]"` and `"美国 02 [0.5x]"`) + Settings `"套餐与倍率"` card save/rule add/remove!

---

## 3. Verification Checklist

1. `CGO_ENABLED=0 go test -v ./internal/quota ./internal/mihomo ./internal/sysproxy ./internal/collector`
2. `go test -race -count=1 ./internal/quota ./internal/mihomo ./internal/sysproxy ./internal/singbox ./internal/v2ray ./internal/collector ./internal/tally`
3. `go tool mygo vet .`
4. `CGO_ENABLED=0 go test -count=1 ./...`
5. `CGO_ENABLED=0 go build ./...`
6. `git diff go.mod go.sum` is empty (zero new dependencies).
7. **Coordinator (Neon 4) Win10 Real-Machine Verification**:
   - Start native `sing-box.exe` (which has `secret: "flowtally-test"` on `:28091` and proxy on `:28191`), switch Win10 System Proxy to `sing-box` (`sysproxy use sing-box`), and verify `collector` detects `AuthAddr == "127.0.0.1:28091"`, `AuthKernel == "sing-box"`!
   - Restore Win10 system proxy and stop native kernels cleanly!
