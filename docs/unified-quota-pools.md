# Unified Subscription Auto-Discovery, System-Proxy Sync, Multi-Pool Quotas & Mid-Cycle Calibration

## Goal

Replace the single-plan / mihomo-provider-only quota model with a **universal, vendor-agnostic** quota system that works cleanly for every type of proxy user without custom per-panel hacks:

1. **Zero-config local client subscription auto-discovery** (ordinary airport users need zero manual input).
2. **System-proxy-aware subscription sync** (fixes Windows proxy bypass in `FetchUserinfo` and gives clear diagnostics).
3. **Unified Multi-Pool Quotas** (one or more independent traffic pools, each with its own node matcher, quota total, reset day, optional `Subscription-Userinfo` URL, and optional calibration baseline).
4. **Universal Mid-Cycle Calibration Baseline** (accurate remaining quota even when FlowTrace starts mid-cycle or when a subscription omits `Subscription-Userinfo`, with zero hourly-bucket drift and automatic expiration on cycle reset).

Constraints:
- **Zero new `go.mod` dependencies** (stdlib + existing deps only).
- **Read-only privacy guarantee**: never modify external client files; never persist, display, or log subscription URLs/tokens discovered from local clients; only read standard numeric `upload`/`download`/`total`/`expire` fields and non-secret profile display names.
- **100% backward compatibility** with existing persisted `quota` JSON settings and existing `quota.Evaluate` callers/tests.
- **Strict test isolation**: tests must never read the host developer's real `%APPDATA%` files.

---

## 1. Local Client Subscription Auto-Discovery (`internal/quota/clientsub.go`)

### What it reads (read-only, size-capped at 2 MiB per file)
Scan standard local profile metadata files under `os.UserConfigDir()` (with an internal helper `discoverClientSubsIn(configDir string)` for hermetic unit tests):

1. **Sparkle**: `<configDir>/sparkle/profile.yaml`
2. **Mihomo Party**: `<configDir>/mihomo-party/profile.yaml`
3. **Clash Verge Rev**: `<configDir>/io.github.clash-verge-rev.clash-verge-rev/profiles.yaml`
4. **Clash Nyanpasu**: `<configDir>/clash-nyanpasu/profiles.yaml`
5. **FlClash**: `<configDir>/com.follow.clash/config.json`

### Parsing rules (zero external YAML dependency)
- **YAML (`profile.yaml` / `profiles.yaml`)**:
  - Implement a small, indentation-aware parser handling CRLF/LF, single/double-quoted values, comments (`#`), flow mappings (`extra: { upload: 1, download: 2, total: 3, expire: 4 }`), and block mappings under `extra:`.
  - Read top-level `current` (string ID/UID) and `items` list entries: `id` / `uid`, `name`, `type`, and `extra` (`upload`, `download`, `total`, `expire`, parsed via existing `userinfoNumber`).
  - Select the **currently active** profile matching `current` (`id == current || uid == current`). If `current` is empty, only fall back when exactly one item has a valid `extra` (`total > 0 || upload+download > 0`).
  - Never read or return the item's `url` field.
- **JSON (`config.json` for FlClash)**:
  - Use `encoding/json` to read `currentProfileId` and `profiles[]` (`id`, `label`, `subscriptionInfo: { upload, download, total, expire }`).
  - Select the active profile matching `currentProfileId` (same single-item fallback if empty).
- **Output**:
  - Return `[]kernel.SubscriptionInfo` where `Provider` is `"<ClientName> · <ProfileName>"` (or `"<ClientName>"` if profile name is empty), deduplicated cleanly.
  - Skip any entry with `Total <= 0 && Upload+Download <= 0`.

### Collector integration (`internal/collector/collector.go`, `main.go`)
- Add `ClientSubs func() []kernel.SubscriptionInfo` to `collector.Options`.
- When `opt.ClientSubs != nil`, `Collector` refreshes client subs periodically (on startup and every ~30s during the sync loop, caching file results cleanly in `c.clientSubs` protected by `c.mu`).
- `Collector.Subscriptions()` merges kernel `/providers/proxies` entries with `c.clientSubs` (kernel provider entries first; skip duplicates by provider name or identical `(Upload, Download, Total, Expire)` tuple so if both a kernel provider and a client metadata file report the exact same subscription, it appears only once).
- Wire `ClientSubs: quota.DiscoverClientSubs` in `main.go` (and leave nil in unit test helpers unless explicitly tested so tests remain 100% hermetic!).

