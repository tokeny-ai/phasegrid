# D02 · 项目领域模型与 WBS 元数据引擎详细设计

| 文档属性 | 内容 |
| :--- | :--- |
| **文档编号** | `PHG-DETAIL-D02` |
| **版本号** | `v1.1.0` |
| **状态** | Gate 2 详细设计基线（R-P2 红队审计闭环冻结版） |
| **归属模块** | `PRJ`（`internal/domain/project`） |
| **归属物理表** | `phg_projects`、`phg_milestones`、`phg_tasks`、`phg_baselines`（兼代持 `D03` 所属 `phg_calendars`、`phg_dependencies` 的 SQL 仓储实现；迁移拓扑序严格遵循 `phg_workspaces -> phg_calendars -> phg_projects`） |
| **错误码命名空间** | `PHG_PRJ_*` |
| **上游依据** | [02-系统设计.md](../02-系统设计.md) `§1 R1/R2/R3/R5/R6/R7`、`§2`、`§3.2`、`§4`、`§6 D1/D4/D5/D6`；[03-技术方案.md](../03-技术方案.md) `§2`、`§3`、`§4.1–§4.5`、`§5`；[05-SaaS商业模式与多租户架构方案.md](../05-SaaS商业模式与多租户架构方案.md) `§1.1`、`§3`、`§4.2` |
| **关联详细设计** | [D01-核心底座与身份权限设计.md](./D01-核心底座与身份权限设计.md)、[D03-工作日历与CPM关键路径排期引擎.md](./D03-工作日历与CPM关键路径排期引擎.md)、[D04-实时协同房间与零Chrome矢量导出引擎.md](./D04-实时协同房间与零Chrome矢量导出引擎.md)、[D05-甲方免登录门户与开放集成沙箱.md](./D05-甲方免登录门户与开放集成沙箱.md)、[D06-Tokeny智能体副驾驶与自托管MCP引擎.md](./D06-Tokeny智能体副驾驶与自托管MCP引擎.md)、[D07-前端四视图工作台与60FPS甘特交互协议.md](./D07-前端四视图工作台与60FPS甘特交互协议.md)、[D08-多租户配额治理、不可变审计与运维体系.md](./D08-多租户配额治理、不可变审计与运维体系.md) |
| **跨文档契约声明** | 本文档权威冻结项目聚合根、阶段里程碑、5 层嵌套 WBS 任务树、Base62 `COLLATE "C"` 字典序 `Fractional Indexing` 无锁排序（含尾插线性步进与双维重平衡）、汇总任务包络与加权进度上卷、计划基线叶任务精确 Ghost-Diff 偏差计算、成员并行负载热力（Workload Heatmap）聚合、12 套内置行业样板 Schema、安全流式 CSV/JSON 导入导出（含 `> 3` 行 `L2` 确认守卫）及脱敏 `webhooks` 的紧凑快照协议（保障 2,000 任务 + 3,000 依赖 Gzip `≤ 35 KB`）。所有上层服务（`collab / export / portal / ai`）读写项目状态必须经由本模块定义的领域接口执行。 |

### 版本修订记录

| 版本 | 日期 | 作者 | 修订摘要 |
| :--- | :--- | :--- | :--- |
| `v1.0.0` | 2026-12-06 | 核心领域与排期架构组 | 完成 12 章工业级详细设计：落定双库兼容 DDL、项目 5 态与任务 7 态状态机、Base62 `Fractional Indexing` 与局部重平衡伪代码、列式字典化快照编码、基线 Ghost-Diff、差分负载热力算法、12 套内置行业样板清单、OWASP 防注入 CSV 编解码及 `T/X/C` 验收矩阵。 |
| `v1.1.0` | 2026-12-06 | 核心领域与排期架构组 | R-P2 红队外科手术修订：1) 全量 `sort_key / kanban_sort_key` 显式追加 `COLLATE "C"` 与唯一索引约束，补齐 `phg_projects` 对 `phg_workspaces / phg_calendars` 外键与建表拓扑序；2) 修复 `GenerateKeyBetween` 尾插线性 `+1` 步进防对数爆长，补充 `RebalanceKanbanColumn`、CSV 均匀预分配键并清除快照非法尾零 `"a0"`；3) 快照 `project.settings` 白名单过滤物理剥离 `webhooks`；4) CSV 正式导入 `> 3` 行归入 `L2` 确认令牌守卫；5) 基线快照增存 `(title, status, isSummary)`，Ghost-Diff 严限叶任务零重复统计且仅计“基线活跃 $\to$ 当前删除/取消”为 `removed`；6) 全面对齐 `D01` 标准 Scope、`D08` Tokeny 绑定配额、`D05` 门户确定性代号匿名化口径，并修正 `2027-01-04 AM = 5120` 与 `2026-09-28 AM = 4924` 槽位算术。 |

---

## 1. 范围与职责

### 1.1 分阶段核心职责矩阵

| 研发阶段 | 核心能力单元 | 关键交付职责与量化约束 |
| :---: | :--- | :--- |
| **M0（POC 地基）** | 紧凑快照编码器验证 | 验证列式元组 + 字符串字典驻留（String Interning）+ 槽位差分编码，确保 2,000 任务 + 3,000 依赖完整快照 Gzip 体积稳定 **`≤ 35 KB`**（实测预算 `~26.4 KB`）。 |
| **M1（领域闭环）** | 项目、里程碑与 5 层 WBS 树引擎 | 落地 `phg_projects / phg_milestones / phg_tasks / phg_baselines` 双库兼容迁移；实现项目 5 态与任务 7 态流转守卫、Base62 `Fractional Indexing` `O(1)` 移动插入与局部重平衡、汇总任务自底向上包络与纯整数加权进度聚合。 |
| **M1（领域闭环）** | 基线快照、负载热力与 CSV 编解码 | 实现计划基线捕获与 Ghost-Diff 工作半天偏移对比；实现基于差分数组与工作日历掩码的成员负载热力聚合；实现 `4 MiB` 硬限流流式 CSV/JSON 导入与 OWASP 公式注入前缀转义导出。 |
| **M1 / M3（生态开箱）** | 12 套精选行业样板与 `--demo` 灌装 | 通过 `go:embed` 内嵌 12 套高频行业项目样板 JSON，支持按立项起始日期与所选工作日历动态锚定全套 WBS 任务、里程碑与依赖拓扑。 |
| **M2（协同与门户底座）** | 仓储事务协调与脱敏投影支撑 | 为 `ProjectRoom` Write-Behind 批写提供单事务乐观锁（`rev`）原子提交接口；为 `/portal/:token` 提供物理剥离 `internal_note / blocked_reason / deliverable_urls_json / settings_json` 且按 `hide_assignees` 将内部人员映射为确定性代号（如 `"研发工程师 A"`）的只读投影（对齐 `D05 §4.1/§4.3`）。 |

### 1.2 明确的非目标与跨文档边界（Non-Goals）

1. **纯排期拓扑求解与环路判定（归属 [D03](./D03-工作日历与CPM关键路径排期引擎.md)）**：半天槽位纪元算术、`BitsetCalendar` 位图查表、显式/隐式环 Kahn 拓扑判定、`FS/SS/FF/SF + Lag` 正逆推 `ES/EF/LS/LF` 及 8 维风险雷达计算逻辑完全收敛在 `internal/domain/cpm` 纯函数包内；本模块仅负责组装 `cpm.SolverInput` 并将 `cpm.ScheduleResult` 原子持久化。
2. **WebSocket 实时房间、48B 瞬态帧与矢量 PDF 绘制（归属 [D04](./D04-实时协同房间与零Chrome矢量导出引擎.md)）**：连接生命周期、光标感知、Per-User 逆操作撤销栈及 `gopdf + sfnt` 甘特/周报矢量渲染由 `service/collab` 与 `service/export` 承载。
3. **免登录甲方分享门户凭证签发与出站 Webhook（归属 [D05](./D05-甲方免登录门户与开放集成沙箱.md)）**：`phg_share_links` 口令校验、限流与防 SSRF Webhook 投递不在本模块处理。
4. **AI 自然语言拆解 WBS 与 `L2` 提案令牌核销（归属 [D06](./D06-Tokeny智能体副驾驶与自托管MCP引擎.md)）**：`phg_ai_proposals` 管理与 `confirmToken` 生成核销由 `service/ai` 负责；核销通过后调用本模块的 `ApplyBatchMutation` 原子落库。
5. **二进制文件上传与车间产能排产（全局物理禁止，`《02》§2`）**：本模块物理拒绝一切 `multipart` 二进制媒体文件存储，任务交付物仅允许挂载经校验的 `http/https` 外部链接数组（`deliverable_urls_json`）；负责人并行过载仅输出负载热力告警，不自动推迟用户手工锁定的任务时间。

---

## 2. 需求追踪（Traceability Matrix）

| 上游来源 | 核心架构要求 / 冻结契约条款 | 本文落点章节 |
| :--- | :--- | :--- |
| **`《02》§1 R1` / `《03》§3`** | 纯 Go `CGO_ENABLED=0`，严禁引入 `xuri/excelize` 等重型表格包，12 套样板内嵌后单二进制 `≤ 18 MiB` | `§4.5` 内嵌样板体积控制、`§6.5` 标准库 `encoding/csv` 流式编解码 |
| **`《02》§1 R2` / `§6 D4`** | 严禁托管二进制附件（仅存 `http/https` 外部 URL）；2,000 任务 + 3,000 依赖完整快照 Gzip `≤ 35 KB` | `§4.3` `deliverable_urls_json` 约束、`§4.4` 列式字典快照契约、`§9.2` 字节测算 |
| **`《02》§1 R3` / `§6 D1`** | 时间最小原子统一为半天整数槽位，严禁浮点工期与浮点进度舍入误差；WBS 父任务自动包络 | `§3.3`、`§4.1` 整数列约束、`§6.2` 纯整数汇总包络与四舍五入进度算法 |
| **`《02》§1 R5` / `§6 D6`** | 四视图共享单一归一化快照源；WBS 与看板排序采用字典序 `Fractional Indexing` 单行无锁更新 | `§4.4` 统一快照结构、`§6.1` Base62 `Fractional Indexing` 与局部重平衡伪代码 |
| **`《02》§1 R6` / `§6 D5`** | 项目根聚合维护乐观锁 `rev`，单事务合批更新零 `SQLITE_BUSY` | `§4.1` `phg_projects.rev`、`§5.3` `CommitRoomBatch` SPI、`§6.6` 并发事务策略 |
| **`《02》§1 R7` / `《05》§4.2`** | 所有查询强制首带 `tenant_id` 防 IDOR；CSV 导入限流 `4 MB`、导出强制转义 `= + - @ \t \r` 公式前缀 | `§4.2` 复合索引、`§6.5` CSV 消毒算法、`§7.1` 四层防 IDOR 与攻击面拦截表 |
| **`《03》§2` 依赖红线** | `internal/domain/project` 仅可依赖 `internal/platform` 与 `internal/domain/cpm`，严禁反向依赖 `service/*` | `§5.3` 内部 Go 接口与仓储依赖方向设计 |
| **`《03》§4.1–§4.5`** | ID 正则 `^(prj\|mls\|tsk\|bsl\|tpl)_[0-9a-hjkmnp-tv-z]{20}$`、`_ms` 毫秒时间戳、`{ok, requestId, data}` 统一信封、批量删或批量导入 `> 3` 任务 `L2` 门禁 | `§4.1` DDL `CHECK`、`§5.1–§5.2` 全套 REST JSON 示例、`§6.5.2 / §7.1` `L2` 确认令牌守卫 |
| **`《05》§3` & `D08 §4.2` 配额** | 项目数、单项目最大任务数（`free` 未绑: `1,500` / `free` 绑 Tokeny: `2,000` / `ce: 3,000` / `team: 5,000` / `enterprise: 20,000`）、单项目基线数（`free` 未绑: `5` / `free` 绑 Tokeny: `10` / `ce: 20` / `team: 50`）超限返回 `402` | `§5.4` `QuotaPolicyGuard` 接缝调用点、`§7.1 SEC-04`、`§8.1` 错误码协同映射 |

---

## 3. 领域模型与状态机

### 3.1 领域实体关系图（ER Diagram）

```mermaid
erDiagram
    PHG_WORKSPACES ||--o{ PHG_PROJECTS : "workspace_id"
    PHG_CALENDARS ||--o{ PHG_PROJECTS : "calendar_id"
    PHG_PROJECTS ||--o{ PHG_MILESTONES : "project_id"
    PHG_PROJECTS ||--o{ PHG_TASKS : "project_id"
    PHG_PROJECTS ||--o{ PHG_BASELINES : "project_id"
    PHG_PROJECTS ||--o{ PHG_DEPENDENCIES : "project_id"

    PHG_TASKS ||--o{ PHG_TASKS : "parent_task_id (depth 1..5)"
    PHG_MILESTONES ||--o{ PHG_TASKS : "milestone_id (nullable)"
    PHG_USERS ||--o{ PHG_TASKS : "assignee_id (nullable)"
    PHG_BASELINES ||--o| PHG_PROJECTS : "active_baseline_id (nullable)"

    PHG_PROJECTS {
        string id PK "prj_<20_crockford_b32>"
        string tenant_id "tnt_<20_crockford_b32>"
        string workspace_id FK "wsp_<20_crockford_b32>"
        string calendar_id FK "cal_<20_crockford_b32>"
        string code "空间内短代号 PRJ-01"
        string name "项目名称 1..120字符"
        string status "planning|active|on_hold|completed|archived"
        string health_status "on_track|at_risk|off_track"
        int anchor_start_slot "立项锚点起始半天槽"
        int calc_start_slot "CPM包络起始半天槽"
        int calc_end_slot "CPM包络结束半天槽"
        int progress_pct "0..100 加权总进度"
        string active_baseline_id "默认对比基线 bsl_..."
        bigint rev "单调递增乐观锁修订号 >= 1"
        bigint created_at_ms "UTC 毫秒"
        bigint updated_at_ms "UTC 毫秒"
    }

    PHG_MILESTONES {
        string id PK "mls_<20_crockford_b32>"
        string tenant_id "tnt_..."
        string project_id FK "prj_..."
        string name "里程碑名称"
        int target_slot "目标达成半天槽边界"
        int predicted_slot "关联任务预测完成槽"
        string status "upcoming|achieved|at_risk|overdue"
        string sort_key "Base62 字典序键"
        bigint achieved_at_ms "实际达成毫秒时间戳"
    }

    PHG_TASKS {
        string id PK "tsk_<20_crockford_b32>"
        string tenant_id "tnt_..."
        string project_id FK "prj_..."
        string parent_task_id FK "父任务ID 根任务为NULL"
        string milestone_id FK "所属里程碑ID 可为NULL"
        int wbs_depth "层级深度 1..5"
        string sort_key "同父级兄弟字典序键"
        string kanban_sort_key "同状态列看板字典序键"
        int is_summary "0=叶任务 1=汇总父任务"
        string title "任务标题 1..200字符"
        string status "backlog|todo|in_progress|blocked|in_review|done|cancelled"
        string priority "low|medium|high|urgent"
        string assignee_id "负责人 usr_... 可为NULL"
        int allocation_pct "负载占比 10..200 默认100"
        int duration_half_days "工作半天数 >= 0"
        int constraint_start_slot "手工SNET锚定起始槽 -1表示无"
        int start_slot "当前排期起始槽 ES"
        int end_slot "当前排期结束槽 EF (左闭右开)"
        int ls_slot "最晚开始槽 LS"
        int lf_slot "最晚结束槽 LF"
        int total_float_half_days "总浮动工作半天"
        int free_float_half_days "自由浮动工作半天"
        int is_critical "0|1 是否处于关键路径"
        int progress_pct "0..100 完成百分比"
        string internal_note "内部备注(公开门户物理剥离)"
        string deliverable_urls_json "外部交付物 http/https URL 数组"
    }

    PHG_BASELINES {
        string id PK "bsl_<20_crockford_b32>"
        string tenant_id "tnt_..."
        string project_id FK "prj_..."
        string name "基线名称 如 v1.0立项基线"
        bigint captured_rev "捕获时刻项目 rev"
        int project_start_slot "基线项目起始槽"
        int project_end_slot "基线项目结束槽"
        int task_count "快照任务总数"
        string snapshot_json "紧凑基线任务与里程碑槽位字典"
    }
```

### 3.2 核心实体层级与领域不变量（Domain Invariants）

