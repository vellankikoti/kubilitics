# Cluster landing page + preflight verdicts — design

Status: DRAFT for approval · 2026-12-09

## Intent and why

When Kubilitics opens, the user must see — without clicking anything — which of
their clusters they can use right now, which need a fix, and what the fix is.
Today the picker shows long truncated names, a mix of "Unreachable" / "Unknown"
dots, and the user has to try clusters one by one ("scouting like a blind").
Headlamp's Home table (Name / Origin / Status / Version) feels calm and scannable;
we match that and go one step further: Headlamp shows a neutral "Connect" for
clusters it hasn't contacted, we actually check them.

## Facts established (code-verified)

- Headlamp does NOT probe every cluster. Only "connected" clusters are polled
  (`GET /version`, 10s, parallel, `retry:false`); the rest show "Connect" =
  "not contacted yet". Errors are classified auth / permission / unavailable.
- Kubilitics `Manager.Snapshot()` only runs the reachability checker for entries
  with a `SessionID` (registered). Kubeconfig-discovered contexts that were never
  registered have no check at all — this is the "Unknown" rows in the screenshot.
- client-go already runs kubeconfig exec plugins, and `cmd/server/main.go`
  already repairs PATH for GUI launches. So there is NO credential-handling gap
  to close (correcting an earlier assumption). The OpenShift/IBM contexts use
  `oc login` bearer tokens, which expire; the failure is a 401 that we label
  generically.
- `NewClient` uses `NewNonInteractiveDeferredLoadingClientConfig` (good), but
  client-go's exec plugin runs outside the request context and can block.

## Goals

1. Every kubeconfig context and registered cluster gets a verdict within ~5s of
   landing, without the user doing anything.
2. One verdict per cluster, with a reason and (where known) the exact fix.
3. Ready clusters sorted to the top, one click to connect.
4. Names readable and distinguishable.
5. Verdicts are truthful: never "Ready" unless an authenticated call succeeded.

## Non-goals

- In-app re-login (browser/token paste) — separate follow-up project.
- Changing how a cluster is connected/informers started (existing flow untouched).
- Replacing the canonical reachability hook used by the dashboard.

## Anti-goals (failure even if it "works")

- **No login or credential handling, ever, in this project or its follow-ups
  (user decision 2026-12-09).** Kubilitics never runs `oc login` / `aws sso login`,
  never collects or stores tokens, never writes to the user's kubeconfig. Fixing
  credentials is done by the user in their own terminal, as with Headlamp/Lens.
  The UI only *diagnoses* and shows a copyable hint.
- Probing must also never *trigger* a login (see exec `InteractiveMode=Never`).
- Probing triggering interactive logins (`aws sso login` browser popups, prompts).
- Probing loading informers or listing pods on 5k–10k-pod clusters.
- Showing red "Unreachable" for an expired login (must be distinct).
- Blocking the landing page on the slowest cluster.
- Blocking the user from trying a non-Ready cluster ("Try anyway" stays available).

## Approaches considered

1. Match Headlamp only (lazy Connect) — calm but still blind. Rejected.
2. **Match Headlamp table + background preflight of all contexts — CHOSEN
   (user picked 2 on 2026-12-09).**
3. Option 2 + in-app re-login — deferred as follow-up.

## Design

### Backend: `internal/cluster/preflight` (new package)

`Probe(ctx, kubeconfigPath, contextName) Result`

```
Result{ State, Reason, Hint, ServerVersion, LatencyMs, User, CheckedAt }
State: ready | login_required | unreachable | plugin_missing | plugin_failed
       | invalid_config | checking
```

Probe steps (single short-lived client, no informers, no list calls):
1. Build rest.Config with the non-interactive loader; `Timeout = 4s`; if an
   exec provider is present set `InteractiveMode = Never` and no stdin.
2. `GET /version` → server version + latency. Failure → classify (below).
3. **Authenticated check** — `SelfSubjectReview` (fallback
   `SelfSubjectAccessReview` on clusters without it). Needed because `/version`
   is often readable anonymously, so a version alone would show a false Ready.
   `system:anonymous` or 401 → `login_required`.
4. Whole probe wrapped in a hard 5s deadline; the goroutine owning a hung exec
   plugin is abandoned (bounded by the semaphore) and the result is
   `plugin_failed` ("credential plugin did not respond").