---

## 2. System-Proxy-Aware Subscription Fetch (`internal/quota/subinfo.go`, `quota.go`)

- Keep existing `FetchUserinfo(ctx, rawURL)` signature intact (delegates to `FetchUserinfoVia(ctx, rawURL, "")`).
- Add `FetchUserinfoVia(ctx context.Context, rawURL, proxyServer string) (SubInfo, error)`:
  - Normalize `proxyServer`: if non-empty (e.g. `"127.0.0.1:7890"` or `"http://127.0.0.1:7890"`), parse into a proxy `*url.URL` (prepending `"http://"` when no scheme is present).
  - Build a clean attempt sequence:
    1. If a valid `proxyURL` was supplied, attempt fetch via `http.ProxyURL(proxyURL)` first.
    2. If that fails with a network/transport error (not `ErrNoUserinfo` and not `ErrBadURL` and `ctx.Err() == nil`), fall back to direct (`http.ProxyFromEnvironment`).
  - Within each transport attempt: try `HEAD` then `GET` (closing `resp.Body` immediately without reading node payload). Proceed from `HEAD` to `GET` whenever `HEAD` does not return valid `Subscription-Userinfo` (including HTTP 400/403/405/501) as long as the server was reachable.
  - Keep strict token hygiene: never include `rawURL` or query tokens in returned errors.
- In `quota.go` (`syncQuota` / pool sync): read `p := a.col.Proxy()`; when `p.ProxyEnabled && p.ProxyServer != ""`, pass `p.ProxyServer` to `FetchUserinfoVia`.
- Improve `syncError(err)` messages in `quota.go`: clearly distinguish invalid URL, timeout, unreachable/proxy error, HTTP status code, and missing `Subscription-Userinfo` header (suggesting manual total + calibration baseline).

---

## 3. Unified Multi-Pool Quotas & Mid-Cycle Calibration (`internal/quota/quota.go`)

### Data model (backward compatible)
Add `Baseline` and `Pool` types to `internal/quota`:

```go
// Baseline is a mid-cycle calibration point recorded at RecordedAt.
// LocalAtBaseline captures this machine's billed bytes for the pool at
// RecordedAt, so future usage inside the same billing cycle is exact:
//   calibrated = UsedBytes + max(billedNow - LocalAtBaseline, 0)
// Once the cycle rolls past RecordedAt, the baseline expires automatically.
type Baseline struct {
	UsedBytes       int64     `json:"usedBytes,omitempty"`
	LocalAtBaseline int64     `json:"localAtBaseline,omitempty"`
	RecordedAt      time.Time `json:"recordedAt,omitzero"`
}

// Pool is one independent traffic quota pool.
// Match is a comma/semicolon/newline-separated list of case-insensitive
// substrings matched against proxy node names; empty Match matches all proxy nodes.
type Pool struct {
	ID         string   `json:"id,omitempty"`
	Name       string   `json:"name,omitempty"`
	Match      string   `json:"match,omitempty"`
	TotalBytes int64    `json:"totalBytes,omitempty"`
	ResetDay   int      `json:"resetDay,omitempty"`
	NoReset    bool     `json:"noReset,omitempty"`
	SubURL     string   `json:"subURL,omitempty"`
	CachedSub  SubInfo  `json:"cachedSub,omitzero"`
	Baseline   Baseline `json:"baseline,omitzero"`
}
```

Extend `quota.Config`:
- Keep all existing fields (`Enabled`, `TotalBytes`, `ResetDay`, `NoReset`, `SubURL`, `CachedSub`, `Rules`) unchanged so existing saved configs deserialize identically.
- Add:
  - `Baseline Baseline` (calibration for the default single-plan mode when `len(Pools) == 0`)
  - `Pools []Pool` (explicit multi-pool list; when `len(Pools) > 0`, these pools are evaluated independently)
- Add helper `MatchNode(pattern, node string) bool`:
  - Empty/whitespace `pattern` returns `true` (matches all proxy nodes).
  - Split on `,`, `，`, `;`, `\n`; trim each token; return `true` if `node` contains any non-empty token case-insensitively.