| 实体 | 层级角色 | 强制领域不变量（任何事务提交前 100% 满足） |
| :--- | :--- | :--- |
| **`Project`** | 聚合根（Aggregate Root） | 1. 同一项目下所有 `Task`、`Milestone`、`Dependency`、`Baseline` 的写操作必须在同一逻辑版本步进下将 `phg_projects.rev` 原子 `+1`；<br>2. 当 `status = 'archived'` 时，聚合体进入**只读冻结态**（拒绝任何任务、里程碑、依赖、基线的新增/修改/删除，仅允许显式解档回 `active / completed` 或执行 `L3` 删除项目）。 |
| **`Milestone`** | 阶段交付锚点 | 1. `target_slot` 表示左闭右开槽位上界（例如定于周五下午下班前交付，对应周五 PM 槽结束边界 `dayIdx*2 + 2`）；<br>2. `predicted_slot` 由绑定该 `milestone_id` 的全体非取消任务的最大 `end_slot` 自动推导（无关联任务时等于 `target_slot`）；若 `status != 'achieved'` 且 `predicted_slot > target_slot`，健康状态自动翻转为 `at_risk`（未过当前真实槽）或 `overdue`（当前真实槽 `> target_slot`）。 |
| **`Task`（Leaf vs Summary）** | 5 层嵌套工作包节点 | 1. **最大深度硬限**：根任务 `wbs_depth = 1`（`parent_task_id IS NULL`），任意子任务 `wbs_depth = parent.wbs_depth + 1 ≤ 5`；<br>2. **汇总任务自动转型**：拥有至少 1 个子任务的节点自动置 `is_summary = 1` 并同步清零 `constraint_start_slot = -1`、`assignee_id = NULL`（防止叶节点时期遗留的 `SNET` 锁死子任务或双倍统计个人负载）；当最后一个子任务被移走或删除时自动退回 `is_summary = 0`（恢复 `duration_half_days = max(1, prevDuration)`）；<br>3. **汇总字段禁写铁律**：`is_summary = 1` 的节点严禁手工覆写 `start_slot`、`end_slot`、`constraint_start_slot`、`duration_half_days`、`progress_pct`、`assignee_id`。 |
| **`Baseline`** | 不可变排期参照快照 | 1. 一旦捕获生成，`snapshot_json` 载荷与 `captured_rev` 永久不可篡改（仅允许重命名 `name`、切换为项目默认对比基线 `active_baseline_id` 或整条删除）；<br>2. 单项目保留基线数受 `QuotaPolicyGuard` 约束（对齐 `D08 §4.2`：`free` 未绑 Tokeny `5`、`free` 已绑 Tokeny `10`、`ce: 20`、`team: 50`、`enterprise: 无限制`）。 |

### 3.3 项目生命周期 5 态状态机（Project State Machine）

```mermaid
stateDiagram-v2
    [*] --> planning : POST /projects (新建空白或从样板初始化)
    [*] --> active : POST /projects (startImmediately=true)

    planning --> active : 启动执行 (project.transition_status)
    planning --> archived : 废弃归档 (owner/admin)

    active --> on_hold : 暂停挂起 (保留排期与基线)
    active --> completed : 结项验收 (记录 completed_at_ms)
    active --> archived : 直接归档 (owner/admin)

    on_hold --> active : 恢复推进
    on_hold --> archived : 终止归档 (owner/admin)

    completed --> active : 重新开启迭代 (清空 completed_at_ms)
    completed --> archived : 结项封存归档 (释放活跃项目配额)

    archived --> active : 解档恢复 (需校验活跃项目配额未满!)
    archived --> completed : 解档为已结项态 (需校验配额)
```

#### 项目状态转换约束矩阵

| 当前状态 | 目标状态 | 允许角色 | 前置守卫条件（Guards） | 状态副作用（Side Effects） | 违规错误码 / `details.reason` |
| :---: | :---: | :---: | :--- | :--- | :--- |
| `planning` | `active` | `owner / admin` | 无 | 更新 `status='active'`, `rev+1`，触发 `phg.project.status_changed` | `403 PHG_AUTH_FORBIDDEN`（非 `project:write`） |
| `planning` | `on_hold / completed` | — | **禁止跨越 `active` 直接挂起或结项** | — | `409 PHG_PRJ_INVALID_STATUS_TRANSITION` / `PROJECT_NOT_STARTED` |
| `active` | `on_hold` | `owner / admin` | 无 | 暂停逾期催办 Webhook，保留全部排期数据 | `403 PHG_AUTH_FORBIDDEN`（若为 `member`） |
| `active` | `completed` | `owner / admin` | 若存在未完成且未取消叶任务，需请求体显式传 `forceCompleteUnfinished=true` | 写入 `completed_at_ms = nowMs`，`rev+1` | `409 PHG_PRJ_UNFINISHED_TASKS_REMAIN` / `OPEN_LEAF_TASKS_EXIST` |
| `on_hold` | `active` | `owner / admin` | 无 | 恢复正常健康度巡检与风险计算 | — |
| `completed` | `active` | `owner / admin` | 无 | 置 `completed_at_ms = NULL`，重新计算 `health_status` | — |
| `planning / active / on_hold / completed` | `archived` | `owner / admin` | 无 | 写入 `archived_at_ms = nowMs`；项目设为只读冻结，**释放 1 个活跃项目配额槽位**（对齐 `《05》§3`“归档不计”） | — |
| `archived` | `active / completed` | `owner / admin` | 调用 `QuotaPolicyGuard.CheckActiveProjectQuota` 通过 | 置 `archived_at_ms = NULL`，恢复可写（若恢复为 `active`） | `402 PHG_QUOTA_PROJECT_LIMIT_EXCEEDED` / `ACTIVE_PROJECT_QUOTA_FULL` |
| `archived` | 任意内部实体写操作 | 任意 | **归档态硬拦截** | 拒绝任务/里程碑/依赖/基线写操作 | `409 PHG_PRJ_ARCHIVED_READONLY` / `PROJECT_IS_ARCHIVED` |

### 3.4 WBS 任务 7 态敏捷状态机（Task State Machine）

```mermaid
stateDiagram-v2
    [*] --> backlog : 新建待规划任务
    [*] --> todo : 新建已排期任务 (默认)

    backlog --> todo : 纳入排期计划
    backlog --> in_progress : 直接启动执行
    backlog --> cancelled : 取消需求

    todo --> backlog : 退回需求池
    todo --> in_progress : 开始执行 (若 progress_pct==0 自动置 5)
    todo --> blocked : 外部阻塞 (建议填写 blocked_reason)
    todo --> done : 快速完成 (progress_pct 置 100)
    todo --> cancelled : 取消任务

    in_progress --> todo : 暂停退回待办
    in_progress --> blocked : 遇到依赖/资源阻塞
    in_progress --> in_review : 提交评审/测试验收
    in_progress --> done : 直接完工 (progress_pct 置 100)
    in_progress --> cancelled : 中止取消

    blocked --> todo : 解除阻塞回待办
    blocked --> in_progress : 解除阻塞继续开发
    blocked --> cancelled : 无法解决予以取消

    in_review --> in_progress : 评审打回返工 (progress_pct 上限收口至 90)
    in_review --> blocked : 验收阶段外部卡点
    in_review --> done : 验收通过 (progress_pct 置 100, 记录 completed_at_ms)
    in_review --> cancelled : 取消交付

    done --> in_progress : 重新打开返工 (清空 completed_at_ms, progress_pct 收口至 90)
    done --> todo : 重置回待办 (清空 completed_at_ms, progress_pct 置 0)

    cancelled --> backlog : 恢复至需求池 (触发全图 CPM 重算)
    cancelled --> todo : 恢复至待办 (触发全图 CPM 重算)
```

#### 任务状态流转与字段联动约束表

1. **汇总父任务（`is_summary = 1`）状态自动派生规则**：
   - 严禁客户端对 `is_summary = 1` 的汇总任务直接调用 `task.transition_status`（违反返回 `422 PHG_PRJ_SUMMARY_IMMUTABLE_FIELD` / `SUMMARY_STATUS_AUTO_DERIVED`）。
   - 汇总任务状态由其直接子任务集合自动自底向上推导：
     - 若全体子任务均为 `cancelled` $\implies$ `cancelled`；
     - 否则剔除 `cancelled` 后的活跃子任务集合 $C_{\text{act}}$ 中：
       - 若 $\forall c \in C_{\text{act}}, c.\text{status} = \text{'done'}$ $\implies$ `done`；
       - 否则若 $\exists c \in C_{\text{act}}, c.\text{status} = \text{'blocked'}$ $\implies$ `blocked`；
       - 否则若 $\exists c \in C_{\text{act}}, c.\text{status} \in \{\text{'in\_progress'}, \text{'in\_review'}, \text{'done'}\}$ $\implies$ `in_progress`；
       - 否则若 $\exists c \in C_{\text{act}}, c.\text{status} = \text{'todo'}$ $\implies$ `todo`；
       - 否则 $\implies$ `backlog`。
2. **叶任务（`is_summary = 0`）进度百分比与状态双向强一致守卫**：
   - 流转至 `done`：强制置 `progress_pct = 100`、`completed_at_ms = nowMs`、`blocked_reason = ''`。
   - 从 `done` 逆向流转至 `in_progress`：置 `completed_at_ms = NULL`，若原 `progress_pct == 100` 则自动回调至 `90`；逆向流转至 `todo / backlog`：置 `completed_at_ms = NULL` 且 `progress_pct = 0`。
   - 手工 PATCH `progress_pct = 100` 且当前叶任务处于 `backlog / todo / in_progress / in_review` 时，领域层自动同步将 `status` 推进至 `done` 并记录 `completed_at_ms`；若当前处于 `cancelled` 或 `done -> cancelled` 非法直连（不允许 `done` 直接变 `cancelled`，须先 Reopen 再取消以防误毁已验收成果），返回 `409 PHG_PRJ_INVALID_TASK_TRANSITION` / `CANNOT_CANCEL_COMPLETED_TASK`。
   - 流转至或离开 `cancelled`：因为 `cancelled` 任务在 CPM 引擎中**彻底隔离**（不参与依赖推移、活跃父包络与关键路径计算，强制 `is_critical = 0`，见 `D03 §6.5`），**必须同步在同一事务内触发 `cpm.ValidateAndSolve` 与 `RollupWBS`**。

---

## 4. 数据与存储设计

### 4.1 双库严格兼容物理表 DDL（SQLite 3 & PostgreSQL 15+）

遵循 `《03》§4.2` 冻结规范：全部物理表无触发器、时间戳统一 `BIGINT NOT NULL`（UTC 毫秒）、布尔值统一 `INTEGER CHECK IN (0,1)`、JSON 扩展列统一 `_json TEXT NOT NULL`。
- **建表迁移拓扑序硬约束**：因 `phg_projects` 同时外键引用 `phg_workspaces`（`ON DELETE CASCADE`）与 `phg_calendars`（`ON DELETE RESTRICT`），全库迁移文件严格按 `0001_auth_foundation.sql`（`D01`：`phg_tenants / phg_users / phg_workspaces`）$\to$ **`0002_calendars.sql`（`D03`：先创建 `phg_calendars`）** $\to$ **`0003_projects_and_wbs.sql`（本文：`phg_projects -> phg_milestones -> phg_tasks -> phg_baselines`）** $\to$ `0004_dependencies.sql`（`D03`：`phg_dependencies`）顺序执行。
- **双库 `COLLATE "C"` 字节序强一致保障**：PostgreSQL 默认 UTF-8 区域规则（如 `en_US.UTF-8` / `zh_CN.UTF-8`）会将 `'a'` 排在 `'A'` 之前，破坏 Base62 ASCII 单调性；因此全部 `sort_key` / `kanban_sort_key` 列显式声明 `COLLATE "C"`，且 `internal/platform/db` 在 `modernc.org/sqlite` 连接初始化钩子中注册同名排序规则 `"C"`（映射 `strings.Compare`，与原生 `BINARY` 100% 等价），使同一份 DDL 在双库下**零方言改写直接执行**：

