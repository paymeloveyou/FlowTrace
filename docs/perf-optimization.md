# FlowTrace Full-Project Performance & Memory Optimization Spec

> Author: Neon 4 (Profiling & Architecture)  
> Target Executor: Opus 5.5 Extra High (`effort: xhigh`)  
> Branch: `feat/perf-optimize` (stacked on `feat/ui-polish-and-quota`)  
> Hardware Baseline: 13th Gen Intel Core i5-13600K, Windows x64, `CGO_ENABLED=0`, Go 1.27.3

---

## 1. Measured Baseline (Before Optimization)

Measured via `CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=500ms ./internal/store ./internal/mihomo ./internal/singbox ./internal/tally ./internal/quota` (with a realistic 30-day, 50,400-row SQLite ledger and 500-connection `/connections` JSON snapshots):

| Benchmark | Baseline Latency | Baseline Memory | Baseline Allocs | Primary Root Cause |
| :--- | ---: | ---: | ---: | :--- |
| `store/Span` | **1,926,810 ns (1.93 ms)** | 18,984 B | 397 | Full scan of `traffic` (`SELECT MIN(bucket)` skips PK prefix `res`) + no cache |
| `store/Sources` | **2,006,697 ns (2.01 ms)** | 19,044 B | 400 | `SELECT DISTINCT source FROM traffic` full scan on every UI refresh |
| `store/TotalsToday` | **219,150 ns (0.22 ms)** | 1,240 B | 29 | Uncached SQLite scan + `tooltips()` calls every 5s even when idle |
| `store/Totals30d` | **13,659,136 ns (13.66 ms)** | 32,200 B | 673 | Scans 50,400 hourly rows instead of pre-aggregated daily totals |
| `store/TopDomain30d` | **31,693,762 ns (31.69 ms)** | 96,937 B | 1,899 | Scans 50,400 hourly rows + 2× SQLite `JOIN names` + string scans |
| `store/TopNode30d` | **22,189,185 ns (22.19 ms)** | 49,328 B | 989 | Scans 50,400 hourly rows + SQLite `JOIN names` |
| `store/SeriesOf60Domains30d` | **47,412,358 ns (47.41 ms)** | **2,482,573 B** | **129,510** | `JOIN names` + `n.name IN (60 strings)` + `time.Unix().In().Date()` per row |
| `store/LinksGroupNode30d` | **41,995,854 ns (41.99 ms)** | 89,952 B | 1,800 | 3× SQLite `JOIN names` (duplicate join on `node`) on 50,400 rows |
| `store/Write200` | **274,620 ns (0.27 ms)** | 58,129 B | 723 | Per-Write `tx.Prepare`, temp maps |
| `mihomo/Snapshot500` | **2,395,564 ns (2.40 ms)** | **903,350 B** | **4,397** | `encoding/json` reflection, fresh buffers, repeated string allocs (runs 2×/sec!) |
| `singbox/Snapshot500` | **2,193,063 ns (2.19 ms)** | **930,382 B** | **3,551** | Same `encoding/json` reflection + per-poll string/slice allocs |
| `tally/TrackerApply500` | **76,759 ns (76.8 µs)** | 18,742 B | 234 | Repeated `DomainOf`/`HostOf` + `publicsuffix` on churned conns |
| `quota/MultiplierOf` | **183.3 ns** | 8 B | 1 | `strings.ToLower(node)` allocates on every call |

---

## 2. Target Optimization Architecture (Zero New `go.mod` Dependencies)

Every optimization below MUST preserve 100% behavioral compatibility, SQLite schema backwards compatibility with existing user databases, and pass `go test -race` + `go tool mygo vet .` + `CGO_ENABLED=0 go test ./...`.

---

### Optimization 1: `internal/store` — 100x+ Query Speedup & Memory Shrinkage (Biggest Win!)