### Evaluation semantics
- Add fields to `quota.Report`:
  - `PoolID string`, `Name string`, `Match string`
  - `Calibrated bool` (true when an active `Baseline` contributed to `EffectiveUsed`)
  - `BaselineAt time.Time` (when `Calibrated` is true)
- Keep `Evaluate(cfg Config, providerSubs []kernel.SubscriptionInfo, nodes []NodeUsage, now time.Time) Report` backward compatible AND honor `cfg.Baseline`:
  - Determine cycle `[from, to)` (unless `NoReset`).
  - Check if `cfg.Baseline` is active: `cfg.Baseline.UsedBytes > 0 && !cfg.Baseline.RecordedAt.IsZero()` AND (`cfg.NoReset || (!cfg.Baseline.RecordedAt.Before(from) && cfg.Baseline.RecordedAt.Before(to))`).
  - If active and no valid server-side `r.Sub` supersedes it (`!r.Sub.Valid()`):
    - `delta := max(r.BilledBytes - cfg.Baseline.LocalAtBaseline, 0)`
    - `r.EffectiveUsed = cfg.Baseline.UsedBytes + delta`
    - `r.Calibrated = true`, `r.BaselineAt = cfg.Baseline.RecordedAt`
    - Recompute `Remaining`, `Ratio`, `ProjectedBytes`, `OverrunLikely` from `EffectiveUsed`.
    - Note on projection with calibration: since `EffectiveUsed` reflects total cycle usage since cycle start `from`, linear projection over `elapsed = now.Sub(from)` is valid even if FlowTrace itself was installed mid-cycle! (Guard `elapsed >= projectAfter` as before.)
- Add `EvaluatePool(pool Pool, rules []Rule, providerSubs []kernel.SubscriptionInfo, nodes []NodeUsage, now time.Time) Report`:
  - Filters `nodes` using `MatchNode(pool.Match, n.Node)`.
  - If `pool.Match == ""`, can attach matching `providerSubs` (largest valid provider sub if `pool.SubURL` has no cached sub); if `pool.Match != ""`, only attaches a provider sub whose `Provider` name matches `pool.Match` (or uses `pool.CachedSub` when `pool.SubURL` is set) so two separate VPS pools don't accidentally inherit an unrelated airport's provider sub!
  - Applies `pool.Baseline` using the exact same cycle-scoped formula.
  - Marks `r.Active = true` when `cfg.Enabled` (or `r.Sub.Valid()`).
- Add `EvaluateAll(cfg Config, providerSubs []kernel.SubscriptionInfo, nodesForCycle func(resetDay int, noReset bool) []NodeUsage, now time.Time) []Report`:
  - If `len(cfg.Pools) > 0`:
    - If `!cfg.Enabled`, return `nil` unless `providerSubs` exist (in which case still surface auto-discovered provider subs if any pool or auto-sub is active; specifically: if `cfg.Enabled`, evaluate every pool in `cfg.Pools`; if `!cfg.Enabled && len(providerSubs) > 0`, return auto-discovered provider reports).
  - If `len(cfg.Pools) == 0`:
    - Evaluate the single legacy/default plan via `Evaluate(...)`; if `!r.Active`, return `nil`; otherwise return `[]Report{r}`.
  - Note: for efficiency, `request.plan` in `quota.go` caches `store.Top` results per unique `(resetDay, noReset)` key so multiple pools sharing the same reset day execute only **one** SQLite query!

---

## 4. UI Integration (`overview.go`, `settings.go`, `quota.go`, `app.go`)

### Overview (`overview.go`)
- Store `quotas []quota.Report` (and keep `quota quota.Report` populated with `quotas[0]` when non-empty for clean backward compatibility with tests/callers).
- When `len(d.ov.quotas) == 1`: render the full-width `quotaCard(c, &d.ov.quotas[0])` just like today.
- When `len(d.ov.quotas) > 1`: render clean, aligned quota cards (2 per row on the 12-column grid — `Grow(1).Basis(0)` pairs, last odd card full-width — or stacked cleanly if narrow) with each card titled `"套餐配额 · " + q.Name` (or `"套餐配额"` when unnamed).
- Show calibration status clearly in `quotaUsedName` / `quotaFacts`:
  - When `q.Calibrated`: label `"已校准"` + facts show `"剩余 … · 校准于 12/8 14:20 · 本机增量 …"` (and do NOT suppress projection with `"本周期自 X/Y 起才有记录"` because calibration already provides full-cycle usage!).
  - When auto-discovered from a local client (e.g. `Sparkle · xxx`): show `"来自客户端 Sparkle · xxx"` clearly in `subSource`.

