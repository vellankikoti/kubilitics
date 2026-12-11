# Known Issues (Kubilitics)

Tracked, intentionally deferred items. Check here before "discovering"
these again.

## Deferred — needs its own task, not a quick fix

### node-drain failure mode has no REST endpoint
`computeNodeDrain` (`internal/graph/snapshot.go`) is fully implemented and
tested at the graph-package level (including the cascade simulation —
see below), but no REST route constructs a Node `ResourceRef` and calls
it with `FailureModeNodeDrain`. `GetBlastRadius`'s route
(`/clusters/{clusterId}/blast-radius/{namespace}/{kind}/{name}`) requires
a non-empty `namespace` path segment, which a cluster-scoped `Node`
resource doesn't have — confirmed live (2026-10-24) by attempting to hit
it against a real kind cluster. Found while live-verifying the Blast
Radius cascade-modeling upgrade; not fixed as part of that work since it's
a separate, pre-existing routing gap, not a cascade-logic bug. Needs a
dedicated route (e.g. `/clusters/{clusterId}/blast-radius/node/{name}`)
or a namespace-optional variant of the existing one.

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


- **Criticality scoring: FMEA-style RPN combination replaces ad-hoc
  additive blend (2026-10-26).** The intelligence-layer review found
  `computeOverallCriticality`'s combination of the four sub-scores
  (resilience/exposure/recovery/impact) was a hand-picked weighted-
  additive blend with an unexplained `max()` between two terms —
  reasonable-looking, but not grounded in any named methodology, and
  structurally prone to letting a catastrophic score in one dimension
  get diluted by decent scores in others. Replaced with FMEA's Risk
  Priority Number (IEC 60812 / SAE J1739 / AIAG-VDA — the standard
  reliability-engineering method for combining severity/probability/
  detectability): `Occurrence=(100-Resilience)/100`,
  `Detection=(100-Recovery)/100`, `Severity=(Impact*0.6+Exposure*0.4)/100`,
  aggregated via geometric mean (`cbrt(Severity*Occurrence*Detection)*100`
  — not the raw product, which compresses too fast; the geometric mean is
  itself a recognized composite-index technique, same reasoning behind
  the UN Human Development Index methodology). `CriticalityLevel`
  thresholds (20/45/70) kept unchanged, verified to still fit.
  **Real bug found and fixed via live verification, not just unit
  tests**: `computeResilience`'s "Pod" case only ever checked
  `HasController`, ignoring the Replicas/HasHPA/HasPDB fields entirely —
  even though those are already resolved up to the owning workload by the
  caller. Every controlled Pod scored a flat 100 resilience regardless of
  its owner's real posture. Survivable under the old additive model
  (resilience capped at a 25% weight); fatal under RPN's multiplicative
  combination — a real coredns Pod (2 replicas, no HPA/PDB) scored
  criticality **0 ("low")** despite the new cascade engine correctly
  showing it takes down the `kube-dns` Service, because
  Resilience=100 → Occurrence=0 zeroed the whole product. Fixed by
  applying the same Deployment/StatefulSet scoring to a controlled Pod
  (the inputs now mean the same thing); re-verified live, score corrected
  to 21.28/"medium", consistent with the cascade finding. Regression
  test: `TestComputeResilience_ControlledPodReflectsOwnerPosture`.
  Sanity-checked against two other real resources with genuinely zero
  dependents (`smoke-test`, `local-path-provisioner`) — both correctly
  score 0/"low" since Severity=0 legitimately dominates when nothing
  actually depends on the resource, confirming the model isn't just
  inflated across the board.