#### 1.1 Bidirectional In-Memory Name Table (`nameToID` + `idToName`)
- Currently `Store` only caches `names map[string]int64` on write, leaving reads to perform 1–3 SQLite `JOIN names` lookups per row AND correlated subqueries `COALESCE((SELECT id FROM names WHERE name = ?), -1)`!
- **Design**:
  - Maintain a thread-safe (protected by `nameMu sync.RWMutex`) bidirectional cache:
    - `nameToID map[string]int64`
    - `idToName []string` (slice indexed by `id` when dense, or `idToName map[int64]string` fallback if `id >= cap` — actually a dense `[]string` up to e.g. `1<<20` plus map fallback is O(1) with zero hashing!).
  - Preload `SELECT id, name FROM names` once in `Open()` (for typical databases of 1,000–20,000 names this takes ~2 ms and uses < 500 KB, eliminating **every** `JOIN names` and **every** `INSERT ... ON CONFLICT` for known names!).
  - On `Write()`, update both `nameToID` and `idToName` (rolling back both on transaction failure).
  - Add helper `resolveID(name string) (int64, bool)` and `nameOf(id int64) string`:
    - **In `Filter.sql()`**: replace `COALESCE((SELECT id FROM names WHERE name = ?), -1)` with direct integer ID binding `t.<col> = ?`! If ANY `Where[dim]` name is not in `nameToID`, return `impossible = true` and short-circuit the query immediately with empty results (0 SQL executed!).
    - **In `Top()`**: query ONLY integer IDs (`SELECT t.<col>, t.node, SUM(t.upload), SUM(t.download), SUM(t.conns), SUM(CASE WHEN t.kind = 0 ...) FROM traffic t WHERE ... GROUP BY t.<col>, t.node`) — **ZERO `JOIN names`**, resolve IDs to strings in Go via `idToName`! (Even faster: accumulate in Go keyed by `int64` ID, convert to `string` only once per distinct key!)
    - **In `SeriesOf()`**: resolve `names []string` to `[]int64` IDs in Go (skip any unknown names; if 0 known IDs, return zeroed map with 0 SQL!). Query `SELECT t.<col>, t.bucket, SUM(t.upload) + SUM(t.download) FROM traffic t WHERE ... AND t.<col> IN (?,?,...) GROUP BY t.<col>, t.bucket` — **ZERO `JOIN names`**!
    - **In `Links()`**: query ONLY integer IDs (`SELECT t.<a>, t.<b>, t.node, SUM(...) FROM traffic t WHERE ... GROUP BY ...`) — **ZERO `JOIN names`** (eliminating 3 SQLite joins per row!), accumulate keyed by `[2]int64`, resolve names once per distinct link!

#### 1.2 Zero-Allocation Bucket-to-Step Lookup in `Series` & `SeriesOf`
- Currently `SeriesOf` calls `st.index[st.start(time.Unix(bucket, 0).In(st.loc)).Unix()]` on EVERY scanned row — allocating `time.Time` / calendar conversions and hitting a Go map **129,510 times** in a single `SeriesOf60Domains30d` call!
- **Design**:
  - In `stepsOf(f, hourly)`: build a sorted slice `bounds []int64` of length `len(starts)+1` where `bounds[i] = starts[i].Unix()` and `bounds[len(starts)] = end.Unix()`.
  - Replace map + `time.Unix().In().Date()` lookup with a tiny inline binary search `stepIndex(bounds []int64, bucket int64) (int, bool)` (`sort.Search` / 6-line binary search): **0 allocations, ~5 ns per row** (and fast-path check for hourly uniform steps: `(bucket - bounds[0]) / 3600` when `bounds` is uniform 3600s!).
  - This alone eliminates >95% of allocations in `SeriesOf`!