### Settings (`settings.go`, `quota.go`, `app.go`)
Keep the settings page crisp, uncluttered, and faithful to FlowTrace's existing minimal aesthetic (and ensure all narrow `860px` layout tests pass!):
1. **Auto-discovered subscriptions banner** (inside the「套餐与倍率」card):
   - When `a.data.subs` has auto-discovered entries (from mihomo providers or local clients like Sparkle / Clash Verge Rev / Mihomo Party / FlClash), display them cleanly (`自动发现订阅：已用 X / Y，到期日（来自 Sparkle · …）`) so users immediately see zero-config discovery working!
2. **Primary plan / Pool selector & management**:
   - Keep the existing top-level fields (`套餐总量`, `每月重置日`, `保存`, `订阅链接`, `同步`) working identically when managing the default single plan (preserving all existing UI labels and `main_test.go` test assertions!).
   - Add a **「当前已用校准 (GB)」** row right below the plan summary (with `"校准"` button and `"清除"` button when calibrated):
     - User types current used GB (e.g. `120.5`), clicks `"校准"` → immediately snapshots current local billed bytes for the active cycle into `Baseline{UsedBytes, LocalAtBaseline, RecordedAt: now}` and saves!
     - Shows clear helper text: e.g. `"已于 12/8 14:25 校准为 120.5 GB（跨过下个重置日自动清零）"` or `"套餐不是从今天开始或订阅不含流量头时，可在此填一次当前已用 GB 作为校准基线。"`.
   - Add a compact **「多流量池」** section inside「套餐与倍率」:
     - Allows adding named pools (`池名称`, `节点关键词`, e.g. `ZGO` + `zgo`, `RN` + `rn`), switching the active editor target via a clean pill/tab row (`默认/池 1`, `池 2`, `+ 新增流量池`), and removing extra pools (with trash icon).
     - When there is only 0 extra pools (the default single-plan mode), all existing fields & labels match the original UI 100% — zero cognitive overhead for single-airport users, and full multi-pool power one click away for multi-provider users!
   - Keep **「节点倍率」** section intact and shared across all pools.

---

## 5. Verification Plan

1. Unit tests in `internal/quota`:
   - `clientsub_test.go`: Sparkle / Mihomo Party `profile.yaml` (block & flow `extra`, quoted names, missing `current`, multiple profiles selecting only active `current`, corrupt/oversized files, zero URL leakage); Clash Verge Rev / Nyanpasu `profiles.yaml`; FlClash `config.json`; empty/non-existent dirs.
   - `subinfo_test.go`: `FetchUserinfoVia` routing through a local mock HTTP proxy, falling back to direct when proxy is unreachable, `HEAD` 405 -> `GET` fallback, token redaction in error strings.
   - `quota_test.go`: `MatchNode`, mid-cycle `Baseline` calibration exact delta math (`LocalAtBaseline`), automatic baseline expiry across cycle reset boundary, `NoReset` baseline persistence, `EvaluateAll` multi-pool isolation (different reset days, separate matchers, provider sub matching, backward compatibility with legacy single-plan config).
2. Collector tests in `internal/collector`:
   - Client sub merging & deduplication with kernel provider subs; zero leakage when `ClientSubs == nil`.
3. UI & integration tests in root package (`main_test.go` / new `quota_pool_test.go`):
   - Calibration flow (mid-cycle calibration, subsequent traffic delta, clear calibration).
   - Multi-pool creation, editing, per-pool node matching, overview rendering multiple pool cards, deletion, and narrow `860px` layout check.
   - Auto-discovered client subscription showing automatically in Overview & Settings without manual config.
4. Full repo checks:
   - `go tool mygo vet .`
   - `CGO_ENABLED=0 go test -race -count=1 ./...`
   - `CGO_ENABLED=0 go build ./...`
   - Confirm `go.mod` / `go.sum` are completely untouched.