```sql
-- ============================================================================
-- 1. 项目根聚合表 (phg_projects) — 须在 phg_workspaces 与 phg_calendars 之后创建
-- ============================================================================
CREATE TABLE IF NOT EXISTS phg_projects (
    id                  TEXT    NOT NULL PRIMARY KEY,
    tenant_id           TEXT    NOT NULL,
    workspace_id        TEXT    NOT NULL,
    calendar_id         TEXT    NOT NULL,
    code                TEXT    NOT NULL,
    name                TEXT    NOT NULL,
    description         TEXT    NOT NULL DEFAULT '',
    status              TEXT    NOT NULL DEFAULT 'planning'
                        CHECK (status IN ('planning', 'active', 'on_hold', 'completed', 'archived')),
    health_status       TEXT    NOT NULL DEFAULT 'on_track'
                        CHECK (health_status IN ('on_track', 'at_risk', 'off_track')),
    health_score        INTEGER NOT NULL DEFAULT 100
                        CHECK (health_score BETWEEN 0 AND 100),
    anchor_start_slot   INTEGER NOT NULL CHECK (anchor_start_slot BETWEEN 0 AND 21915),
    calc_start_slot     INTEGER NOT NULL CHECK (calc_start_slot BETWEEN 0 AND 21916),
    calc_end_slot       INTEGER NOT NULL CHECK (calc_end_slot BETWEEN 0 AND 21916 AND calc_end_slot >= calc_start_slot),
    progress_pct        INTEGER NOT NULL DEFAULT 0 CHECK (progress_pct BETWEEN 0 AND 100),
    task_count          INTEGER NOT NULL DEFAULT 0 CHECK (task_count >= 0),
    critical_task_count INTEGER NOT NULL DEFAULT 0 CHECK (critical_task_count >= 0),
    active_baseline_id  TEXT,
    template_slug       TEXT    NOT NULL DEFAULT '',
    settings_json       TEXT    NOT NULL DEFAULT '{}',
    owner_id            TEXT    NOT NULL,
    rev                 BIGINT  NOT NULL DEFAULT 1 CHECK (rev >= 1),
    completed_at_ms     BIGINT  CHECK (completed_at_ms IS NULL OR completed_at_ms >= 0),
    archived_at_ms      BIGINT  CHECK (archived_at_ms IS NULL OR archived_at_ms >= 0),
    created_at_ms       BIGINT  NOT NULL,
    updated_at_ms       BIGINT  NOT NULL,
    CONSTRAINT uq_phg_projects_ws_code UNIQUE (tenant_id, workspace_id, code),
    CONSTRAINT fk_phg_projects_workspace
        FOREIGN KEY (workspace_id) REFERENCES phg_workspaces(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_projects_calendar
        FOREIGN KEY (calendar_id) REFERENCES phg_calendars(id) ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_phg_projects_tenant_ws_status
    ON phg_projects (tenant_id, workspace_id, status, updated_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_phg_projects_tenant_cal
    ON phg_projects (tenant_id, calendar_id);

-- ============================================================================
-- 2. 阶段里程碑表 (phg_milestones)
-- ============================================================================
CREATE TABLE IF NOT EXISTS phg_milestones (
    id                  TEXT    NOT NULL PRIMARY KEY,
    tenant_id           TEXT    NOT NULL,
    project_id          TEXT    NOT NULL,
    name                TEXT    NOT NULL,
    description         TEXT    NOT NULL DEFAULT '',
    target_slot         INTEGER NOT NULL CHECK (target_slot BETWEEN 0 AND 21916),
    predicted_slot      INTEGER NOT NULL CHECK (predicted_slot BETWEEN 0 AND 21916),
    status              TEXT    NOT NULL DEFAULT 'upcoming'
                        CHECK (status IN ('upcoming', 'achieved', 'at_risk', 'overdue')),
    owner_id            TEXT,
    sort_key            TEXT    NOT NULL COLLATE "C" CHECK (length(sort_key) BETWEEN 1 AND 64),
    deliverable_urls_json TEXT  NOT NULL DEFAULT '[]',
    achieved_at_ms      BIGINT  CHECK (achieved_at_ms IS NULL OR achieved_at_ms >= 0),
    created_at_ms       BIGINT  NOT NULL,
    updated_at_ms       BIGINT  NOT NULL,
    CONSTRAINT uq_phg_milestones_prj_sort UNIQUE (tenant_id, project_id, sort_key),
    CONSTRAINT fk_phg_milestones_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_milestones_tenant_prj_sort
    ON phg_milestones (tenant_id, project_id, sort_key ASC);
CREATE INDEX IF NOT EXISTS idx_phg_milestones_tenant_prj_slot
    ON phg_milestones (tenant_id, project_id, target_slot ASC);

-- ============================================================================
-- 3. WBS 任务表 (phg_tasks) — 最多 5 层嵌套 + 双 COLLATE "C" 字典序键 + 排期缓存列
-- ============================================================================
CREATE TABLE IF NOT EXISTS phg_tasks (
    id                    TEXT    NOT NULL PRIMARY KEY,
    tenant_id             TEXT    NOT NULL,
    project_id            TEXT    NOT NULL,
    parent_task_id        TEXT,
    milestone_id          TEXT,
    wbs_depth             INTEGER NOT NULL DEFAULT 1 CHECK (wbs_depth BETWEEN 1 AND 5),
    sort_key              TEXT    NOT NULL COLLATE "C" CHECK (length(sort_key) BETWEEN 1 AND 64),
    kanban_sort_key       TEXT    NOT NULL COLLATE "C" CHECK (length(kanban_sort_key) BETWEEN 1 AND 64),
    is_summary            INTEGER NOT NULL DEFAULT 0 CHECK (is_summary IN (0, 1)),
    title                 TEXT    NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description           TEXT    NOT NULL DEFAULT '',
    internal_note         TEXT    NOT NULL DEFAULT '',
    status                TEXT    NOT NULL DEFAULT 'todo'
                          CHECK (status IN ('backlog', 'todo', 'in_progress', 'blocked', 'in_review', 'done', 'cancelled')),
    priority              TEXT    NOT NULL DEFAULT 'medium'
                          CHECK (priority IN ('low', 'medium', 'high', 'urgent')),
    assignee_id           TEXT,
    allocation_pct        INTEGER NOT NULL DEFAULT 100 CHECK (allocation_pct BETWEEN 10 AND 200),
    duration_half_days    INTEGER NOT NULL DEFAULT 2 CHECK (duration_half_days BETWEEN 0 AND 1460),
    constraint_start_slot INTEGER NOT NULL DEFAULT -1 CHECK (constraint_start_slot BETWEEN -1 AND 21915),
    start_slot            INTEGER NOT NULL CHECK (start_slot BETWEEN 0 AND 21916),
    end_slot              INTEGER NOT NULL CHECK (end_slot BETWEEN 0 AND 21916 AND end_slot >= start_slot),
    ls_slot               INTEGER NOT NULL CHECK (ls_slot BETWEEN 0 AND 21916),
    lf_slot               INTEGER NOT NULL CHECK (lf_slot BETWEEN 0 AND 21916 AND lf_slot >= ls_slot),
    total_float_half_days INTEGER NOT NULL DEFAULT 0,
    free_float_half_days  INTEGER NOT NULL DEFAULT 0 CHECK (free_float_half_days >= 0),
    is_critical           INTEGER NOT NULL DEFAULT 0 CHECK (is_critical IN (0, 1)),
    progress_pct          INTEGER NOT NULL DEFAULT 0 CHECK (progress_pct BETWEEN 0 AND 100),
    blocked_reason        TEXT    NOT NULL DEFAULT '',
    tags_json             TEXT    NOT NULL DEFAULT '[]',
    deliverable_urls_json TEXT    NOT NULL DEFAULT '[]',
    created_by            TEXT    NOT NULL,
    completed_at_ms       BIGINT  CHECK (completed_at_ms IS NULL OR completed_at_ms >= 0),
    created_at_ms         BIGINT  NOT NULL,
    updated_at_ms         BIGINT  NOT NULL,
    CONSTRAINT uq_phg_tasks_sibling_sort
        UNIQUE (tenant_id, project_id, parent_task_id, sort_key),
    CONSTRAINT fk_phg_tasks_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_tasks_parent
        FOREIGN KEY (parent_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_tasks_milestone
        FOREIGN KEY (milestone_id) REFERENCES phg_milestones(id) ON DELETE SET NULL,
    CONSTRAINT chk_phg_tasks_self_parent
        CHECK (parent_task_id IS NULL OR parent_task_id <> id)
);

-- 补齐根任务 (parent_task_id IS NULL) 的同级 sort_key 物理唯一部分索引（双库 ANSI 兼容，解决标准 UNIQUE 对 NULL 放行问题）
CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_tasks_root_sort
    ON phg_tasks (tenant_id, project_id, sort_key)
    WHERE parent_task_id IS NULL;
-- WBS 树同级无锁字典序扫描索引
CREATE INDEX IF NOT EXISTS idx_phg_tasks_tenant_prj_parent_sort
    ON phg_tasks (tenant_id, project_id, parent_task_id, sort_key ASC);
-- 敏捷看板按状态列无锁字典序扫描与列内唯一索引
CREATE UNIQUE INDEX IF NOT EXISTS ux_phg_tasks_tenant_prj_status_kanban
    ON phg_tasks (tenant_id, project_id, status, kanban_sort_key ASC);
-- 团队成员跨任务负载热力范围扫描索引
CREATE INDEX IF NOT EXISTS idx_phg_tasks_tenant_prj_assignee_slot
    ON phg_tasks (tenant_id, project_id, assignee_id, start_slot, end_slot);
-- 里程碑下属任务聚合索引
CREATE INDEX IF NOT EXISTS idx_phg_tasks_tenant_prj_milestone
    ON phg_tasks (tenant_id, project_id, milestone_id);

-- ============================================================================
-- 4. 计划基线快照表 (phg_baselines)
-- ============================================================================
CREATE TABLE IF NOT EXISTS phg_baselines (
    id                  TEXT    NOT NULL PRIMARY KEY,
    tenant_id           TEXT    NOT NULL,
    project_id          TEXT    NOT NULL,
    name                TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    note                TEXT    NOT NULL DEFAULT '',
    captured_rev        BIGINT  NOT NULL CHECK (captured_rev >= 1),
    project_start_slot  INTEGER NOT NULL CHECK (project_start_slot BETWEEN 0 AND 21916),
    project_end_slot    INTEGER NOT NULL CHECK (project_end_slot BETWEEN 0 AND 21916),
    task_count          INTEGER NOT NULL CHECK (task_count >= 0),
    milestone_count     INTEGER NOT NULL DEFAULT 0 CHECK (milestone_count >= 0),
    snapshot_json       TEXT    NOT NULL,
    captured_by         TEXT    NOT NULL,
    created_at_ms       BIGINT  NOT NULL,
    updated_at_ms       BIGINT  NOT NULL,
    CONSTRAINT fk_phg_baselines_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_phg_baselines_tenant_prj_created
    ON phg_baselines (tenant_id, project_id, created_at_ms DESC);
```

### 4.2 字段级验证规则与 JSON 扩展列 Schema

| 物理列 | Go 类型 | 严格校验规则与边界 |
| :--- | :--- | :--- |
| `id` | `string` | 强制匹配 `^(prj\|mls\|tsk\|bsl)_[0-9a-hjkmnp-tv-z]{20}$`（由 `platform/idgen` 基于毫秒时间戳 + CSPRNG 生成）。 |
| `phg_projects.code` | `string` | 正则 `^[A-Z0-9][A-Z0-9_-]{1,15}$`（如 `PRJ-01`、`NPI-2026`），同一 `(tenant_id, workspace_id)` 内唯一。 |
| `phg_projects.settings_json` | `ProjectSettings` | 持久化完整配置（含 UI 偏好 `statusLabels / defaultView / warnOverloadPct` 及 `D05 §4.2` 出站 `webhooks[]` 信封加密数组），总字节上限 `16,384 B`；**在 `/snapshot` 序列化时强制经由白名单结构体 `SnapshotProjectSettings` 过滤，物理剥离 `webhooks` 及一切未知键**！ |
| `phg_tasks.deliverable_urls_json` | `[]DeliverableLink` | 数组最多 **10 个元素**，总字节上限 `4,096 B`；每项结构 `{"label":"PRD v1.2","url":"https://..."}`：`label` 长度 `1..60`，`url` 长度 `10..512`，经 `net/url.Parse` 强制限定 `Scheme ∈ {"http", "https"}` 且 `Host != ""`，物理阻断 `javascript:`、`data:`、`file:` 与二进制 Data URI 塞库（落实 `R2` 与 `R7`）。 |
| `phg_tasks.internal_note` | `string` | 最长 `2,000` UTF-8 字符；内部协作敏感字段，在公开门户投影 SQL 中**物理不出现在 `SELECT` 列清单内**。 |
| `phg_tasks.constraint_start_slot` | `int` | `-1` 表示无人工起始下限锚定（完全随前置依赖最早可排槽位紧凑前移）；`≥ 0` 表示用户手工拖拽甘特条设定的 `SNET`（Start-No-Earlier-Than）锚点槽位；一旦叶任务升格为汇总节点（`is_summary = 1`），强制自动重置为 `-1`。 |
| `phg_baselines.snapshot_json` | `BaselineSnapshotBlob` | 采用列式紧凑 JSON，完整记录 `(title, statusCode, isSummary)` 以支撑已物理删除任务的标题回显、已取消任务排除与仅叶任务方差统计：`{"t":[["tsk_...",8120,8130,10,1,"mls_...","任务标题",1,0],...],"m":[["mls_...",8150,"里程碑名"],...]}`，2,000 任务原始 JSON 约 `108 KB`。 |

### 4.3 交付物外链零二进制策略（落实 `R2`）

本模块提供统一的 `ValidateDeliverableLinks(links []DeliverableLink) error` 纯函数校验器：
1. 条目数 `len(links) ≤ 10`；
2. `url` 严禁包含控制字符（`0x00..0x1F`），解析后 `u.Scheme` 小写必须严格等于 `"http"` 或 `"https"`；
3. 严禁后缀或 Query 伪装内嵌超长 Base64 载荷（`len(url) ≤ 512`），彻底杜绝把数据库 JSON 列滥用为微缩文件网盘。

### 4.4 2,000 任务紧凑快照协议（保障 Gzip `≤ 35 KB` · 落实 `R2` & `R5`）

若以常规冗长键值对象数组返回 2,000 个任务 + 3,000 条依赖，未压缩 JSON 约 `1.1 MB`、Gzip 后约 `115 KB`，会突破 `R2` 的 **`≤ 35 KB`** 硬红线。因此 `/api/v1/projects/:projectId/snapshot` 采用 **「字符串字典驻留（String Pool Interning）+ 锚点相对槽位偏移（Anchor-Relative Slot Offset）+ 固定位置列式元组（Positional Columnar Tuples）」** 协议：

- **`project.settings` 白名单投影（物理剥离 `webhooks`）**：`GetCompactSnapshot` 严禁将 `phg_projects.settings_json` 裸字节直接透传至响应，必须显式拷贝至强类型白名单结构体 `SnapshotProjectSettings{StatusLabels, DefaultView, WarnOverloadPct}` 后再序列化，**100% 物理剥离 `webhooks`**（含飞书/企微群机器人 Webhook 地址与 `secretCipherRef` 密文，见 `D05 §4.2`），防止空间 `viewer / member` 或只读 `project:read` API Key 越权窥探集成密钥配置。
- **字典表 `dicts`**：
  - `users`: 项目内出现过的去重成员对象列表 `[{"id":"usr_...","name":"林知夏","avatarColor":"#2563EB"}, ...]`；任务元组内仅存整数下标 `assigneeIdx`（`-1` 代表未指派）！
  - `statuses`: 固定枚举映射 `0=backlog, 1=todo, 2=in_progress, 3=blocked, 4=in_review, 5=done, 6=cancelled`。
  - `priorities`: 固定枚举映射 `0=low, 1=medium, 2=high, 3=urgent`。
  - `depTypes`: 固定枚举映射 `0=FS, 1=SS, 2=FF, 3=SF`。
- **任务列式元组 `tasks.rows[i]`**（按先序 WBS 遍历排好序，任务元组下标 `i ∈ [0, N-1]` 直接充当同响应包内父任务引用 `parentIdx` 与依赖边两端节点引用 `predIdx / succIdx`，**在依赖数组 `deps.rows` 中彻底省掉 6,000 次 24 字节 `tsk_...` 字符串重复出现**！）：
  - `tasks.cols`: `["id","parentIdx","mlsIdx","depth","sortKey","kanbanKey","isSummary","title","statusCode","prioCode","assigneeIdx","allocPct","dur","cStartOff","sOff","eOff","lsOff","lfOff","tf","ff","isCrit","pct","hasNote","urls"]`
  - 所有槽位字段（`cStartOff, sOff, eOff, lsOff, lfOff`）存储相对于 `project.anchorStartSlot` 的小整数偏移（例如 `0..730`，仅占 1～3 个 ASCII 字节；`cStartOff = null` 表示 `-1` 无约束）。
- **依赖边列式元组 `deps.rows[j]`**：
  - `deps.cols`: `["id","predIdx","succIdx","typeCode","lag"]` —— 每条依赖边仅类似 `["dep_01j9x8m2m0n2p4q6r8s0",14,15,0,0]`（未压缩 36 字节，且 `"dep_<10位共享时间前缀>"` 在 Deflate LZ77 滑动窗口中极高压缩比，每条边 Gzip 后仅 **`~4.2 Bytes`**！）。
- **Gzip 字节数精算（2,000 任务 + 3,000 依赖）**：
  - 项目头 + 日历规则 + 15 个成员字典 + 8 个里程碑：Gzip `≈ 1.4 KB`
  - 2,000 条任务元组（含中文短标题、小整数偏移、枚举码）：未压缩 `≈ 148 KB` $\xrightarrow{\text{Gzip level 6}}$ **`≈ 12.6 KB`**
  - 3,000 条依赖元组（`predIdx/succIdx` 整数引用）：未压缩 `≈ 108 KB` $\xrightarrow{\text{Gzip level 6}}$ **`≈ 12.4 KB`**
  - **总计传输体积：`≈ 26.4 KB`（严格 `≤ 35.0 KB / 35,840 Bytes` 红线，留有 `24.5%` 安全裕度！）**。
  - 前端 `web/src/store/snapshotCodec.ts` 在 `1.8 ms` 内将列式元组一次性还原为归一化内存 Map，同时支撑四视图 `O(1)` 读取。

### 4.5 内置 12 套精选行业项目样板库（`internal/domain/project/templates`）

通过 `//go:embed templates/*.json` 编译进二进制（12 套紧凑 JSON 合计原始体积 `~68 KB`，压缩进二进制增量 `< 22 KB`），全部样板均包含真实业务里程碑、3～4 层 WBS 结构、`FS/SS/FF` 混合依赖关系与外部交付物命名范例：

