# Known Issues (Kubilitics)

Tracked, intentionally deferred items. Check here before "discovering"
these again.

## Deferred — needs its own task, not a quick fix

### Informer-cache coverage gap — CLOSED
Backend informer cache (`resourceKindToStoreKey` in `informer.go`) tracked
27 resource kinds; Headlamp's comparable cache-invalidation allowlist
covers 46. All 11 previously-missing kinds are now cached.

8 (all GA/stable APIs, zero new go.mod dependencies): `ResourceQuota`,
`LimitRange`, `EndpointSlice`, `Lease`, `VolumeAttachment`,
`MutatingWebhookConfiguration`, `ValidatingWebhookConfiguration` (same
`SharedInformerFactory` as everything else) and `CustomResourceDefinition`
(separate apiextensions clientset built from `client.Config` in
`NewInformerManager` — already a vendored dependency via
`internal/addon/helm/uninstall.go`'s existing use of the same clientset).
Regression tests: `internal/k8s/informer_coverage_gap_test.go`.

The final 3, previously deferred as "needs its own task" (Phase 4 of
`docs/ai/STABILIZATION-PLAN.md`), closed:
- `APIService` — added `k8s.io/kube-aggregator` (exact version match to
  the existing `k8s.io/*` v0.35.1 pins, no transitive bump). Always
  constructed: apiregistration.k8s.io is a core, always-present API group.
- `VerticalPodAutoscaler` — added
  `k8s.io/autoscaler/vertical-pod-autoscaler` v1.6.0 (also an exact
  client-go v0.35.1 match; v1.7+ requires client-go v0.36+). Gated on
  `clusterServesResources` discovery first — most clusters don't have the
  VPA CRDs installed, and building the informer anyway (without checking)
  was tried first and found to retry a 404 forever, spamming logs; fixed
  before landing.
- `ResourceSlice` / `DeviceClass` (DRA) — no new dependency; client-go
  v0.35.1 already has these informers. `discoverDRAVersion` negotiates
  the version (`v1`/`v1beta2`/`v1beta1`) a given cluster actually serves
  at startup instead of hardcoding one, avoiding the permanent-sync-
  failure risk this item was originally deferred over.

All three use a new generalized `auxInformerFactory` + `auxByKind`
mechanism (generalizing the original hand-written `crdFactory`/
`crdSynced` pair) so a kind's RBAC gap, missing CRD, or version mismatch
can only ever disable ITS OWN cache-first path, never the main ~34-kind
cache or another aux kind. Regression tests:
`internal/k8s/informer_aux_factories_test.go`.

## Security disposition (v1.2.5, 2026-10-15)

48 open Dependabot/code-scanning findings reduced to 5, via (in order):
Go toolchain 1.25.8→1.26.0 + `x/net`→v0.61.0/`x/crypto`→v0.58.0 (closed
~30 real CVE duplicates across the 5 Go modules), dismissing 14 confirmed
false positives (bidi attack-detection literals, intentional JSON
decode-into-`interface{}`, intentional dedup-map pattern, TLS-at-Ingress
nginx config, marshaled-JSON ResponseWriter write, a fake test-probe
string — all re-verified against the actual source before dismissal),
and npm `overrides` forcing `postcss-selector-parser`→7.1.6 and
`uuid`→13.0.2 to their real patched versions without a Tailwind/Storybook
major-version migration (verified: `tsc`, full vitest suite 1100/1101,
`vite build`, and `storybook build` all unchanged/clean with the
overrides in place).

**Fixed and verified:**
- All ~30 Go CVE duplicates (`x/net/http2` DoS/smuggling family,
  `x/crypto/ssh` DoS family) — real upgrade, not a rescan artifact;
  confirmed via `go build`/`vet`/`test` on all 5 modules plus a real
  Docker image rebuild on the new toolchain, both locally and on the
  actual `Backend CI` GitHub Actions runner.
- `postcss-selector-parser` (CVE-2026-104844) → 7.1.6 via `overrides`.
- `uuid` (CVE-2026-41907, Storybook-only) → 13.0.2 via a nested
  `overrides` entry scoped to `@storybook/addon-essentials` (can't
  override at top level — conflicts with the already-correct direct
  dependency).

**Waiting on upstream — no patched version exists:**
- `braces` (CVE-2026-93687, GHSA-vfj7-8cjw-p6xm) — advisory's own
  `first_patched_version` is `null`; latest release is still 3.0.3.
  **Mitigated, not fixed**: the CVE requires attacker-controlled input
  reaching `braces`' recursive parser. Our only consumers are
  `tailwindcss`'s `chokidar` (file-watcher, watches our own fixed
  source paths) and `micromatch` (glob-matches our own
  `tailwind.config.ts` content array) — both invoked only at local
  build time over developer-controlled strings, never over
  network/user input. Re-check when micromatch/braces ships a fix.
- `GO-2026-5932` (`x/crypto/openpgp` unmaintained) — transitive via
  `helm.sh/helm/v3/pkg/{action,provenance}`, pulled in by
  `kubilitics-backend/internal/addon/helm`. **Mitigated, not fixed**:
  grepped `internal/addon/helm/{install,upgrade,dryrun}.go` for
  `Verify` — the field is never set, so it stays at its Go zero-value
  `false`; Helm's `action.Install.Verify`/`Upgrade.Verify` gate is what
  calls into `provenance`/`openpgp` at all, and our code never does. The
  openpgp code is linked but never executed by any Kubilitics code path.
  Re-check if provenance verification is ever added as a feature, or
  when Helm migrates off `x/crypto/openpgp` upstream.

