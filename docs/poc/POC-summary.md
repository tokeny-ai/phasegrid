# 序格 PhaseGrid 核心技术红线 POC 实测总览报告 (`POC-Summary`)

- **项目名称**：**序格 PhaseGrid** (`github.com/tokeny-ai/phasegrid`)
- **版本基线**：`v1.1.0` (Release `v0.1.0`)
- **测试日期**：2026-12-06
- **实测平台**：Windows (`windows/amd64`), Go `1.26.4` (`CGO_ENABLED=0`), Node `v22.21.1` + Vite `6`

---

## 1. 六大硬核架构红线（`R1–R6`）实测成绩单

| 红线编号 | 核心考核指标 | 设计目标阈值 | 实测真实数据 | 压测分册 | 结论 |
| --- | --- | --- | --- | --- | --- |
| **R1** | `CGO_ENABLED=0` 全栈单二进制体积 (`phasegrid.exe`) | `<= 18.00 MiB` | **`13.42 MiB`** (`14,073,856 Bytes`) | [POC-1](./POC-1-单二进制体积冷启动与协同并发压测.md) | **PASS** |
| **R1** | 独立进程空载物理内存 (`OS WorkingSet / RSS`) | `< 25.00 MiB` | **`16.11 MiB`** (`16,891,904 Bytes`) | [POC-1](./POC-1-单二进制体积冷启动与协同并发压测.md) | **PASS** |
| **R1** | 引擎冷启动 + 14 表拓扑迁移 + `/readyz` 探针耗时 | `P95 <= 50.0 ms` | **`P50 = 23.39 ms` / `P95 = 28.89 ms`** | [POC-1](./POC-1-单二进制体积冷启动与协同并发压测.md) | **PASS** |
| **R2** | 2,000 任务完整列式快照 Gzip 网络载荷 | `<= 35.00 KB` | **`34.84 KB`** (`35,678 Bytes`；45 任务常规项目仅 **`4.03 KB`**) | [POC-4](./POC-4-前端双层Canvas帧率与快照省带宽压测.md) | **PASS** |
| **R2** | WebSocket 多人实时拖拽瞬态二进制帧长 | `== 48 Bytes` | **`48 Bytes`** (`0x50 0x47` 紧凑帧，零 DB 落盘) | [POC-4](./POC-4-前端双层Canvas帧率与快照省带宽压测.md) | **PASS** |
| **R3** | 2,000 任务 + 3,000 依赖边整数半日槽 CPM 重算延迟 | `P99 < 2.00 ms` | **`0.292 ms/op`** (`P50 = 0.307 ms` / `P95 = 1.013 ms` / `P99 = 1.527 ms`, `3 allocs/op`) | [POC-2](./POC-2-千级任务整数CPM与中国调休压测.md) | **PASS** |
| **R4** | 零 Chrome 矢量中文甘特图 / 一页纸周报 PDF 导出 | `< 350 KB` & `< 150 ms` | **甘特 `61.20 KB` (`13.23 ms`) / 周报 `39.01 KB` (`8.51 ms`) / 热路径 `P95 = 9.55 ms`** | [POC-3](./POC-3-零Chrome矢量中文甘特与周报PDF压测.md) | **PASS** |
| **R5** | 前端全量静态产物体积（Gzip）与 3,000 任务视口渲染 | `< 220 KB` & `< 16.6 ms` | **产物 `176.61 KB`；视口帧耗 `P50 = 0.110 ms` / `P95 = 0.365 ms` / `P99 = 0.831 ms`** | [POC-4](./POC-4-前端双层Canvas帧率与快照省带宽压测.md) | **PASS** |
| **R6** | 50 并发协同写锁争用 & 密钥吊销在线会话瞬时踢出 | `SQLITE_BUSY == 0` | **`SQLITE_BUSY = 0`；吊销踢出延迟 `0.55 ms` (`4401`)** | [POC-1](./POC-1-单二进制体积冷启动与协同并发压测.md) | **PASS** |

---

## 2. 安全红队与契约回归核验清单 (`Gate 3` 零 `P0/P1` 闭环)

- **跨租户 IDOR 防护**：Tenant B 携带合法 JWT 访问 Tenant A 项目快照返回 `404 PHG_PRJ_NOT_FOUND`（零存在性侧信道泄露）。
- **甲方门户物理脱敏 (`SEC-08`)**：实测原始响应字节流 `0` 处 `internalNote`、`0` 处内部交付外链、`0` 处成员邮箱与 `usr_` 主键，且强制附带 `X-Robots-Tag: noindex, nofollow, noarchive`。
- **AI / MCP 越权自批阻断 (`G-07`)**：`/mcp` `tools/list` 仅暴露 8 个工具（物理不含确认工具），`phasegrid_propose_wbs_plan` 对 MCP 通道零下发 `confirmToken`，使用 `api_key` 调用 `/confirm` 强制拦截返回 `403 PHG_AI_CONFIRM_INVALID`。
- **篡改可感知审计链与在线热备**：`POST /api/v1/governance/audit-logs/verify` 校验 SHA-256 哈希链 `verified = true`，`VACUUM INTO` 在线热备生成完整 `.sqlite3` 快照并自动校验 SHA-256。