| 序号 | 样板主键 ID (`tpl_...`) | 唯一标识 (`slug`) | 样板中文名称 | 行业分类 | 默认日历模式 | 里程碑 / 任务 / 依赖数 | 典型关键路径特征与交付物 |
| :---: | :--- | :--- | :--- | :---: | :---: | :---: | :--- |
| 01 | `tpl_01j9x8m4a1b2c3d4e5f6` | `rd-agile-release` | **产研敏捷发版双周冲刺** | 软件研发 | 标准五天制 + 法定节假日 | `4` / `28` / `34` | PRD 评审 $\to$ 接口契约冻结 $\to$ 前后端并行(`SS+2`) $\to$ 联调提测 $\to$ 灰度放量 |
| 02 | `tpl_01j9x8m4g7h8j9k0m1n2` | `gov-digital-delivery` | **政企数字化项目全周期交付** | 政企集成 | 中国国务院法定调休日历 | `6` / `46` / `58` | 蓝图设计签字 $\to$ 政务云资源开通 $\to$ 定制开发 $\to$ 初验试运行(`FS+20`) $\to$ 终验回款 |
| 03 | `tpl_01j9x8m4p3q4r5s6t7v8` | `saas-customer-onboarding` | **SaaS 大客户实施上线交付** | 企业服务 | 中国国务院法定调休日历 | `5` / `32` / `39` | Kick-off 启动会 $\to$ SSO/主数据对接 $\to$ 历史数据清洗迁移 $\to$ 关键用户培训 $\to$ 正式切流 |
| 04 | `tpl_01j9x8m4w9x0y1z2a3b4` | `marketing-product-launch` | **市场年度新品发布会战役** | 市场营销 | 大小周/活动冲刺六天制 | `5` / `38` / `45` | 核心卖点 Key Message $\to$ 场地舞美搭建 $\to$ KOL 预热物料(`FF`) $\to$ 彩排联调 $\to$ 直播发布与战报 |
| 05 | `tpl_01j9x8m5c5d6e7f8g9h0` | `mlps-level3-compliance` | **等保三级安全合规差距整改** | 网络安全 | 中国国务院法定调休日历 | `4` / `35` / `41` | 定级备案 $\to$ 差距评估与渗透扫描 $\to$ 主机/数据库加固与日志留存改造 $\to$ 测评机构进场复测 |
| 06 | `tpl_01j9x8m5j1k2m3n4p5q6` | `hardware-npi-evt-dvt-pvt` | **智能硬件 NPI 打样导入量产** | 硬件制造 | 研发六天制 + 节假日 | `5` / `48` / `64` | 原理图与 PCB Layout $\to$ 结构开模(`FS+10` 委外等待) $\to$ EVT 手板验证 $\to$ DVT 可靠性摸底 $\to$ PVT 小批试产 |
| 07 | `tpl_01j9x8m5r7s8t9v0w1x2` | `mobile-app-dual-launch` | **移动 App iOS/Android 双端首发** | 移动互联网 | 中国国务院法定调休日历 | `4` / `34` / `42` | 交互视觉定稿 $\to$ 双端原生与后端 API 开发 $\to$ 隐私合规 SDK 自查 $\to$ App Store 提审缓冲(`FS+6`) $\to$ 全渠道上架 |
| 08 | `tpl_01j9x8m5y3z4a5b6c7d8` | `data-warehouse-migration` | **企业级数据仓库平滑迁移割接** | 数据工程 | 中国国务院法定调休日历 | `5` / `36` / `47` | 血缘盘点与 DDL 映射 $\to$ ETL 批流作业改写 $\to$ 双跑数据一致性比对(`FF`) $\to$ 下游报表切流 $\to$ 旧集群下线 |
| 09 | `tpl_01j9x8m6e9f0g1h2j3k4` | `campus-recruitment-campaign` | **年度秋季校园招聘全流程战役** | 人力资源 | 中国国务院法定调休日历 | `5` / `30` / `35` | HC 预算审批 $\to$ 雇主品牌空中宣讲 $\to$ 统一机试笔试 $\to$ 集中面试日 $\to$ Offer 发放与三方签约 |
| 10 | `tpl_01j9x8m6m5n6p7q8r9s0` | `expo-booth-production` | **大型行业展会特装搭建筹备** | 会展活动 | 冲刺六天制 + 节假日 | `4` / `29` / `36` | 展位选址与 3D 效果图审图 $\to$ 报馆电箱消防审批 $\to$ 工厂木作预搭建 $\to$ 进馆通宵搭建彩排 $\to$ 开展接待与撤展 |
| 11 | `tpl_01j9x8m6t1v2w3x4y5z6` | `oss-major-release` | **开源社区旗舰大版本发布** | 开源生态 | 标准五天制（国际无调休） | `4` / `26` / `31` | RFC 架构冻结 $\to$ 核心特性合入与 Benchmark $\to$ RC 候选版安全红队审计 $\to$ 双语文档与官网上线 $\to$ GA 发布宣发 |
| 12 | `tpl_01j9x8m6a7b8c9d0e1f2` | `consulting-due-diligence` | **投资并购商业与技术尽调交付** | 专业咨询 | 中国国务院法定调休日历 | `4` / `27` / `33` | 资料清单 VDR 建库 $\to$ 管理层访谈与客户抽样暗访 $\to$ 财务/技术底座交叉核验 $\to$ 风险红旗摘要汇报 $\to$ 终版尽调报告签发 |

---

## 5. 接口与协议设计

### 5.1 REST 端点全量清单

所有接口遵循 `《03》§4.3–§4.5` 统一鉴权与响应信封约定，租户 ID 一律从服务端已验签 `RequestContext.TenantID` 提取，严禁由请求参数覆盖：

| HTTP 方法 & 路径 | Action / Op 标识 | 最低空间角色 / API Key Scope（对齐 `D01 §5.2`） | 风险等级 | 功能说明 |
| :--- | :--- | :---: | :---: | :--- |
| `GET /api/v1/templates` | `template.list` | 登录用户 / `project:read` | `L0` | 获取内置 12 套精选行业样板摘要列表（支持 `?category=` 过滤） |
| `GET /api/v1/templates/:templateId` | `template.get` | 登录用户 / `project:read` | `L0` | 获取指定样板的完整 WBS 预览树、里程碑与依赖拓扑 |
| `GET /api/v1/workspaces/:workspaceId/projects` | `project.list` | `viewer+` / `project:read` | `L0` | 分页/状态过滤查询工作空间内项目列表（带健康度、进度与关键任务数） |
| `POST /api/v1/workspaces/:workspaceId/projects` | `project.create` | `admin+` / `project:write` | `L1` | 创建空白项目或基于 `templateId` 一键实例化完整排期项目 |
| `GET /api/v1/projects/:projectId` | `project.get` | `viewer+` / `project:read` | `L0` | 获取单个项目元数据详情 |
| `PATCH /api/v1/projects/:projectId` | `project.update` | `admin+` / `project:write` | `L1` | 更新项目名称、代号、切换绑定日历（切换日历同步触发全图 CPM 重算） |
| `POST /api/v1/projects/:projectId/status` | `project.transition_status` | `admin+` / `project:write` | `L1` | 执行项目 5 态生命周期流转（含归档/解档配额校验） |
| `DELETE /api/v1/projects/:projectId` | `project.delete` | `owner / admin`（仅 `user_jwt`） / `project:write` | **`L3`** | 永久物理删除项目及其级联数据（强制校验 `X-PhaseGrid-Confirm-Token` 并写审计链） |
| `GET /api/v1/projects/:projectId/snapshot` | `project.snapshot` | `viewer+` / `project:read` | `L0` | 获取四视图同源列式紧凑全量快照（白名单剥离 `webhooks`，支持 `304` 与 Gzip `≤35KB`） |
| `GET /api/v1/projects/:projectId/workload` | `project.workload` | `viewer+` / `project:read` | `L0` | 查询指定槽位区间 `[fromSlot, toSlot)` 的成员半天级并行负载热力矩阵 |
| `POST /api/v1/projects/:projectId/milestones` | `milestone.create` | `member+` / `task:write` | `L1` | 新建阶段里程碑 |
| `PATCH /api/v1/projects/:projectId/milestones/:milestoneId` | `milestone.update` | `member+` / `task:write` | `L1` | 更新里程碑名称、目标槽位、达成状态或排序键 |
| `DELETE /api/v1/projects/:projectId/milestones/:milestoneId` | `milestone.delete` | `member+` / `task:write` | `L1` | 删除里程碑（关联任务的 `milestone_id` 自动置 `NULL`） |
| `POST /api/v1/projects/:projectId/tasks` | `task.create` | `member+` / `task:write` | `L1` | 新建 WBS 任务（自动分配 `sort_key`、校验 5 层深度并触发包络与 CPM 重算） |
| `PATCH /api/v1/projects/:projectId/tasks/:taskId` | `task.update` | `member+` / `task:write` | `L1` | 更新任务标题、负责人、优先级、工期、进度、内部备注、外部交付物链接 |
| `POST /api/v1/projects/:projectId/tasks/:taskId/move` | `task.move` | `member+` / `task:write` | `L1` | WBS 升降级重挂载或看板拖拽排序（Base62 `Fractional Indexing` + 局部重平衡 + 隐式环重验） |
| `POST /api/v1/projects/:projectId/tasks/:taskId/status` | `task.transition_status` | `member+` / `task:write` | `L1` | 执行叶任务 7 态流转并自底向上更新父任务派生状态与进度 |
| `DELETE /api/v1/projects/:projectId/tasks/:taskId` | `task.delete` | `member+` / `task:write` | `L1 / L2` | 删除单个任务（若含子孙且总删除节点数 `> 3`，自动升级触发 `L2` 确认守卫！） |
| `POST /api/v1/projects/:projectId/tasks/batch-delete` | `task.batch_delete` | `member+` / `task:write` | `L1 / L2` | 批量删除任务：删除总节点数 `≤ 3` 按 `L1` 执行；`> 3` 强制走 `L2` `Dry-Run` + `confirmToken` |
| `GET /api/v1/projects/:projectId/baselines` | `baseline.list` | `viewer+` / `project:read` | `L0` | 查询项目历史计划基线列表 |
| `POST /api/v1/projects/:projectId/baselines` | `baseline.capture` | `member+` / `baseline:write` | `L1` | 冻结当前 `rev` 全项目排期捕获新基线（可同时设为 `setAsActive=true`） |
| `GET /api/v1/projects/:projectId/baselines/:baselineId/diff` | `baseline.diff` | `viewer+` / `project:read` | `L0` | 计算指定基线与当前最新排期的叶任务/里程碑 Ghost-Diff 工作半天偏差报告 |
| `DELETE /api/v1/projects/:projectId/baselines/:baselineId` | `baseline.delete` | `admin+` / `baseline:write` | `L1` | 删除指定基线快照（若为当前 `active_baseline_id` 则同步置空或回退最近一条） |
| `POST /api/v1/projects/:projectId/import/csv` | `project.import_csv` | `member+` / `task:write` | `L0 / L1 / L2` | 流式导入 CSV（`≤ 4 MiB`；`dryRun=true` 为 `L0` 预检；`dryRun=false` 且行数 `> 3` 强制校验 `L2` `confirmToken`） |
| `GET /api/v1/projects/:projectId/export/csv` | `project.export_csv` | `viewer+` / `export:read` | `L0` | 流式导出 UTF-8 BOM CSV（强制执行 OWASP 公式注入前缀单引号消毒，按权限控制内部备注） |

### 5.2 核心接口精确请求与响应载荷示例

#### 5.2.1 基于行业样板创建项目 `POST /api/v1/workspaces/:workspaceId/projects`

**Request**（Header 含 `X-PhaseGrid-Idempotency-Key: idem_create_prj_20261206_01`）：
```json
{
  "code": "MLPS-2027",
  "name": "核心交易系统等保三级合规整改",
  "description": "2027 Q1 完成定级备案、主机加固与测评机构复测拿证",
  "calendarId": "cal_01j9x8k7c0d2e4f6g8h0",
  "anchorStartDate": "2027-01-04",
  "anchorStartHalf": "AM",
  "templateId": "tpl_01j9x8m5c5d6e7f8g9h0",
  "startImmediately": true,
  "captureInitialBaseline": true
}
```

**Response（HTTP `201 Created`）**（注：`2027-01-04` 距 `2020-01-01` 精确相隔 `2,560` 自然日，对应 `AM` 槽位 `2560 × 2 = 5120`）：
```json
{
  "ok": true,
  "requestId": "req_9f81c204a1b3e710",
  "data": {
    "project": {
      "id": "prj_01j9x8k6w8x0y2z4a6b8",
      "workspaceId": "wsp_01j9x8k3a5b7c9d1e3f5",
      "calendarId": "cal_01j9x8k7c0d2e4f6g8h0",
      "code": "MLPS-2027",
      "name": "核心交易系统等保三级合规整改",
      "status": "active",
      "healthStatus": "on_track",
      "healthScore": 96,
      "anchorStartSlot": 5120,
      "calcStartSlot": 5120,
      "calcEndSlot": 5248,
      "progressPct": 0,
      "taskCount": 35,
      "criticalTaskCount": 14,
      "activeBaselineId": "bsl_01j9x8m3t2v4w6x8y0z2",
      "templateSlug": "mlps-level3-compliance",
      "rev": 1,
      "createdAtMs": 1796573220000,
      "updatedAtMs": 1796573220000
    }
  }
}
```

#### 5.2.2 四视图同源列式紧凑快照 `GET /api/v1/projects/:projectId/snapshot?includeBaseline=active`

请求支持 `Accept-Encoding: gzip` 与条件缓存头 `If-None-Match: "prj_01j9x8k6w8x0y2z4a6b8:rev:12"`（未变更直接返回 `304 Not Modified`，`0 Bytes` 正文）。

**Response（HTTP `200 OK`，Header 含 `ETag: "prj_01j9x8k6w8x0y2z4a6b8:rev:12"`, `Content-Encoding: gzip`）**：
```json
{
  "ok": true,
  "requestId": "req_4a72d910b8c5e301",
  "data": {
    "schemaVersion": 1,
    "project": {
      "id": "prj_01j9x8k6w8x0y2z4a6b8",
      "code": "MLPS-2027",
      "name": "核心交易系统等保三级合规整改",
      "status": "active",
      "healthStatus": "at_risk",
      "healthScore": 74,
      "anchorStartSlot": 5120,
      "calcStartSlot": 5120,
      "calcEndSlot": 5254,
      "progressPct": 38,
      "activeBaselineId": "bsl_01j9x8m3t2v4w6x8y0z2",
      "rev": 12,
      "settings": {
        "defaultView": "gantt",
        "warnOverloadPct": 100
      }
    },
    "calendar": {
      "id": "cal_01j9x8k7c0d2e4f6g8h0",
      "name": "中国国务院法定节假日调休日历 (2026-2027)",
      "workweekMask": 62,
      "timezone": "Asia/Shanghai",
      "overrides": [
        {"date": "2027-01-31", "mode": "work", "label": "春节调休补班"},
        {"date": "2027-02-05", "mode": "off", "label": "春节除夕"}
      ]
    },
    "dicts": {
      "users": [
        {"id": "usr_01j9x8k4g6h8j0k2m4n6", "name": "陈默", "avatarColor": "#2563EB"},
        {"id": "usr_01j9x8k5p7q9r1s3t5v7", "name": "苏婉", "avatarColor": "#0D9488"}
      ],
      "statusEnum": ["backlog", "todo", "in_progress", "blocked", "in_review", "done", "cancelled"],
      "priorityEnum": ["low", "medium", "high", "urgent"],
      "depTypeEnum": ["FS", "SS", "FF", "SF"]
    },
    "milestones": [
      {
        "id": "mls_01j9x8k8j2k4m6n8p0q2",
        "name": "M1 差距评估与加固方案冻结",
        "targetSlot": 5150,
        "predictedSlot": 5154,
        "status": "at_risk",
        "sortKey": "a",
        "ownerIdx": 0
      }
    ],
    "tasks": {
      "cols": [
        "id", "parentIdx", "mlsIdx", "depth", "sortKey", "kanbanKey", "isSummary",
        "title", "statusCode", "prioCode", "assigneeIdx", "allocPct", "dur",
        "cStartOff", "sOff", "eOff", "lsOff", "lfOff", "tf", "ff", "isCrit", "pct",
        "hasNote", "urls"
      ],
      "rows": [
        [
          "tsk_01j9x8k9r4s6t8v0w2x4", -1, 0, 1, "a", "a", 1,
          "第一阶段：定级备案与安全差距评估", 2, 2, -1, 100, 16,
          null, 0, 20, 0, 20, 0, 0, 1, 62, 0, []
        ],
        [
          "tsk_01j9x8m0y6z8a0b2c4d6", 0, 0, 2, "a", "a", 0,
          "核心资产盘点与系统边界拓扑绘制", 5, 2, 0, 100, 6,
          null, 0, 6, 0, 6, 0, 0, 1, 100, 1,
          [{"label": "网络拓扑图", "url": "https://docs.example.com/arch/net-v1"}]
        ],
        [
          "tsk_01j9x8m1e8f0g2h4j6k8", 0, 0, 2, "b", "b", 0,
          "全量漏洞扫描与高危基线核查", 2, 3, 1, 100, 10,
          null, 6, 20, 6, 20, 0, 0, 1, 40, 0, []
        ]
      ]
    },
    "deps": {
      "cols": ["id", "predIdx", "succIdx", "typeCode", "lag"],
      "rows": [
        ["dep_01j9x8m2m0n2p4q6r8s0", 1, 2, 0, 0]
      ]
    },
    "activeBaseline": {
      "id": "bsl_01j9x8m3t2v4w6x8y0z2",
      "name": "立项初始基线",
      "capturedRev": 1,
      "taskOffsets": [
        [0, 0, 18],
        [1, 0, 6],
        [2, 6, 18]
      ]
    }
  }
}
```
> **安全与体积双注记**：1) `project.settings` 经 `SnapshotProjectSettings` 白名单过滤，**物理剥离 `settings_json.webhooks`**（绝不向只读成员泄露机器人 Webhook URL 与密文）；2) `internal_note` 原文不在全量快照首包中批量塞入（仅传布尔标志 `hasNote=1`，用户点开单个任务抽屉时按需读取或编辑）。

#### 5.2.3 WBS 任务移动 / 升降级 `POST /api/v1/projects/:projectId/tasks/:taskId/move`

