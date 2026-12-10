# Cluster Landing + Preflight Verdicts Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** On open, Kubilitics shows every kubeconfig context with a truthful, pre-computed verdict (Ready / Login required / Unreachable / …) so the user never has to click around to find a working cluster.

**Architecture:** A new Go package `internal/cluster/preflight` probes each discovered context with a short-lived, non-interactive client (`/version` + an authenticated SelfSubjectReview), classifies the outcome, caches it with verdict-dependent re-probe rules, and serves it at `/api/v1/preflight`. The React picker becomes a Headlamp-style table that merges these verdicts by identity key.

**Tech Stack:** Go 1.24 + client-go, gorilla/mux; React 18 + TS, Zustand, Vitest, Tailwind/shadcn.

**Spec:** `docs/superpowers/specs/2026-12-09-cluster-landing-preflight-design.md`

## Global Constraints

- Kubilitics NEVER performs login, stores tokens, or writes to the user's kubeconfig; hints are copyable text only.
- Probes never trigger interactive login: exec providers get `InteractiveMode = Never`, no stdin.
- Probe uses one short-lived client: no informers, no list calls. Per-probe timeout 4s, hard deadline 5s.
- Concurrency 4; per-key singleflight; ready TTL 30s; unreachable re-probe 10s (landing open / focus); `login_required`/`plugin_*`/`invalid_config` re-probe only on kubeconfig change or explicit recheck.
- "Ready" only if an authenticated call succeeded (`/version` alone is never enough).
- No token or kubeconfig content in any `Result` string.
- Frontend: tokens/CSS vars only, `cn()`, existing `components/ui` (Badge, Button), lucide icons, Zustand persist pattern; Cards `border-none soft-shadow glass-panel`.
- Type-check frontend with `tsc -p tsconfig.app.json` (root tsconfig is a no-op).
- Do not tag/release. Do not touch `useClusterReachability` / dashboard logic.

## Review Focus

- 40+ contexts in one kubeconfig: endpoint answers immediately with `checking` entries, never blocks on the slowest cluster (Task 3).
- Exec plugin that hangs forever: verdict `plugin_failed` within ~5s, not a stuck row (Task 2).
- Server returns 200 + HTML (captive portal/proxy) on `/version`: `unreachable` ("unexpected response"), not Ready (Task 2).
- Backend just restarted / no result yet: UI shows "Checking…", never "Unreachable" (Task 5).
- Error strings never contain bearer tokens or file contents (Task 1).

---

### Task 1: Result types and error classifier

**Files:**
- Create: `kubilitics-backend/internal/cluster/preflight/types.go`
- Create: `kubilitics-backend/internal/cluster/preflight/classify.go`
- Test: `kubilitics-backend/internal/cluster/preflight/classify_test.go`

**Interfaces:**
- Produces:
  - `type State string` with consts `StateReady="ready"`, `StateLoginRequired="login_required"`, `StateUnreachable="unreachable"`, `StatePluginMissing="plugin_missing"`, `StatePluginFailed="plugin_failed"`, `StateInvalidConfig="invalid_config"`, `StateChecking="checking"`.
  - `type Result struct { State State "json:\"state\""; Reason string "json:\"reason,omitempty\""; Hint string "json:\"hint,omitempty\""; ServerVersion string "json:\"server_version,omitempty\""; LatencyMs int64 "json:\"latency_ms,omitempty\""; User string "json:\"user,omitempty\""; CheckedAt time.Time "json:\"checked_at\"" }`
  - `func Classify(err error, hasCredentials bool) (State, string)` — state + human reason.
  - `func HintFor(state State, provider, serverURL, contextName string) string`
  - `func (s State) Heals() bool` — true only for `ready`/`unreachable` (timer re-probe allowed).

