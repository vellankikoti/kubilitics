# Kubilitics Stability & Enterprise-Readiness Gaps

Branch: `feat/stability` (cut from `main` @ 46c1117c, 2026-12-10)

Method: five read-only expert audits (SRE, backend architect, frontend/perf, appsec, test/CI),
each using an agency-agents persona. Every item cites code evidence from the audit. Items marked
**(unverified)** were not reproduced live. Status boxes are updated as work lands.

Symptoms driving this work: UI freezes, topology never stabilises, pods stuck "Creating",
clusters flipping reachable/unreachable wrongly, raw JS errors (`null is not an object (evaluating 't.slice')`)
on the Secrets page.

---------------------------------------------------------------------------------------------------

## A. Reliability (backend) — root causes of freezes / stale live data

| ID | Pri | Gap | Evidence | Fix |
|----|-----|-----|----------|-----|
| REL-1 | P0 | One slow WS client stalls every cluster's broadcast (5s block under RLock; `BroadcastResourceEvent` blocks on a 256-slot channel) | websocket/hub.go ~88-112, ~177 | Non-blocking per-client send, drop/evict slow clients, non-blocking enqueue + metric |
| REL-2 | P0 | Informer→hub wiring invalidates topology cache with ns="" so per-namespace entries go stale while the all-ns entry thrashes; no singleflight on topology build | handler.go AttachInformerManager, topologycache/cache.go:89-100, topology_service.go:56-110 | Pass object namespace; ns=="" invalidates whole cluster; skip Event/Lease/Endpoints churn; singleflight |
| REL-3 | P0 | Debounce flush goroutines unrecovered; whole k8s objects (incl. Secrets) marshalled and pushed over WS | websocket/handler.go:106-117 | recover(); slim payload; never send Secret data |
| REL-4 | P0 | Informers idle-stopped after 10 min while a WS client is subscribed | cluster_lifecycle.go ~296-325 | Hub subscription touches lastAccess / exempts subscribed clusters |
| REL-5 | P1 | Circuit breaker counts caller `context.Canceled` as cluster failure | circuit_breaker.go ~170-185 | Ignore caller cancellation |
| REL-6 | P1 | Informer manager construction does untimed discovery under per-cluster lock on request path; rest.Config has no Timeout | informer.go ~205-250, client.go 106-160, cluster_lifecycle.go ~150-165 | rest.Config.Timeout; bound activation |
| REL-7 | P1 | Coalesced WS frames joined with `\n`; topology client JSON.parse drops whole batches | websocket/client.go ~148-156; useTopologyWebSocket.ts:95-100 | Split on `\n` client-side (and/or one msg per frame) |
| REL-8 | P1 | Server WriteTimeout (15s) < handler budget (30s); kills long/streaming responses | main.go 1243-1284 | Raise write timeout / per-route deadlines |
| REL-9 | P2 | informer handler map unsynchronised; handlers unrecovered | informer.go 275-292 | mutex + recover wrapper |
| REL-10 | P2 | Shutdown order wrong; lifecycle manager/informers never stopped | main.go ~1385-1398 | HTTP → hub → lifecycle |
| REL-11 | P2 | Topology cache never evicts expired entries | topologycache/cache.go 45-72 | Janitor sweep / size cap |

## B. API contract / null-safety — root cause of the Secrets crash class