**Request**：
```json
{
  "baseRev": 12,
  "mode": "wbs",
  "newParentTaskId": "tsk_01j9x8k9r4s6t8v0w2x4",
  "afterTaskId": "tsk_01j9x8m0y6z8a0b2c4d6",
  "beforeTaskId": "tsk_01j9x8m1e8f0g2h4j6k8"
}
```
> 当 `mode = "kanban"` 时，请求传递 `"targetStatus": "in_review", "afterTaskId": "...", "beforeTaskId": "..."`，服务端自动重算 `kanban_sort_key`（若超 `32` 字符软上限自动触发同状态列 `RebalanceKanbanColumn`）并同步执行状态机流转。

**Response（HTTP `200 OK`）**：
```json
{
  "ok": true,
  "requestId": "req_8c19e042f7a1b209",
  "data": {
    "newRev": 13,
    "movedTask": {
      "id": "tsk_01j9x8m9a2b4c6d8e0f2",
      "parentTaskId": "tsk_01j9x8k9r4s6t8v0w2x4",
      "wbsDepth": 2,
      "sortKey": "aV"
    },
    "rebalancedSiblings": [],
    "changedTasks": [
      {
        "id": "tsk_01j9x8k9r4s6t8v0w2x4",
        "isSummary": 1,
        "startSlot": 5120,
        "endSlot": 5142,
        "durationHalfDays": 18,
        "progressPct": 55,
        "isCritical": 1
      }
    ],
    "criticalTaskIds": ["tsk_01j9x8k9r4s6t8v0w2x4", "tsk_01j9x8m0y6z8a0b2c4d6", "tsk_01j9x8m1e8f0g2h4j6k8"]
  }
}
```

#### 5.2.4 基线 Ghost-Diff 偏差对比 `GET /api/v1/projects/:projectId/baselines/:baselineId/diff`

**Response（HTTP `200 OK`）**（注：`summary` 方差计数与 `taskVariances` 严格限定**叶任务**，绝不重复计入汇总父任务行）：
```json
{
  "ok": true,
  "requestId": "req_7b02f193c6d4a518",
  "data": {
    "baselineId": "bsl_01j9x8m3t2v4w6x8y0z2",
    "baselineName": "立项初始基线",
    "capturedRev": 1,
    "currentRev": 13,
    "summary": {
      "projectEndSlipHalfDays": 6,
      "delayedTaskCount": 4,
      "criticalDelayedCount": 2,
      "aheadTaskCount": 1,
      "addedTaskCount": 2,
      "removedTaskCount": 0
    },
    "milestoneVariances": [
      {
        "milestoneId": "mls_01j9x8k8j2k4m6n8p0q2",
        "name": "M1 差距评估与加固方案冻结",
        "baselineSlot": 5150,
        "currentPredictedSlot": 5154,
        "slipWorkingHalfDays": 4,
        "varianceState": "delayed"
      }
    ],
    "taskVariances": [
      {
        "taskId": "tsk_01j9x8m1e8f0g2h4j6k8",
        "title": "全量漏洞扫描与高危基线核查",
        "baselineStartSlot": 5126,
        "baselineEndSlot": 5138,
        "currentStartSlot": 5126,
        "currentEndSlot": 5140,
        "startDeltaHalfDays": 0,
        "endDeltaHalfDays": 2,
        "durationDeltaHalfDays": 2,
        "isCritical": true,
        "varianceState": "critical_delayed"
      }
    ]
  }
}
```

#### 5.2.5 成员并行负载热力查询 `GET /api/v1/projects/:projectId/workload?fromSlot=5120&toSlot=5140`

**Response（HTTP `200 OK`）**：
```json
{
  "ok": true,
  "requestId": "req_2e65a811d4f9c027",
  "data": {
    "fromSlot": 5120,
    "toSlot": 5140,
    "warnThresholdPct": 100,
    "members": [
      {
        "userId": "usr_01j9x8k5p7q9r1s3t5v7",
        "userName": "苏婉",
        "peakLoadPct": 200,
        "overloadedSlotCount": 4,
        "slotLoads": [0, 0, 0, 0, 100, 100, 200, 200, 200, 200, 0, 0, 0, 0, 100, 100, 100, 100, 100, 100],
        "collisions": [
          {
            "fromSlot": 5126,
            "toSlot": 5130,
            "loadPct": 200,
            "taskIds": ["tsk_01j9x8m1e8f0g2h4j6k8", "tsk_01j9x8m9a2b4c6d8e0f2"]
          }
        ]
      }
    ]
  }
}
```

### 5.3 内部 Go 服务 SPI 与模块注册清单

`internal/domain/project/service.go` 暴露纯领域服务接口（供 `httpserver`、`collab.ProjectRoom`、`portal`、`ai` 调用）：

```go
package project

type Service interface {
    // 样板与项目生命周期
    ListTemplates(ctx context.Context, category string) ([]TemplateSummary, error)
    CreateProject(ctx context.Context, rc platform.RequestContext, cmd CreateProjectCmd) (*ProjectDTO, error)
    TransitionProjectStatus(ctx context.Context, rc platform.RequestContext, cmd TransitionProjectCmd) (*ProjectDTO, error)
    GetCompactSnapshot(ctx context.Context, rc platform.RequestContext, projectID string, opts SnapshotOpts) (*CompactSnapshot, error)

    // WBS 任务、移动与状态流转
    CreateTask(ctx context.Context, rc platform.RequestContext, cmd CreateTaskCmd) (*MutationDelta, error)
    UpdateTask(ctx context.Context, rc platform.RequestContext, cmd UpdateTaskCmd) (*MutationDelta, error)
    MoveTask(ctx context.Context, rc platform.RequestContext, cmd MoveTaskCmd) (*MutationDelta, error)
    TransitionTaskStatus(ctx context.Context, rc platform.RequestContext, cmd TransitionTaskCmd) (*MutationDelta, error)
    DeleteTasks(ctx context.Context, rc platform.RequestContext, cmd DeleteTasksCmd) (*MutationDelta, error)

    // 基线、负载热力与流式 CSV（dryRun=false 且有效行数 > 3 时强制核验 confirmToken）
    CaptureBaseline(ctx context.Context, rc platform.RequestContext, cmd CaptureBaselineCmd) (*BaselineDTO, error)
    ComputeBaselineDiff(ctx context.Context, rc platform.RequestContext, projectID, baselineID string) (*BaselineDiffReport, error)
    ComputeWorkloadHeatmap(ctx context.Context, rc platform.RequestContext, projectID string, fromSlot, toSlot int) (*WorkloadReport, error)
    ImportCSVStream(ctx context.Context, rc platform.RequestContext, projectID string, r io.Reader, dryRun bool, confirmToken string) (*ImportResult, error)
    ExportCSVStream(ctx context.Context, rc platform.RequestContext, projectID string, includeInternalNote bool, w io.Writer) error

    // 专供 D04 ProjectRoom Write-Behind 合批原子落库与 D05 物理脱敏门户投影
    LoadRoomAggregate(ctx context.Context, tenantID, projectID string) (*RoomAggregateState, error)
    CommitRoomBatch(ctx context.Context, batch RoomPersistenceBatch) error
    QueryPortalSanitizedProjection(ctx context.Context, tenantID, projectID string, hideAssignees bool) (*PortalRawProjection, error)
}
```

### 5.4 领域事件与扩展接缝（Extension Seams）目录

| 领域事件名 | 分发语义 (`@mode`) | 触发时机 | 关键载荷字段 | 订阅消费者 |
| :--- | :---: | :--- | :--- | :--- |
| `phg.project.created` | `@async` | 新建或样板实例化提交后 | `tenantId, workspaceId, projectId, templateSlug` | `governance`（活跃项目计数审计） |
| `phg.project.status_changed` | `@async` | 项目 5 态流转提交后 | `projectId, oldStatus, newStatus, rev` | `collab`（若归档踢为只读连接）、`portal`、`governance` |
| `phg.project.deleted` | `@sync` + `@async` | `L3` 删除项目事务内写审计链，事务后清理房间 | `projectId, actorId, confirmTokenId` | `governance`（同步哈希链审计）、`collab`（销毁房间） |
| `phg.task.status_changed` | `@async` | 任务状态变更落库后 | `projectId, taskId, oldStatus, newStatus, rev` | `portal.WebhookSvc`（逾期/完工群机器人卡片） |
| `phg.milestone.delayed` | `@async` | 重算后 `predicted_slot > target_slot` 首次触发 | `projectId, milestoneId, slipHalfDays, rev` | `portal.WebhookSvc` |
| `phg.baseline.captured` | `@async` | 捕获新计划基线后 | `projectId, baselineId, capturedRev` | `governance` |
| `phg.project.imported` | `@async` | CSV 正式导入提交后 | `projectId, importedCount, newRev` | `collab`（通知在线客户端刷新快照）、`governance` |

- **调用的平台扩展接缝（`internal/platform/ext`）**：
  - `QuotaPolicyGuard.CheckActiveProjectQuota(ctx, tenantID, workspaceID)`：在 `project.create` 与 `archived -> active/completed` 时调用；
  - `QuotaPolicyGuard.CheckProjectTaskQuota(ctx, tenantID, projectID, deltaCount)`：在 `task.create`、`project.import_csv`、AI 批量拆解合入时调用；
  - `QuotaPolicyGuard.CheckBaselineQuota(ctx, tenantID, projectID)`：在 `baseline.capture` 时调用。

---

## 6. 核心流程与算法

### 6.1 Base62 字典序 `Fractional Indexing` 无锁排序与局部重平衡算法

#### 6.1.1 字母表与排序不变量
采用严格按 **ASCII 码点升序排列** 的 62 字符字母表：
`const Base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"`
- 最小下界哨兵对应空串 `""`（隐式每位为 `'0'`），最大上界哨兵对应无穷 `'z'` 序列。
- **双库 `COLLATE "C"` 零差异保证**：因为 `'0'(0x30) < '9'(0x39) < 'A'(0x41) < 'Z'(0x5A) < 'a'(0x61) < 'z'(0x7A)` 严格单调，物理列显式声明 `COLLATE "C"`（SQLite 注册同名 `BINARY` 比较器、PostgreSQL 强制字节序比较）与 Go 原生 `a < b` 字符串比较 **100% 等价**！
- **禁止尾随 `'0'` 不变量**：任何合法生成的 `sort_key` / `kanban_sort_key` 末字符严禁为 `'0'`（否则在 `""` 与尾随 `'0'` 键之间无法生成有限长中点）。空列表首个种子键统一取正中单字符 **`"V"`**（下标 `31`），后续尾插采用**末位线性 `+1` 步进**（`"W", "X", ..., "z", "zV", "zW", ...`），彻底消除纯二分尾插每 6 次即膨胀 1 字节的伪对数爆长缺陷。

#### 6.1.2 尾插线性步进、批量均匀预分配与双维局部重平衡伪代码

```go
const (
    Base62Alphabet      = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
    MaxSortKeySoftLimit = 32 // 超过 32 字符自动触发同父级兄弟或同看板列局部重平衡（物理列上限 64）
)

// GenerateKeyBetween 计算满足 prev < key < next 且末位永不为 '0' 的 COLLATE "C" 字典序键。
// prev == "" 表示插入在最前；next == "" 表示追加在末尾（走线性 +1 快速通道）。
func GenerateKeyBetween(prev, next string) (string, error) {
    if err := validateSortKeyNoTrailingZero(prev); err != nil {
        return "", err
    }
    if err := validateSortKeyNoTrailingZero(next); err != nil {
        return "", err
    }
    if prev != "" && next != "" && prev >= next {
        return "", ErrInvalidSortKeyOrder
    }
    if prev == "" && next == "" {
        return "V", nil
    }
    // 纯尾插快速通道：末字符 < 'z' 时直接 +1 线性步进；仅末字符 == 'z' 时进位追加 'V'（32 字符可容纳 992 次连续尾插！）
    if next == "" {
        return stepKeyLinear(prev), nil
    }

    var buf []byte
    for i := 0; ; i++ {
        prevDigit := 0
        if i < len(prev) {
            prevDigit = indexOfBase62(prev[i])
        }
        nextDigit := 62 // 虚拟上界哨兵
        if i < len(next) {
            nextDigit = indexOfBase62(next[i])
        }

        if prevDigit == nextDigit {
            buf = append(buf, Base62Alphabet[prevDigit])
            continue
        }
        if nextDigit-prevDigit > 1 {
            // 存在严格中间字符，一次二分收敛，且 mid >= prevDigit+1 >= 1 末位必不为 '0'！
            mid := (prevDigit + nextDigit) / 2
            buf = append(buf, Base62Alphabet[mid])
            return string(buf), nil
        }
        // 紧邻情况 (nextDigit - prevDigit == 1)：当前位锁定 prevDigit 后高位已严格小于 next，剩余后缀转入线性步进
        buf = append(buf, Base62Alphabet[prevDigit])
        if i+1 < len(prev) {
            return string(buf) + stepKeyLinear(prev[i+1:]), nil
        }
        buf = append(buf, 'V')
        return string(buf), nil
    }
}

func stepKeyLinear(k string) string {
    lastIdx := indexOfBase62(k[len(k)-1])
    if lastIdx < 61 { // 末字符 < 'z'，原位 +1 步进（结果属于 '1'..'z'，绝不为 '0'）
        return k[:len(k)-1] + string(Base62Alphabet[lastIdx+1])
    }
    return k + "V" // 末字符 == 'z'，进位追加中位字符 'V'
}

// GenerateBulkUniformKeys 为 CSV 批量导入、行业样板实例化及局部重平衡一次性预分配 K 个均匀间隔的短键（长 2~3 字符）
func GenerateBulkUniformKeys(count int) []string {
    if count <= 0 {
        return nil
    }
    width, space := 2, 62*62 // 3,844 空间
    if count >= 1800 {
        width, space = 3, 62*62*62 // 238,328 空间（覆盖企业版单项目 20,000 任务上限）
    }
    step := space / (count + 1)
    keys := make([]string, count)
    for idx := 0; idx < count; idx++ {
        val := step * (idx + 1)
        if val%62 == 0 {
            val++ // 强制跳过 62 的整数倍，100% 保证末位永不为 '0'
        }
        keys[idx] = encodeFixedBase62(val, width)
    }
    return keys
}

// RebalanceSiblings 当新生成 sort_key 长度 > 32 时，仅对同一 (project_id, parent_task_id) 下的直接兄弟均匀重排
func RebalanceSiblings(siblings []*Task) []SiblingKeyPatch {
    uniform := GenerateBulkUniformKeys(len(siblings))
    patches := make([]SiblingKeyPatch, 0, len(siblings))
    for idx, t := range siblings {
        if t.SortKey != uniform[idx] {
            t.SortKey = uniform[idx]
            patches = append(patches, SiblingKeyPatch{TaskID: t.ID, NewSortKey: uniform[idx]})
        }
    }
    return patches
}

// RebalanceKanbanColumn 当看板拖拽或状态流转导致 kanban_sort_key 长度 > 32 时，对同一 (project_id, status) 列局部重排
func RebalanceKanbanColumn(columnTasks []*Task) []KanbanKeyPatch {
    uniform := GenerateBulkUniformKeys(len(columnTasks))
    patches := make([]KanbanKeyPatch, 0, len(columnTasks))
    for idx, t := range columnTasks {
        if t.KanbanSortKey != uniform[idx] {
            t.KanbanSortKey = uniform[idx]
            patches = append(patches, KanbanKeyPatch{TaskID: t.ID, NewKanbanKey: uniform[idx]})
        }
    }
    return patches
}
```
- **复杂度与唯一键冲突自动步进重试**：常规单任务上下移动或尾插仅更新 1 行（`O(1)` 写放大）；即便对同一缝隙连续折半插入超 32 次触发重平衡，`RebalanceSiblings` / `RebalanceKanbanColumn` 也仅局部更新同父节点或同看板状态列 `O(K)`。若并发无 `baseRev` 新建任务偶发命中 `uq_phg_tasks_sibling_sort` / `ux_phg_tasks_root_sort` / `ux_phg_tasks_tenant_prj_status_kanban` 唯一约束（`db.ErrUniqueConflict`），仓储层自动重读最新末尾键执行 `stepKeyLinear` 步进重试（上限 3 次），确保零冲突落盘。

