# 序格 PhaseGrid

<p align="center">
  <strong>简体中文</strong> | <a href="README_EN.md">English</a>
</p>

<p align="center">
  <strong>新一代纯 Go 单二进制「WBS 多级拆解 + CPM 关键路径甘特 + 一页纸路线图 + 甲方物理脱敏门户 + AI 智能体」轻量项目管理引擎</strong><br/>
  <em>Single-Binary Critical-Path Project Workbench, Client Sanitized Portal & Native MCP Engine (Zero Headless Chrome · Ultra-Low Bandwidth)</em>
</p>

<p align="center">
  <a href="https://github.com/tokeny-ai/phasegrid/stargazers"><img alt="GitHub Stars" src="https://img.shields.io/github/stars/tokeny-ai/phasegrid?style=flat&logo=github&color=2563eb" /></a>
  <a href="https://gitee.com/galaxy_sailing/phasegrid/stargazers"><img alt="Gitee Stars" src="https://gitee.com/galaxy_sailing/phasegrid/badge/star.svg?theme=dark" /></a>
  <img alt="License" src="https://img.shields.io/badge/License-Apache--2.0%20(No--SaaS)-blue.svg" />
  <img alt="Go" src="https://img.shields.io/badge/Go-1.26+%20(CGO__ENABLED%3D0)-00ADD8.svg" />
  <img alt="Binary Size" src="https://img.shields.io/badge/Single%20Binary-13.43%20MiB-10B981.svg" />
  <img alt="CPM Engine" src="https://img.shields.io/badge/2000--Task%20CPM-0.29ms-EF4444.svg" />
  <img alt="Zero Chrome PDF" src="https://img.shields.io/badge/Vector%20PDF-Zero%20Chrome%20(61KB)-8B5CF6.svg" />
</p>

<p align="center">
  <a href="https://velanave.github.io/phasegrid/">🌐 官方网站（GitHub Pages）</a> ·
  <a href="https://galaxy_sailing.gitee.io/phasegrid/">🇨🇳 国内镜像（Gitee Pages）</a> ·
  <a href="#界面实拍截图">🖼️ 界面实拍</a> ·
  <a href="#30-秒快速启动">🚀 30 秒启动</a> ·
  <a href="docs/poc/POC-summary.md">📊 POC 基准报告</a> ·
  <a href="docs/">📚 工业级架构文档</a> ·
  <a href="./LICENSE">⚖️ 开源协议（禁止第三方 SaaS）</a>
</p>

---

## 界面实拍截图

> 以下全部为 **序格 PhaseGrid v1.1.0** 本地实机运行截图（`1440×900` 高清），也可打开 [静态着陆页 `docs/index.html`](docs/index.html) 交互式放大切换预览。

### 1. 60FPS 双层 Canvas 关键路径甘特图工作台（红线零浮动高亮 + 计划基线虚影对照 + 法定调休日历）
![CPM 关键路径甘特图工作台](docs/images/01-gantt-workbench.png)

### 2. 一页纸里程碑决策路线图（目标日期 vs CPM 预测达成偏差 + 全周期阶段泳道）
![一页纸里程碑决策路线图](docs/images/02-wbs-and-roadmap.png)

### 3. 敏捷看板 + 团队成员半日槽并行负载热力条 & 12 套中国本土行业标准排期样板市场
| 敏捷看板与半日槽撞期过载热力条（精准定位 200% 并发瓶颈） | 12 套行业标准项目样板市场（等保三级 / 政企交付 / AI SaaS） |
| :---: | :---: |
| ![敏捷看板与成员负载热力条](docs/images/03-kanban-workload.png) | ![12 套行业标准项目样板市场](docs/images/04-template-market.png) |

### 4. Tokeny AI 排期副驾驶（L2 Dry-Run 沙箱预览）& 甲方免登录物理脱敏只读进度门户
| Tokeny AI 排期副驾驶（零 Key 确定性拆解 + 甘特虚线预览） | 甲方免登录脱敏门户（物理剥离内部备注与成本隐私 + 角色匿名化） |
| :---: | :---: |
| ![Tokeny AI 排期副驾驶](docs/images/05-ai-copilot-mcp.png) | ![甲方免登录物理脱敏进度门户](docs/images/06-client-portal.png) |

---

## 为什么做 序格 PhaseGrid？

产研、交付、咨询与市场团队在日常项目排期与向甲方/管理层汇报时，长期困在两难境地：

1. **重型企业研发套件太臃肿**：Jira / OpenProject / 禅道动辄需要数 GB 内存与复杂表单流转，只为排一份 3 周上线甘特图却要先配半天工作流；国内商业 SaaS 免费版普遍卡死「5–10 人上限」或阉割关键路径与基线对比。
2. **表格与轻量看板不懂排期算术**：用 Excel / 飞书表格画甘特图，前置任务延期 2 天，后续 30 个关联任务与里程碑全靠人工手动平移，更算不出谁在**零浮动关键路径**上、也跳不过**中国国务院春节/国庆周末调休补班**。
3. **对外发进度总怕漏内部隐私**：把内部项目链接直接发给甲方客户，极易误泄内部成本备注、供应商阻塞原因或研发私人邮箱；截图发群又立刻过期。