#### 1.3 Materialized `day_totals` Rollup Table + `traffic_day` Rollup (Massive Cold-Query Speedup!)
- **A. `day_totals` table** (tiny: ~3 rows per day, ~40 KB/year!):
  ```sql
  CREATE TABLE IF NOT EXISTS day_totals (
      bucket   INTEGER NOT NULL, -- local day start Unix time
      source   INTEGER NOT NULL,
      kind     INTEGER NOT NULL,
      upload   INTEGER NOT NULL,
      download INTEGER NOT NULL,
      conns    INTEGER NOT NULL,
      PRIMARY KEY (bucket, source, kind)
  ) WITHOUT ROWID;
  ```
  - Maintained atomically inside `Write()` (for each local day touched in the ledger, upsert the aggregated delta per `(dayBucket, srcID, kind)` — usually just 1–3 rows per `Write()`!).
  - Backfilled once on `Open()` if `meta['day_totals_v1']` is not set (summing existing `traffic` into `day_totals` inside a single transaction, then setting `meta['day_totals_v1'] = '1'`).
  - Rebuilt if `Compact()` ever runs? Wait: `Compact()` only moves `res=0` -> `res=1` without changing daily totals, so `day_totals` stays **100% invariant across `Compact()`**!
  - **Where `day_totals` accelerates queries**:
    - `Totals(f)` when `len(f.Where) == 0` (or only `DimSource`) and `[f.From, f.To)` are aligned to local midnight boundaries (or unbounded): scans **`day_totals`** (~30–90 rows instead of 50,400 rows -> **>100x faster cold!**).
    - `Series(f, hourly=false)` when `len(f.Where) == 0` (or only `DimSource`): scans **`day_totals`**!
- **B. `Span()` and `Sources()` O(1) Memory Cache**:
  - `Span()`:
    - On cold miss, use two PK index seeks:
      ```sql
      SELECT MIN(b) FROM (
          SELECT MIN(bucket) AS b FROM traffic WHERE res = 0
          UNION ALL
          SELECT MIN(bucket) AS b FROM traffic WHERE res = 1
      )
      ```
    - Cache `(firstBucket int64, hasFirst bool, valid bool)` on `Store`. On `Write()`, update `firstBucket = min(firstBucket, minWrittenHour)` in O(1); invalidate on `Compact()`.
    - Result: **1.93 ms → < 50 ns (~40,000x faster!)**.
  - `Sources()`:
    - Cache `sources []string` (sorted) + `sourceIDs map[int64]bool` on `Store`.
    - Lazily loaded once; on `Write()`, if `!sourceIDs[src]`, add it in O(1)!
    - Result: **2.01 ms → < 100 ns (~20,000x faster!)**.

#### 1.4 Generation-Scoped Bounded Query Cache + Split-Immutable-Past Optimization
- Add a clean, bounded (max 64 entries, ~256 KB ceiling), generation-invalidated query cache inside `Store` (protected by `cacheMu`), **plus** expose `func (s *Store) Gen() uint64` so callers like `main.go`'s `tooltips()` know whether anything changed!
- **CRITICAL**: Return defensive copies of slices/maps (or immutable cloned results) so callers mutating returned slices can NEVER corrupt the cache!
- **EVEN BETTER — Split-Past Cache for `Top`, `Links`, `SeriesOf`**:
  - Think about `request.run()` refreshing a 30-day window every 5 seconds while new traffic arrives in **Today**:
    - `s.Write()` tracks `minDirtyDay` (normally `today`!).
    - Keep `pastGen uint64` (only incremented when a write touches a day **strictly before `today`**, or on `Compact()`) alongside `gen uint64` (incremented on every write)!
    - Cache entries whose `To <= today` (strictly historical queries like `lastMonth`, `yesterday`, or past days) key on `pastGen` — **they stay 100% cached even while Today is actively receiving writes!!**
    - Cache entries touching Today key on `gen` — **they stay 100% cached across tab switches, tooltips, and repeated reads between flushes, and invalidate cleanly the instant new data is flushed!**
- **Wait**: Make sure our benchmarks measure **BOTH** cold (uncached / fresh DB or post-write) AND warm (cached) performance so we don't fool ourselves with cache-only benchmarks! Keep `BenchmarkStoreQueries` testing realistic warm+cold (add explicit `Cold` sub-benchmarks that clear the query cache per iteration so we verify genuine SQLite speedups too!).