**Accepted risk for this release — build-tool only, real fix requires a
major-version migration not undertaken as part of a security pass:**
- `glib` (GHSA-wrw7-89jp-8q8g, `VariantStrIter`/`DoubleEndedIterator`
  unsoundness) — hard-locked to `0.18.5` by `tauri@2.12.3`'s own `gtk
  v0.18.2` dependency (`cargo update -p glib --precise 0.20.0 --dry-run`
  fails with the conflict). Our own Rust code never calls the affected
  `VariantStrIter` API directly (grepped, zero hits) — exposure is
  limited to whatever GTK's own internals do with GVariant data on
  Linux desktop integration paths (window menus, clipboard, D-Bus),
  not anything reachable from the Tauri webview's untrusted web content.
  Owner/trigger: reassess when Tauri bumps its `gtk` dependency past
  0.18, or ships a release built against a patched glib.

Severity/exploitability note: all 5 remaining findings require either
(a) a build machine already running attacker-controlled glob/brace
input (not our threat model — CI runs our own fixed config), or (b) a
GTK-internal/openpgp code path our own code never invokes. None are
reachable from the shipped desktop app's actual attack surface (the
Tauri webview, the backend's HTTP API, or cluster-facing code). Do not
mark any of them "resolved" — they are open, tracked, and re-assessed
at the next upstream release of the relevant tool.

## Pre-existing, confirmed not regressions

- **CORRECTION (2026-10-10):** `ClusterPickerPage.test.tsx` ×2 and
  `AddClusterDialog.test.tsx` ×1, previously filed here as "confirmed
  pre-existing, not a regression" (parallel-run flakiness), turned out to
  be three different deterministic bugs, not flakiness — fixed:
  - `ClusterPickerPage.test.tsx`'s reachability test used `getByLabelText`
    against an element with only a `title` attribute — that query never
    matches `title` at all, so the assertion was silently vacuous, not
    flaky. Fixed to `getByTitle`.
  - Its empty-state test asserted text ("No clusters found") the
    component has never rendered (actual: "No clusters detected") — a
    typo-level mismatch. It also asserted an empty-state "Add a cluster"
    dialog trigger that doesn't exist in the current two-pane layout;
    that half is a product decision (add the feature vs. drop the
    assertion), so it's split out and `it.skip`'d with an explanation
    rather than resolved unilaterally.
  - `AddClusterDialog.test.tsx` mocked `@/services/backendApiClient` (a
    re-export facade) while the component imports
    `addClusterWithUpload` from `@/services/api/clusters` directly —
    `vi.mock` intercepts by exact specifier, so the mock never took
    effect and every run hit a real (failing, no backend in jsdom) fetch.
  All four now pass deterministically; see
  `kubilitics-frontend/src/pages/ClusterPickerPage.test.tsx` and
  `.../src/components/cluster/AddClusterDialog.test.tsx`. If a test is
  filed here as "pre-existing flaky" again, verify it actually IS
  nondeterministic (reruns disagree) before accepting that label — a
  wrong query or wrong mock target reproduces as a 100%-consistent
  failure, which parallel-suite noise can look like at a glance.
- `kubilitics-desktop/package.json`'s own `version` field has never been
  part of `scripts/bump-version.sh`'s 6 tracked files — stays at `1.0.0`,
  not a bug.

## Fixed, for reference (don't re-investigate)

- **P0 — unreachable-cluster identity collision causing app-wide freeze
  (2026-10-10).** User-reported: clicking an inaccessible/unreachable
  cluster showed a stuck "loading" state, and the rest of the app
  (navigating to Fleet, any interaction) stopped responding. Reproduced
  live end-to-end: a real backend process + frontend dev server + a
  kubeconfig context pointed at a network-blackholed IP (TCP SYN never
  answered — the worst-case unreachable shape) + Playwright driving an
  actual click. Before the fix: clicking the cluster card never navigated
  within 30s. Root cause, found by tracing the actual identity data, not
  assumption: `addClusterWithSource` in `cluster_service.go` left
  `ServerURL` as `""` whenever the live connection test failed — it was
  only ever set inside the success branch. But
  `kubeconfig_source.go`'s `Enumerate()` reads the exact same
  `server:` field straight off the kubeconfig file (no network call) for
  the same cluster. Result: the moment any cluster is unreachable, it
  gets TWO different `identity.LogicalIdentity{Name, ServerURL}` keys
  system-wide — a real one from discovery, an empty one from the
  registered/manual record — so `discovery.Manager`'s dedup-by-key never
  merges them. The frontend renders the discovery-sourced entry (the one
  the user actually sees/clicks) with none of the enrichment that landed
  on the other, invisible entry — no `session_id`, no `kubeconfig_path`.
  Clicking it then re-POSTed `/api/v1/clusters` with
  `ClusterPickerPage.tsx`'s wrong fallback path
  (`c.kubeconfigPath ?? '~/.kube/config'`), producing the confusing stuck
  interaction. Fixed by `serverURLFromKubeconfig()` seeding `ServerURL`
  from the kubeconfig's declared field before the connection test runs,
  mirroring discovery's own parse, so the identity never depends on
  reachability. Confirmed fixed live: click now resolves in ~5s (the
  pre-existing bounded connection-test timeout), and Fleet
  navigation/page interactivity stay fully responsive throughout.
  Regression test:
  `TestClusterService_AddCluster_UnreachableClusterKeepsDeclaredServerURL`.
  **If a user reports "clicking a cluster freezes everything" again,
  check for a NEW instance of split identity first** — grep for any other
  place a `LogicalIdentity`-bearing struct gets built with a field that's
  only populated on a successful network call.

- Cluster detection/sync reliability (Headlamp comparison pass, 2026-10-10)
  — three root causes behind "cluster detection is unreliable and
  confusing," found by comparing Kubilitics' presence architecture against
  Headlamp's and verifying every claim against the actual code:
  1. `clusterSwitch.ts`'s invalidation bus (9 Zustand stores subscribed,
     fully tested) was never actually triggered — `emitClusterSwitch()`
     had zero production call sites, only test-file ones. Every
     cache-holding store silently kept the previous cluster's data after a
     switch. Fixed by emitting from inside
     `clusterPresenceStore.setActiveByLogicalIdentity()`, the one choke
     point every switch call site (`ClusterPickerPage`, `Header`,
     `useAutoConnect`, `Settings`, `FleetDashboard`, ...) funnels through.
  2. `discovery.Manager.Snapshot()`'s `Connected` list was hardcoded empty
     with a comment deferring it as needing a future `ConnectionManager` —
     but `SetReachabilityChecker`'s own doc comment already describes
     exactly that session tracking (ClusterService's live client
     registry). `Connected` is now derived as the subset of `Registered`
     the checker reports reachable.
  3. The real mechanism behind "recreating a kind cluster outside the app
     takes up to 60s to show up": each watch source (e.g.
     `KubeconfigFileSource`'s fsnotify handler) diffs its own prev/curr
     state independently of `Manager.discovered`, which only
     `Refresh()` rebuilds — previously called only on explicit
     add/remove or the 60s tick, never on a raw watch event. The
     frontend's SSE handler re-fetches `Snapshot()` the instant any event
     arrives, so it raced ahead of the next scheduled `Refresh()` and got
     stale data. `Manager.Events()` now calls `Refresh()` before
     forwarding each event.
  Also fixed an unrelated flaky `-race` failure in
  `manager_bounded_refresh_test.go`'s `hangingSource` test helper
  (check-then-close on a channel, racy under concurrent `Enumerate`
  calls — `sync.Once` instead), found while stress-testing the above.
  Kubilitics' identity model (name+serverURL logical identity surviving
  session-UUID churn) and SSE-push architecture were confirmed already
  sound and arguably ahead of Headlamp's polling model — the
  unreliability was wiring, not architecture.

- Vitest 2→4 / Vite 5→6 migration — cleared both critical CVEs
  (tinypool's prototype-pollution RCE; vitest's own UI-server file-read
  CVE — vitest 4 dropped tinypool as a dependency entirely). Done in an
  isolated worktree given the documented history of a prior attempt
  breaking 107/108 suites at the collection level; this attempt hit zero
  collection failures. Landed on `vite@6.4.4` + `vitest@4.1.11` +
  `@vitejs/plugin-react-swc@4.3.3` (the documented minimum-risk target —
  vitest 4 hard-requires vite ≥6 — not the latest vite 8/vitest 5, to
  keep the jump as small as the CVE fix needs). Two real issues surfaced
  and were fixed at the source, not papered over in tests:
  - `src/lib/topologyExport.test.ts` — vitest 4's mock "new" handling
    requires a `function`/`class` implementation (not an arrow function
    returning an object literal) for `new FileReader()` to correctly
    delegate to the mock factory.
  - `src/services/api/client.ts`'s `isRequestTimeout()` — `instanceof
    DOMException` is realm-fragile: Node's built-in
    `AbortSignal.timeout()` constructs its DOMException via an internal
    binding that isn't the same class reference as a jsdom test
    environment's `globalThis.DOMException`. Fixed by duck-typing on
    `.name === 'TimeoutError'` instead, which is also more robust in
    production (any multi-realm context, not just tests).

  `npm install` hit an unrelated `npm` 11.4.2 arborist bug (`Cannot read
  properties of null (reading 'edgesOut')`) on this specific optional-peer
  graph — worked around with `--legacy-peer-deps` for the one install
  command; the resulting lockfile installs fine with plain `npm ci`
  afterward. Verified: 965/968 tests passing (3 pre-existing failures,
  unchanged), typecheck clean, lint clean, both `vite build` and
  `TAURI_BUILD=true vite build` succeed, dev server boots, 0 critical
  `npm audit` findings (down from 2).
- ProjectDetailPage / ProjectDashboardPage status-badge gap — both pages
  now surface `useClustersFromBackend()`'s `isError` as a dismissible
  retry banner instead of silently discarding it. Root cause traced to
  the *callers*, not the hook (it already exposed `error`). Both pages
  also had the same real functional bug in their Connect handler: it
  gated the Connect action on finding the cluster in the enrichment list
  (`allClusters.find(...)`), so a metadata-fetch failure made Connect a
  silent no-op even though `clusterId` was already known from
  `project.clusters`. Fixed by connecting directly on the known id;
  enrichment data is now display-only for the success-toast name.
  **Caught two different ways**: `ProjectDashboardPage`'s fix was unit
  tested first (`src/pages/ProjectDashboardPage.test.tsx`); the identical
  bug in `ProjectDetailPage.handleConnect` was missed in the first pass
  (only its error *message* was improved, not the no-op itself) and only
  surfaced by live end-to-end testing — backend + frontend started
  against a real kind cluster, driven with Playwright, clusters API
  mocked to fail. Lesson: when the same bug class appears on two pages,
  verify the fix landed identically on both, not just the one with a
  test.
- 81 silent-data-failure / panic-recovery / resource-leak / cluster-switch-
  race fixes shipped in v1.2.3 — see
  `docs/releases/v1.2.3-RELEASE-REPORT.md` and
  `docs/UI-RELIABILITY-AUDIT-OCT2026.md` for full detail if the exact
  file/fix is needed again.
- Security audit (XSS, SQLi, path traversal, RBAC, secret-logging) —
  clean, confirmed via full adversarial pass, not unexamined.
- Concurrency audit (data races, unprotected shared state) — clean,
  confirmed via full trace of every goroutine-touching lifecycle manager.
- Goroutine panic recovery (2026-10): the v1.2.3-era claim that "all 26
  backend goroutines carry `defer recover()`" (previously stated in
  `docs/ai/ARCHITECTURE.md`) was stale/false — a fresh audit found ~40
  production goroutines with zero panic recovery, where an unrecovered
  panic in any one of them would crash the entire backend process for
  every connected cluster/session. Fixed by centralizing recovery in
  `kubilitics-backend/internal/pkg/safego` (`safego.Go` /
  `safego.GoContext`) and converting every bare `go func(){}()` / `go
  x.Method(...)` production launch site to go through it. See
  `docs/ai/ARCHITECTURE.md`'s goroutine-panic-recovery entry for the
  current state and how this is now mechanically checkable (CI grep for
  bare `go func(` / `go \w+\.\w+\(` outside `safego.go`/`_test.go`).

- **Cluster picker shows raw, unreadable kubeconfig context names with no
  hover tooltip (2026-12-05).** User-reported, after being embarrassed in a
  live client demo: IBM Cloud/OpenShift clusters reached through a private
  API gateway (PAG) register with kubeconfig context names shaped like
  `<pag-endpoint-host>--<cluster-name>--<opaque-cluster-id>` (e.g.
  `1457a9b2-d5ff-...-us-south.pag.appdomain.cloud--prod-au-syd-ocp--cvcjjoos0en7jeeark50`).
  `ClusterPickerPage.tsx` and 3 identical spots in `Header.tsx`'s cluster
  switcher rendered `identity.name` / `cluster.name` verbatim in a
  `truncate`d span with **no `title` attribute**, so the one piece of
  information the user actually needs (the cluster name) was buried mid-
  string, truncated away, and unrecoverable even on hover. Root cause
  confirmed by reading the render code directly (not assumed) — this is a
  presentation-layer gap only; `LogicalIdentity.Name` (kubeconfig context
  name) is load-bearing for cluster identity/dedup
  (`kubilitics-backend/internal/cluster/identity/logical.go`'s
  `Name + "|" + ServerURL` key), so it must never be rewritten, only
  re-rendered. Fixed with a presentation-only helper,
  `getFriendlyClusterName()` in
  `kubilitics-frontend/src/lib/kubeconfigUtils.ts`: when a context name
  matches the `<endpoint>--<name>--<id>` shape, renders `<name> · <id>`
  (name first, id last, endpoint host dropped) and otherwise falls back to
  the raw name unchanged; `full` (always the untouched input) is wired to
  `title` everywhere the friendly name is used, so the complete raw name is
  always available on hover regardless of whether the heuristic fired.
  Wired into `ClusterPickerPage.tsx`'s card heading/avatar-initial/
  aria-label and all 3 `displayName` sites in `Header.tsx`'s favorites /
  environment-grouped / ungrouped cluster-switcher lists (same bug,
  3 more instances of the identical pattern — same lesson as the
  goroutine-panic-recovery entry above: one found instance of this class
  always means grep for the rest). Regression test:
  `ClusterPickerPage.test.tsx`'s "shows a friendly name for an IBM
  Cloud/OpenShift PAG-endpoint context name..." +
  `kubeconfigUtils.test.ts`.
  **Follow-up (2026-12-05): stale/duplicate discovered clusters — root
  cause and fix.** The cluster list also showed several near-duplicate
  entries for the same physical cluster stuck in "Checking connection…" /
  "Unknown" / "Unavailable" indefinitely. Traced (not guessed) to:
  `discovery.Manager.Refresh()` rebuilds `discovered` by re-reading every
  configured kubeconfig file from scratch on every refresh
  (`cmd/server/main.go`'s `resolveKubeconfigPaths()` →
  `KubeconfigFileSource`) — nothing ever prunes a dead/old context out of
  it, and dedup only collapses an exact `(Name, ServerURL)` match
  (`identity.LogicalIdentity.Key()`), so two kubeconfig entries that a
  human recognizes as "the same cluster, just an old session" but that
  differ in either field (very plausible for IBM Cloud's Private Access
  Gateway, whose endpoint hostname — baked into both the context name and
  the server URL — is reissued on each reconnect; **this specific
  mechanism is a plausible, UNVERIFIED hypothesis, not confirmed by live
  reproduction** — no PAG-connected cluster or the original kubeconfig
  snapshot from the user's demo was available to click through) stay as
  two permanently-separate rows forever. Confirmed by direct code
  inspection: there was no way to dismiss, hide, or remove a stale
  discovered cluster from the picker at all — `grep` across
  `ClusterPickerPage.tsx` for remove/hide/forget/dismiss/delete returned
  nothing.
  Researched how Headlamp (the closest prior art — also kubeconfig-driven,
  no login) solves this before implementing: Headlamp's desktop app lets
  the user delete a cluster by editing the kubeconfig file directly
  (`backend/cmd/headlamp.go`'s `deleteCluster`), gated to the single-user
  Electron/desktop build only — never exposed in a shared/server
  deployment, since there's no per-user account to scope a "hide" against.
  Kubilitics has the exact same shape (Personal/Desktop vs. Team
  Server/Helm in-cluster), so the fix mirrors Headlamp's approach instead
  of inventing a backend "dismissed" flag or frontend-only
  localStorage hide:
  - `discovery.RemoveContext(path, contextName)`
  (`kubilitics-backend/internal/cluster/discovery/kubeconfig_source.go`)
  deletes one context from a real kubeconfig file via `clientcmd`, along
  with its cluster/user entries only if no other remaining context still
  references them, clears `current-context` if it pointed at the removed
  one, and writes a best-effort timestamped backup
  (`<path>.bak-<unixnano>`) first — there is no other copy of this file to
  recover from, unlike every other kubeconfig write path in this codebase
  (`AddClusterFromBytes` writes to Kubilitics' own copy under
  `~/.kubilitics/kubeconfigs/`, never the user's real file).
  - `PresenceHandler.RemoveKubeconfigContext`
  (`internal/api/rest/presence_handler.go`), wired to
  `DELETE /api/v1/presence/kubeconfig-context`, is the only caller — it
  refuses (403) outside `ModeDesktop`/`ModeBrowser` (i.e. in
  `config.ModeInCluster`/Team Server mode, since the backend's local
  kubeconfig there belongs to whoever deployed it, not to a remote browser
  user) and refuses (403) any `kubeconfig_path` not in the exact allowlist
  the backend was itself configured to watch
  (`resolveKubeconfigPaths()`) — the request body's path is never trusted
  directly, which would otherwise let any caller delete an arbitrary
  context from an arbitrary file on the backend host.
  - Frontend: a "Remove from kubeconfig" trash-can action (guarded by
  `isTauri()` — desktop build only, matching the user's own framing that
  "the desktop app is the only app... it should handle based on the local
  kubeconfig") on discovered, non-connected, kubeconfig-sourced cards in
  `ClusterPickerPage.tsx`, behind an explicit `AlertDialog` confirmation
  (irreversible from inside Kubilitics — the dialog says so and names the
  re-add command, e.g. `ibmcloud oc cluster config`). Required converting
  the card's root element from `<motion.button>` to `<motion.div
  role="button">` so the trash-can `<button>` could nest inside it without
  invalid button-in-button HTML.
  Regression tests: `kubeconfig_source_remove_test.go` (5 cases: removes +
  cleans up orphaned cluster/user, keeps a still-referenced cluster/user,
  clears vs. preserves `current-context`, errors on a missing context,
  writes a backup), `presence_handler_test.go` (403 in in-cluster mode,
  403 for a path outside the allowlist, 400 for a missing field, happy
  path removes + triggers `Manager.Refresh`), `ClusterPickerPage.test.tsx`
  (button hidden outside desktop mode, hidden for the active cluster,
  confirm-and-call-API happy path).

- **Dashboard self-contradiction: Cluster Health shows a real score while
  Cluster Capacity shows "No clusters connected," same cluster, same
  moment (2026-12-05).** User-reported with screenshots from a live
  client demo over an IBM Cloud/OpenShift PAG connection — Health: 60,
  "Needs Attention", real breakdown numbers; Capacity, right next to it:
  "No clusters connected" / "Connect Cluster" button; a third tile
  (Deployments: 230) showed real data at the same time. This exact
  contradiction was partially fixed before
  (`ClusterCapacity.test.tsx`'s own file header: "Task 6... the exact
  contradiction reported") by making the unreachable/connecting message
  branches agree with `useClusterReachability` — but the fix missed that
  `ClusterCapacity.tsx`'s actual node/pod DATA FETCH was still gated on a
  different, independently-computed hook, `useConnectionStatus()`
  (`isBackendConfigured && !!activeCluster` from clusterPresenceStore) —
  confirmed by reading the component: `useK8sResourceList("nodes", {
  enabled: isConnected })` where `isConnected` came from
  `useConnectionStatus`, not from `reachability`. The two can disagree for
  a render or two around a reconnect (reachability flips to 'connected'
  before/after activeCluster settles), during which the message branches
  correctly show nothing-is-wrong but the query that would populate
  `cap.nodeCount` never fires, so the component falls through to its own
  `!hasData` → "No clusters connected" empty state — the identical bug
  class reappearing from a different internal source, exactly like the
  sidebar-counters history ("patched one symptom, the zero-mask kept
  re-emerging from a different source"). `useHealthScore`/
  `useClusterOverview` were never wired to `useConnectionStatus` at all
  (they gate on `isConfigured && !!clusterId`), which is why Health kept
  showing real numbers while Capacity zeroed out.
  Fixed by removing `useConnectionStatus` from `ClusterCapacity.tsx`
  entirely and gating both `useK8sResourceList` calls on
  `reachability.status === 'connected'` — the same signal already driving
  the component's own isUnreachable/isConnecting branches, so it is now
  structurally impossible for this component to disagree with itself.
  Checked all other dashboard widgets that still use `useConnectionStatus`
  (`PodHealthSummary`, `ClusterPulseRow`, `AlertsStrip`,
  `DashboardQuickStats`, `RecentActivityPanel`) — none of them also import
  `useClusterReachability`, so none has this same two-signal-in-one-
  component shape; this appears to have been an isolated regression in
  `ClusterCapacity.tsx`, not a systemic pattern, but worth re-checking if
  a similar contradiction surfaces on a different widget pair.
  Regression test: `ClusterCapacity.test.tsx`'s "renders real capacity
  data when reachability is connected, even though useConnectionStatus is
  never involved" — asserts the component doesn't even import that hook,
  not just that it behaves correctly with a particular mock.

- **Raw Go/client-go error text shown verbatim in the UI (2026-12-05).**
  Same user report, quoted directly: a sidebar banner reading
  `Cluster unreachable — connection "https://<pag-endpoint>...:7202/api/
  v1/nodes?limit=1": context deadline exceeded`. Traced to
  `resilient.WrapClusterHandler` (`kubilitics-backend/internal/api/
  resilient/wrap.go`) — the single shared middleware every cluster-scoped
  "resilient" endpoint (including `/summary`, which feeds
  `useResourceCounts` → `Sidebar.tsx`'s `ClusterUnreachableBoundary`) goes
  through — setting `ErrorMessage: err.Error()` directly, with zero
  humanization, confirmed by reading the line. `ClusterUnreachableBoundary`
  then interpolates that string straight into the banner
  (`` `Cluster unreachable — ${errorMessage}` ``) with no further
  processing on the frontend either.
  Fixed by adding `HumanizeClusterError(err) string`
  (`internal/api/resilient/classify.go`, alongside the existing
  `IsTransientClusterError` it mirrors branch-for-branch so "is this
  transient" and "how do I describe it" can never disagree) and calling
  it at that one choke point instead of `err.Error()` — fixes every
  resilient endpoint at once, not just `/summary`. The raw error is now
  logged server-side (`log.Printf("resilient: cluster unreachable (%s):
  %v", ...)`) instead of being silently dropped, so operators still get
  the detail the user should never have to see. Deliberately NOT fixed in
  this pass: `internal/api/rest/fleet.go` has two sibling spots
  (`ErrorMessage: summaryErr.Error()`, `LastErrorMsg: lastErr.Error()`)
  with the identical bug — skipped because that file already had
  unrelated uncommitted changes in progress from a different piece of
  work at the time, and editing it risked colliding with that; pick these
  up in the next session that touches `fleet.go` cleanly.
  Regression tests: `internal/api/resilient/humanize_test.go` — 11 cases
  including the literal reported shape (a `*url.Error` wrapping
  `context.DeadlineExceeded` with a PAG-style URL) and a shared
  `assertNoRawGoInternals` helper so every case is checked against the
  same "must not leak Go/network internals" bar, not just "returns some
  string."

- **Follow-up (2026-12-05): why first connect to a PAG-style cluster took
  minutes, not seconds, and felt flaky — root-caused and bounded.** Same
  user report: "after connecting and clicking retry and waiting for more
  than 5 minutes I got some details... but disappeared again," contrasted
  with Headlamp feeling instant on the same cluster.
  **First hypothesis, checked and corrected before shipping anything:**
  initially suspected `cachedList`'s pre-check (`im.HasSynced()`, a single
  flag for ALL ~26 kinds) was wrongly blocking kinds whose OWN informer
  had already finished syncing, since a per-kind check (`kindSynced`)
  already exists in `internal/k8s/informer.go`. Reading `kindSynced`
  closely disproved this: the ~26 kinds `buildClusterSummary` fetches are
  ALL on the one main `SharedInformerFactory` (per-kind independence via
  `auxByKind` only exists for APIService/VerticalPodAutoscaler/
  ResourceSlice/DeviceClass — none of which this summary uses), so
  `kindSynced()` for every one of these 26 kinds falls through to the same
  `im.HasSynced()` this file already checked. Removing that pre-check
  would have been a no-op dressed up as a fix; reverted before committing
  anything, specifically so as not to repeat the "patched one symptom,
  not the real one" pattern this project has hit before.
  **Actual root cause, confirmed by reading `buildClusterSummary`
  directly:** each of the ~26-32 live-API fallback `.List(ctx, listOpts)`
  calls (used whenever the shared informer factory hasn't finished its
  one combined initial sync yet — exactly the state of a brand-new
  connection) inherited `ctx` directly — the SAME context bounded only by
  `clusterSummaryTimeout` (20s) for the ENTIRE request. With
  `maxConcurrentSummaryListCalls = 10` and ~30 calls needing ~3 worker-pool
  waves, a single slow kind (large List response over the PAG link's
  latency) could consume most of a wave's share of that 20s budget by
  itself — and since the frontend re-polls on an interval, every poll
  re-paid close to the same cost for as long as the factory's initial sync
  was still warming up, matching the reported pattern exactly (repeated
  near-20s waits, data appearing then disappearing, no single moment the
  dashboard "became" reliable).
  **Fix:** added `liveListTimeout` (`internal/api/rest/handler.go`, a
  package `var` beside `clusterSummaryTimeout` so tests can shrink it the
  same way), 4 seconds, bounding each INDIVIDUAL live-fallback call
  independently of the whole request's 20s ceiling — each of the 32 call
  sites (30 in the `g.Go` fan-out plus the 2 sequential nodes/namespaces
  fallbacks before it) now opens its own fresh
  `context.WithTimeout(ctx, liveListTimeout)` right where it's made, not
  one shared clock, so a kind whose goroutine starts late (worker pool was
  full) gets the same real budget as one that started immediately. A kind
  that times out is already handled by the existing partial-result
  contract (`failedListCalls` → `HealthReason`) — no new fallback behavior
  invented, same as `clusterSummaryTimeout`'s own precedent. This is
  complementary to, not a replacement for, `clusterSummaryTimeout`
  (`docs/BUILDCLUSTERSUMMARY-FANOUT-INVESTIGATION.md`'s Phase A fix),
  which bounds a kind that hangs forever; `liveListTimeout` bounds the
  much more common case of a kind that's merely slow.
  Regression test:
  `handler_live_list_timeout_test.go`'s
  `TestBuildClusterSummary_LiveListTimeoutBoundsOneSlowKindIndependentlyOfClusterSummaryTimeout`
  — sets `clusterSummaryTimeout` to a generous 5s and `liveListTimeout` to
  50ms, against a permanently-blocked pods List call, and asserts the
  request completes in well under 1s (proving `liveListTimeout`, not the
  outer bound, is what stopped the wait) while nodes/services — concurrent
  calls that were never blocked — still return real data. Confirmed clean
  under `go test -race` and the full existing `handler_summary_fanout_test.go`
  suite (the prior hung-forever tests) still passes unmodified.
  **Still not addressed (separate, larger architecture question, correctly
  out of scope for a bounded fix):** Headlamp's model fetches resources
  lazily per page, never blocking one eager ~26-kind fan-out behind a
  single landing-page summary; this fix bounds the WORST-CASE latency
  tightly but doesn't change the eager-fan-out shape itself. If the
  dashboard still feels slow to first-paint after this (as opposed to
  "slow once in a while when it retries"), that's the next place to
  look — candidate directions noted here for whoever picks it up: partial/
  incremental summary responses, a visible informer-sync-progress
  indicator instead of an undifferentiated spinner, or pre-warming
  informers at cluster-registration time instead of on first dashboard
  visit.

- **Follow-up (2026-12-05): real informer-sync progress instead of an
  undifferentiated "Connecting…" spinner.** The previous slow-connect fix
  (above) bounds worst-case latency but doesn't tell the user anything
  about what's actually happening during a brand-new connection's warm-up
  — "Connecting…" looks identical whether the cluster is seconds away or
  permanently stuck. `InformerManager` only ever exposed `HasSynced()`
  (one all-or-nothing bool for the whole ~34-kind main factory) — no way
  to report partial progress.
  Added `InformerManager.SyncProgress() (synced, total int)`
  (`internal/k8s/informer.go`), counting each registered informer's own
  `HasSynced()`. Needed plumbing first: most `setupXInformer` functions
  register their store directly (`im.stores["Kind"] =
  informer.GetIndexer()`) rather than through the one shared helper
  (`setupInformer`) — only 12 of ~34 kinds went through it. Added an
  `informers map[string]cache.SharedIndexInformer` field alongside the
  existing `stores` map, populated at the same ~34 call sites (one
  mechanical, scripted change — `im.stores["Kind"] = ...` and
  `im.informers["Kind"] = informer` always appear as a pair now).
  Surfaced via two new fields on `models.ClusterSummary`
  (`InformerCachesSynced`/`InformerCachesTotal`), populated in
  `buildClusterSummary` right after the summary struct is built.
  Frontend: `ClusterHealthWidget.tsx`'s "Connecting to cluster…" state now
  reads `useClusterSummary` (same query `useHealthScore` already fetches
  internally — React Query dedupes, no extra request) and shows
  "Connecting to cluster… 18/26 resource caches ready" when the backend
  reports progress, falling back to the bare spinner text otherwise.
  Regression tests: `internal/k8s/informer_sync_progress_test.go` (4
  cases: nil-manager, before-start, after-start-fully-synced, and that
  both registration styles — shared helper and direct — count equally),
  `internal/api/rest/handler_sync_progress_test.go` (end-to-end: a real
  `InformerManager.Start()` against a fake clientset, asserting the HTTP
  response carries matching synced/total), `ClusterHealthWidget.test.tsx`'s
  new progress-text case. Full backend suite (`go test ./...`, plus
  `-race` on the touched packages) and frontend (`tsc`/`eslint`/`vitest`)
  clean.
  Also used this investigation to re-verify the original Oct-10 P0
  ("clicking an unreachable cluster froze the whole app") is still
  correctly fixed and not regressed: `AddCluster`'s connection test
  remains hard-capped at 5s server-side (`internal/service/
  cluster_service.go`'s `regCtx`), 20s client-side — confirmed by reading
  the code directly, not assumed. No fix needed there.

- **Architecture-level fix (2026-12-05): the summary endpoint no longer
  blocks on cluster network latency at all for cached resource kinds — a
  stability fix, not a retuned timeout.** The two prior slow-connect
  entries above (liveListTimeout, SyncProgress) made a cold connection's
  worst case bounded and visible, but every poll still attempted a live
  API round trip for every not-yet-synced kind — meaning response time
  still depended on the cluster's network latency, just capped at 4s
  instead of 20s. That's a tuned number, not a structural guarantee, and
  the user explicitly asked for the latter: "a stable solution that works
  anytime, not just tweaking."
  The actual fix: `buildClusterSummary`'s fan-out now checks whether an
  `InformerManager` exists for the cluster (`im != nil`) before ever
  attempting a live fallback for the ~24 of ~30 kinds that have a cache.
  If one exists, a cache miss means "not synced YET, but a background sync
  is already running" (confirmed by reading `GetInformerManager`'s
  `EnsureActive` lifecycle, `internal/service/cluster_service.go` —
  informers start on first touch, independent of whether this particular
  request waits for them) — so the live call is skipped entirely, the
  field is left at its zero value, and `trackErr(errCacheNotYetSynced)`
  keeps the existing partial-result contract (`failedListCalls` →
  `HealthReason`) honest about it. Only the 6 kinds that have NO cache at
  all (EndpointSlice, LimitRange, ResourceQuota, PriorityClass,
  Mutating/ValidatingWebhookConfiguration) still make a live call every
  time, bounded by `liveListTimeout` as before — there's nothing else that
  would ever populate them.
  Net effect: a brand-new connection's dashboard summary now returns
  near-instantly regardless of how slow or fast the cluster's network
  link is, with real counts filling in on subsequent polls as the
  background sync (already running) catches up — exactly the Headlamp-
  style "never block the UI on network latency" property, achieved
  without replacing the eager ~26-kind fan-out architecture itself (a
  materially larger, higher-risk rewrite that would need its own dedicated
  session with a live cluster to validate against).
  Regression test:
  `handler_no_live_fallback_when_warming_test.go`'s
  `TestBuildClusterSummary_SkipsLiveFallbackEntirelyWhenInformerManagerExistsButCold`
  — uses a pods client that blocks forever if its List is ever called at
  all (not merely slow), against a real, deliberately-unstarted
  `InformerManager`, and asserts both that the request returns in well
  under 1s AND that the blocking client's List was never invoked — proving
  the live call is skipped outright, not just bounded. Confirmed existing
  tests (`TestBuildClusterSummary_OneHungResourceTypeIsBoundedAndDoesNotCorruptOthers`,
  the `liveListTimeout` test, the `SyncProgress` test) still pass unchanged
  — they use a nil `InformerManager`, which correctly preserves the
  original bounded-live-call behavior, confirming this change is additive,
  not a regression of the prior two fixes. Full backend suite
  (`go test ./...`) and `go vet ./...` clean.
  Confirmed NOT affected: Fleet's overview path
  (`internal/service/cluster_service.go`'s own `GetClusterSummary`) is a
  completely separate implementation from `buildClusterSummary` — this
  change has zero blast radius into Fleet.

- **Core-layer robustness pass at scale — 50/5k/10k pods (2026-12-05).**
  User explicitly asked to deprioritize blast-radius/intelligence work and
  instead harden the core layer (cluster connect, resource browsing,
  workload actions) for enterprise-scale clusters before any further
  analysis-feature work. Three parallel audits (backend list/watch path,
  frontend resource pages, cluster connection/discovery) found and this
  pass fixed:
  - **P0 — 10 resource-list pages (Deployments/Services/StatefulSets/
    DaemonSets/Jobs/CronJobs/Ingresses/ConfigMaps/Secrets/
    PersistentVolumeClaims) fetched up to 5,000 full objects per request
    and rendered every row unvirtualized.** At enterprise scale this is
    the literal "browser tab hangs" failure mode. Pods.tsx/ReplicaSets.tsx
    already had the right pattern — `useServerPaginatedResourceList`
    (server-side limit+offset+search+sort, page size capped at 100).
    Ported all 10 pages to it. ConfigMaps/Secrets/PVCs' stats cards
    (large/binary/immutable/in-use counts) still need a cluster-wide view
    a backend aggregate doesn't yet provide, so those three keep their
    full-list fetch for stats only — same cost as before, not worse, and
    called out here as a follow-up needing a backend aggregate endpoint
    rather than silently left as-is.
    `Nodes.tsx` still does one unbounded full-pod fetch to compute
    per-node pod counts — this needs a backend aggregate (node→pod-count)
    to fix properly; no frontend-only fix exists since it genuinely needs
    every pod's `nodeName`. Flagged, not fixed — needs its own backend
    task.
  - **P1 — WebSocket broadcaster had no debounce/coalescing**
    (`internal/api/websocket/handler.go`'s `SetupInformerHandlers`): every
    informer event for 26 kinds broadcast immediately into a
    256-slot-bounded channel that drops/disconnects clients on overflow —
    exactly what a rolling deploy's event burst on a large cluster would
    trigger, at the worst possible moment. Added
    `resourceEventDebouncer` (50ms window, test-overridable via
    `wsResourceEventDebounceWindow`), coalescing repeated events on the
    same object into one broadcast per window. Does not reduce
    distinct-object burst volume by design — only redundant repeat
    traffic from flapping/thrashing objects, which is the actual overflow
    trigger. Regression tests: `debounce_test.go`.
  - **P1 — "not actually exotic" sort keys were still O(cluster-size) per
    request regardless of page size** (`internal/k8s/informer.go`'s
    `ListFromCacheWithPagination`): the existing fast-path pagination only
    covered name/namespace/creationTimestamp. `status.phase`, `restarts`,
    `spec.nodeName`, `status.podIP`, `spec.replicas`, `status.replicas`,
    `status.readyReplicas` — the most-clicked Pods/Deployments columns in
    practice — still did `ToUnstructured` reflection + a full sort over
    every cached object every request. Extended the fast path with typed
    field access for all of these. Regression tests:
    `informer_pagination_fastpath_extended_test.go`.
  - **P1 — mid-session watch-drop was invisible, not just unverified.**
    Investigated: client-go's reflector does relist/resume automatically
    on a watch error (cache correctness was never at risk), but
    `HasSynced()`/`SyncProgress()` only ever go false→true and stay true
    forever by client-go's own contract — so a cluster silently
    relisting after a connection blip looked identical to one that had
    been rock-solid the whole time, with zero signal either way. Added
    `SetWatchErrorHandler` wiring (installed before any factory starts,
    as client-go requires) that logs clearly and records a per-kind
    timestamp; `InformerManager.IsResyncing()` reports true for ~30s
    after a watch error (test-overridable), self-clearing without needing
    a success callback — the same "sticky signal that doesn't get
    silently overwritten" principle as `ClusterGraphEngine.syncWarning`
    (Phase 0 P1 follow-up #3, above), applied to `InformerManager`.
    Wired into `ClusterSummary.InformerResyncing` (new additive,
    `omitempty` JSON field) — backend-only for now; a frontend
    "resyncing" badge is a follow-up, not part of this fix.
    Regression tests: `informer_watch_error_test.go`.
  - **P2 — log `tail` had no upper bound** (`internal/api/rest/logs.go`):
    `tail=99999999` would stream unbounded. Added `clampTailLines`,
    capped at 10,000, clamps rather than errors. Regression test:
    `logs_tail_cap_test.go`.
  **Confirmed already solid, no action needed:** multi-cluster informer
  startup is properly isolated (per-cluster `singleflight.Group` + mutex,
  confirmed no global lock spans client resolution or informer start —
  several large clusters added simultaneously sync independently); the
  existing `ENTERPRISE-SCALE-RELIABILITY-REPORT.md` campaign's bounded
  fan-out, lazy informer lifecycle, and name/namespace/creationTimestamp
  fast-path pagination all still hold up on direct re-read.
  **Still open, correctly deferred (needs its own task):** Topology's
  namespace-drill-down worst case at 5-10k pods remains untested against
  a real large cluster (`ENTERPRISE-SCALE-RELIABILITY-REPORT.md` §20
  item 1) — full build/vet/`-race` test suite clean across all backend
  packages; frontend `tsc -p tsconfig.app.json` shows zero new errors
  (confirmed by diffing error output against the pre-change baseline) and
  the full `vitest run src/pages` suite (70 passed, 1 skipped) is
  unaffected.

- **Core-layer robustness pass, follow-ups closed (2026-12-05).** Two
  items deferred from the same-day scale pass above (needs a backend
  aggregate, not a frontend patch) are now closed:
  - **Nodes.tsx's redundant unbounded pod fetch** (used only to compute
    per-node pod counts, duplicating Pods.tsx's own fetch) replaced with
    a new `GET /clusters/{clusterId}/resources/pods/counts-by-node`
    aggregate, computed server-side from the informer cache.
  - **ConfigMaps/Secrets/PersistentVolumeClaims stats cards** replaced
    their full-list client fetch with new per-kind `.../resources/
    {configmaps,secrets,persistentvolumeclaims}/stats` aggregates.
    **Found a real correctness bug while fixing the perf one**:
    ConfigMaps.tsx's `inUse`/`unused` stat tiles computed "is this
    ConfigMap referenced by anything" via one backend HTTP call per
    ConfigMap (`useQueries`), capped at the first 100 — on any cluster
    with more than 100 ConfigMaps, those stat tiles were silently wrong,
    not just slow, undercounting `inUse` for every ConfigMap past the
    cap. The new `GetConfigMapStats` endpoint does one pass over all
    pods to build a referenced-keys set (reusing the existing
    `podReferencesConfigMap` detection logic, generalized to collect all
    references per pod in one pass instead of one query per ConfigMap),
    then one pass over all ConfigMaps — fixing the undercount and the
    N+1 in the same change. Regression test
    `TestGetConfigMapStats_InUseCorrectAcross150Items` proves 75/150
    reports correctly where the old 100-item-capped approach would have
    undercounted. Secrets.tsx was checked and ruled out — it has no
    equivalent all-items stat tile, only the already-bounded
    per-visible-row "Used By" tooltip, so no equivalent bug existed
    there. Each page's per-row "Used By"/"usage" column still uses the
    narrower, pre-existing per-visible-page lookup — unchanged, since
    that's a different, already-bounded concern from the stat tiles.
  - **Topology namespace-drill-down at 5-10k pod scale — investigated,
    confirmed already adequate, not a defect.** The other deferred item
    (`ENTERPRISE-SCALE-RELIABILITY-REPORT.md` §20 item 1). Traced the
    actual code path first: `useTopologyData.ts` already fires exactly
    one unscoped backend request regardless of whether 0, 1, or all N
    namespaces are selected — "expand many/all namespaces" is a
    client-side re-filter of already-fetched data (`filterByNamespaces`,
    O(nodes+edges), Set-based), never N backend round-trips; already
    proven by an existing test suite
    (`useTopologyData.test.tsx`). The genuinely untested variable was
    whether the single unscoped `Engine.BuildGraph` call stays fast when
    the cluster's objects are spread across many distinct namespaces —
    every prior benchmark hardcoded a single namespace. New load test
    (`internal/topology/namespace_scale_test.go`, same `fake.
    NewSimpleClientset` convention as `engine_resource_test.go`): 10,000
    pods + Deployment/ReplicaSet/Service/ConfigMap/Secret per namespace
    across 250 distinct namespaces. Measured: unscoped `BuildGraph`
    (the real "many/all namespaces" path) ~70-90ms for ~11,500 nodes;
    scoped to 1 namespace &lt;1ms, correctly returning only that
    namespace's 46 nodes (confirms `PruneDisconnectedClusterScoped` and
    namespace-scoped List calls take effect). No fix needed — this
    closes §20 item 1 as "tested, confirmed adequate," not "still
    unknown."
  Full backend suite (`go build`/`vet`/`test -race`, all packages) and
  frontend (`tsc -p tsconfig.app.json`, `vitest run src/pages` — 72
  passed/1 skipped) clean.

- **Desktop P0 — app unresponsive after closing the window until force-quit
  and relaunch; verified fix (2026-12-05).** User-reported (multiple Mac
  users): after clicking the window's close button, the app stays in the
  Dock, but clicking the Dock icon to reopen it does nothing — the user
  has to force-quit and relaunch.
  **Root cause, confirmed by reading the code:**
  `kubilitics-desktop/src-tauri/src/main.rs`'s window `CloseRequested`
  handler hides (not closes) the main window — "minimize to tray" by
  design — but the only code paths that called `window.show()` +
  `window.set_focus()` again were wired to the tray (menu-bar) icon's
  click handler, never to `RunEvent::Reopen` (Tauri's event for macOS's
  `applicationShouldHandleReopen`, fired when the Dock icon is clicked to
  reactivate a backgrounded app with no visible windows). Clicking the
  Dock icon after closing the window had no handler at all — the app
  looked "open" (process alive, Dock icon present) but nothing brought
  the window back.
  **Fix:** added a `#[cfg(target_os = "macos")] RunEvent::Reopen` arm
  that calls the same `window.show()` + `window.set_focus()` the tray
  handler already used.
  **Live-verified, not just read**: built a real signed `Kubilitics.app`
  (`APPLE_SIGNING_IDENTITY` + `npm run build`, hardened runtime, matching
  production bundling — not the unsigned dev binary) and reproduced the
  full user flow end to end: launched via `open`, confirmed a real
  visible window, closed it via the native red close button (window
  correctly disappears from the OS window list, process stays alive),
  clicked the Dock icon, confirmed the window reappears, and confirmed it
  is genuinely responsive — not just visually present — by clicking
  through to open a cluster and land on a fully interactive Dashboard
  (real navigation, not a frozen screenshot). Quit via the app's own menu
  afterward; confirmed the backend/brain sidecars shut down cleanly with
  no orphaned processes (the existing `RunEvent::Exit` cleanup, unaffected
  by this change, still works).
  **A false lead ruled out before shipping, not just assumed away**:
  testing this first against the unsigned `cargo tauri dev` binary (not a
  proper `.app` bundle) reproduced a DIFFERENT, more severe symptom —
  `Reopen` fired correctly and `window.show()`/`set_focus()` both
  returned success and `is_visible()` reported `true`, yet no window
  ever appeared on screen at all (confirmed via both the OS window list
  and Mission Control showing zero windows for the process). Rebuilding
  as a real signed bundle and testing again showed this did NOT
  reproduce there — the dev-mode-only symptom was a `cargo run`
  dev-tooling artifact (likely related to running an unsigned, unbundled
  binary outside normal LaunchServices registration), not a defect
  reachable by real users running the signed, bundled, distributed app.
  Recorded here specifically so a future session doesn't mistake dev-mode
  testing for production verification on this exact bug again.

- **"Checking connection…" never resolving — root-caused live and fixed
  (2026-12-05).** User-reported: a registered cluster can show "Checking
  connection…" on the cluster picker forever — no competitor tool has an
  equivalent indefinite spinner.
  **Root cause, confirmed via a real reproduction, not guessed:** found
  while live-testing the desktop reopen fix (above) — two registered
  clusters (`kind-kong-workshop`, `kind-nightshift-dev`) whose kubeconfig
  contexts no longer existed were logged as skipped at startup
  (`LoadClustersFromRepo`: `"failed to build config: context ... does not
  exist"`), and on the actual running instance they were stuck showing
  "Checking connection…" indefinitely. Traced to
  `cmd/server/main.go`'s reachability checker
  (`discoveryMgr.SetReachabilityChecker`): when `clusterService.GetClient`
  fails — which it always will for a cluster with no live client, exactly
  this orphaned-context case — it returned a bare
  `ReachabilityStatus{Reachable: false}`, leaving `LastCheckedAt` at its
  zero value. `ClusterPickerPage.tsx`'s merge logic
  (`!r.last_checked_at ? 'checking' : r.reachable ? 'reachable' :
  'unreachable'`) can't tell "never checked yet" apart from "checked, no
  client exists" — both read as a zero/absent timestamp — so this
  category of cluster was permanently misclassified as "still checking"
  instead of settling to "Unreachable."
  **Fix:** "no live client" is itself a definitive, real-time
  reachability result, not an absence of one — `newReachabilityChecker`
  (extracted to `cmd/server/reachability_checker.go` for testability) now
  returns `LastCheckedAt: time.Now()` and the `GetClient` error as
  `LastError` on this path, so the frontend correctly resolves to
  "Unreachable" instead of spinning forever. The success path (a client
  does exist) is unchanged.
  Regression test:
  `reachability_checker_test.go`'s
  `TestNewReachabilityChecker_NoClientGetsRealTimestampNotZeroValue`,
  against a narrow `clientGetter` fake (not the full `ClusterService`
  interface) asserting `LastCheckedAt` is a real, current timestamp and
  `LastError` is populated. Full backend suite (`go build`/`vet`/`test
  -race`, all packages) clean.

- **Fleet page cluster list could disagree with sidebar/header cluster
  list (2026-10-24, committed 2026-12-05).** User-reported: "so many
  discrepancies... couldn't understand which one is true." Two separate,
  pre-existing root causes:
  1. `GetFleetOverview`/`GetFleetSearch` (`internal/api/rest/fleet.go`)
     called `clusterService.ListClusters` directly, skipping the
     BE-AUTHZ-001 per-user permission filter `ListClusters` (the
     sidebar/header's source) applies — in auth-enabled mode, a
     non-admin user's Fleet page could show clusters the sidebar
     correctly hid. Fixed by extracting the filter into
     `Handler.filterClustersByUserPermission` and calling it from all
     three call sites, so they can't drift again. Regression test:
     `TestGetFleetOverview_AppliesSamePermissionFilterAsListClusters`.
  2. The two frontend hooks backing these surfaces
     (`useClustersFromBackend` for the sidebar/header, `useFleetOverview`
     for Fleet) hit different endpoints with no shared cache, and had
     asymmetric polling — Fleet self-heals every 30s, the sidebar/header
     hook only refetched on mount/focus/manual invalidation. Fixed by
     giving `useClustersFromBackend` the same 30s `refetchInterval`.
  Also closed out the last two stragglers from the same-day graph-
  canonicalization sweep (`a685468e`): `internal/fleet/aggregator.go`
  and `comparison.go` inlined their own SPOF/criticality cutoffs
  (`replicas <= 1 && !hasHPA && fanIn > 0`, `score >= 70.0`) instead of
  using the canonical `graph.GraphSnapshot.IsSPOF`/`CriticalityLevel` —
  one of these was off by one at the exact boundary score (`>= 70` vs.
  the canonical `> 70`). Now both call the canonical implementation.
  Full backend suite (`go build`/`vet`/`test -race` on the touched
  packages) and frontend `tsc` clean.