**序格 PhaseGrid 用一个 `13.43 MiB` 纯 Go 零依赖单二进制，打通「WBS 拆解 → 整数 CPM 排期 → 四视图同源联动 → 甲方脱敏门户 → 零 Chrome 矢量 PDF → Tokeny `/mcp` 智能体协同」完整闭环：**

| 对比维度 | 传统重型项目管理套件 | Excel / 普通看板工具 | 商业项目管理 SaaS | **序格 PhaseGrid** |
| :--- | :--- | :--- | :--- | :--- |
| **部署体积与空载内存** | Docker 多容器，`2–4 GB` RAM | 本地文件散落难协同 | 仅云端托管，按席位年付 | **单文件 `13.43 MiB`，空载内存 `16.11 MiB`** |
| **CPM 关键路径与调休日历** | 部分支持，重算慢 | 无依赖推演，纯手填 | 高阶付费版专属 | **`2,000` 任务 `0.29 ms` 重算 + 内置中国法定调休补班** |
| **多视图同源零延迟切换** | 页面刷新重载慢 | 仅单表或仅看板 | 多页面跳转 | **甘特 / WBS 树 / 路线图 / 看板 `< 16ms` 内存同源秒切** |
| **甲方免登录物理脱敏门户** | 需建外部访客账号 | 手工删列另存易漏 | 普遍缺失或高价插件 | **独立 SQL 物理白名单查询 + HMAC 角色匿名化** |
| **甘特图与一页纸周报 PDF** | 依赖 400MB Headless Chrome | 打印分页截断严重 | 导出带重水印 | **100% 纯 Go 动态字形子集矢量直出（`61 KB` / `9.5 ms`）** |
| **公网带宽消耗** | 富媒体附件吃满带宽 | 文件反复传群 | — | **零二进制托管，`2,000` 任务快照 Gzip `34.8 KB`，拖拽帧 `48 B`** |
| **AI 与原生 `/mcp` 协议** | 外挂插件 | 无 | 封闭绑定昂贵席位 | **内置 `/mcp` Streamable HTTP + L2 `Dry-Run` 人类确认门禁** |

---

## 核心实测性能指标（真实压测，零虚标）

> 完整复现脚本与分位数原始记录详见 [`docs/poc/POC-summary.md`](docs/poc/POC-summary.md)。

| 考核维度 | 架构红线目标 | 实测成绩 (`windows/amd64`, `CGO_ENABLED=0`) |
| :--- | :--- | :--- |
| **单二进制体积 (`phasegrid`)** | `<= 18.00 MiB` | **`13.43 MiB`** (`14,079,488 Bytes`，内嵌完整前端 + SQLite + PDF 引擎) |
| **独立进程空载物理内存 (`RSS`)** | `< 25.00 MiB` | **`16.11 MiB`** (`16,891,904 Bytes`) |
| **冷启动 + 14 表迁移 + `/readyz`** | `P95 <= 50.0 ms` | **`P50 = 23.39 ms` / `P95 = 28.89 ms`** |
| **2,000 任务 + 3,000 边 CPM 求解** | `P99 < 2.00 ms` | **`0.292 ms/op`** (`P50 = 0.307 ms` / `P95 = 1.013 ms` / `P99 = 1.527 ms`, `3 allocs/op`) |
| **3,000 任务双层 Canvas 视口帧耗** | `< 16.6 ms` (`60 FPS`) | **`P50 = 0.110 ms` / `P95 = 0.365 ms` / `P99 = 0.831 ms`** |
| **2,000 任务列式快照 Gzip 载荷** | `<= 35.00 KB` | **`34.84 KB`**（45 任务常规项目仅 **`4.03 KB`**） |
| **零 Chrome 中文矢量 PDF 导出** | `< 350 KB` & `< 150 ms` | **甘特图 `61.20 KB` (`13.23 ms`) · 一页纸周报 `39.01 KB` (`8.51 ms`)** |
| **50 并发 WebSocket 拖拽与改期写** | `SQLITE_BUSY == 0` | **`SQLITE_BUSY = 0` · 吊销 API Key 在线踢出延迟 `0.55 ms` (`4401`)** |

---

## 30 秒快速启动

### 方式一：源码一键编译运行（零 CGO 依赖）

环境要求：Go `1.26+`、（可选，仅修改前端时需 Node `22+` & `pnpm`；仓库已同步内嵌生产静态资源）。

```bash
git clone https://github.com/tokeny-ai/phasegrid.git
cd phasegrid

# 纯 Go 静态编译单二进制（无需安装 GCC / SQLite / Chrome）
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o phasegrid ./cmd/phasegrid

# 启动本地工作台（自动初始化 SQLite WAL 与 3 个本土旗舰演示项目）
./phasegrid --addr 127.0.0.1:8092 --data-dir ./data --mode local --demo=true
```

