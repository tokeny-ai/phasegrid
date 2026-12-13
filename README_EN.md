# PhaseGrid (序格)

<p align="center">
  <a href="README.md">简体中文</a> | <strong>English</strong>
</p>

<p align="center">
  <strong>Single-Binary Critical-Path Project Workbench, Sanitized Client Portal & Native MCP Engine</strong><br/>
  <em>Pure Go (`CGO_ENABLED=0`) · 60FPS Dual-Canvas Gantt · Zero Headless Chrome Vector PDF · Ultra-Low Bandwidth</em>
</p>

<p align="center">
  <img alt="License" src="https://img.shields.io/badge/License-Apache--2.0%20(No--SaaS)-blue.svg" />
  <img alt="Go" src="https://img.shields.io/badge/Go-1.26+%20(CGO__ENABLED%3D0)-00ADD8.svg" />
  <img alt="Binary Size" src="https://img.shields.io/badge/Single%20Binary-13.43%20MiB-10B981.svg" />
  <img alt="CPM Engine" src="https://img.shields.io/badge/2000--Task%20CPM-0.29ms-EF4444.svg" />
  <img alt="Zero Chrome PDF" src="https://img.shields.io/badge/Vector%20PDF-Zero%20Chrome%20(61KB)-8B5CF6.svg" />
</p>

---

## Live Workbench Screenshots (`1440×900`)

### 1. 60FPS Dual-Layer Canvas Critical-Path Gantt Workbench (Baseline Ghost-Diff + Statutory Makeup Calendar)
![Gantt Workbench](docs/images/01-gantt-workbench.png)

### 2. One-Page Executive Milestone Roadmap
![Milestone Roadmap](docs/images/02-wbs-and-roadmap.png)

### 3. Agile Kanban + Half-Day Workload Heatmap & 12 Built-In Industry Templates
| Agile Kanban + Parallel Overload Heatmap | 12 Industry Project Templates Gallery |
| :---: | :---: |
| ![Kanban and Workload Heatmap](docs/images/03-kanban-workload.png) | ![12 Industry Templates](docs/images/04-template-market.png) |

### 4. Tokeny AI Copilot (`L2 Dry-Run` Preview) & Physically Sanitized Read-Only Client Portal
| Tokeny AI Copilot (`Dry-Run` Schedule Simulation) | Passwordless / Passcode-Protected Sanitized Client Portal |
| :---: | :---: |
| ![AI Copilot and MCP](docs/images/05-ai-copilot-mcp.png) | ![Sanitized Client Portal](docs/images/06-client-portal.png) |

---

## Verified Benchmark Highlights

All metrics below are measured on real hardware and reproducible via [`docs/poc/POC-summary.md`](docs/poc/POC-summary.md):

- **Single Static Binary (`CGO_ENABLED=0`)**: **`13.43 MiB`** (`14,079,488 Bytes`, embeds React 19 UI, SQLite WAL engine, vector PDF subsetter, and MCP server).
- **Idle OS Memory (`WorkingSet / RSS`)**: **`16.11 MiB`**.
- **Cold Start + 14 Topological Migrations + `/readyz`**: **`P50 = 23.39 ms` / `P95 = 28.89 ms`**.
- **2,000-Task + 3,000-Edge Split-Node Integer CPM Solver**: **`0.292 ms/op`** (`P99 = 1.527 ms`, `3 allocs/op`).
- **3,000-Task Dual-Canvas Viewport Frame Render**: **`P50 = 0.110 ms` / `P95 = 0.365 ms`**.
- **Ultra-Low Bandwidth Wire Protocol**: **`34.84 KB`** Gzipped columnar snapshot for 2,000 tasks (`4.03 KB` for a 45-task project) + **`48-Byte`** binary WebSocket drag preview frames + zero binary attachment hosting.
- **Zero-Chrome Vector CJK PDF Export**: **`61.20 KB`** (`13.23 ms`) for A4 Gantt chart & **`39.01 KB`** (`8.51 ms`) for 1-page executive weekly report, with dynamic TrueType (`glyf` + `loca`) glyph subsetting and fontless `FROM scratch` container fallback.
- **50-Client Concurrent Collaborative Load**: **`0` `SQLITE_BUSY`** errors; live WebSocket session revocation (`4401`) in **`0.55 ms`**.

---

## 30-Second Quick Start

```bash
git clone https://github.com/tokeny-ai/phasegrid.git
cd phasegrid

# Build single pure-Go binary (no GCC, no Chrome, no external DB required)
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o phasegrid ./cmd/phasegrid

# Launch local workbench with seeded flagship demo projects
./phasegrid --addr 127.0.0.1:8092 --data-dir ./data --mode local --demo=true
```

Open **`http://127.0.0.1:8092`** in your browser.

---

## License

Licensed under the **Apache License, Version 2.0 with Additional Commercial SaaS Restrictions** (see [LICENSE](./LICENSE)):
- **Free & Permitted**: Internal enterprise self-hosting, personal/team use, internal customization, and private on-premise delivery for end clients.
- **Prohibited without Commercial License**: Offering PhaseGrid as a public or multi-tenant commercial SaaS/hosted service, white-label reselling, or stripping required portal attribution notices.