| ID | Pri | Gap | Evidence | Fix |
|----|-----|-----|----------|-----|
| API-1 | P0 | Go nil slices/maps serialise as `null`; `respondJSON` does a raw Encode; ~78 raw encoder sites | rest/handler.go:3332, rest/consumers.go:67-74 | Central nil→`[]`/`{}` normalisation in respondJSON; constructor fixes; reflection test |
| API-2 | P0 | Frontend `backendRequest` is a bare type cast; no runtime normalisation | services/api/client.ts:228-355 | Central `normalizeResponse` (null list keys → []), `asArray` helper |
| API-3 | P1 | Unguarded `.slice/.map/.length` in pages (129/756/1002) | src/pages | Fixed by API-2 + lint rule |
| API-4 | P1 | Page sections not isolated; error names route not section | GlobalErrorBoundary.tsx:122, AsyncSection unused | Wrap detail sections in section error boundaries |
| API-5 | P2 | No shared list envelope | rest/* | `ListResponse[T]` with non-nil Items (follow-up) |

Note: the exact literal "Failed to load … credentials" string was not found in `src`; the audit could
not pinpoint the single `.slice`. API-1/API-2 close the class; a repro against a dev build is tracked as FE-11.

## C. Frontend stability / topology

| ID | Pri | Gap | Evidence | Fix |
|----|-----|-----|----------|-----|
| FE-1 | P0 | Topology refetch storm: invalidated on every 200ms WS flush + 2nd debounce + refetchOnWindowFocus | useResourceLiveUpdates.ts:109, useTopologyLiveUpdates.ts:36-43 | Remove WS-driven topology invalidation; throttle 8s leading+trailing; staleTime 30s; no focus refetch |
| FE-2 | P0 | V1 topology runs ELK on main thread, relayout every tick | pages/Topology.tsx:47,405,436,475,929-957 | Fingerprint gate + generation counter (V2 default already uses worker) |
| FE-3 | P0 | V2 relayouts on any id change; worker terminated on every supersede so layout never completes; no cap/collapse | topology/hooks/useElkLayout.ts:118-165 | Debounce, don't kill in-flight for small deltas, size cap → cheaper algorithm |
| FE-4 | P1 | Stale pod status: no reconcile on WS reopen | useBackendWebSocket.ts onopen | Invalidate on reconnect + fallback poll while WS down |
| FE-5 | P1 | React Query defaults (focus refetch, offlineFirst, retry 2) hide failures and storm | App.tsx:209-243 | Global refetchOnWindowFocus:false, retry 1, background polling off |
| FE-6 | P1 | Lists not virtualised/paginated by default | useBackendResources.ts:272 | Default limit + shared virtualisation (follow-up for non-ResourceList tables) |
| FE-7 | P1 | Cluster switch leaves topology queries / in-flight fetches | Header.tsx:193, App.tsx:674 | cancelQueries + remove topology keys |
| FE-8 | P1 | Raw JS error text shown to users | GlobalErrorBoundary.tsx:125, error-display.tsx:216,288 | Friendly message; details behind toggle |
| FE-9 | P2 | Only route-level boundaries | App.tsx:466 | Section boundaries |
| FE-10 | P2 | Multiple WS sockets, no jitter | useTopologyWebSocket.ts, useBackendWebSocket.ts | Shared manager + jitter (follow-up) |
| FE-11 | P2 | Pin the literal Secrets `.slice` with a dev-build repro | — | Repro with no-consumers/no-events secret |

## D. Security

| ID | Pri | Gap | Evidence | Fix |
|----|-----|-----|----------|-----|
| SEC-1 | P0 | auth defaults to disabled incl. Helm (0.0.0.0) → anonymous shell/exec/apply | config.go:243, values.yaml:102,110 | Startup warning when disabled + non-loopback; chart refuses/guards |
| SEC-2 | P0 | AI chat WS `CheckOrigin: return true` | ai/handlers/chat.go:32-34 | Strict origin check |
| SEC-3 | P0 | REST WS origin uses prefix match (`localhost.evil.com` passes) | rest/handler.go:348-360 | Parse URL, exact host |
| SEC-4 | P1 | Rate limiter trusts XFF; limiter map never evicted | rate_limit.go:57-79 | Trusted proxies only + TTL eviction |
| SEC-5 | P1 | ClusterRole `*/*` read incl. secrets, exec | rbac.yaml | Opt-in values (follow-up) |
| SEC-6 | P1 | NetworkPolicy off, egress allow-all, no seccomp/readOnlyRootFS | values.yaml:348-372 | Chart hardening (follow-up) |
| SEC-7 | P1 | CORS `*` + credentials only warns | cors_validation.go, main.go:1239 | Refuse to start |
| SEC-8 | P2 | JWT accepted in `?token=` | middleware/auth.go:189-201 | Ticket flow (follow-up) |
| SEC-9..12 | P2 | Bypass lists, CSP, secret redaction in kcli/shell, plaintext admin pass in chart | see audit | Follow-ups |

## E. Test / CI

| ID | Pri | Gap | Fix |
|----|-----|-----|-----|
| TEST-1 | P0 | No frontend typecheck in CI | `typecheck` script + CI step (`tsconfig.app.json`) |
| TEST-2 | P0 | `vitest … \| tee` masks failures (no pipefail); 3 known-failing tests | pipefail; document baseline |
| TEST-3 | P0 | Backend `go test \| tee` same issue | `shell: bash` / pipefail |
| TEST-4 | P1 | Contract test swallows failures (`\|\| echo`) | Golden JSON null-contract Go test (added with API-1) |
| TEST-5 | P1 | No tests: auth oidc/mfa/saml, audit, presence, metrics | Follow-up |
| TEST-6 | P1 | No chaos/soak: slow WS client, goroutine leaks, 4xx/5xx | Tests added with REL-1/3/5 |
| TEST-7 | P1 | No global coverage gate; govulncheck non-blocking | Follow-up |
| TEST-8..10 | P2 | Sleep-based flakes, stray tracked artifacts, thin e2e | `git rm --cached` nohup.out now; rest follow-up |

---------------------------------------------------------------------------------------------------

## Task list (execution order) — `[x]` done, `[~]` partly done

Phase 1 — Backend reliability
- [x] T1  REL-1 non-blocking hub delivery, slow-client eviction, non-blocking enqueue (`hub.go`, `stability_test.go`)
- [x] T2  REL-3 recover in debounce timers; slim payload (identity + pod phase), never Secret data
- [x] T3  REL-2 namespace-aware topology invalidation (also drops all-namespaces view), Event/Endpoints no longer invalidate, singleflight on topology builds
- [x] T4  REL-4 WS subscribe/60s keep-alive activates cluster informers (`Hub.SetClusterActivator`); frontend now sends `subscribe`
- [x] T5  REL-5 circuit breaker ignores caller cancellation
- [x] T6  REL-6 discovery bounded to 10s; REL-8 write timeout = request budget + 15s; REL-9 handler panic isolation; REL-10 shutdown order; REL-11 cache sweep

Phase 2 — Null contract
- [x] T7  API-1 `internal/pkg/jsonx` copy-on-write nil→`[]`/`{}` applied in `respondJSON`
- [x] T8  API-2 `normalizeResponse` in `backendRequest`, `asArray` helper
- [x] T9  FE-8 friendly errors (raw JS text behind Details); API-4/FE-9 every resource-detail tab wrapped in its own error boundary

Phase 3 — Frontend stability
- [x] T10 FE-1 topology invalidation removed from the 200ms flush; 8s leading+trailing throttle; FE-5 no focus refetch, retry 1, topology staleTime 120s
- [x] T11 FE-3 one layout at a time, never terminated by new data, 1.5s debounce for shape changes
- [x] T12 FE-4 reconcile on WS reopen; FE-7 cancel+clear topology on cluster switch; REL-7 newline-frame parsing

Phase 4 — Security
- [x] T13 SEC-2/SEC-3 strict WS origin validation (`internal/pkg/wsorigin`) on AI chat and REST streams
- [x] T14 SEC-4 trusted-proxy client IP (also closes `X-Forwarded-For: 127.0.0.1` rate-limit bypass), idle eviction
- [~] T15 SEC-1/SEC-7 startup warning for auth-disabled + non-loopback bind. **Chart default NOT changed** (see decisions)

Phase 5 — CI
- [x] T16 TEST-1 typecheck ratchet (648 baseline), TEST-2/3 pipefail, TEST-9 `nohup.out` untracked + ignored

## Decisions needed from you (not done on purpose)
1. **SEC-1 Helm default `authMode: disabled` on 0.0.0.0.** Changing it breaks the zero-click install you shipped in v1.0.0. Options: keep + warn (done), or default to a generated admin password.
2. **SEC-5/6 chart hardening** (no `*/*` read, NetworkPolicy on, read-only root FS) will break clusters whose CRDs/egress rely on today's defaults.

## Deferred (documented, separate PRs)
SEC-8 (`?token=` query auth → ticket flow), SEC-9..12, API-5 (`ListResponse[T]`), FE-2 (V1 topology is off by default; V2 is the default and uses the worker), FE-6 virtualisation of non-ResourceList tables, FE-10 shared socket manager, FE-11 pin the literal Secrets `.slice`, TEST-4..8/10 (contract goldens, auth package tests, chaos/soak, coverage gate).

## Known unrelated failure
`internal/service/overview_cache_essential_ready_test.go` (untracked, written by another session in this checkout) is a red test for "overview Ready once essential kinds sync" — the implementation does not exist yet. Not part of this branch.