浏览器打开 **`http://127.0.0.1:8092`** 即可免配置进入四视图工作台！

### 方式二：接入 Claude Desktop / Cursor / Tokeny 智能体 (`/mcp`)

1. 在顶部工具栏点击 **「接入 `/mcp`」**，一键签发绑定至当前项目的最小权限密钥（`phg_key_...`）。
2. 将生成的标准 Streamable HTTP 配置粘贴至任意支持 MCP `2025-03-26` 的客户端：

```json
{
  "mcpServers": {
    "phasegrid": {
      "type": "streamable-http",
      "url": "http://127.0.0.1:8092/mcp",
      "headers": {
        "Authorization": "Bearer phg_key_your_scoped_project_key"
      }
    }
  }
}
```

> **安全门禁保证（`G-07`）**：MCP 智能体调用 `phasegrid_propose_wbs_plan` 仅在内存沙箱生成 `L2 Dry-Run` 排期差异预览并返回人类确认链接 `confirmUrl`，**物理不向 AI 下发核销令牌**，彻底杜绝大模型幻觉静默覆写生产排期。

### 方式三：把历史计划整体挪到今天（运维工具）

老数据里锚定在过去的计划不会自动修正；用 `phg-reanchor` 一次性搬到今天，并按项目工作日历重算全部起止、浮动与关键路径（工作日位移按日历秩计算，跨国庆/春节也不会改变工期）：

```bash
# 先预览（事务内计算后回滚，不落库）
go run ./cmd/phg-reanchor --db-file ./data/phasegrid.db --dry-run

# 只搬「整体已结束」的计划，并对单个项目强制搬迁
go run ./cmd/phg-reanchor --db-file ./data/phasegrid.db --project prj_xxx --force
```

默认只处理**计划已完全落在今天之前**且未归档的项目；仍在进行中的计划需要 `--force` 或显式 `--project` 才会移动。里程碑目标日期与基线快照一并平移，基线的虚影对照因此仍然对齐。

---

## 工业级架构与详细设计文档导航

本项目严格遵循「先契约冻结、后压测编码、红队审计闭环」工程标准，完整 `13` 册架构设计文档位于 [`docs/`](docs/)：

- **顶层规划与架构总纲**
  - [01-轻量项目管理市场调研报告](docs/01-轻量项目管理市场调研报告.md)
  - [02-系统设计](docs/02-系统设计.md)
  - [03-技术方案](docs/03-技术方案.md)
  - [04-开发计划](docs/04-开发计划.md)
  - [05-SaaS商业模式与多租户架构方案](docs/05-SaaS商业模式与多租户架构方案.md)
- **模块级工业详细设计（`D01–D08`）**
  - [D01-核心底座与身份权限设计](docs/detail/D01-核心底座与身份权限设计.md)
  - [D02-项目领域模型与WBS元数据引擎](docs/detail/D02-项目领域模型与WBS元数据引擎.md)
  - [D03-工作日历与CPM关键路径排期引擎](docs/detail/D03-工作日历与CPM关键路径排期引擎.md)
  - [D04-实时协同房间与零Chrome矢量导出引擎](docs/detail/D04-实时协同房间与零Chrome矢量导出引擎.md)
  - [D05-甲方免登录门户与开放集成沙箱](docs/detail/D05-甲方免登录门户与开放集成沙箱.md)
  - [D06-Tokeny智能体副驾驶与自托管MCP引擎](docs/detail/D06-Tokeny智能体副驾驶与自托管MCP引擎.md)
  - [D07-前端四视图工作台与60FPS甘特交互协议](docs/detail/D07-前端四视图工作台与60FPS甘特交互协议.md)
  - [D08-多租户配额治理、不可变审计与运维体系](docs/detail/D08-多租户配额治理、不可变审计与运维体系.md)

---

## 开源许可说明（Apache-2.0 with No-SaaS Condition）

序格 PhaseGrid 采用 **`Apache License 2.0 + 附加商业 SaaS 限制条款`** 双重保障协议（详见 [LICENSE](./LICENSE)）：

| 使用场景 | 是否免费允许 |
| :--- | :---: |
| 个人学习、团队自用、企业内网私有化部署（不限人数、不限项目数） | ✅ **完全免费允许** |
| 系统集成商为特定政企终端客户定制交付并私有化部署于客户自有服务器 | ✅ **完全免费允许** |
| 修改源码用于企业内部研发管理或内部 AI 工具链集成 | ✅ **完全免费允许** |
| **将本软件托管包装为面向公众或多租户的公共/商业 SaaS 云服务、OEM 贴牌转售或抹除门户合规标识** | ❌ **严格禁止（须获官方书面商业授权）** |

---

<p align="center">
  Crafted with precision as part of the <a href="https://tokeny.ai"><strong>Tokeny AI Productivity Matrix</strong></a> · 绘界 DiagramForge · 墨格 InkGrid · <strong>序格 PhaseGrid</strong>
</p>