- [ ] **Step 1: Write failing tests** in `classify_test.go` (table-driven `TestClassify`): `apierrors.NewUnauthorized("x")`→`login_required`; `*url.Error` wrapping `x509.UnknownAuthorityError`→`unreachable` reason contains "certificate"; `&net.DNSError{IsNotFound:true}`→`unreachable` reason contains "DNS"; `context.DeadlineExceeded`→`unreachable` reason contains "timed out"; `syscall.ECONNREFUSED`→`unreachable` "refused"; `exec.ErrNotFound` wrapped as `fmt.Errorf("exec: executable aws not found: %w", exec.ErrNotFound)`→`plugin_missing` reason names `aws`; error string `"getting credentials: exec: executable oc failed with exit code 1"`→`plugin_failed`; `os.ErrNotExist` wrapped in clientcmd load error→`invalid_config`; `apierrors.NewForbidden` with `hasCredentials=true`→`ready`. Add `TestReasonNeverContainsToken`: error text `"Authorization: Bearer sha256~SECRETTOKEN"` → returned reason must not contain `SECRETTOKEN`. Add `TestHealsOnlyReadyAndUnreachable` and `TestHintFor` (openshift → contains `oc login`, eks → `aws sso login`, gke → `gcloud auth login`, generic → contains context name).
- [ ] **Step 2: Run** `cd kubilitics-backend && go test ./internal/cluster/preflight/ -run 'TestClassify|TestReason|TestHeals|TestHint' -v` → FAIL (undefined).
- [ ] **Step 3: Implement** `types.go` and `classify.go`. Classify with `errors.As/Is` (reuse patterns from `internal/api/resilient/classify.go`, but do NOT call it — its contract maps unauthorized to "transient"). Reasons are fixed strings per class; never echo `err.Error()` verbatim except the executable name extracted from the exec error.
- [ ] **Step 4: Run** same command → PASS.
- [ ] **Step 5: Commit** `git add kubilitics-backend/internal/cluster/preflight && git commit -m "feat(preflight): result types, classifier, fix hints"`

### Task 2: Probe

**Files:**
- Create: `kubilitics-backend/internal/cluster/preflight/probe.go`
- Test: `kubilitics-backend/internal/cluster/preflight/probe_test.go`

**Interfaces:**
- Consumes: `Classify`, `HintFor`, `Result` (Task 1).
- Produces: `type ProbeInput struct { KubeconfigPath, Context, Provider string }` and `func Probe(ctx context.Context, in ProbeInput) Result` (never returns an error; always a Result with `CheckedAt` set).

- [ ] **Step 1: Write failing tests** with helper `writeKubeconfig(t, serverURL, userYAML string) string` (temp file, `insecure-skip-tls-verify: true`) and `httptest.NewTLSServer` handlers:
  - `TestProbe_Ready`: `/version` → `{"gitVersion":"v1.34.9"}`, `/apis/authentication.k8s.io/v1/selfsubjectreviews` → status.userInfo.username `alice` → `State==ready`, `ServerVersion=="v1.34.9"`, `User=="alice"`, `LatencyMs>=0`.
  - `TestProbe_AnonymousVersionIsNotReady`: `/version` 200 but review returns `system:anonymous` → `login_required`.
  - `TestProbe_Expired401`: both endpoints 401 → `login_required`, Hint non-empty.
  - `TestProbe_HTMLOn200IsUnreachable`: `/version` returns `200 text/html` → `unreachable`, reason contains "unexpected response".
  - `TestProbe_SlowServerTimesOut`: handler sleeps 10s → returns within 6s, `unreachable`.
  - `TestProbe_ExecPluginHangsIsBounded`: kubeconfig user with `exec` command `sleep 30` → returns within 6s, `plugin_failed`.
  - `TestProbe_ExecMissing`: exec command `definitely-not-installed-xyz` → `plugin_missing`.
  - `TestProbe_ExecInteractiveModeNever`: exported-for-test helper `buildConfig(in) (*rest.Config, error)` yields `ExecProvider.InteractiveMode == clientcmdapi.NeverExecInteractiveMode`.
  - `TestProbe_MissingContext` → `invalid_config`.
- [ ] **Step 2: Run** `go test ./internal/cluster/preflight/ -run TestProbe -v` → FAIL.
- [ ] **Step 3: Implement `Probe`**: `buildConfig` via `clientcmd.NewNonInteractiveDeferredLoadingClientConfig` (ExplicitPath, CurrentContext), set `Timeout=4s`, force exec `InteractiveMode=Never`; run the work in a goroutine, `select` on result vs a 5s deadline (abandoned goroutine acceptable, bounded by Service semaphore). Steps: GET `/version` through `discovery.NewDiscoveryClientForConfig` + validate parseable JSON else "unexpected response"; then `AuthenticationV1().SelfSubjectReviews().Create`; if NotFound/405 fall back to `AuthorizationV1().SelfSubjectAccessReviews().Create` (verb `get`, resource `namespaces`) and use `hasCredentials` derived from the kubeconfig AuthInfo (token, cert, exec, authProvider) for the 403 case. Anonymous username → `login_required`.
- [ ] **Step 4: Run** `go test ./internal/cluster/preflight/ -race -v` → PASS.
- [ ] **Step 5: Commit** `git commit -am "feat(preflight): non-interactive bounded probe"` (add new files first).