#### 6.1.3 WBS 子树移动深度与自祖先环校验算法
当执行 `MoveTask(task, newParentID)` 时：
1. 若 `newParentID != nil`：沿 `newParentID` 向上回溯至根（最多 5 跳），若途中遇到 `task.ID`，立即拒绝并返回 `422 PHG_PRJ_MOVE_INTO_DESCENDANT`；记录 `newParentDepth`。
2. BFS/DFS 计算 `task` 当前子树的最大相对高度 `subHeight`（叶节点为 `0`）：若 `newParentDepth + 1 + subHeight > 5`，立即拒绝并返回 `422 PHG_PRJ_WBS_DEPTH_EXCEEDED`（`details.maxAllowedDepth = 5`）。
3. 若原父节点因移出 `task` 导致子任务数归零，将其自动降级为叶任务 `is_summary = 0`；若 `newParent` 原为叶任务（`is_summary = 0`），先校验其既无入向 `FF / SF` 约束（`PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN`）亦无出向 `SS / SF` 约束（`PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED`，对齐 `D03 §3.3`），通过后升格为汇总任务 `is_summary = 1` 并**同步清零 `newParent.ConstraintStartSlot = -1`、`newParent.AssigneeID = nil`**，随后调用 `cpm.ValidateAndSolve` 验证未引入父子隐式依赖环！

### 6.2 汇总父任务自底向上包络与纯整数加权进度上卷（`RollupWBS`）

```go
// RollupWBS 按树后序遍历（深度 5 -> 1）自底向上计算所有汇总任务的时间槽位包络、工作工期、加权进度与派生状态
func RollupWBS(tasks []*Task, childrenMap map[string][]*Task, cal *cpm.BitsetCalendar) {
    // 按 wbs_depth 降序桶遍历，严格保证处理父节点前其全部子节点已完成更新 (O(N))
    for depth := 5; depth >= 1; depth-- {
        for _, p := range tasksAtDepth(tasks, depth) {
            kids := childrenMap[p.ID]
            if len(kids) == 0 {
                p.IsSummary = 0
                continue
            }
            p.IsSummary = 1
            p.ConstraintStartSlot = -1 // 汇总节点严禁保留叶节点时期遗留的人工 SNET 锚点
            p.AssigneeID = nil         // 汇总节点清空个人执行人，严防负载热力双倍统计

            activeKids := make([]*Task, 0, len(kids))
            for _, c := range kids {
                if c.Status != StatusCancelled {
                    activeKids = append(activeKids, c)
                }
            }
            targetSet := activeKids
            allCancelled := false
            if len(targetSet) == 0 {
                targetSet = kids
                allCancelled = true
            }

            minStart := targetSet[0].StartSlot
            maxEnd := targetSet[0].EndSlot
            var weightedPctSum int64 = 0
            var weightSum int64 = 0

            for _, c := range targetSet {
                if c.StartSlot < minStart {
                    minStart = c.StartSlot
                }
                if c.EndSlot > maxEnd {
                    maxEnd = c.EndSlot
                }
                if !allCancelled {
                    // 权重取工作半天数（0 工期里程碑叶任务赋予最小权重 1，严防全 0 工期除零）
                    w := int64(c.DurationHalfDays)
                    if w < 1 {
                        w = 1
                    }
                    weightedPctSum += w * int64(c.ProgressPct)
                    weightSum += w
                }
            }

            p.StartSlot = minStart
            p.EndSlot = maxEnd
            p.DurationHalfDays = cal.WorkingSlotsBetween(minStart, maxEnd)
            if allCancelled {
                p.ProgressPct = 0
                p.Status = StatusCancelled
            } else {
                // 100% 纯整数四舍五入：(num * 2 + den) / (2 * den)，零 float64 指令
                p.ProgressPct = int((weightedPctSum*2 + weightSum) / (2 * weightSum))
                p.Status = deriveSummaryStatus(activeKids)
            }
        }
    }
}
```
- **项目根总进度同步上卷**：同样对全部 `wbs_depth == 1` 且非 `cancelled` 的顶层节点按 `max(DurationHalfDays, 1)` 加权计算 `project.ProgressPct`，确保工作台顶栏总进度与一级阶段包络 100% 口径一致。

### 6.3 计划基线捕获与 Ghost-Diff 叶任务精确偏差计算

1. **基线捕获（`CaptureBaseline`）**：
   在只读一致性快照下读取当前项目 `rev`、全部 `phg_tasks` 的 `(id, start_slot, end_slot, duration_half_days, is_critical, milestone_id, title, status_code, is_summary)` 与全部 `phg_milestones` 的 `(id, target_slot, name)`，序列化为紧凑列式 `snapshot_json` 落入 `phg_baselines`。增存 `title, status_code, is_summary` 三元元数据确保后续即使任务被物理删除或升降级，仍能精确判定状态跃迁并展示原任务标题。
2. **Ghost-Diff 偏差计算（`ComputeBaselineDiff`）**：
   - **严格限定叶任务、杜绝父子双倍统计**：`summary` 聚合计数（`delayedTaskCount / criticalDelayedCount / aheadTaskCount / addedTaskCount / removedTaskCount`）及 `taskVariances[]` 列表**100% 仅统计叶任务（`isSummary == 0`）**，绝不将汇总父任务包络行重复计入延期或删减指标！
   - **真实工作半天偏差公式**（跨双休日或法定假期零虚增）：
     $$
     \text{SignedWorkingDelta}(s_{\text{base}}, s_{\text{curr}}) = \text{cal.PrefixWorkSum}[s_{\text{curr}}] - \text{cal.PrefixWorkSum}[s_{\text{base}}]
     $$
   - **精确状态跃迁分类（消除已取消任务假阳性 `removed`）**：
     - **新增叶任务（`added`）**：当前存在且为活跃叶任务（`curr.IsSummary == 0 && curr.Status != 'cancelled'`），而基线中不存在或捕获基线时已处于 `cancelled`（`base == nil || base.Status == 'cancelled'`）；
     - **移除叶任务（`removed`）**：**仅当基线捕获时为活跃叶任务**（`base != nil && base.IsSummary == 0 && base.Status != 'cancelled'`），而当前已被物理删除或当前状态变为 `'cancelled'` 时计为 `removed`（回填 `base.Title`）；若基线捕获时原本就是 `'cancelled'` 且当前仍为 `'cancelled'` 或已删，**直接忽略不计入 `removed`**！
     - **存续活跃叶任务排期对比**（`base.Status != 'cancelled' && curr.IsSummary == 0 && curr.Status != 'cancelled'`）：
       - `endDeltaHalfDays == 0` $\implies$ `on_schedule`；
       - `endDeltaHalfDays < 0` $\implies$ `ahead`（提前）；
       - `endDeltaHalfDays > 0 && curr.IsCritical == 1` $\implies$ `critical_delayed`（关键路径延期，甘特图高亮红虚影告警）；
       - `endDeltaHalfDays > 0 && curr.IsCritical == 0` $\implies$ `delayed`。

### 6.4 成员时间槽并行负载热力聚合算法（`ComputeWorkloadHeatmap`）

为避免对每个任务逐槽循环导致跨季度长任务出现 `O(N · S)` 扫描热点，采用 **「一维整数差分数组 + 工作日历掩码清零」** 算法：

```go
func ComputeWorkloadHeatmap(
    tasks []*Task,
    cal *cpm.BitsetCalendar,
    fromSlot, toSlot int,
    warnThresholdPct int,
) *WorkloadReport {
    windowLen := toSlot - fromSlot // 单次查询限制 windowLen <= 1460 (最长 1 年 = 730 自然日)
    type memberAcc struct {
        diff       []int32           // 长度 windowLen + 1 的差分数组
        slotTasks  map[int][]string  // 仅在检测到超载槽时按需回填碰撞任务 ID
        tasksInWin []*Task
    }
    accByUser := make(map[string]*memberAcc)

    // Pass 1: O(N) 构建差分端点（严格仅统计：叶任务 + 已指派负责人 + 未完工/未取消）
    for _, t := range tasks {
        if t.IsSummary == 1 || t.AssigneeID == nil || *t.AssigneeID == "" {
            continue
        }
        if t.Status == StatusDone || t.Status == StatusCancelled || t.DurationHalfDays == 0 {
            continue
        }
        lo := max(t.StartSlot, fromSlot)
        hi := min(t.EndSlot, toSlot)
        if lo >= hi {
            continue
        }
        acc := getOrCreateAcc(accByUser, *t.AssigneeID, windowLen)
        acc.diff[lo-fromSlot] += int32(t.AllocationPct)
        acc.diff[hi-fromSlot] -= int32(t.AllocationPct)
        acc.tasksInWin = append(acc.tasksInWin, t)
    }

    // Pass 2: O(M * windowLen) 前缀和还原 + 非工作槽位强制归零
    report := &WorkloadReport{FromSlot: fromSlot, ToSlot: toSlot, WarnThresholdPct: warnThresholdPct}
    for userID, acc := range accByUser {
        loads := make([]int, windowLen)
        running := int32(0)
        peak := 0
        overloadedSlots := 0
        for i := 0; i < windowLen; i++ {
            running += acc.diff[i]
            slot := fromSlot + i
            if !cal.IsWorkingSlot(slot) {
                // 关键不变量：横跨周末/法定假期的任务在休息日实际工作负载恒为 0%，绝不误报周末撞期！
                loads[i] = 0
                continue
            }
            val := int(running)
            loads[i] = val
            if val > peak {
                peak = val
            }
            if val > warnThresholdPct {
                overloadedSlots++
            }
        }
        collisions := extractOverloadSpans(acc.tasksInWin, loads, fromSlot, warnThresholdPct)
        report.Members = append(report.Members, MemberWorkload{
            UserID: userID, PeakLoadPct: peak, OverloadedSlotCount: overloadedSlots,
            SlotLoads: loads, Collisions: collisions,
        })
    }
    return report
}
```
- **复杂度保证**：`Pass 1` 为 `O(N)`，`Pass 2` 为 `O(M · W)`（`M ≤ 50` 成员、`W ≤ 1460` 槽位时仅 `~73,000` 次寄存器加法，耗时 **`< 0.15 ms`**）。

### 6.5 流式 CSV/JSON 导入导出与 OWASP 公式注入消毒

#### 6.5.1 OWASP CSV 公式注入双向防御规范（落实 `R7`）
在导出 CSV（`ExportCSVStream`）时，任何文本列（项目名、WBS 编码、任务标题、负责人姓名、状态标签、外部 URL、内部备注）在送入 `csv.Writer` 前**必须**经过 `SanitizeCSVCell` 处理：

```go
// SanitizeCSVCell 严格防御 OWASP CSV Injection (DDE / Formula Execution)
// 拦截首字符及跳过前导空格后的首个非空字符命中 '=', '+', '-', '@', '\t', '\r', '\n', '|'
func SanitizeCSVCell(raw string) string {
    if raw == "" {
        return ""
    }
    // 检查原始首字节
    if isFormulaTriggerByte(raw[0]) {
        return "'" + raw
    }
    // 防御 "  =CMD()" 前导空白绕过（Excel 部分区域版本会忽略前导空格执行公式）
    trimmed := strings.TrimLeft(raw, " ")
    if len(trimmed) > 0 && isFormulaTriggerByte(trimmed[0]) {
        return "'" + raw
    }
    return raw
}

func isFormulaTriggerByte(b byte) bool {
    switch b {
    case '=', '+', '-', '@', '\t', '\r', '\n', '|':
        return true
    default:
        return false
    }
}
```
- 导出响应流首部写入 3 字节 UTF-8 BOM `0xEF 0xBB 0xBF` 并设置响应头 `Content-Type: text/csv; charset=utf-8`、`Content-Disposition: attachment; filename="phasegrid-<code_safe>.csv"`、`X-Content-Type-Options: nosniff`。

#### 6.5.2 流式 CSV 导入、均匀预分配键与 `L2` 确认守卫链路（`ImportCSVStream`）
1. **字节流硬截断**：网关与服务层双保险包裹 `http.MaxBytesReader(w, r.Body, 4*1024*1024)`，一旦请求体超过 `4,194,304 Bytes`，流式读取立即中止并返回 `413 PHG_PRJ_CSV_TOO_LARGE`（进程零大缓冲分配）。
2. **UTF-8 BOM 自动剥离与编码核验**：自动识别并跳过头部 `\xEF\xBB\xBF`；若检测到非法 UTF-8 字节序列（如未转码 GB18030 二进制乱码），在首行即快速失败返回 `422 PHG_PRJ_CSV_INVALID_ENCODING` 并提示保存为 UTF-8 CSV。
3. **WBS 大纲号栈式树重建与批量均匀预分配键**：支持标准列 `wbs_code, title, status, priority, duration_days, start_date, predecessors, assignee_email, deliverable_urls`：
   - 解析 `wbs_code`（如 `1`, `1.1`, `1.1.2`）：切分点号层级深度 `depth ≤ 5`，维护长度为 5 的活动祖先栈 `ancStack[depth]` 自动绑定 `parent_task_id`；对每个父节点分组及每个看板状态列分组统一调用 `GenerateBulkUniformKeys` **一次性均匀预分配 2～3 字符 Base62 短键**（避免逐行尾插膨胀）；
   - `duration_days` 仅允许 `0.5` 的整数倍（如 `0`, `0.5`, `1`, `1.5`, `3`，立即乘以 `2` 转为精确整数 `duration_half_days`；若出现 `0.33` 等非半天粒度小数，返回行级精准定位错误 `row=14, reason=NON_HALF_DAY_GRANULARITY`）；
   - 解析 `predecessors` 表达式（支持行业通用语法如 `1.1FS+1d`、`2.3SS-0.5d`），构建完整内存任务集与依赖集，先调用 `QuotaPolicyGuard` 核验任务总数，再调用 `cpm.ValidateAndSolve` 执行全图环检测与排期求解。
4. **`dryRun` 预检与 `> 3` 行 `L2` 确认令牌硬门禁**：
   - 若 `dryRun == true`：直接返回排期预览摘要（含新增任务数、预计完工槽、关键路径预览及用于正式提交的 `L2` 预览摘要）且**零数据库写操作**；
   - 若 `dryRun == false`：当待导入有效任务行数 `> 3` 时，强制归入 **`L2` 批量写动作**，核验请求头 `X-PhaseGrid-Confirm-Token`（绑定 `(tenantID, actorID, "project.import_csv", projectID)`）；缺失或令牌失效立即阻断并返回 `428 PHG_PRJ_CONFIRM_REQUIRED`（`details.reason = "BATCH_IMPORT_EXCEEDS_L1_THRESHOLD"` 及 `dryRunSummary`）；校验通过后方可在单一写事务内原子插入并递增 `rev`。

### 6.6 乐观锁并发竞争、幂等去重与部分失败回滚

1. **乐观锁修订号（`baseRev`）仲裁**：
   - 当请求携带 `baseRev`（甘特拖拽、任务移动、协同房间命令）时，SQL 更新根表强制执行：
     `UPDATE phg_projects SET rev = rev + 1, updated_at_ms = ? WHERE tenant_id = ? AND id = ? AND rev = ?`
   - 若 `RowsAffected == 0`（被另一并发请求抢先提交），事务回滚并返回 `409 PHG_PRJ_REV_CONFLICT`（`details.currentRev` 附带服务端最新修订号，引导前端拉取增量或由 `ProjectRoom` 串行重放）。
2. **写接口幂等去重（`X-PhaseGrid-Idempotency-Key`）**：
   - 对 `project.create`、`task.create`、`baseline.capture`、`project.import_csv` 校验 `(tenant_id, actor_id, action, idempotency_key)` 内存/短时表指纹缓存（TTL `15 分钟`）：若相同幂等键与相同请求摘要重放，直接原样返回首次成功响应；若相同幂等键但请求体摘要不同，返回 `409 PHG_PRJ_IDEMPOTENCY_MISMATCH`。

---

## 7. 权限与安全设计

### 7.1 子系统攻击面枚举与硬防御矩阵