#### 1.5 `Store.Write()` & `Store.ShrinkMemory()`
- In `Write()`:
  - Reuse a prepared `*sql.Stmt`? Note in `database/sql`, `s.db.Prepare` binds to the DB pool and `tx.Stmt(s.writeStmt)` reuses it cheaply; alternatively keep `tx.Prepare` if `tx.Stmt` has overhead, measure via `BenchmarkStoreWrite200`! Definitely eliminate `added` map allocation when all names are already cached (`nameToID` hit!).
  - Update `day_totals` inside the same transaction (aggregate per `(dayBucket, kind)` in a tiny stack/slice accumulator in Go first so even 200 hourly rows produce only **1–3 SQL upserts** into `day_totals`!).
- Add `func (s *Store) ShrinkMemory()`:
  - Clears the bounded query cache (keeping tiny `nameToID`/`idToName`/`sources`/`span`).
  - Runs `PRAGMA wal_checkpoint(PASSIVE)` and `PRAGMA shrink_memory` on SQLite so `modernc.org/sqlite` releases cached pages back to Go/OS when the window closes!

---

### Optimization 2: Zero-Reflection Streaming JSON Parser + String Interning (`internal/clashjson`)

Both `internal/mihomo` and `internal/singbox` poll `/connections` every 500ms (172,800 times/day per kernel!), currently burning **2.2–2.4 ms, ~920 KB, ~4,000 allocs per 500-conn snapshot**.