### Task 3: Service (scheduler + cache)

**Files:**
- Create: `kubilitics-backend/internal/cluster/preflight/service.go`
- Modify: `kubilitics-backend/internal/cluster/discovery/manager.go` (add `Discovered()`)
- Test: `kubilitics-backend/internal/cluster/preflight/service_test.go`, `kubilitics-backend/internal/cluster/discovery/manager_test.go`

**Interfaces:**
- Consumes: `Probe`, `ProbeInput`, `Result`, `State.Heals`.
- Produces:
  - `func (m *Manager) Discovered() []DiscoveredCluster` (copy under RLock).
  - `type Target struct { Key, KubeconfigPath, Context, Provider string }`
  - `type Service struct{...}`; `func NewService(targets func() []Target, probe func(context.Context, ProbeInput) Result, opts Options) *Service` where `Options{ Concurrency int; ReadyTTL, UnreachableTTL time.Duration; Now func() time.Time }` (zero values → 4 / 30s / 10s / time.Now).
  - `func (s *Service) Snapshot() map[string]Result` — never blocks on probes; targets with no result yet appear as `StateChecking`.
  - `func (s *Service) Recheck(keys []string)` (nil/empty = all; clears cache entries then schedules).
  - `func (s *Service) Refresh()` — schedule probes for targets that are missing or whose TTL rules say stale.
  - `func (s *Service) Start(ctx context.Context)` — background loop ticking every 5s calling `Refresh`.