| 编号 | 攻击面 / 威胁场景 | 刚性拦截规则与数值硬上限 | 拦截返回码 |
| :---: | :--- | :--- | :--- |
| **SEC-01** | **跨租户 / 跨空间 IDOR 越权读写**（篡改 URL 中的 `prj_...` / `tsk_...` / `bsl_...`） | 严格落实 `《05》§4.2` 四层防线：1) `tenant_id` 仅取自验签 `RequestContext`；2) 校验 `ActorID` 在项目所属 `workspace_id` 的有效角色与 API Key `AllowedScopes ∩ AllowedProjects`；3) 所有 Repository SQL `WHERE` 首条件强制 `tenant_id = ? AND project_id = ?`；跨租户猜中 ID 统一返回 `404` 消除存在性侧信道。 | `404 PHG_PRJ_NOT_FOUND` / `403 PHG_AUTH_FORBIDDEN` |
| **SEC-02** | **外键跨项目脏引用注入**（在项目 A 的任务上挂载项目 B 的 `parent_task_id` 或 `milestone_id`） | 写事务内强制执行同项目归属核验：`SELECT count(1) FROM phg_tasks WHERE tenant_id=? AND project_id=? AND id=?` 必须等于 `1`，严禁仅依赖数据库单列 `FOREIGN KEY` 导致跨项目父子串联泄露！ | `422 PHG_PRJ_CROSS_PROJECT_REFERENCE` |
| **SEC-03** | **CSV 公式注入（OWASP Formula Injection）** | 导出 CSV 所有字符串单元格强制执行 `SanitizeCSVCell`，凡首字符或去前导空格后首字符命中 `= + - @ \t \r \n |` 一律前置单引号 `'`。 | 导出时静默安全转义 |
| **SEC-04** | **超大 CSV 内存耗尽 DoS（CSV Bomb）** | `http.MaxBytesReader` 硬上限 **`4 MiB`（`4,194,304 Bytes`）**；单文件最大行数受租户单项目任务配额硬约束（对齐 `D08 §4.2`：`free` 未绑 Tokeny `1,500`，`free` 已绑 Tokeny `2,000`，`ce: 3,000`，`team: 5,000`，`enterprise: 20,000`）；单单元格最大字符数 `4,096 B`；禁止 `LazyQuotes` 畸形长引号吞噬整文件内存。 | `413 PHG_PRJ_CSV_TOO_LARGE` / `422 PHG_PRJ_CSV_MALFORMED` |
| **SEC-05** | **存储型 XSS 与恶意协议外链注入**（`deliverable_urls_json` 传入 `javascript:alert(1)` 或超大 `data:` 伪附件） | 服务端入库前强制 `url.Parse` 白名单校验 `Scheme ∈ {"http", "https"}`，单任务最多 `10` 条外链、单 URL `≤ 512` 字符；全接口 JSON 响应带 `Content-Type: application/json` 与 `X-Content-Type-Options: nosniff`。 | `422 PHG_PRJ_INVALID_DELIVERABLE_URL` |
| **SEC-06** | **客户端伪造超长 `sort_key` 触发索引膨胀** | REST/WS 移动接口仅接收 `afterTaskId / beforeTaskId` 锚点任务 ID，**物理不接受客户端直接传入 `sortKey` 字符串**；`sort_key` / `kanban_sort_key` 100% 由服务端计算并在 `> 32` 字节时自动局部重平衡。 | 协议层忽略/拒绝未知字段 |
| **SEC-07** | **绕过 `L2` 门禁批量删空或批量覆写灌入任务**（删除级联总节点 `> 3` 或 CSV `dryRun=false` 导入 `> 3` 行） | `DeleteTasks`（`totalCascadeCount > 3`）与 `ImportCSVStream`（`dryRun=false && validRows > 3`）无论通过 REST、AI 还是 `/mcp` 发起，一律强制校验有效 `X-PhaseGrid-Confirm-Token`，否则零写库返回 `Dry-Run` 影响面摘要。 | `428 PHG_PRJ_CONFIRM_REQUIRED` |
| **SEC-08** | **公开甲方门户敏感备注、外链与人员身份泄密**（严格对齐 `D05 §4.1/§4.3`） | `QueryPortalSanitizedProjection` SQL 物理不查询 `internal_note`、`blocked_reason`、`deliverable_urls_json`、`settings_json`、`email`；输出结构体物理不含 `usr_...` 主键：当 `hideAssignees=true`（默认）时在内存按项目内出现序映射为确定性匿名代号（如 `"研发工程师 A"`），当 `hideAssignees=false` 时仅输出成员昵称。 | 架构层物理零暴露 |
| **SEC-09** | **快照接口泄露 `settings_json.webhooks` 密文与机器人地址** | `GetCompactSnapshot` 强制通过 `SnapshotProjectSettings` 白名单结构体投影 `statusLabels / defaultView / warnOverloadPct`，**100% 物理剥离 `webhooks` 数组**（含 Webhook URL 与 `secretCipherRef`）。 | 白名单序列化物理隔离 |

---

## 8. 错误码与故障处理

### 8.1 `PHG_PRJ_*` 全量错误码登记表

| 错误码 | HTTP 状态 | `details.reason` 枚举值 | 触发条件 | `retryable` | 客户端推荐处理方式 |
| :--- | :---: | :--- | :--- | :---: | :--- |
| `PHG_PRJ_NOT_FOUND` | `404` | `PROJECT_NOT_FOUND` / `TASK_NOT_FOUND` / `MILESTONE_NOT_FOUND` / `BASELINE_NOT_FOUND` | 目标实体不存在，或不属于当前 `RequestContext.TenantID` | `false` | 提示资源不存在或已删除，返回工作空间列表 |
| `PHG_PRJ_DUPLICATE_CODE` | `409` | `WORKSPACE_PROJECT_CODE_EXISTS` | 同一工作空间下项目短代号 `code` 重复 | `false` | 高亮代号输入框提示更换代号 |
| `PHG_PRJ_REV_CONFLICT` | `409` | `OPTIMISTIC_LOCK_MISMATCH` | 请求 `baseRev` 低于服务端当前 `phg_projects.rev` | `true` | 拉取最新 `rev` 增量快照后合并或重试 |
| `PHG_PRJ_IDEMPOTENCY_MISMATCH` | `409` | `IDEMPOTENCY_PAYLOAD_CHANGED` | 复用同一 `X-PhaseGrid-Idempotency-Key` 但请求载荷哈希不一致 | `false` | 生成全新幂等键重新发起 |
| `PHG_PRJ_ARCHIVED_READONLY` | `409` | `PROJECT_IS_ARCHIVED` | 对处于 `archived` 归档态的项目执行任务/里程碑/基线写操作 | `false` | 顶部横幅提示项目已归档，需管理员解档后编辑 |
| `PHG_PRJ_INVALID_STATUS_TRANSITION` | `409` | `PROJECT_NOT_STARTED` / `DISALLOWED_PROJECT_TRANSITION` | 项目状态流转违反 `§3.3` 状态机约束 | `false` | 刷新项目当前状态 |
| `PHG_PRJ_UNFINISHED_TASKS_REMAIN` | `409` | `OPEN_LEAF_TASKS_EXIST` | 项目结项 `completed` 时仍存在未完工且未取消叶任务且未传 `forceCompleteUnfinished` | `false` | 弹出二次确认框展示剩余未完任务数 |
| `PHG_PRJ_INVALID_TASK_TRANSITION` | `409` | `CANNOT_CANCEL_COMPLETED_TASK` / `DISALLOWED_TASK_TRANSITION` | 任务状态流转违反 `§3.4` 7 态转换规则 | `false` | 回滚看板卡片乐观拖拽位置并提示原因 |
| `PHG_PRJ_SUMMARY_IMMUTABLE_FIELD` | `422` | `SUMMARY_DURATION_READONLY` / `SUMMARY_PROGRESS_READONLY` / `SUMMARY_STATUS_AUTO_DERIVED` / `SUMMARY_ASSIGNEE_FORBIDDEN` | 试图手工直接修改汇总父任务的工期、起止槽、进度、状态或负责人 | `false` | 引导用户展开子任务编辑具体叶任务 |
| `PHG_PRJ_WBS_DEPTH_EXCEEDED` | `422` | `MAX_WBS_DEPTH_5_EXCEEDED` | 新建子任务或移动子树导致最大嵌套深度 `> 5` | `false` | 禁用继续缩进（`Tab`）按钮并轻提示最多支持 5 层 WBS |
| `PHG_PRJ_MOVE_INTO_DESCENDANT` | `422` | `CANNOT_REPARENT_TO_SELF_OR_DESCENDANT` | 将父任务移动挂载到其自身或其子孙节点之下 | `false` | 树表拖拽目标行显示红色禁止落点图标 |
| `PHG_PRJ_CROSS_PROJECT_REFERENCE` | `422` | `FOREIGN_ENTITY_PROJECT_MISMATCH` | `parent_task_id`、`milestone_id` 或排序锚点不属于当前 `project_id` | `false` | 阻断请求并记录异常审计告警 |
| `PHG_PRJ_INVALID_DELIVERABLE_URL` | `422` | `UNSUPPORTED_URL_SCHEME` / `TOO_MANY_LINKS` / `URL_TOO_LONG` | 交付物外链非 `http/https`、超过 10 条或单条超过 512 字符 | `false` | 表单行内提示仅支持 `http://` 或 `https://` 链接 |
| `PHG_PRJ_INVALID_INPUT` | `422` | `INVALID_FIELD_RANGE` / `INVALID_SORT_ANCHOR` / `HEATMAP_WINDOW_TOO_WIDE` | 字段越界或热力查询窗口 `toSlot - fromSlot > 1460` | `false` | 修正参数范围 |
| `PHG_PRJ_TEMPLATE_NOT_FOUND` | `404` | `BUILTIN_TEMPLATE_UNKNOWN` | 传入不存在的 `templateId` | `false` | 刷新模板市场列表 |
| `PHG_PRJ_CSV_TOO_LARGE` | `413` | `CSV_EXCEEDS_4MB_LIMIT` | 上传 CSV 流超过 `4,194,304 Bytes` | `false` | 提示拆分文件或精简无用备注列 |
| `PHG_PRJ_CSV_INVALID_ENCODING` | `422` | `NON_UTF8_BYTE_SEQUENCE` | 上传 CSV 非合法 UTF-8 编码 | `false` | 提示另存为“CSV UTF-8（逗号分隔）”格式 |
| `PHG_PRJ_CSV_MALFORMED` | `422` | `MISSING_REQUIRED_HEADER` / `NON_HALF_DAY_GRANULARITY` / `ORPHAN_WBS_CODE` | CSV 缺少必填表头、工期非 `0.5` 天倍数或大纲号跳级断层（如无 `1` 直接出现 `1.1.1`） | `false` | 展示精确行号 `details.rowNumber` 与修复建议 |
| `PHG_PRJ_CONFIRM_REQUIRED` | `428` | `CASCADE_DELETE_EXCEEDS_L1_THRESHOLD` / `BATCH_IMPORT_EXCEEDS_L1_THRESHOLD` | 单次/级联删除任务总数 `> 3`，或 CSV 正式导入（`dryRun=false`）行数 `> 3` 且未携带有效 `X-PhaseGrid-Confirm-Token` | `true` | 展示返回的 `dryRunSummary` 确认弹窗，用户确认后附带 `confirmToken` 重发 |
| `PHG_PRJ_STORAGE_UNAVAILABLE` | `503` | `DB_TRANSACTION_TIMEOUT` | 极端负载下数据库写事务超时 | `true` | 按指数退避（`200ms -> 500ms`）自动重试 |

---

## 9. 性能目标、容量预算与可观测性

### 9.1 核心操作延迟目标（2C4G 标准轻量云环境）

| 操作链路 | 基准数据规模 | P50 目标 | P95 目标 | P99 硬门禁 |
| :--- | :--- | :---: | :---: | :---: |
| `GetCompactSnapshot`（含 Gzip 序列化） | 2,000 任务 + 3,000 依赖 | `2.8 ms` | `6.5 ms` | **`< 12.0 ms`** |
| `GetCompactSnapshot`（`ETag` 命中 `304`） | 任意规模 | `0.15 ms` | `0.4 ms` | **`< 1.0 ms`** |
| `MoveTask`（Fractional Index + WBS 包络 + CPM 重算 + WAL 落盘） | 2,000 任务 + 4 层嵌套 | `1.9 ms` | `4.2 ms` | **`< 8.0 ms`** |
| `ComputeWorkloadHeatmap`（差分热力聚合） | 2,000 任务 · 30 名成员 · 360 槽（半年） | `0.12 ms` | `0.35 ms` | **`< 1.0 ms`** |
| `ComputeBaselineDiff`（Ghost-Diff 全量比对） | 2,000 任务 + 20 里程碑 | `0.45 ms` | `1.1 ms` | **`< 2.5 ms`** |
| `ImportCSVStream`（流式解析 + 环检测 + 单事务批量写入） | 1,000 行任务 CSV | `14.0 ms` | `28.0 ms` | **`< 50.0 ms`** |

### 9.2 存储与带宽容量预算

| 指标项 | 预算上限 | 实测工程保障机制 |
| :--- | :--- | :--- |
| **2,000 任务 + 3,000 边快照 Gzip 响应体** | **`≤ 35 KB`（`35,840 B`）** | 列式元组 + `users` 字符串池 + 槽位锚点差分 + 下标化依赖边（预估 `~26.4 KB`） |
| **500 任务常规中型项目快照 Gzip 响应体** | **`≤ 9.0 KB`** | 同上（预估 `~7.8 KB`，5Mbps 带宽每秒可支撑 `70+` 并发秒开） |
| **单项目 SQLite 磁盘占用（150 任务 + 3 基线）** | **`≤ 48 KB`** | 物理零二进制附件 + 紧凑列式基线 JSON |
| **12 套内置行业样板编译体积增量** | **`≤ 30 KB`** | 纯文本紧凑 JSON 内嵌，零图片媒体资产 |

### 9.3 可观测性指标与审计埋点

- **内部核心监控计数器与直方图（暴露于 `/metrics` 与管理健康面）**：
  - `phg_prj_snapshot_gzip_bytes`（Histogram：实时监控线上快照压缩字节分布，配置 `> 32768` 预警线）；
  - `phg_prj_sortkey_rebalance_total`（Counter：监控局部重平衡触发频率）；
  - `phg_prj_csv_import_rejected_total{reason}`（Counter：监控超限、编码异常与环路拦截分布）；
  - `phg_prj_optimistic_conflict_total`（Counter：监控 `rev` 并发冲突率）。
- **强制审计链事件（写入 `phg_audit_logs`）**：`project.create`、`project.transition_status (archived/unarchived)`、`project.delete (L3)`、`task.batch_delete (L2)`、`baseline.capture`、`baseline.delete`、`project.import_csv (L1/L2)`。

---

## 10. 测试要点与验收用例矩阵

### 10.1 功能验收用例（`T-01 ~ T-14`）