- Create **`internal/clashjson`** (shared by `internal/mihomo` and `internal/singbox`, zero external dependencies):
  - **`Parser`** struct (reusable per `Client`, guarded by mutex or owned by client):
    - Reusable `buf []byte` (reads `resp.Body` into `buf[:0]` via `io.ReaderFrom` / growing loop; trims buffer back to 64 KB if it temporarily spiked > 512 KB so memory never stays bloated!).
    - Bounded string interner `intern map[string]string` (max 2,048 entries; `clear(intern)` on overflow so it NEVER leaks memory; uses Go's zero-alloc `intern[string(b)]` compiler optimization!!).
      - **Pro Go trick**: `if s, ok := p.intern[string(rawBytes)]; ok { return s }` does **ZERO heap allocation** on cache hit because the Go compiler optimizes map lookups keyed by `string([]byte)`!
    - Zero-reflection hand-written JSON byte-slice scanner for the `/connections` schema:
      - Reads top-level `downloadTotal`, `uploadTotal`, `connections` (skips `memory` and any unknown top-level fields without allocating!).
      - For each connection object:
        - Reads `id`, `upload`, `download`, `chains` (tracks ONLY `first` and `last` element — zero `[]string` slice allocation!!), `rule`, `rulePayload`, and `metadata` (`host`, `sniffHost`, `destinationIP`, `process`, `processPath`).
        - Skips all 15+ unused `metadata` fields (`sourceGeoIP`, `destinationGeoIP`, `sourceIPASN`, `inboundIP`, `start`, `providerChains`, etc.) by fast byte-scanning (`skipValue`) with **ZERO allocations**!
        - Handles JSON string escapes (`\"`, `\\`, `\uXXXX`, surrogate pairs) accurately (fast zero-copy slice when no `\` present, unescape into tiny scratch `[]byte` when `\` present — e.g. Windows `processPath` `C:\\Windows\\...`!).
        - Interns `Host`, `Sniffed`, `DestIP`, `Node`, `Group`, `Rule`, `Process` (and builds `Rule(Payload)` / sing-box `normalizeRule` + `processName` into a tiny reusable scratch `[]byte` before interning -> **0 allocs on steady-state repeated strings**!).
      - Pre-sizes `s.Conns` using last snapshot's `len(Conns)` as capacity hint!
  - Wire `internal/mihomo/client.go` and `internal/singbox/client.go` to use `clashjson.Parser` for `Snapshot()`.
  - Add exhaustive unit tests in `internal/clashjson/parser_test.go` (valid mihomo & sing-box payloads, unicode/escaped Windows paths, surrogate pairs, `connections: null`, `connections: []`, nested unknown objects/arrays, malformed JSON error handling, interner cap reset) verifying **byte-for-byte identical `kernel.Snapshot` output** vs `encoding/json`!

---

### Optimization 3: `internal/tally` & `internal/quota` Allocation Elimination

1. **`internal/tally/tally.go`**:
   - **`HostOf`**: fast-path check whether `h` is already trimmed, lowercase, and has no trailing `.` — avoiding `strings.ToLower` allocation in 99% of inputs!
   - **`Tracker` bounded domain cache**: add `domains map[string]string` (max 4,096 entries, clear on overflow) on `Tracker` so `t.dims(k)` caches `host -> DomainOf(host)` with **0 allocs** on cache hit!
   - Keep exported `DomainOf(host string) string` fast (also add fast-path avoiding `netip.ParseAddr` for obvious domain strings that don't start with a digit and contain no `:`).
2. **`internal/quota/multiplier.go`**:
   - Replace `strings.ToLower(node)` in `MultiplierOf` with a zero-alloc ASCII case-insensitive substring helper `containsFold(s, substr string) bool` -> drops `BenchmarkMultiplierOf` to **0 allocs/op**!

---

### Optimization 4: Background Collector, OS Syscalls & Ultra-Low Tray RSS (`internal/collector`, `internal/sysproxy`, `main.go`)

1. **Zero-Alloc Idle Polling in `internal/collector/collector.go`**:
   - In `read()`: do NOT allocate `moved: map[tally.Dims][2]int64{}` on every 500ms tick! Leave `beat.moved = nil` and lazily `make(map[tally.Dims][2]int64, 4)` inside the callback ONLY when `up > 0 || down > 0`!
   - Hoist the `Each` callback out of the 500ms loop (pointing to a local `&beat` variable) so zero closures are allocated per tick!
2. **Consolidate Windows OS Syscalls in `sync()` (Every 5s)**:
   - Currently `sync()` calls `CreateToolhelp32Snapshot` 3× and `GetExtendedTcpTable` 5× every 5 seconds.
   - Add a lightweight snapshot type in `internal/sysproxy` (Windows): `Snapshot` holding `procs map[uint32]string` (from **1** `CreateToolhelp32Snapshot`) and `tcp4`, `tcp6` listeners (from **1** `GetExtendedTcpTable` per family), with `TakeSnapshot() *Snapshot` and `DetectFrom(snap)` / `ListenersForPIDs(snap, pids)` helpers!
   - Use one `sysproxy.TakeSnapshot()` per `sync()` cycle across `sysproxy.DetectFrom`, `singbox`, `v2ray`, and `authHint` (while keeping standalone `Detect()` / `Discover()` public APIs 100% compatible!).
   - Cuts background OS syscalls by **~70–75%**!
3. **Zero-Idle-SQLite `tooltips()` & Lean Tray Memory (`main.go`)**:
   - In `s.tooltips()`:
     - Track `lastDay int64`, `lastGen uint64`, `cachedToday store.Totals`, `lastTip string`.
     - Only query `s.st.Totals(today)` when `today.Unix() != lastDay || s.st.Gen() != lastGen`!
     - Only invoke `mygo.RunOnMain(func() { s.tray.SetToolTip(tip) })` when `tip != lastTip`!
   - **Lean Tray Memory Mode**:
     - When started hidden (`*hidden || WasOpenedAtLogin()`), set `debug.SetGCPercent(25)`.
     - When `s.open()` opens the window, restore `debug.SetGCPercent(100)`.
     - When `s.win.OnClosed` fires:
       - Clear ALL UI caches: `s.app.data = data{}`, `s.app.list = listing{}`, `s.app.live = liveState{}`, `s.app.inView = nil`, `s.app.inViewKey = ""`.
       - Call `s.st.ShrinkMemory()`.
       - Set `debug.SetGCPercent(25)` and call `releaseMemory()` (after 1s delay as before).

---

### Optimization 5: 30 FPS UI Rendering Allocations (`live.go`)

- In `live.go`:
  - Cache `liveCurve` on `a.live` (`curves map[[4]float32]*liveCurve`, pruned/replaced cleanly each frame or capped at 256 entries) so `newLiveCurve` (64 Bezier steps + `math.Hypot`) is ONLY computed when a band's endpoints actually move, NOT 30 times/sec for stationary bands!
  - Reuse `a.live.links` maps (`clear(a.live.links[i])`) across frames instead of allocating 2 new maps per frame at 30 FPS!

---

## 3. Verification & Benchmark Acceptance Criteria

Before finishing, run and report **exact before-vs-after numbers** for:
1. `CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=500ms ./internal/store ./internal/mihomo ./internal/singbox ./internal/tally ./internal/quota` (including BOTH cold and warm `internal/store` sub-benchmarks!)
2. `go test -race -count=1 ./internal/clashjson ./internal/store ./internal/tally ./internal/quota ./internal/mihomo ./internal/singbox ./internal/v2ray ./internal/sysproxy ./internal/collector`
3. `go tool mygo vet .`
4. `CGO_ENABLED=0 go test -count=1 ./...`
5. `CGO_ENABLED=0 go build ./...`
6. `GOOS=linux go vet ./internal/... ./cmd/...` & `GOOS=darwin go build ./internal/...`
7. `git diff go.mod go.sum` (confirm zero new dependencies!).

---

## 4. Round 2: Process and Adapter Reads (Measured)

After round 1, the running app still spent 2.5-3% of one core whether its window was visible or minimized. Thread CPU times and an A/B against a build without the 1 s live tick showed the UI draws about 1.25 frames a second at ~1 ms each; nearly all the rest was `CreateToolhelp32Snapshot`, called once per 5 s sync and once per 30 s client-plan read. On a machine with ~500 processes and ~10,000 threads, it costs ~90 ms of CPU per call, because the system lists every thread with the processes. `NtQuerySystemInformation(SystemProcessInformation)` costs the same (71 ms) for the same reason.

What replaced it (`internal/sysproxy`):

| Read | Before | After |
|---|---|---|
| Listing processes (`readProcesses`, used by `PIDs`) | Toolhelp, 88-91 ms | `NtGetNextProcess` walk, 0.85 ms |
| One process's program (`ProcessName`) | a lookup in the full list | `SystemProcessIdInformation` (class 88) plus an exit-code check, 1.5 µs, cached per snapshot |
| Kernels to probe (`prober`, `v2ray`) | `PIDs(match)` over every process | `ListeningPIDs(match)`: only the PIDs in the IPv4 TCP table, since only their ports are probed |
| A kernel's parent (`AppName`) | a full Toolhelp snapshot | `NtQueryInformationProcess(ProcessBasicInformation)` on that process |
| Adapters that are up (`detectTUNs`) | `net.Interfaces()`, 5.0 ms | `GetAdaptersAddresses` that skips addresses and DNS, 1.6 ms |

Caveats, all covered by tests:
- `NtGetNextProcess` also returns processes that have exited but are still held open by another program (221 of 558 on the Win10 test bed). Class 88 names them too. Both paths check `GetExitCodeProcess == STILL_ACTIVE`; without that check, clients closed long ago counted as running and their plans showed.
- The walk sees only processes this user may open with `PROCESS_QUERY_LIMITED_INFORMATION`. That includes the user's elevated processes (checked from a non-elevated process on Win10). It excludes SYSTEM services unless FlowTrace runs as administrator. That is why kernels are found through `ListeningPIDs`, which sees every listener whoever runs it.

Measured on the app itself, in steady state with the same window state and frame count (`FlowTrace` built from the commit before and after):

| | Window visible | Minimized | Win10 test bed, in the tray |
|---|---|---|---|
| Before | 2.55% of one core | 3.02% | 2.24% |
| After | 0.42% | 0.27% | 0.34% |

Kernel discovery (`collector.DiscoverLocal`) went from 101-110 ms to 7-8 ms locally and from 38 ms to 15 ms on Win10. Results matched exactly on both machines, elevated or not.