- [ ] **Step 1: Write failing tests** with a fake probe: `TestSnapshot_ReturnsCheckingImmediately_With40Targets` (probe blocks on a channel; Snapshot returns <50ms, all 40 `checking`); `TestConcurrencyBoundedToFour` (track max in-flight ≤ 4); `TestSingleflightPerKey` (concurrent Recheck of same key → 1 probe); `TestReadyReprobedAfterTTL`, `TestUnreachableReprobedAfter10s`, `TestLoginRequiredNeverReprobedOnTimer` (advance fake clock 10 min → probe count unchanged), `TestRecheckClearsLoginRequired`, `TestRemovedTargetsDroppedFromSnapshot`. Manager test: `TestManagerDiscovered_ReturnsCopy`.
- [ ] **Step 2: Run** `go test ./internal/cluster/... -run 'Snapshot|Concurrency|Singleflight|Reprobed|Recheck|Removed|Discovered' -v` → FAIL.
- [ ] **Step 3: Implement** with a buffered semaphore, `sync.Mutex`-guarded map, in-flight set, and a `golang.org/x/sync/singleflight`-style per-key guard (hand-rolled set if the module isn't already a dependency — check `go.mod`). Use `safego.Go` (existing helper in repo) for goroutines so panics are recovered.
- [ ] **Step 4: Run** `go test ./internal/cluster/... -race -v` → PASS.
- [ ] **Step 5: Commit** `git commit -m "feat(preflight): scheduler with verdict-aware re-probe policy"`

### Task 4: REST handler and wiring

**Files:**
- Create: `kubilitics-backend/internal/api/rest/preflight_handler.go`
- Modify: `kubilitics-backend/cmd/server/main.go` (near line 796–810: after `presenceHandler` routes; and the kubeconfig-watch block near line 541)
- Test: `kubilitics-backend/internal/api/rest/preflight_handler_test.go`

**Interfaces:**
- Consumes: `preflight.Service` (`Snapshot`, `Recheck`, `Refresh`).
- Produces: `func NewPreflightHandler(svc PreflightService) *PreflightHandler` with `PreflightService interface { Snapshot() map[string]preflight.Result; Recheck([]string); Refresh() }`; `GetPreflight` (GET `/api/v1/preflight` → `{"results":{key:Result},"in_flight":n}`) and `Recheck` (POST `/api/v1/preflight/recheck`, body `{"identity_keys":[...]}` optional, → 202).

- [ ] **Step 1: Write failing tests**: `TestGetPreflight_ShapeAndNeverNullResults` (empty service → `"results":{}` not null), `TestGetPreflight_CountsChecking`, `TestRecheck_EmptyBodyMeansAll`, `TestRecheck_RejectsMalformedJSON` (400).
- [ ] **Step 2: Run** `go test ./internal/api/rest/ -run Preflight -v` → FAIL.
- [ ] **Step 3: Implement handler; wire in `main.go`:** build `targets` from `discoveryMgr.Discovered()` (Key=`Identity.Key()`, path/context/provider from the discovered entry; entries with empty `KubeconfigPath` are skipped so the UI falls back to presence reachability); create `preflight.NewService(targets, preflight.Probe, preflight.Options{})`; `Start(ctx)`; register the two routes next to the presence routes; call `svc.Refresh()` after `refreshDiscoveryBounded` and call `svc.Recheck(nil)` from the kubeconfig watcher's change callback (find where `kubeconfigwatch.New(...)` is started and add the call in the existing change hook, or in `handler.OnClusterMutation` if the watcher has no hook).
- [ ] **Step 4: Run** `go test ./internal/api/rest/ ./cmd/server/ -run 'Preflight' -race -v` then `go build ./... && go vet ./...` → PASS/clean. Manual: start backend, `curl -s localhost:8190/api/v1/preflight | jq` shows all contexts within ~6s (use the real port from startup log).
- [ ] **Step 5: Commit** `git commit -m "feat(preflight): /api/v1/preflight endpoints and wiring"`

### Task 5: Frontend data layer

**Files:**
- Create: `kubilitics-frontend/src/services/api/preflight.ts`
- Create: `kubilitics-frontend/src/stores/preflightStore.ts`
- Create: `kubilitics-frontend/src/stores/clusterPrefsStore.ts`
- Modify: `kubilitics-frontend/src/lib/kubeconfigUtils.ts` (`getFriendlyClusterName`)
- Test: `preflightStore.test.ts`, `clusterPrefsStore.test.ts`, `kubeconfigUtils.test.ts` (same dirs)

**Interfaces:**
- Produces:
  - `type PreflightState = 'ready'|'login_required'|'unreachable'|'plugin_missing'|'plugin_failed'|'invalid_config'|'checking'`; `interface PreflightResult { state; reason?; hint?; server_version?; latency_ms?; user?; checked_at }`.
  - `fetchPreflight(baseUrl): Promise<{results: Record<string,PreflightResult>; in_flight: number}>`; `recheckPreflight(baseUrl, keys?: string[]): Promise<void>`.
  - `usePreflightStore`: `{ results, inFlight, lastError, load(baseUrl), recheck(baseUrl, keys?) }`. Key = `logicalIdentityKey(identity)` equivalent to Go `Identity.Key()` (`name|normalizedUrl`) — verify with a shared fixture test.
  - `useClusterPrefsStore` (persist key `kubilitics-cluster-prefs`): `{ favorites: string[]; hidden: string[]; toggleFavorite(key); hide(key); unhide(key) }`.
  - `getFriendlyClusterName(raw)` additionally unpacks `host:port/<ns-or-label>/<user>` (OpenShift) → display `<ns-or-label>` + host's first label, and `/c107-e-us-south-containers-cloud-ibm-com:32337/IAM#user` → `IBM Cloud · <user>`; unknown shapes unchanged; `full` always the raw string.

- [ ] **Step 1: Write failing tests**: store keeps previous results when a fetch fails (sets `lastError`, does not clear); missing key ⇒ caller treats as `checking` (helper `verdictFor(results, key): PreflightResult` returns `{state:'checking'}` when absent — this pins Review Focus #4); prefs persist/toggle/hide; friendly-name cases using the real names from the screenshots (`1457a9b2-…us-south.pag.appdomain.cloud:7202/prod-au-syd-…` etc.) and unchanged passthrough for `kind-test`; existing `--` triple behaviour unchanged.
- [ ] **Step 2: Run** `cd kubilitics-frontend && npx vitest run src/stores/preflightStore.test.ts src/stores/clusterPrefsStore.test.ts src/lib/kubeconfigUtils.test.ts` → FAIL.
- [ ] **Step 3: Implement** the files (use `backendRequest`/fetch pattern from `services/api/clusters.ts`).
- [ ] **Step 4: Run** same + `npx tsc -p tsconfig.app.json --noEmit` → PASS/clean.
- [ ] **Step 5: Commit** `git commit -m "feat(picker): preflight client store, cluster prefs, friendly names"`

### Task 6: Picker table UI

**Files:**
- Create: `kubilitics-frontend/src/components/clusters/ClusterTable.tsx`
- Modify: `kubilitics-frontend/src/pages/ClusterPickerPage.tsx` (replace list render ~lines 482–620 and the `Reachability` merge; keep right-pane add-cluster and removal dialog)
- Test: `kubilitics-frontend/src/components/clusters/ClusterTable.test.tsx`, update `src/pages/ClusterPickerPage.test.tsx`

**Interfaces:**
- Consumes: `usePreflightStore`, `useClusterPrefsStore`, `verdictFor`, `getFriendlyClusterName`, existing `MergedCluster`, `handlePick`.
- Produces: `<ClusterTable rows onConnect onTryAnyway onToggleFavorite onHide onRecheckAll />` where `rows: Array<MergedCluster & { verdict: PreflightResult }>`.

- [ ] **Step 1: Write failing tests**: renders columns Name/Origin/Status/Version; sort order Ready → login/attention → unreachable → checking, favorites first within group; summary text `"1 ready · 2 need login · 1 unreachable"`; Ready row has enabled **Connect**; login_required row shows reason + hint with a copy button and **no** Connect button (only "Try anyway" in the row menu); unreachable group collapsed by default with count and expandable; `checking` shows "Checking…" not red; hidden clusters appear only under "Hidden (n)"; Recheck all calls handler; verdict missing ⇒ "Checking…". In page test: with presence containing only discovered (unregistered) contexts and preflight returning verdicts, rows show verdicts (not "Unknown").
- [ ] **Step 2: Run** `npx vitest run src/components/clusters src/pages/ClusterPickerPage.test.tsx` → FAIL.
- [ ] **Step 3: Implement.** Page effect: `load` on mount, every 2s while `inFlight>0`, 10s while any `unreachable`, else 30s; reload on `window` focus. Status pill colours from tokens (`--success`, `--warning`, `--destructive`, muted for checking). Row primary text = friendly name with full string in `title`; show server version + latency in Version column. Keep `handlePick` semantics; "Try anyway" calls it directly. Header: summary + Recheck all (calls `recheck(baseUrl)` then `load`). Last-used cluster (from `activeLogicalIdentity`) pinned first.
- [ ] **Step 4: Run** the vitest command → PASS; `npx tsc -p tsconfig.app.json --noEmit`; `npx eslint src/components/clusters src/pages/ClusterPickerPage.tsx` → clean.
- [ ] **Step 5: Commit** `git commit -m "feat(picker): Headlamp-style cluster table with preflight verdicts"`

### Task 7: Real-artifact validation (no release)

**Files:** none modified; evidence goes in `docs/superpowers/specs/2026-12-09-cluster-landing-preflight-validation.md`.

- [ ] **Step 1:** Run full suites: `cd kubilitics-backend && go test ./... -race 2>&1 | tail -30` (compare against known pre-existing baseline from `kubilitics-testing` skill) and `cd kubilitics-frontend && npx vitest run`.
- [ ] **Step 2:** Build the backend, launch with an isolated `HOME` whose `.kube/config` is a copy of the real one; `curl /api/v1/preflight` repeatedly; record time-to-all-verdicts (target < 6s) and that expired OpenShift/IBM contexts are `login_required` with an `oc login` hint and that no interactive prompt/browser opened.
- [ ] **Step 3:** Run the frontend against it, screenshot the landing table, confirm sort/collapse behaviour. Report results (pass/fail with numbers) to the user; stop before any tag or release.

---

## Self-Review

- Spec coverage: probe + states (T1–2), re-probe policy (T3), endpoints + triggers incl. kubeconfig change (T4), table/sort/summary/Recheck/Try anyway/favorites/hidden/collapse/friendly names/polling (T5–6), no-login rule (Global Constraints + exec `InteractiveMode` test), verification + real-artifact (T7). Registered-without-path fallback handled in T4 (skipped targets fall back to presence reachability).
- Types: `Result`, `State`, `Target`, `ProbeInput`, `verdictFor`, `PreflightResult` names consistent across tasks.
- Proportion: tasks specify signatures and test assertions; bodies left to the implementer.