Classification (extends `resilient/classify.go` patterns, new function so the
existing "transient → 200" contract is untouched):
- 401 / anonymous / exec exits non-zero asking for login → `login_required`
- exec binary not found → `plugin_missing` (names the binary)
- dial/DNS/timeout/refused/TLS → `unreachable` with sub-reason
- missing cert/key file, context absent → `invalid_config`
- 403 on review → still `ready` (version + auth worked), note "limited access"

Hints are static templates keyed on provider (openshift → `oc login <server>`,
eks → `aws sso login` / `aws eks update-kubeconfig`, gke → `gcloud auth login`,
generic → "refresh credentials for context X"). Results never contain tokens or
kubeconfig contents.

Scheduler/store:
- Concurrency 4 (semaphore), per-key singleflight, TTL cache 30s.
- Triggered: backend start, discovery refresh, kubeconfig file change
  (existing `kubeconfigwatch`), explicit recheck.
- Re-probe policy depends on the verdict, because only some failures can heal:
  - `ready`: re-check every 30s (cheap, keeps version/latency fresh).
  - `unreachable`: re-check on window focus, OS network change, and every 10s
    while the landing page is open (VPN coming up).
  - `login_required` / `plugin_*` / `invalid_config`: NEVER on a timer — an
    expired token cannot heal itself. Re-check only on kubeconfig file change or
    explicit Recheck. This avoids hammering enterprise clusters with repeated 401s
    that security monitoring may flag.

API (new, separate from presence so the dashboard work is not disturbed):
- `GET  /api/v1/preflight` → `{ results: { <identityKey>: Result }, inFlight: n }`
- `POST /api/v1/preflight/recheck` body `{ identityKeys?: [] }` (empty = all)

Keyed by the same identity key presence uses, so the frontend merges by key.

### Frontend: landing / picker

`ClusterPickerPage` left pane becomes a table (Headlamp-style):
`Name | Origin | Status | Version · latency | Action`.

- Status pill by state; non-Ready rows expand to show reason + copyable fix command.
- Sort/group: Ready → Needs login/attention → Unreachable → Checking.
- Header summary: "3 ready · 4 need login · 2 unreachable" + **Recheck all**.
- Action: **Connect** (primary) on Ready; on others a muted "Try anyway" in the row menu.
- Last-used cluster pinned first with a one-click Connect.
- Clutter control: user can pin favorites (always first) and hide stale contexts
  (kept in a "Hidden" group, restorable); the Unreachable group is collapsed by
  default, with a count, so dead contexts never push live ones off screen.
  Stored in a Zustand persisted store (existing pattern).
- Polling: `GET /preflight` every 2s while anything is `checking`, otherwise 30s;
  refetch on window focus.
- Friendly names: extend `getFriendlyClusterName` to unpack OpenShift-style
  `host:port/namespace/user` and IBM `…:32337/IAM#user` contexts into
  `provider · cluster-label` with the full string on hover.
- Add-cluster pane on the right stays as is.

## Calls I made (not agreed in conversation)

- Landing always shows the list (no auto-skip when one cluster is Ready).
- New endpoint rather than extending presence.
- Concurrency 4, 4s/5s timeouts, 30s/10s TTLs.
- Registered clusters with stored kubeconfig bytes are probed with the same
  function; if the bytes aren't accessible to the probe, fall back to the existing
  presence reachability mapped to ready/unreachable.

## Left to the builder

Exact copy of reasons/hints, row visual details within existing tokens
(`border-none soft-shadow glass-panel`, lucide icons), SSE vs polling if polling
proves chatty, i18n keys.

## Verification

- Go: table tests for the classifier (401, anonymous, x509, DNS, timeout, refused,
  exec-not-found, exec-fails); probe against `httptest` TLS servers (version+review
  ok, 401, anonymous-allowed `/version`, slow server); concurrency bound; TTL and
  singleflight; assert exec providers get `InteractiveMode=Never`; `-race`.
- Frontend: row rendering per state, sort order, Try-anyway path, polling cadence.
- Real-artifact validation (per `kubilitics-release`): build the desktop app, run in
  an isolated HOME against the real kubeconfig, confirm every row gets a verdict in
  <6s and expired OpenShift contexts show Login required with the `oc login` hint.
  No release/tag without separate approval.
