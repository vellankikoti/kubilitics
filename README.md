<p align="center">
  <img src="kubilitics-frontend/public/brand/logo.png" alt="Kubilitics" height="120" />
</p>

<p align="center">
  <strong>A desktop app for exploring and operating Kubernetes clusters.</strong><br />
  Live resource lists, workload details, logs, terminal, metrics and topology — built to stay accurate and responsive on large clusters.
</p>

<p align="center">
  <a href="https://github.com/vellankikoti/kubilitics/releases"><img src="https://img.shields.io/github/v/release/vellankikoti/kubilitics?style=flat-square&color=blue" alt="Release" /></a>
  <a href="https://github.com/vellankikoti/kubilitics/blob/main/LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-green?style=flat-square" alt="License" /></a>
</p>

---

## Status

Kubilitics is a **desktop application**. It is validated against real clusters with **1,500 to 5,000 pods**; the target is 10,000 pods. We ship only what has been tested end to end, and we say plainly what has not.

| | |
|---|---|
| **macOS (Apple silicon), Windows** | Tested. These are the supported platforms. |
| **Linux** | Installers are published but have **not** been validated yet. |
| **Web app, in-cluster / Helm deployment** | **Not supported** and not tested. |
| **Experimental features** | Off by default, see below. |

## Download

**[Download the latest release](https://github.com/vellankikoti/kubilitics/releases/latest)**

```bash
# macOS
brew tap vellankikoti/kubilitics
brew install --cask kubilitics
```

Or download the `.dmg` from the releases page. Releases are signed and notarized. The backend runs as a bundled sidecar inside the app: no server, Docker or extra setup.

On first launch, Kubilitics finds your `~/.kube/config`; your clusters appear on the landing page.

## What it does

- **Cluster dashboard** — health, capacity (allocatable memory/CPU, with node capacity shown alongside) and resource counts. Utilization uses metrics-server when your cluster has it.
- **Resource lists** — pods, workloads, networking, storage, config, RBAC and more, with counters that match what the filters show and server-side filtering/search. Lists past 5,000 items use server-computed counts (verified on test clusters; not yet on a real 5,000+ item list).
- **Resource detail** — overview, containers, logs, terminal, events, YAML, compare, topology and metrics (CPU, memory, network with auto-scaled units).
- **Resource topology** — interactive relationship graph for a resource.
- **Multi-cluster** — switch between kubeconfig contexts; reachability is probed continuously, so a single cancelled request never marks a healthy cluster unreachable.

## Experimental features (off by default)

Blast radius, and the Insights section (Health Scores, Risk Ranking, SPOF Inventory, Events Intelligence, Traces, Simulation, Auto-Pilot, Reports) are **not production-ready** and are hidden. Preview them in **Settings → Experimental features**. They will be released when they meet the same bar as the rest of the app.

## Develop

Requirements: Go (see `kubilitics-backend/go.mod`), Node 20+, Rust (for the Tauri shell).

```bash
# backend
cd kubilitics-backend && go run ./cmd/server

# frontend (web dev server, development only)
cd kubilitics-frontend && npm ci && npm run dev

# desktop app
cd kubilitics-desktop && npm ci && npm run build
```

Tests: `cd kubilitics-backend && go test ./...` and `cd kubilitics-frontend && npm test`.

Branches: work lands on `develop`, CI runs there, and releases are cut by merging `develop` into `main` and tagging. See `docs/ai/RELEASE-PROCESS.md`.

## License

Apache 2.0. See [LICENSE](LICENSE).