- **Risk Ranking: worst-case-dominated namespace score + resource-level
  Risk Register replaces two divergent formulas (2026-10-26).** The
  intelligence-layer review found Risk Ranking had two separate
  problems, in two separate implementations that predated Features 1-3
  entirely (written 2026-10-23):
  - `health.ComputeRiskRanking` computed a namespace's risk as
    `100 - healthScore`, where `healthScore` is a linear weighted
    average of 6 presence/absence components. A namespace with 20
    workloads where 1 is a severe SPOF scored `spof_density = 19/20 =
    0.95` — the SPOF barely dented the blended score. The exact dilution
    bug Feature 2 already fixed at the node level (additive blend → FMEA
    RPN geometric mean), never carried up to the namespace level.
  - `reports.buildRiskSection` was a SECOND, entirely independent
    formula (`avgCriticalityScore + 5.0*spofCount`, capped at 100) that
    could and did disagree with the first for the same cluster — the
    same "two sources of truth drift apart" bug class as the earlier
    Fleet/sidebar cluster-list inconsistency fix.
  Fixed by: (1) `ComputeRiskRanking` now takes the **max** RPN
  criticality score (`CriticalityInfo.Score`, Feature 2's `NodeScores`)
  across a namespace's workloads instead of inverting the averaged
  health score — "worst case dominates," the same principle Feature 2
  applied, now one level up; the 6-component `NamespaceHealth` engine
  itself is untouched, only `RiskScore`'s derivation changed. (2) Added
  `RiskRanking.TopFindings []RankedFinding` — a cluster-wide, top-10,
  resource-identified Risk Register (not just namespace buckets), built
  from the same `CriticalityInfo` data already flowing through the
  `ClusterData` interface, with `Reasons` derived from the same
  SPOF/PDB/HPA signals `detectRisks` already checks. (3)
  `reports.buildRiskSection`'s divergent formula was deleted outright
  and replaced with a thin mapper over the now-canonical
  `health.ComputeRiskRanking` — eliminating the second formula instead
  of aligning it, since it would only drift again. `GenerateReport` now
  computes the health report once, shared by both the risk section and
  the executive summary, instead of twice.
  Live-verified against a real kind cluster: `kube-system` (home of the
  Feature-3-flagged `coredns` SPOF) now correctly ranks highest
  (risk_score 18.49, matching `coredns`'s own RPN score exactly) with a
  `TopFindings` entry naming `coredns` and its SPOF/no-PDB/no-HPA
  reasons; the resilience report's `risk_ranking` section now returns
  the identical numbers as the dedicated `/risk-ranking` endpoint for
  the same cluster — the divergence is gone.
  This closes the four-feature intelligence-layer upgrade program
  (Blast Radius cascade modeling, Criticality Scoring RPN, SPOF
  Detection articulation points, Risk Ranking).

- **Intelligence Phase 0 P1 follow-up #5 — health-naming disambiguation,
  and a new third "health" duplicate flagged (2026-11-11).** The Phase
  0 audit's last P1 item: `internal/healthscore` (live operational
  health — crash-loops/OOM/node-ready, "is anything broken right now")
  and `internal/intelligence/health` (structural resilience posture —
  SPOF density/PDB/HPA coverage, "how well-architected is this
  namespace") are two genuinely different, correctly-separate
  computations (confirmed: no formula secretly blends them) both
  surfaced to users as "cluster health" with zero disambiguation — a
  naming/documentation problem, not a code-merge candidate, per the
  audit's own conclusion. Fixed with the audit's recommended
  low-risk option: added clear, cross-referencing package doc comments
  to both packages stating what each measures and explicitly pointing
  to the other; renamed the unexported, single-call-site
  `computeClusterHealth` (`internal/api/rest/handler.go`) to
  `computeLiveOperationalHealth` for local clarity where both concepts
  live in the same file. No API/route/frontend changes — deliberately
  out of scope, since the existing JSON contract (`HealthStatus`/
  `HealthReason` on `ClusterSummary`, `/clusters/{id}/health`) is a
  breaking-change risk for a naming issue, not a functional one.
  **New finding surfaced while confirming no stale references
  remained**: a **third**, previously undiscovered duplicate —
  `internal/service/cluster_service.go`'s `computeClusterHealthStatus`
  is yet another independent, hand-rolled live-health heuristic
  (simple node-ready / pod-failure-ratio thresholds), not reusing
  `internal/healthscore` at all. Flagged for the gap register, not
  fixed in this pass — consistent with this program's own discipline
  of recording rather than auto-implementing newly-found items outside
  the current scope.
  **A real data race caught by `-race`, not just a code-review
  oversight**: the first version of Phase 0 P1 follow-up #3's fix
  (sync-timeout testability) used a shared package-level
  `var initialSyncTimeout`, mutated directly by its own tests. Running
  the full suite surfaced a genuine `WARNING: DATA RACE` — an earlier
  `lifecycle_test.go` test's `Start()`-spawned background goroutine
  (not joined when that test function returned) was still reading the
  var when a later test wrote to it. Fixed by moving the timeout to a
  per-engine `ClusterGraphEngine.syncTimeout` field, set once before
  `Start()` on each test's own engine instance — race-free by
  construction, not by luck. Confirmed via 5 consecutive clean
  `-race` runs of the graph package plus a clean full-backend run
  afterward. This is the second real bug this program's own
  verification discipline caught mid-pass (after Phase 2's DaemonSet-
  pod regression) — both were found specifically because testing and
  live verification were never skipped in favor of "it builds."

- **Intelligence Phase 0 P1 follow-up #4 — SPOF reason text now
  surfaces the articulation-point cause (2026-11-11).** The Phase 0
  audit found `internal/intelligence/spof/inventory.go`'s
  `determineSPOFReason`/`generateRemediations` only ever checked
  capacity signals (`Replicas`/`HasPDB`/`FanIn`) — `NodeInfo` had no
  field for the topological half of `IsSPOF` (graph articulation
  points). Since `Replicas` is `0` for every non-workload kind
  (ConfigMap/Secret/PVC/NetworkPolicy/Node — `getReplicaCountFromResources`
  only resolves Deployment/StatefulSet/DaemonSet/ReplicaSet), a resource
  flagged `IsSPOF` **solely** because it's a genuine articulation point
  got "Single replica — no redundancy if this pod fails" and a full
  scale/HPA/PDB/topology-spread remediation set — all nonsensical for a
  kind with no replicas at all. Confirmed earlier in this program
  (Intelligence Phase 2): `ConfigMap/kube-system/kube-root-ca.crt` hit
  exactly this path when flagged via articulation point.
  Fixed by threading `IsArticulationPoint` through to `NodeInfo` (one
  construction site, `internal/api/rest/spof_handler.go`, confirmed via
  repo-wide grep) and checking it **first**, ahead of the capacity
  branches, in both functions: a distinct, honest reason
  ("No alternate path in the dependency graph — this resource
  structurally bridges otherwise-disconnected resources",
  code `topological-bridge`) and a `redundant-path` remediation instead
  of the replica-based ones, which are now gated on `Replicas > 0` so
  they're only offered for kinds that actually have a replica concept.
  A workload that's both a bridge and under-replicated gets both pieces
  of advice — this isn't an either/or.
  7 new unit tests (new `inventory_test.go`) + full backend race suite:
  0 failures. Live-verified against `kind-kubilitics-phase-e`:
  `Node/kubilitics-phase-e-control-plane`, flagged SPOF via articulation
  point, now gets `topological-bridge` with **only** the `redundant-path`
  remediation (previously would have gotten the full nonsensical
  scale/HPA/PDB/topology-spread set); `coredns` Deployment (also an
  articulation point in this check) correctly keeps `hpa`/`pdb` advice
  alongside `redundant-path` since it genuinely lacks both and has a
  real replica count. `kindnet-h82bb`/`kube-proxy-z79fc`/DaemonSets
  remain correctly absent from `/spofs` — no regression.

- **Intelligence Phase 0 P1 follow-up #3 — ClusterGraphEngine RBAC/sync-
  failure visibility (2026-11-11).** The Phase 0 audit found
  `ClusterGraphEngine.Start()`'s initial `WaitForCacheSync(ctx.Done())`
  call discarded its return value (a `map[reflect.Type]bool` naming
  exactly which informer types did/didn't sync) and had no timeout of
  its own — `ctx` is the engine's full lifecycle context, cancelled
  only on `Stop()`. A single resource kind whose informer could never
  sync (most commonly 403 Forbidden from a restrictive RBAC role, but
  also any sustained connectivity issue) meant `rebuild()` never ran at
  all: the engine served the empty placeholder snapshot forever,
  `Status().Ready` stayed permanently `false`, with zero diagnostic
  signal anywhere about why. Fixed by: wrapping the initial sync wait in
  a bounded, test-overridable timeout (`initialSyncTimeout`, a `var`
  not `const`, default 60s); **using** the previously-discarded return
  map to identify exactly which kinds failed; and always calling
  `rebuild()` regardless, so the engine serves whatever DID sync instead
  of freezing entirely over one forbidden kind.
  **A real design flaw found and fixed via testing, not just the
  implementation**: the first version stored the degraded message in
  the existing `e.lastError` field — which gets unconditionally
  overwritten to `""` on every successful `rebuild()`, including the
  routine debounced rebuilds `markDirty()` schedules for the Add events
  of the kinds that DID sync (2s debounce). The message was silently
  erased within one debounce cycle, in production as much as in the
  test that caught it. Fixed by adding a separate, sticky
  `e.syncWarning` field that `Status()` merges in independently of
  `lastError`'s own churn — a kind that failed its initial sync almost
  certainly won't start syncing later without an RBAC change, which
  needs a new engine instance anyway, so persisting the warning for the
  engine's lifetime is the right default.
  2 new regression tests (`lifecycle_test.go`, using the existing
  `k8sfake` pattern + a `PrependReactor` returning `apierrors.NewForbidden`
  for Secrets): the forbidden-kind case becomes ready within the
  test-scoped timeout with a specific, named error, and the happy-path
  case stays error-free (explicit non-regression pin). Full backend
  race suite: 0 failures. Live-verified against
  `kind-kubilitics-phase-e`: the engine still starts and warms up
  normally; `kindnet-h82bb`/`kube-proxy-z79fc`/the DaemonSets remain
  correctly non-SPOF. (`coredns` Deployment showed `isSPOF: true` in
  this check, vs. `false` in some earlier passes' live checks —
  confirmed via `kubectl` its replicas/HPA/PDB are genuinely unchanged
  [2 replicas, no HPA, no PDB, a real capacity SPOF per the
  long-established rule]; the earlier `false` readings are explained by
  `fanIn` depending on the `kube-dns` Service edge resolving by
  snapshot-build time, which can vary run to run on a live,
  continuously-reconciling cluster — not a regression from this change,
  which touches only `Start()`'s sync-wait/error-surfacing logic, not
  SPOF/scoring.)
  Deliberately out of scope, per the approved plan: per-kind partial
  collection in `collectResources()` (today, any one kind's *steady-
  state* list error still aborts that whole rebuild attempt — a
  separate, larger refactor mirroring `internal/k8s/informer.go`'s
  aux-factory isolation) and per-informer `SetWatchErrorHandler` for
  ongoing watch errors after the initial sync window.

- **Intelligence Phase 0 P1 follow-up #2 — Service resilience now
  derived from its backing workload (2026-10-27).** The Phase 0 audit
  found `computeResilience`'s `"Service"` case
  (`internal/graph/scoring_v2.go`) appended a factor note *"Resilience
  from backing workload"* but never actually read
  `Replicas`/`HasHPA`/`HasPDB` — every Service in the cluster scored a
  flat 100 resilience regardless of its backing Deployment's real
  posture, directly understating its criticality (the same consequence
  class as the controlled-Pod resilience bug Feature 2 already fixed
  once this session). Fixed by: resolving each Service's backing
  workload via the existing Service→owner `"selects"` edge
  (`forward[key]` in `builder.go`'s per-node loop, same insertion point
  and map-iteration-order discipline as the adjacent Pod-owner
  resolution) and feeding its real replicas/HasHPA/HasPDB into the
  Service's own `ResilienceInput`; `computeResilience`'s `"Service"`
  case now applies the same Deployment/StatefulSet penalty formula.
  Multiple backing workloads (a broad selector matching pods from two
  distinct owners) resolve to the **worst** (lowest-replica) one —
  worst-case-dominates, the same principle Features 2 and 4 already
  established. A Service whose selector matches nothing (no resolvable
  backing workload — external/manually-managed Service) deliberately
  keeps the old flat-100 behavior, now with an honest factor note ("No
  backing workload resolved") instead of the previous, inaccurate one.
  6 new unit tests (`scoring_v2_test.go`) + 3 new `BuildSnapshot`-level
  tests (`builder_test.go`, including the worst-of-multiple-backing-
  workloads case) all pass; full backend race suite: 0 failures.
  Live-verified against `kind-kubilitics-phase-e`: the real `kube-dns`
  Service's Resilience sub-score is now **57** (was a flat 100),
  correctly showing "resilience from backing workload: 2 replica(s)" /
  "no autoscaler" / "no disruption budget" — exactly the real
  `coredns` Deployment's posture. `kindnet-h82bb`/`kube-proxy-z79fc`/
  `coredns` all remained correctly unaffected — no regression.

- **Intelligence Phase 0 P1 follow-up #1 — Node-to-Pod scheduling wired
  as a first-class graph edge (2026-10-26).** The Phase 0 audit found
  `corev1.Node` resources weren't collected by `ClusterGraphEngine` at
  all, and `pod.Spec.NodeName` was captured only into a side-map
  (`GraphSnapshot.PodNodes`) consumed solely by `computeNodeDrain`'s own
  direct scan — Node never participated in `Forward`/`Reverse`
  adjacency, so Tarjan's articulation points and Brandes' betweenness
  centrality never accounted for node-level failure domains at all.
  Fixed, purely additively (PodNodes/computeNodeDrain untouched, already
  correct): added Node collection to `internal/graph/engine.go`
  (informer + `collectResources`), registered Node as a graph node in
  `builder.go`, and a new `inferNodeSchedulingDeps` (`inference.go`)
  Pod→Node edge from `pod.Spec.NodeName`, existence-checked against the
  collected Node list (no phantom nodes, same discipline as Phase 2).
  A Node is deliberately NOT given the DaemonSet-style `IsSPOF`
  exclusion — a Node being a genuine structural bridge is a real,
  valuable finding, unlike a DaemonSet pod's expected, self-healing
  failure.
  **Scope finding, documented rather than silently discovered and
  dropped**: co-locating ALL of one Deployment's replicas on a single
  Node does NOT by itself make that Node a Tarjan articulation point —
  the Deployment's own "owns" edges already connect its replicas to each
  other independent of node placement, so an alternate path exists.
  "This Deployment has zero node-level redundancy" is a different,
  simpler aggregation question (count distinct NodeNames across a
  workload's pods) than graph connectivity, and is NOT solved by this
  pass — a good candidate for a dedicated, separately-scoped signal if
  node-spread awareness becomes a priority.
  Full backend race suite: 0 failures. Live-verified against
  `kind-kubilitics-phase-e`: the cluster's Node now appears as a
  connected graph node; `kindnet-h82bb`, `kube-proxy-z79fc`, and
  `coredns` all remain correctly unaffected (the exact live-only
  regression class the previous pass, Intelligence Phase 2, found and
  fixed for a different edge type — repeated here specifically because
  of that precedent, and this time clean on the first live check).

- **Intelligence Phase 2 — ConfigMap/Secret/PVC/PV/StorageClass/NetworkPolicy
  graph edges wired in (2026-10-26).** A multi-agent audit of the
  intelligence-upgrade program (Features 1-4) found a real P0 defect:
  `internal/graph/builder.go` registered ConfigMap, Secret, PVC, and
  NetworkPolicy as graph nodes but never connected them to anything —
  zero edges, ever (confirmed via exhaustive grep for `VolumeSource`/
  `EnvFrom`/`ClaimName` across the whole graph package). Deleting a
  ConfigMap mounted by 50 Pods showed **zero affected resources** in
  Blast Radius — a silent false negative. PersistentVolume and
  StorageClass weren't even collected by this engine at all. Fixed by:
  - Four new edge-inference functions in `internal/graph/inference.go`
    (`inferConfigDeps`, `inferStorageDeps`, `inferNetworkPolicyDeps`):
    Pod→ConfigMap/Secret/PVC (volumes, projected volumes, env, envFrom,
    imagePullSecrets), PVC→PV→StorageClass, NetworkPolicy→Pod
    (`spec.podSelector` only — NOT `ingress[].from`/`egress[].to` peer
    rules, which would be effective-traffic analysis, a separate,
    larger, explicitly out-of-scope concern). Missing targets create no
    phantom nodes; cross-namespace references correctly never match.
    This mirrors (doesn't import — incompatible types) already-correct,
    already-tested field-level logic discovered in
    `internal/topology/v2/relationships/{volume_mount,projected_volume,
    env_ref,storage,selector}.go`, written earlier for a different
    consumer (the topology-v2 visualization) — a third, independent
    relationship-inference engine. Unifying all three is flagged as a
    separate, larger refactor, not attempted here.
  - PersistentVolume and StorageClass informers/collection added to
    `internal/graph/engine.go`.
  - `internal/graph/spof.go`'s `isSPOFFromSignals`: replaced the
    `DaemonSet`-only blacklist with a `capacityScoredKinds` allowlist
    (`Deployment`/`StatefulSet`/`ReplicaSet`) — every other kind
    (including the newly-wired ConfigMap/Secret/PVC/NetworkPolicy, and
    pre-existing Service/Ingress/ServiceAccount) previously fell through
    to `getReplicaCountFromResources` returning 0, which the
    `surviving<=0` branch treated as "unconditionally capacity-exceeded"
    the instant `fanIn>0`. This was **already a latent pre-existing bug**
    for any Service fronted by an Ingress (also fixed by this change,
    confirmed via regression test) and would have made every single
    newly-wired ConfigMap/Secret/PVC/NetworkPolicy immediately flag as a
    capacity SPOF with a meaningless "0 replicas" reason.
  - **A real regression found and fixed via live verification, not just
    unit tests**: wiring the new ConfigMap edges made `kindnet-h82bb`/
    `kube-proxy-z79fc` (DaemonSet-owned pods, the canonical "not a SPOF"
    sanity check used throughout Features 1/3/4's own live verification)
    become genuine Tarjan articulation points — their DaemonSet's entire
    connection to the rest of the graph routed through that one pod's new
    "mounts" edge to `kube-root-ca.crt` (the auto-injected, boilerplate,
    per-namespace CA bundle nearly every pod references). Topologically
    correct, but DaemonSets run one pod per node by design — that pod
    failing is expected and self-healing, not a structural outage risk.
    Fixed by extending the existing DaemonSet exclusion in `IsSPOF`
    (`internal/graph/spof.go`) to BOTH halves (topological and capacity),
    not just capacity as before. Regression test:
    `TestBuildSnapshot_DaemonSetPodBridgingSharedConfigMapNotSPOF`.
    Confirmed live after the fix: `kindnet-h82bb`/`kube-proxy-z79fc` are
    correctly `isSPOF: false` again.
  - Live-verified against a real kind cluster: `ConfigMap/kube-system/
    coredns` now correctly shows 4 affected resources in blast radius
    (both coredns Pods via "mounts", the Deployment via "owns", the
    `kube-dns` Service via "selects" — the cascade model even propagates
    through it) — previously 0.
  - **Known limitation, not a bug**: `ConfigMap/kube-system/kube-root-ca.crt`
    (or any other boilerplate, auto-injected ConfigMap with very high
    fan-in) can flip in and out of being a genuine Tarjan articulation
    point as the live cluster's pod set changes slightly — structurally
    accurate per the algorithm, but the SPOF reason-text generator
    (`internal/intelligence/spof/inventory.go`'s `determineSPOFReason`)
    has no branch for the topological cause and would show a misleading
    "single replica" reason if this ever surfaces for a non-Pod kind.
    This is the already-identified, separately-scoped P1 follow-up
    ("explicit articulation-point explanations in SPOF findings") from
    the Phase 0 audit — not fixed in this pass.
  - Full backend race suite: 0 failures. 23 new regression tests across
    `inference_config_test.go` and `builder_test.go`, including the
    exact 50-Pod-mounting-one-ConfigMap reproduction of the original
    defect report, asserting exact affected resource identities.
  - Remaining P1 follow-ups from the same audit, separately scoped, not
    touched in this pass: Node-to-Pod scheduling as a first-class graph
    edge (SPOF/betweenness currently never see node-level failure
    domains), Service-kind resilience hardcoded to 100 (never actually
    derives from its backing workload), `ClusterGraphEngine`'s own
    informer path having no RBAC/sync-failure visibility, and
    `internal/healthscore` vs `internal/intelligence/health` being two
    disconnected concepts both surfaced to users as "health."

- **SPOF Detection: topological articulation points added alongside a
  cascade-consistent capacity check (2026-10-26).** The intelligence-layer
  review found `isSPOFFromSignals` was a pure capacity heuristic
  (`replicas <= 1 && !hasHPA && fanIn > 0`) with no notion of graph
  *structure* — a resource with 5 healthy replicas could still be a true
  single point of failure if it's the only path connecting two parts of
  the dependency graph, which the old rule could never express. It also
  disagreed with Feature 1's own cascade model on `coredns` (2 replicas,
  no HPA): the cascade engine correctly showed losing 1 of 2 replicas
  cascades, but the old SPOF rule didn't flag it (`replicas<=1` is false
  for `replicas==2`). Replaced with
  `IsSPOF = ArticulationPoint(node) || CapacitySPOF(node)` — two
  independently-grounded, independently-testable conditions, not one
  combined heuristic (topological and capacity SPOF-ness are genuinely
  different failure mechanisms in network-reliability analysis: no
  alternate path at all, vs. insufficient redundancy along an existing
  path):
  - `internal/graph/articulation.go` (new) — Tarjan's algorithm
    (1972, the standard DFS discovery-time/low-link method for cut-vertex
    detection, O(V+E)), iterative to avoid recursion-depth risk on large
    clusters. Computed once per `BuildSnapshot`, reusing the same
    undirected adjacency Feature 1's betweenness centrality already
    builds (`buildUndirectedAdjacency`) — no new adjacency construction.
    New `GraphSnapshot.NodeArticulationPoint map[string]bool` field.
  - `isSPOFFromSignals` rewritten to use the *same*
    `cascadeOverloadThreshold`/HPA-ceiling arithmetic as
    `cascade.go`'s per-workload capacity check, instead of an
    independently-invented threshold: losing your only/last replica is
    unconditionally a SPOF (`surviving<=0`); otherwise a SPOF if the
    resulting load factor exceeds the 1.2x overload threshold and HPA
    headroom doesn't cover it. This is a deliberate, documented widening
    — `coredns` (2 replicas, no HPA) now correctly flags, matching what
    the cascade engine already independently demonstrated in Feature 1.
  - `IsSPOF` checks `NodeArticulationPoint` first, then falls through to
    the capacity check — a resource can be a SPOF for either reason,
    independently of the other.
  - `detectRisks`'s SPOF risk-indicator text deliberately stays
    capacity-only (no graph-topology access at that call site, and "single
    replica with dependents" is naturally a capacity statement) — not
    extended to mention topological SPOF-ness in this pass; recorded here
    so it isn't mistaken for an oversight later.
  - Live-verified against a real kind cluster: `coredns` (both pods and
    the Deployment) now correctly appear in `/spofs` and
    `/topology/criticality` with `isSPOF: true` — the headline,
    demonstrable improvement. `kindnet-h82bb`/`kube-proxy-z79fc`
    (DaemonSet-owned pods, Feature 1's own live-test resources) correctly
    remain `isSPOF: false`, confirming the new articulation-point check
    doesn't sweep in resources it shouldn't.
  - Intentional capacity-SPOF widening rippled into existing fixture-based
    tests across `graph`, `simulation`, and `autopilot` (e.g. a 3-replica,
    no-HPA `payment-svc` now correctly flags SPOF where the old
    `replicas<=1` rule missed it) — all updated with comments explaining
    the behavior change is expected, not a regression to route around.
  - Risk Ranking (Feature 4) remains a separate, not-yet-started feature
    in the same program.

- **Blast Radius: real cascade modeling added (2026-10-24).** The
  intelligence-layer review found Blast Radius was deterministic BFS
  reachability only — "everything downstream is affected," no distinction
  between a dependency that degrades gracefully and one that actually
  fails too. Added, on top of the existing BFS (not replacing it):
  - `internal/graph/betweenness.go` — Brandes' algorithm betweenness
    centrality, replacing the already-dead PageRank machinery
    (`simplePageRank`/`ComputeCriticalityScore`/`ScoringParams`, deleted).
    Blended with fan-in (not replacing it) in `computeExposure`'s
    no-OTel-data fallback.
  - `internal/graph/cascade.go` — `SimulateCascade`, a load-redistribution
    cascading-failure model (Motter–Lai, standard in
    critical-infrastructure/power-grid research): when a workload loses
    some but not all replicas, checks whether surviving capacity (current
    HPA `MaxReplicas` ceiling, newly captured in
    `GraphSnapshot.NodeMaxReplicas` — was parsed and discarded before)
    can absorb the redistributed load; only workloads that actually
    exceed capacity cascade onward to their own dependents. A workload
    that survives its own capacity check stops the cascade there — the
    precise, demonstrable difference from plain reachability.
  - New `BlastRadiusResult.Cascade` field (nullable; populated for
    pod-crash/workload-deletion/node-drain, omitted for
    namespace-deletion where "lost capacity" isn't coherent).
  - Live-verified against a real kind cluster: losing 1 of coredns' 2
    replicas (no HPA) correctly cascades to the `kube-dns` Service
    losing its only backing; a small loss relative to a large replica
    count (documented 1.2x overload threshold in `cascade.go`) correctly
    stays contained.
  - Monte Carlo confidence bands (run the model N times, report "87% of
    simulations stay contained") were explicitly deferred as a fast-follow
    — not built. Wiring real metrics-server CPU/memory utilization into
    the load model (currently a documented uniform-per-replica
    assumption) is the natural next precision upgrade. Frontend rendering
    of `Cascade` is not yet wired up — backend-first, data shape proven.
  - Criticality scoring, SPOF detection, and risk-ranking algorithm
    upgrades are separate, not-yet-started features in the same program.

- **P0 — app unresponsive after laptop sleep/wake until force-quit and
  relaunch (2026-10-24).** User-reported: after the laptop slept and was
  woken, the app showed as open in the macOS dock but the window never
  reappeared on click; only quitting and relaunching restored it.
  Diagnosed by reading the Tauri shell's event loop (not reproduced live —
  system-sleep timing isn't practically reproducible in an automated
  session; see `UNVERIFIED` note below): `kubilitics-desktop/src-tauri/src/main.rs`'s
  `.run(|app_handle, event| ...)` only matched `RunEvent::Exit`. The main
  window's `CloseRequested` handler hides (not closes) the window —
  "minimize to tray" — and the only code paths that show+focus it again
  were wired to the tray icon click (`tray.rs`), never to
  `RunEvent::Reopen`, Tauri's event for macOS's
  `applicationShouldHandleReopen` — the exact mechanism the OS uses when
  the dock icon is clicked to reactivate a backgrounded app, which is
  what happens after sleep/wake. Fixed by adding a `#[cfg(target_os =
  "macos")] RunEvent::Reopen` arm that calls the same `window.show()` +
  `window.set_focus()` the tray handler already used. Backend health-monitor
  loop, HTTP client (`AbortSignal.timeout()` on every fetch), and
  WebSocket reconnect (`visibilitychange`-triggered) were all checked and
  found already hardened against sleep/wake — not implicated.
  **UNVERIFIED — could not reproduce** the actual sleep/wake transition in
  this session (no way to suspend/resume this machine mid-session); the
  fix addresses the one concrete gap found by reading the event-loop code
  (a categorically absent handler, not a timing race), but if the symptom
  recurs after this fix ships, re-open and check for a wedged
  NSWindow/WKWebView independent of app-level event handling (would need
  Console.app log correlation around a real sleep/wake to diagnose).

- **P1 — Fleet page cluster list could disagree with sidebar/header
  cluster list (2026-10-24).** User-reported: "so many discrepancies...
  couldn't understand which one is true." Two separate, pre-existing root
  causes, both confirmed by reading the code:
  1. `GetFleetOverview` (`internal/api/rest/fleet.go`) called
     `clusterService.ListClusters` directly, skipping the BE-AUTHZ-001
     per-user permission filter `ListClusters` (the sidebar/header's
     source) applies — in auth-enabled mode, a non-admin user's Fleet
     page could show clusters the sidebar correctly hid. `GetFleetSearch`
     had the identical gap. Fixed by extracting the filter into
     `Handler.filterClustersByUserPermission` and calling it from all
     three call sites, so they can't drift again. Regression test:
     `TestGetFleetOverview_AppliesSamePermissionFilterAsListClusters`.
  2. The two frontend hooks backing these surfaces
     (`useClustersFromBackend` for the sidebar/header, `useFleetOverview`
     for Fleet) hit different endpoints with no shared cache, and had
     asymmetric polling — Fleet self-heals every 30s
     (`refetchInterval`), the sidebar/header hook only refetched on
     mount/focus/manual invalidation. After any backend blip or external
     cluster change, the sidebar could stay stale indefinitely relative
     to Fleet if the user didn't refocus the window. Fixed by giving
     `useClustersFromBackend` the same 30s `refetchInterval`. A prior
     "Headlamp-style cluster sync" (name+serverURL identity matching,
     shipped ~Apr 20) does NOT cover this gap — confirmed via git log
     that its files (`backendClusterAdapter.ts`, the old `clusterStore`)
     were deleted in a later refactor (`5bc5b2e4`), and even before that,
     it only ever governed which cluster is *active*, not why the two
     *list*-producing hooks disagree. A full architectural unification
     (one hook, one cache, for "the list of clusters") was deliberately
     NOT done here — out of scope for this fix, flagged as a good
     candidate for a dedicated session if the two surfaces drift again
     in a way this staleness fix doesn't cover.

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

- **P0 — dashboard showed contradictory, misleading states on a real
  enterprise OpenShift cluster, found and fixed live (2026-12-06).**
  User-reported with screenshots from a real ~1788-pod OpenShift cluster
  (IBM Cloud-hosted, IAM token auth) — none of this reproduced on the
  local `kind` clusters this project's own testing had used up to this
  point:
  - Dashboard's "Cluster Health" card read "100, Grade A, Good State"
    directly beside "Cluster Capacity: 0 nodes, 0 active pods" — for the
    same cluster, same moment.
  - A later screenshot of the same session showed BOTH cards correctly
    saying "Cluster unreachable — never successfully reached," while the
    sidebar's per-resource-kind badges showed a confusing mix: some kinds
    at 0 (Pods, ReplicaSets — the cluster's two highest-cardinality kinds)
    sitting beside others showing real, large numbers (Deployments: 230,
    StatefulSets: 28, DaemonSets: 24, Jobs: 170, CronJobs: 35).
  - A Pods page visited directly showed "0 pods / No Pods found" despite
    the sidebar badge having shown "Pods 1788" minutes earlier.
  **Two distinct, confirmed root causes — not guessed, each traced to the
  exact line and reproduced with a dedicated regression test:**
  1. **`OverviewCache.StartClusterCache`** (`internal/service/
     overview_cache.go`) seeds `entry.overview` with a fixed placeholder
     (`Score:100, Grade:"A", Status:"healthy"`, all-zero `Counts`) the
     INSTANT a cluster connects — before its informers have synced a
     single object — and `GetOverview` returned it immediately with
     `ok=true`, no signal telling it apart from a genuinely-computed
     result. On a tiny local test cluster, real data overwrites this
     placeholder within milliseconds (invisible); on a real ~1788-pod
     cluster the window is long enough to see, and this placeholder's
     literal values are exactly "100, Grade A, Good State" + "0 nodes, 0
     active pods" from the first screenshot. Fixed: added `ClusterOverview
     .Ready bool`, false at placeholder creation, flipped true only once
     `im.HasSynced()` (checked right after the informer-start goroutine's
     `im.Start()` returns, with a periodic-reconciliation-tick safety net
     for the case where the initial sync itself timed out and succeeded
     later via the background retry). `overview.go`'s separate raw-fallback
     path sets `Ready: true` unconditionally — it makes fresh live List
     calls every time, never a cached placeholder. Frontend:
     `useHealthScore` now treats `overviewQuery.data?.ready === false`
     (checked with `=== false`, not `!ready`, so an older cached response
     missing the field isn't wrongly trusted) the same as still-loading,
     so `ClusterHealthWidget` shows its existing loading state instead of
     the fabricated score. Regression tests:
     `overview_cache_ready_test.go` (placeholder is Ready:false
     immediately, flips true once a fake clientset's near-instant sync
     completes) and `useHealthScore.ready-gate.test.tsx` (the hook reports
     `isLoading:true` while `ready:false`, the real score once it flips).
     **A second, real concurrency bug found via `-race` while fixing
     this, not assumed**: `GetOverview` returned the live, mutable
     `*ClusterOverview` pointer directly — any caller reading its fields
     after the lock was released raced against every informer event
     handler mutating the same struct in place (the streaming/notify path
     already worked around this with its own manual deep-copy; the main
     `GetOverview` path, used by the primary `/overview` HTTP handler,
     did not). Fixed with a reusable `ClusterOverview.Clone()` method,
     used by both `GetOverview` and the streaming path (replacing its
     duplicated manual copy code). Confirmed via `go test -race`: failed
     before the fix, clean after, full `internal/service` suite still
     green.
  2. **Sidebar per-kind count mixing (`internal/api/rest/handler.go`'s
     `buildClusterSummary`, `useResourceCounts.ts`)**: the architecture-
     level "skip live fallback when cache is cold" fix shipped earlier
     this release (see above) made a resource kind whose informer hadn't
     finished its first sync (or whose live fallback failed/timed out)
     return a confident, indistinguishable-from-real **zero** — on a tiny
     cluster this cold window is sub-second and invisible; on the real
     ~1788-pod cluster it's long enough that users saw it. `trackErr` now
     records WHICH kind failed/is cold (not just a count), surfaced as a
     new `ClusterSummary.IncompleteKinds []string` field. `useResourceCounts
     .ts`'s `getCount` now checks each kind against `incomplete_kinds`
     individually — for a listed kind, it keeps showing that ONE kind's
     last confirmed-good cached value instead of the fresh (possibly
     zero) one, while every OTHER kind in the same response still updates
     normally. This is what stops a real Deployments count from sitting
     beside a stale-looking Pods zero: each kind's data now has its own
     independent "is this confirmed" signal instead of the whole response
     being trusted or distrusted as one unit. Regression tests:
     `handler_incomplete_kinds_test.go` (a cold cache names "pods" in
     IncompleteKinds while Reachable stays true) and a new case in
     `useResourceCounts.test.ts` (only the specific kind named in
     `incomplete_kinds` is preserved from cache; every other kind's fresh
     value comes through).
  **What this does NOT yet fully close**: this is two concrete, verified
  fixes for the exact mechanisms behind the reported screenshots — not a
  full architectural unification of every independent health/count
  computation path. A Headlamp-source comparison done as part of this
  investigation confirmed the deeper structural gap: Headlamp has exactly
  one function that derives a cluster's displayable status from one typed
  error shape, and one query-key convention (cluster id always in a fixed
  position) that every cache read/write/invalidation obeys — Kubilitics
  still has at least 3-4 independent health/count computation paths
  (`buildClusterSummary`'s own health calc, `OverviewCache`'s event-
  sourced hot path, `overview.go`'s raw-fallback path, and `intelligence/
  health.ComputeHealthReport`) that could in principle still disagree
  with each other in ways these two fixes don't cover. Flagged here as
  the real next step, not silently left implied-fixed.
  Full backend suite (`go build`/`vet`/`test -race`, all 69 packages) and
  frontend (`tsc`, `vitest run` — 141 files / 1117 tests, 1 skipped)
  clean.

- **The sidebar and health score now read the SAME canonical reachability
  signal everything else already used (2026-12-06, same investigation as
  the P0 above).** `useClusterReachability.ts` already existed and is
  explicitly documented as "THE ONLY HOOK ANY UI MAY GATE ON" for cluster
  reachability — `ClusterHealthWidget`/`ClusterCapacity` already used it.
  `useResourceCounts` (the sidebar) and `useHealthScore` did not: each
  derived its OWN separate reachability fact from a DIFFERENT endpoint
  (`/summary`'s own `reachable` field for the sidebar; `/overview`'s data
  presence for health) instead of the shared `/presence`-derived signal.
  Two independently-computed answers to the same question can disagree —
  exactly the mechanism behind the user's reported contradictions. Fixed
  by making both hooks additionally gate on `useClusterReachability`'s
  status: for the sidebar, a non-`'connected'` canonical status now vetoes
  `/summary`'s own `reachable:true` the same way `reachable:false` already
  did; for health, `'connecting'`/`'unknown'` canonical status is folded
  into `isLoading`. A quick competitor-UX check (Aptakube, closed-source —
  confirmed via its own changelog, not guessed) independently reinforces
  the same principle: their v1.22.2 merged two previously-separate
  overview pages into one "Health page," and v1.22.3 explicitly
  distinguishes connection-state from data-loading-state as two separate
  signals rather than conflating "no data yet" with "unreachable" — the
  same distinction this fix and the P0 above both lean on.
  Regression tests: a new case in `useResourceCounts.test.ts` (canonical
  hook says unreachable while `/summary` still claims reachable — counts
  fall back to last-known-good) and the existing `useHealthScore`
  suites updated to mock the now-required `useClusterReachability`
  dependency. Full frontend suite (`tsc`, `vitest run` — 141 files/1118
  tests, 1 skipped) clean.
  **Still open** (unchanged from the P0 entry above): this does not
  unify the 3-4 independent BACKEND health/count computation engines
  (`buildClusterSummary`, `OverviewCache`, `overview.go`'s raw fallback,
  `intelligence/health`) into one — it closes the gap where the
  FRONTEND had access to one canonical signal and some consumers simply
  weren't using it. A true backend-side unification is the next, larger
  step if this class of bug recurs through a path these two fixes don't
  cover.

- **Resource-list pages' shared empty state now reachability-aware too
  (2026-12-06, same investigation as the two entries above).** The
  reported screenshots included a Pods page showing "No Pods found" —
  indistinguishable from "this cluster genuinely has zero pods" — while
  the sidebar badge for the same cluster still showed a real cached pod
  count. `TableEmptyState` (the ONE shared empty-state component every
  resource-list page uses — Pods, Deployments, and ~10 others) already
  handled "no cluster connected at all" but had no concept of "connected
  to a cluster, but this specific one isn't reachable or is still
  connecting." Fixed by having it additionally consume
  `useClusterReachability` — the same canonical signal the sidebar and
  health score were just wired onto — and render a distinct "Connecting
  to cluster…" or "Cluster unreachable" state instead of the generic
  empty-list message whenever reachability isn't confirmed. Fixing this
  in the one shared component fixes every resource-list page at once
  instead of requiring a per-page change.
  Regression tests: new `TableEmptyState.test.tsx` (4 cases — connected/
  reachable shows the real empty message; no cluster at all keeps the
  existing message; connecting and unreachable each get their own
  distinct message, never the generic "No Pods found"). Full frontend
  suite (`tsc`, `vitest run` — 142 files/1122 tests, 1 skipped) clean.

- **P0 — dashboard flips to "Cluster unreachable" on a healthy cluster, and
  pod status stays stale (2026-12-10).** User report on v1.2.6: dashboard
  works briefly then shows `Cluster unreachable ... the server could not
  find the requested resource`; created pods show `ContainerCreating` in the
  UI until the user navigates away and waits, while `kubectl` shows Running.
  Two independent root causes, both reproduced live before fixing:
  1. `k8s.Client.updateHealth` (called from Get/List/Patch/DeleteResource)
     recorded EVERY error as a cluster-health failure, including 4xx answers
     like NotFound. `HealthStatus()` → presence `reachable` → the UI banner.
     One GET of a missing pod (or a list of an uninstalled kind such as VPA)
     flipped the cluster to unreachable, sticky until some later live call
     succeeded. Fix: `isAPIServerAnswer` — a 4xx other than 401/408/429 proves
     the API server is reachable and counts as success. Tests:
     `internal/k8s/client_health_apierror_test.go`.
  2. The WebSocket hub had NO event source in production:
     `Handler.SetupInformerHandlers()` was only ever called from a test
     (main.go: "informer setup would be done when a cluster is added" — never
     was). The frontend relies on `resource_update` events with a 5-minute poll
     as a fallback, so nothing updated in real time. Live probe: pod created
     and Running in <30s, zero WS events. Fix: `Hub.AttachInformerManager`
     (debounced, cluster-scoped), `InformerManager.AddHandler` (chains instead
     of `RegisterHandler`'s overwrite, so OverviewCache's handlers survive),
     `OverviewCache.SetInformerHook`, wired in `cmd/server/main.go`. Tests:
     `internal/api/websocket/attach_informer_test.go`.
  Lesson: the earlier "do not activate" note on the dormant WS path predates
  the CONTAM-1 cluster-scoping fix; the path is now scoped and enabled.

- **P0 — list pages: wrong totals/counters, name search returns unrelated rows, page 2 repeats page 1, multi-namespace ignored, filters lost on "Back to <list>", circular "radio-looking" checkboxes (2026-12-10).**
  User report on a 32-node / 1,496-pod OpenShift cluster (IMG_2036–2038): Services "Total 10 / Showing 1–10 of 10" next to a sidebar badge of 326; Deployments "Total 10" vs 238; dashboard "496 active pods" of 1,496.
  Root causes (all reproduced by tests before fixing):
  1. `ListResources` direct-API fallback (used whenever an informer kind is not served from cache — common on large/RBAC-restricted clusters) ignored `search` and `offset`, reported `total = len(returned page)` (the API server's watch-cache lists carry no `remainingItemCount`), and capped every list at 500 (so the dashboard's `limit=5000` pod list returned 500 → "496 active"). Multi-namespace merged `limit/N` per namespace and reported the wrong total. Fix: `rest/list_fallback.go` — `listAllPages` walks limit/continue to completion (bounded at 5,000, flagged `metadata.truncated`), `applyListQuery` filters/sorts/pages in memory with the cache path's exact contract. Tests: `rest/list_fallback_test.go`.
  2. Stat cards were counted from the rows on screen (`services.filter(...)` over a 10-row page). New `hooks/useFullListStats.ts` (shared React Query cache) feeds Services/Deployments/ReplicaSets. **Other paginated pages (ConfigMaps, CronJobs, DaemonSets, Ingresses, Jobs, PVCs, Secrets, StatefulSets) still count page rows — same one-line change each; not yet done.**
  3. 11 paginated pages passed only a single `namespace` to the server and did no client filtering in backend mode, so selecting 2+ namespaces filtered nothing. Now pass `namespaces`.
  4. `<NamespaceFilter>` built its options from the current page of rows (≤10 namespaces). It now reads the cluster's real namespace list (`useNamespacesFromCluster`), keeps selected-but-absent entries, and adds "Select N matching" + a selected counter.
  5. Namespace filter lived only in `?ns=` — "Back to Pods" is a bare link, so it vanished. `useNamespaceFilter` now falls back to session storage per cluster + route; the search box persists the same way (`useListSearchState`, 27 pages).
  6. Checkboxes looked like radios: theme `--radius: 1rem` makes `rounded-sm` (= radius − 4px = 12px) a perfect circle on a 16px box. `components/ui/checkbox.tsx` now uses a fixed 4px radius (68 files inherit), supports indeterminate, and follows the Emil Kowalski design-eng rules (specific transition properties, strong ease-out <200ms, press-scale, reduced-motion).

- **Follow-up (2026-12-10): counters, column filters and card clicks now operate on the whole cluster; sidebar counters + eager prefetch removed.**
  - *Cards/filters were page-local.* Stat cards and column filters ran over the 10 rows on screen (clicking "NodePort 3" filtered the visible page to nothing). The 8 template list pages (Services, Deployments, ReplicaSets, DaemonSets, StatefulSets, Jobs, CronJobs, Ingresses) now load the full list once (`FULL_LIST_LIMIT` = 5,000, `lib/listLimits.ts`) and reuse their existing client-side mode to filter/sort/count/page over the whole set; server pagination remains the first-paint path and the fallback for lists >= 5,000. Stat cards follow the namespace/search selection and shimmer until the full set arrives. Pods counts statuses over the whole scoped set (shared cache with the dashboard). ConfigMaps/Secrets/PVCs already take tiles from backend aggregates (unchanged); their column filters are still page-local.
  - *Sidebar:* removed per-kind count badges and the "Cluster unreachable" wrapper — they depended on `/summary` polled every 60s, flashed false alarms on large clusters and disagreed with list pages (2437 vs 1947). `Sidebar.no-counts.test.tsx` locks it; the two old banner tests were deleted with the behavior.
  - *Eager prefetch removed:* `usePrefetchResources` listed 13 kinds (full Secrets/ConfigMaps/Pods) on every connect under a React Query key no page reads.
  - *AI polling:* `/ai/status` and `/ai/capabilities` polled every 5s while healthy; now 30s healthy / 10s degraded or unknown.
  - Verified locally (Playwright against a real backend + vite + kind): 17/17 + 7/7 checks, incl. 23 services over 3 pages (cards 23/16/7 = kubectl), card-click filtering across pages, name search, multi-namespace, "Back to Pods" restoring namespace + search.
  - **Not done:** Services' "Unhealthy Endpoints" card is a hardcoded 0 (its filter column is also constant). ConfigMaps/Secrets/PVCs column filters remain page-local. Lists >= 5,000 items stay on server pagination (page-local cards).
     cluster needs `kubectl get nodes -o custom-columns=N:.metadata.name,MEM:.status.allocatable.memory`.
  3. *Which number is true*: Headlamp's 3,272 GB total is plausible (102 GB/node for 827 cores); Kubilitics's
     111 GiB was not. Headlamp's 815 GB "requested" most likely also counts Succeeded/Failed Job pods, which hold
     no scheduler reservation (Kubilitics correctly excludes them: "496 active" of 1,496) — unverified.

- **Follow-up (2026-12-10): dashboard API traffic 44 → 26 calls / 25s (measured, local).**
  `ClusterCapacity` and `ClusterEfficiencyCard` computed actual usage through `useClusterUtilization` — one request PER NODE every 30s (32 on a 32-node cluster). Both now read the overview's server-side aggregate (`useOverviewUtilization`, one metrics-server list in Go with the real Quantity parser); the memory % stays correct even when the client cannot read node memory. `useDashboardResourceHealth` fetched whole lists of nodes/pods/deployments/services/daemonsets/namespaces/**configmaps/secrets/cronjobs** at `limit: 500` (silently truncating pods at 500) just to draw tile bars; it now fetches only what the tiles need at the shared 5,000 limit (one cached request per kind, shared with the list pages), skips pods when the overview has pod status, and drops the ConfigMaps/Secrets/CronJobs distribution bars (tiles keep their counts).
  Remaining duplicates are React Query dev-mode double-mounts and `/summary` (sidebar no longer polls it).

- **Card matrix audit (2026-12-10): every stat card on every list page, clicked from a clean load, compared with the table footer, visible rows and kubectl.** First run 42/54 consistent. Root causes fixed: Pods filtered by raw `status.phase` on the server while the cards counted the derived status (card "Pending 4" vs footer 7 — ErrImagePull pods are phase Pending); only 4 of 12 derived statuses belonged to any card (CrashLoop/ImagePull/OOM pods were in none) — now one shared `POD_CARD_STATUSES` grouping so cards always sum to the total; ConfigMaps/Secrets/PVCs drew rows from a server page while cards counted a separate full list (clicks filtered the wrong set) — now full-set client mode like the other pages. After fixes: 54/54, Pods cards 30+12+4+6 = 52 = kubectl. Harness: fixtures in a throwaway namespace + Playwright (see session notes; not committed).
  Still open: ConfigMaps issues ~100 per-item consumer requests per visit for the per-row In-use badge (should become one backend call); lists >= 5,000 items stay page-local; Services "Unhealthy Endpoints" is a hardcoded 0; DaemonSets cards (Fully/Partially) do not sum to Total when a DaemonSet has 0 ready pods.

## 2026-12-10 — List-page follow-ups: per-row request fan-outs, dead/lying cards, large lists (FIXED, except where noted)

Found by clicking every stat card on every list page against a kind cluster and `kubectl` ground truth
(Playwright matrix: click card -> compare card number, table total, visible rows).

| Finding | Root cause | Fix |
|---|---|---|
| ConfigMaps made ~100 `/consumers` requests per visit | per-row `useQueries` fan-out (first 100 only) | `GET .../configmaps/stats` now returns `usedBy` ("ns/name" -> pod count); page makes 0 per-row calls (measured: 0 with 136 ConfigMaps) |
| Services "Unhealthy Endpoints" hardcoded 0; Endpoints column = 1 request per row | stats `unhealthyEndpoints: 0`; per-row `useQueries` | new `GET .../services/stats` (one cache pass over Services+Endpoints): per-service ready/total + unhealthy list. Unhealthy = has selector, not ExternalName, and 0 ready or any not-ready address |
| DaemonSets Fully+Partial != Total; DS with 0 ready in no card; Node Coverage averaged all items over the filtered count | card predicates differed from the filter they apply (`available===desired` vs status) | cards now count exactly what their click filters; added "Not Ready" card; "Updating" card made clickable via `isUpdating` filter column |
| NetworkPolicies Ingress/Egress cards 2 vs 1 row | card counts policies *applying to* Ingress (incl. "Both"), filter matched exact `policyTypes` value | dedicated `hasIngress`/`hasEgress` filter columns using the same predicate as the count |
| Dead cards: no onClick or `onClick={() => {}}` (APIServices, Leases, ControllerRevisions, DeviceClasses, PodTemplates, RoleBindings, ServiceAccounts, VPA, NetworkPolicies Default Deny, CronJobs) | never wired | wired to hidden filter columns; Leases "Held" now excludes expired (same rule as the leaseState column) |
| CronJobs "Overdue" always 0, "Success Rate (7d)" always "-", "On Schedule" really "has ever run" | hardcoded placeholders | removed the two placeholder cards; renamed to "Has Run" and made it filter |
| Events "Resources Affected" click only cleared filters | metric (distinct objects), not a row subset | plain non-clickable metric |
| Lists >= 5000 items: cards/filters covered only loaded rows | browser holds at most FULL_LIST_LIMIT rows | **FIXED (server-side facets)**: `GET .../resources/{kind}?facets=1&facet=<id>` counts every card over the whole scoped set in the informer cache and filters before paging (`list_facets.go`, 12 kinds). Pages switch to it automatically past the limit (`useServerFacets`). Go predicates are twins of each page's `transformResource`; pinned by `list_facets_test.go` and by running the live card matrix with `VITE_FULL_LIST_LIMIT=1` (forces every list into server mode): same numbers as client mode, equal to kubectl. Deployments "Scale Events" (events-based, client only) is non-clickable in this mode. |

Intentionally still non-clickable (metrics, not row subsets): DaemonSets Node Coverage, Jobs Completion Rate,
StatefulSets PVC Bound, LimitRanges Namespaces Covered, NetworkPolicies Unprotected Pods, IngressClasses Controllers,
PodTemplates Namespaces, ResourceSlices By Driver/Nodes/Pools.
Not audited live (no fixtures / CRD-backed): VPA, DeviceClasses, ResourceSlices, VolumeSnapshots*, BGP/IPAddressPools.

Also removed: Ingresses "TLS Expiring" (hardcoded 0, never computed). ReplicaSets "Mismatched" now counts the same rows its click selects;
legacy `kubernetes.io/dockercfg` Secrets now count under "Docker Config" in both modes.
To exercise the >5000 path on a small cluster: `VITE_FULL_LIST_LIMIT=1 npx vite` (backend unchanged).

## 2026-12-11 — Dashboard "Cluster unreachable" flapping on healthy clusters (P0) — FIXED on develop
- **Symptom:** landing dashboard randomly shows "Cluster unreachable — Get ".../api/v1/nodes?limit=500": context canceled" (or "client rate limiter Wait returned an error: context canceled"), clears by itself, returns. Worst on large clusters where the dashboard fires many parallel requests.
- **Root cause:** reachability was a side effect of the last request's outcome. `Client.updateHealth` recorded `context.Canceled` (a browser/React-Query abort) as a cluster failure — the circuit breaker already ignored it (REL-5) but health did not. Nothing else probed the cluster, so a poisoned state stayed until some later request happened to succeed.
- **Fix:** (1) `updateHealth` ignores caller cancellation; (2) `StartHealthMonitor` probes every client every 15s with its own bounded context (authoritative, self-healing, drives breaker half-open); (3) `useClusterReachability` holds a previously-connected cluster as connected for 20s of continuous unreachable before the UI blanks.
- **Memory discrepancy vs Headlamp:** Kubilitics totals node *allocatable* memory; Headlamp reports node *capacity*. Reported pairs (2847.8 vs 3083.45, 2412 vs 2612) have the same ratio (0.9236), consistent with a fixed kubelet/system reservation per node. The tooltip now shows both. UNVERIFIED against those clusters — confirm with `kubectl get nodes -o custom-columns=N:.metadata.name,CAP:.status.capacity.memory,ALLOC:.status.allocatable.memory`.