| 用例编号 | 测试场景 | 输入与前置条件 | 期望输出与可自动化断言 |
| :---: | :--- | :--- | :--- |
| **`T-01`** | 12 套行业样板完整性与动态日期锚定 | 遍历内置 `tpl_01..tpl_12`，指定 `anchorStartDate = "2026-09-28"`（`AM` 槽位 `4924`）与国务院调休日历依次创建项目 | 12 个项目全部 `201` 创建成功；每个项目 `taskCount > 25`、无悬空外键、**`calcStartSlot == 4924`**、经过国庆 7 天长假的任务 `end_slot` 精确顺延且 `rev == 1`。 |
| **`T-02`** | 项目 5 态合法流转与归档释放活跃配额 | `free` 租户已满 `20` 个活跃项目；将 1 个 `completed` 项目流转为 `archived` 后再新建第 21 个项目 | 归档成功记录 `archived_at_ms`；新建第 21 个项目 `201` 成功；随后尝试解档刚归档的旧项目返回 `402 PHG_QUOTA_PROJECT_LIMIT_EXCEEDED`。 |
| **`T-03`** | 任务 7 态流转与 `progress_pct` 联动 | 叶任务 `todo(0%) -> in_progress -> in_review -> done -> in_progress -> todo` | 到达 `done` 时 `progress_pct == 100` 且 `completed_at_ms != nil`；退回 `in_progress` 时 `completed_at_ms == nil` 且 `progress_pct == 90`；退回 `todo` 时 `progress_pct == 0`。 |
| **`T-04`** | Base62 `COLLATE "C"` 尾插线性步进与任意中插 | 在同一父任务下连续尾插 300 次、头插 20 次、随机相邻对中插 50 次 | 300 次连续尾插因 `+1` 线性步进使最大键长 `<= 10`（零超限重平衡）；全部 `sort_key` 末字符均不为 `'0'`；双库 `ORDER BY sort_key ASC`（`COLLATE "C"`）顺序与内存列表 100% 一致。 |
| **`T-05`** | WBS 5 层嵌套边界与第 6 层拦截 | 依次创建 `L1 -> L2 -> L3 -> L4 -> L5` 任务，再尝试在 `L5` 下新建子任务，以及将含 2 层子树的节点移入 `L4` 下 | 前 5 层创建成功（`wbs_depth == 5`）；`L5` 下建子任务及超深子树移动均返回 `422 PHG_PRJ_WBS_DEPTH_EXCEEDED`。 |
| **`T-06`** | 汇总任务自底向上包络与零浮点加权进度 | 父任务 `P` 含叶任务 `A(dur=2, pct=100%)`、`B(dur=4, pct=25%)`、`C(dur=6, status=cancelled, pct=0%)` | `C` 被排除出活跃包络；`P.ConstraintStartSlot == -1`；`P.ProgressPct == ((2*100 + 4*25)*2 + 6) / 12 == 50`；`P` 状态自动派生为 `in_progress`；删光 `A,B,C` 后 `P.IsSummary` 自动恢复为 `0`。 |
| **`T-07`** | 基线叶任务精确 Ghost-Diff 与 `removed` 状态过滤 | 捕获基线 `B1`（含父阶段 `P`、活跃叶 `X`[周五 PM `109..110`]、活跃叶 `Y`、已取消叶 `Z`）；随后将 `X` 推迟至下周一 AM（`114..115`）、物理删除 `Y`、保持 `Z` 取消后查 Diff | `X` 的 `endDeltaHalfDays == +1` 且父阶段 `P` 不重复计入 `delayedTaskCount == 1`；已删活跃叶 `Y` 计入 `removedTaskCount == 1` 并完整回显 `Y` 原标题；原已取消的 `Z` 不计入 `removed`。 |
| **`T-08`** | 成员负载热力跨周末零误报与并行碰撞定位 | 成员 `U1` 同时负责跨越五一假期的两个 `100%` 叶任务 `T1`、`T2` | 假期放假槽位的 `slotLoads[i] == 0`；节前节后工作槽位 `slotLoads[i] == 200`；`collisions` 精确列出 `[T1, T2]` 与碰撞起止槽。 |
| **`T-09`** | 2,000 任务 + 3,000 边快照 Gzip 体积硬门禁 | 构造 4 层 WBS 树共 2,000 个中文标题任务 + 3,000 条混合依赖 + 15 名成员 + 激活基线，请求 `/snapshot` 开启 Gzip | HTTP `200` 压缩响应字节数严格 **`≤ 35,840 Bytes`**；解压后经前端解码器还原任务数 `== 2000`、依赖数 `== 3000`、字段零损。 |
| **`T-10`** | `ETag / If-None-Match` 零带宽缓存命中 | 携带上次快照返回的 `ETag` 再次请求 `/snapshot`；修改任意任务标题（`rev+1`）后再带旧 `ETag` 请求 | 未变更时返回 `304 Not Modified` 且响应体 `0 Bytes`；`rev` 递增后返回 `200 OK` 与新 `ETag`。 |
| **`T-11`** | CSV 往返一致性（均匀预分配键 + 携带 `L2` 令牌正式导入） | 将含 4 层 WBS、里程碑外链与 `FS/SS+Lag` 的 50 任务项目导出 CSV，经 `dryRun=true` 获取确认令牌后导入空白项目 | 导入后全部 `sort_key / kanban_sort_key` 均为 2 字符均匀短键，层级 `wbs_depth`、工作半天 `duration_half_days`、依赖拓扑与关键路径集合 100% 等价。 |
| **`T-12`** | CSV `dryRun=true` 无副作用预检 | 上传合法 30 行 CSV 并指定 `?dryRun=true` | 返回预计新增任务数、关键路径预览及项目预计完工槽，数据库 `phg_tasks` 行数与 `phg_projects.rev` 保持不变。 |
| **`T-13`** | 里程碑自动风险态翻转 | 里程碑 `M1` `target_slot = 5150`，将其下属叶任务工期拉长使 `end_slot = 5156` | 同一事务内 `M1.predicted_slot` 自动更新为 `5156`，`M1.status` 自动由 `upcoming` 变为 `at_risk`，并触发 `phg.milestone.delayed` 事件。 |
| **`T-14`** | 写接口幂等重放保护 & Tokeny 绑定扩容配额联动 | 1) 同一 `X-PhaseGrid-Idempotency-Key` 重放 `POST /tasks`；2) `free` 租户未绑 Tokeny 在 `1,500` 任务拦截 `402`，绑定 Tokeny 后可继续建至 `2,000` 任务 | 幂等重放仅落 1 行，篡改载荷返回 `409 PHG_PRJ_IDEMPOTENCY_MISMATCH`；Tokeny 绑定后配额实时升至 `2,000`（对齐 `D08`）。 |

### 10.2 安全与越权防御用例（`X-01 ~ X-10`）

| 用例编号 | 攻击向量 | 攻击载荷构造 | 期望拦截结果与断言 |
| :---: | :--- | :--- | :--- |
| **`X-01`** | 跨租户 IDOR 读取快照与修改任务 | 租户 B 的合法 `owner` 令牌请求租户 A 的 `/api/v1/projects/prj_A/snapshot` 与 `PATCH /tasks/tsk_A` | 100% 返回 `404 PHG_PRJ_NOT_FOUND`，响应体零租户 A 元数据泄露。 |
| **`X-02`** | 跨项目外键缝合注入 | 租户 A 用户在同空间下的项目 `P1` 创建任务时，将 `parentTaskId` 设为同租户另一项目 `P2` 的任务 `tsk_P2` | 返回 `422 PHG_PRJ_CROSS_PROJECT_REFERENCE`，事务回滚。 |
| **`X-03`** | API Key 标准 Scope 交集与权限降级瞬时生效 | 签发含 `task:write, export:read`（不含 `baseline:write`）的 API Key：1) 调用 `POST /baselines`；2) 将签发人降级为 `viewer` 后调用 `POST /tasks` | 1) 因缺少 `baseline:write` 返回 `403 PHG_AUTH_FORBIDDEN`；2) 降级同一毫秒内交集判定失败返回 `403`。 |
| **`X-04`** | OWASP CSV 公式注入载荷消毒 | 创建标题分别为 `=1+1`、`+cmd|' /C calc'!A0`、`-2+3`、`@SUM(A1:A2)`、`  =HYPERLINK("http://evil")`、`\t=1` 的任务并导出 CSV | 解析导出 CSV 字节流，上述 6 个标题单元格原文首字符 100% 为单引号 `'`（如 `'=1+1`、`'=HYPERLINK...`）。 |
| **`X-05`** | 超限 CSV 内存炸弹（`4 MiB + 1 Byte`） | 构造 `4,194,305 Bytes` 的 CSV 流上传至 `/import/csv` | 流式读取在 `4 MiB` 边界立即中断，返回 `413 PHG_PRJ_CSV_TOO_LARGE`，堆内存增量 `< 6 MB`。 |
| **`X-06`** | 恶意协议与伪二进制 Data URI 外链注入 | `PATCH /tasks/:id` 传入 `deliverableUrls: [{"label":"XSS","url":"javascript:alert(document.cookie)"}]` 及 `data:application/pdf;base64,...` | 两次请求均 100% 拦截并返回 `422 PHG_PRJ_INVALID_DELIVERABLE_URL`。 |
| **`X-07`** | 公开门户脱敏代号映射与 `/snapshot` 物理剥离 `webhooks` 核验 | 在项目中配置 `settings_json.webhooks`（含 `secretCipherRef`），任务写入机密 `internal_note` 与内部外链；分别请求 `viewer` `/snapshot` 与公开门户 `QueryPortalSanitizedProjection(..., hideAssignees=true)` | `/snapshot` 的 `project.settings` 中 `webhooks` 与 `secretCipherRef` 出现次数 `== 0`；公开门户响应中 `internal_note`、外链 URL、`usr_...` 原生 ID 出现次数 `== 0`，负责人统一显示为 `"研发工程师 A"`。 |
| **`X-08`** | 绕过 `L2` 门禁批量删任务或正式导入 `> 3` 行 CSV | 无 `X-PhaseGrid-Confirm-Token` 直接调用：1) `DELETE /tasks/:summaryId`（级联删 6 节点 `> 3`）；2) `POST /import/csv?dryRun=false`（含 10 行任务 `> 3`） | 两次请求均 100% 拦截并返回 `428 PHG_PRJ_CONFIRM_REQUIRED` 及 `dryRunSummary`，数据库 `phg_tasks` 行数零变化。 |
| **`X-09`** | 未携带 `L3` 确认令牌或使用 API Key 删除项目 | `admin` 无确认令牌或持 `project:write` API Key 调用 `DELETE /api/v1/projects/:id` | 100% 拦截（无令牌返 `403/428`，API Key 禁执行 `L3` 动作），项目未被删除且记录安全审计日志。 |
| **`X-10`** | 归档项目冻结态绕过写操作 | 将项目置为 `archived` 后，依次尝试新建任务、捕获基线、导入 CSV、移动看板卡片 | 4 类请求 100% 返回 `409 PHG_PRJ_ARCHIVED_READONLY`。 |

### 10.3 并发与极端边界用例（`C-01 ~ C-08`）

| 用例编号 | 极端/并发场景 | 压测与边界条件构造 | 期望收敛行为与断言 |
| :---: | :--- | :--- | :--- |
| **`C-01`** | 同位置连续折半中插触发 WBS 与看板列局部重平衡 | 在任务 `A` 与 `B` 之间连续执行 40 次折半中点插入（分别在 WBS 视图与看板列视图超过 32 字符软阈值） | 第 33 次左右自动触发 `RebalanceSiblings` / `RebalanceKanbanColumn`，全部任务键长收敛至 `<= 3`，相对顺序 100% 不变，其他父节点或状态列零受扰。 |
| **`C-02`** | 20 并发协程同时修改同一项目任务（乐观锁冲突检测） | 20 个 Goroutine 同时携带相同 `baseRev = 5` 直接调用 `Service.UpdateTask` | 恰好 1 个成功推进至 `rev = 6`，其余 19 个干净返回 `409 PHG_PRJ_REV_CONFLICT`，SQLite `SQLITE_BUSY == 0`，无脏写覆盖。 |
| **`C-03`** | 父任务自己移入自身 4 层孙节点边界 | 构造 `T1 -> T2 -> T3 -> T4`，并发请求将 `T1` 移入 `T4` 下 | 100% 检出祖先环并返回 `422 PHG_PRJ_MOVE_INTO_DESCENDANT`，树结构不出现孤岛断根。 |
| **`C-04`** | 全部子任务均为 `0` 工期里程碑叶任务时的汇总进度计算 | 父任务 `P` 下挂载 3 个 `duration_half_days = 0` 的检查点子任务（进度分别为 `100%, 0%, 0%`） | 零除零 Panic（权重自动兜底为 `1`），`P.ProgressPct == 33`，`P.StartSlot == P.EndSlot`。 |
| **`C-05`** | 切换项目工作日历引发全项目 1,500 任务原子重算 | 将含 1,500 任务的活跃项目从“标准五天制”切换为“含春节长假的国务院调休日历” | 单一写事务内完成全项目 `start_slot/end_slot`、汇总包络与里程碑预测槽位重算，`P99 < 15 ms`。 |
| **`C-06`** | 精确 `4 MiB` 合法边界 CSV vs 畸形未闭合引号 CSV | 上传恰好 `4,194,300 Bytes` 合法 CSV 与含单侧未闭合引号的 CSV | 前者 `200` 成功导入；后者立即返回 `422 PHG_PRJ_CSV_MALFORMED` 并指出错误行号。 |
| **`C-07`** | SQLite 与 PostgreSQL 双库行为同构回归 | 同一套 `domain/project` 集成测试套件分别挂载 `modernc.org/sqlite` 内存 WAL 库与 PostgreSQL 15 实例跑全量用例 | 排序结果、外键级联删除、乐观锁冲突、JSON 序列化结果 100% 字节级同构通过。 |
| **`C-08`** | 级联删除中间层汇总任务后的依赖边清理与父任务退化 | `P1 -> MidSummary -> Leaf1`，且 `Leaf1 --FS--> ExternalTask`；携带确认令牌删除 `MidSummary` | `MidSummary`、`Leaf1` 及其关联 `phg_dependencies` 级联清除；`P1` 无剩余子任务自动退化为 `is_summary = 0`；`ExternalTask` 自动前移重算无悬空引用。 |

---

## 11. 缺口收口、假设与待定事项（G / Q 追踪表）

### 11.1 已消解的跨文档契约缺口（Gap Closure `G-01 ~ G-05`）

| 编号 | 早期潜在歧义点 | 对齐收口结论 | 关联对齐文档 |
| :---: | :--- | :--- | :---: |
| **`G-01`** | `《03》§5` 将 `phg_calendars`、`phg_dependencies` 归口在 `D03`，但 `《03》§2` 规定 `internal/domain/cpm` 严禁依赖 `database/sql` | **已收口**：两张表的逻辑 Schema 与业务规则在 `D03` 权威定义，物理 SQL 增删改查代码统一放在 `internal/domain/project/repo_*.go` 中与 `phg_tasks` 共享同一数据库事务，保持 `internal/domain/cpm` 100% 纯内存零 I/O。 | `《03》§2/§5`、`D03 §4.1` |
| **`G-02`** | 2,000 任务 + 3,000 依赖若用常规对象数组 JSON，Gzip 约 `115 KB`，超出 `R2` 的 `≤ 35 KB` 红线 | **已收口**：`§4.4` 冻结列式位置元组 + `users` 字符串池驻留 + 锚点相对槽位偏移 + 下标化依赖边协议，2,000 任务 + 3,000 边 Gzip 稳定收敛至 `~26.4 KB`（`≤ 35 KB`）。 | `《02》§1 R2`、`D07` |
| **`G-03`** | 汇总任务若同时允许手工指派负责人，会导致成员负载热力图父子双倍叠加虚高 | **已收口**：`§3.2` 与 `§6.2` 明确规定 `is_summary = 1` 汇总任务强制 `assignee_id = NULL`，负载热力与工时口径 100% 仅由叶任务承载。 | `《02》§2`、`D03 §6.6` |
| **`G-04`** | 基线延期天数若直接用 `(currEndSlot - baseEndSlot)` 相减，会把周末休息槽算成延期天数 | **已收口**：`§6.3` 统一采用 `cal.SignedWorkingSlotsBetween` 前缀和差值计算真实工作半天偏差。 | `D03 §6.2` |
| **`G-05`** | `phg_baselines` 作为快照表是否包含 `updated_at_ms` 公共列 | **已收口**：严格遵守 `《03》§4.2.3`（仅 `phg_audit_logs` 声明免除 `updated_at_ms`），`phg_baselines` 完整保留 `id, tenant_id, created_at_ms, updated_at_ms`，支持重命名基线标题且不修改 `snapshot_json`。 | `《03》§4.2` |

### 11.2 待 M0 POC 验证与后续迭代事项（Open Questions `Q-01 ~ Q-04`）

| 编号 | 待验证命题 / 演进边界 | 当前 v1 冻结策略与 M0 验证计划 | 目标收口阶段 |
| :---: | :--- | :--- | :---: |
| **`Q-01`** | Gzip 压缩级别（`gzip.DefaultCompression (6)` vs `gzip.BestSpeed (1)`）在 2,000 任务快照上的体积与 CPU 折中 | 默认采用 `Level 4`（兼顾 `< 29 KB` 体积与 `< 2.5 ms` 压缩耗时），在 `POC-4` 中输出 Level 1/4/6/9 实测对照表锁死最优档位。 | **M0 (`POC-4`)** |
| **`Q-02`** | 跨项目全局成员负载热力视图（同一工程师同时参与空间内 3 个项目时的合并撞期预警） | v1 开源核心版与免费云优先聚焦单项目内 `ComputeWorkloadHeatmap` 零延迟实时热力；跨项目资源池全局平衡列为 `《02》§7` 企业版（EE）扩展接口预留。 | **v1.2 / EE 扩展** |
| **`Q-03`** | MS Project `.mpp / .xml` 格式导入需求 | `.mpp` 二进制专有格式解析器体积庞大且易引入安全漏洞，v1 统一引导用户在 MS Project / 飞书中一键导出标准 UTF-8 CSV 后通过 `ImportCSVStream` 无损还原 WBS 大纲号与依赖边。 | **v1 明确边界** |
| **`Q-04`** | 单任务多协作者（Co-Assignees）分摊比例需求 | v1 坚持“单叶任务单一第一责任人（DRI，`assignee_id`）+ `allocation_pct`（`10%..200%`）”极简问责模型；多人协作任务推荐拆分为并行的 `SS` 子任务各自指派负责人。 | **v1 冻结设计** |
