# D03 · 工作日历与 CPM 关键路径排期引擎详细设计

| 文档属性 | 内容 |
| :--- | :--- |
| **文档编号** | `PHG-DETAIL-D03` |
| **版本号** | `v1.1.0` |
| **状态** | Gate 2 详细设计基线（R-P2 红队审计闭环冻结版） |
| **归属模块** | `CPM`（`internal/domain/cpm` 纯内存计算内核，零外部 I/O） |
| **归属物理表** | `phg_calendars`、`phg_dependencies`（逻辑契约与 DDL 由本文权威定义；物理 SQL 持久化收口于 `internal/domain/project` 仓储事务中执行，建表迁移拓扑序须保证 `phg_calendars` 先于 `D02` 的 `phg_projects`，确保 `internal/domain/cpm` 保持 **100% 零 SQL、零网络、零系统时钟依赖**） |
| **错误码命名空间** | `PHG_CPM_*` |
| **上游依据** | [02-系统设计.md](../02-系统设计.md) `§1 R1/R2/R3/R6/R8`、`§3.1–§3.2`、`§4`、`§5.1`、`§6 D1/D5`；[03-技术方案.md](../03-技术方案.md) `§2`、`§4.1–§4.5`、`§5`、`§6 POC-2`；[04-开发计划.md](../04-开发计划.md) `§2 M0`、`§3` |
| **关联详细设计** | [D02-项目领域模型与WBS元数据引擎.md](./D02-项目领域模型与WBS元数据引擎.md)、[D04-实时协同房间与零Chrome矢量导出引擎.md](./D04-实时协同房间与零Chrome矢量导出引擎.md)、[D06-Tokeny智能体副驾驶与自托管MCP引擎.md](./D06-Tokeny智能体副驾驶与自托管MCP引擎.md)、[D07-前端四视图工作台与60FPS甘特交互协议.md](./D07-前端四视图工作台与60FPS甘特交互协议.md) |
| **跨文档契约声明** | 本文档权威冻结序格 PhaseGrid 的时间原子公理（`2020-01-01` 纪元半天整数槽位）、`BitsetCalendar` 位图与前缀和编译结构（含 2026–2027 中国国务院法定节假日及调休补班预置规则）、`FS/SS/FF/SF + Lag` 四类依赖槽位转移不等式（含汇总前驱仅限 `FS/FF`、汇总后继仅限 `FS/SS` 的凸合取边界）、`2N` 裂点统一有向图（双端口 `inLS / outLF` 对偶逆推 + 逆向汇点树剥离非空环核提取）、`cancelled` 任务彻底隔离规则与 **8 维零 Key 确定性项目风险审计核（RiskRadar）**。服务端权威落盘、`ProjectRoom` 实时拖拽重算与 AI `Dry-Run` 沙箱推演共享同一纯函数入口。 |

### 版本修订记录

| 版本 | 日期 | 作者 | 修订摘要 |
| :--- | :--- | :--- | :--- |
| `v1.0.0` | 2026-12-06 | 核心领域与排期架构组 | 完成 12 章工业级详细设计：确立半天槽位与工作秩（Working-Rank）对偶代数、`BitsetCalendar` `O(1)/O(log N)` 算法、2026–2027 国务院节假日调休全表、`2N` 裂点图显式/隐式环检测与最短环提取伪代码、完整正逆推 CPM 求解器与 8 维确定性风险雷达规范。 |
| `v1.1.0` | 2026-12-06 | 核心领域与排期架构组 | R-P2 红队外科手术修订：1) 收紧汇总前驱仅允许 `FS/FF`（拒绝非凸析取 `SS/SF` 返回 `PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED`），重构 `2N` 双端口 `inLS/outLF` 精确对偶逆推与祖先出边钳制的 `FreeFloat` 公式；2) 修复裸 `reqStartRank < 0` 下溢与 `totalWork` 上溢校验，`ValidateAndSolve` 显式返回 `(*ScheduleResult, error)`；3) 修复 `dur == 0` 完工驱动型里程碑跨长假跳变倒挂；4) 环提取前增加逆向 `outDeg == 0` 汇点树剥离确保 `cyclePath` 100% 非空；5) 落地 `cancelled` 节点彻底隔离与全子集取消父任务预推导。 |

---

## 1. 范围与职责

### 1.1 分阶段核心职责矩阵

| 研发阶段 | 核心能力单元 | 关键交付职责与量化约束 |
| :---: | :--- | :--- |
| **M0（`POC-2` 硬门禁）** | 半天槽位算术与 `BitsetCalendar` | 实现 `2020-01-01 ~ 2049-12-31`（`21,916` 槽位）纯整数日期映射、位图 `O(1)` 判工作槽、前缀和二分 `O(log N)` 工作半天跳转，预置 2026–2027 中国法定节假日与周末补班规则。 |
| **M0（`POC-2` 硬门禁）** | 统一环路检测与亚毫秒整数 CPM | 实现 `2N` 裂点图（显式依赖 + WBS 父子包络双向约束）Kahn 拓扑排序、BFS 最短环路径提取、`FS/SS/FF/SF + 正负 Lag` 正逆推求解；2,000 任务 + 3,000 边全图重算 **`P99 < 2.0 ms`**。 |
| **M1（领域服务集成）** | 日历管理、依赖 CRUD 与单任务改期 | 通过 `project` 仓储落地 `phg_calendars / phg_dependencies` 持久化，暴露工作日历配置、依赖连线校验与单任务拖拽改期增量重算 REST 接口。 |
| **M1 / M2（智能体检底座）** | 8 维确定性风险审计核（`RiskRadar`） | 零外部 LLM Key、零网络请求完成关键路径瓶颈、里程碑倒挂、拓扑断头、负责人撞期等 8 维确定性扫描并输出 `0..100` 健康分与结构化修复建议，直接支撑 `/risks`、周报导出与 AI 副驾驶上下文。 |

### 1.2 明确的非目标与纯净边界（Non-Goals）

1. **严禁任何 I/O 与非确定性副作用（`《02》§3.2` / `《03》§2`）**：`internal/domain/cpm` 包导入白名单仅限 Go 纯内存标准库（`bits`、`sort`、`slices`、`strings`、`fmt`、`errors`），**CI 静态扫描严禁出现 `database/sql`、`net/http`、`os`、`time.Now`、`math/rand`**（当前评估槽位 `evalSlot` 必须由调用方作为显式整数参数传入，确保历史回放与单测 100% 可复现）。
2. **不做车间有限产能自动推迟（Resource Leveling，归属 `《02》§2` 非目标）**：CPM 引擎严格基于拓扑依赖与工作日历计算理论最早/最晚排期（Infinite-Capacity CPM）；同一负责人并行撞期由 `RiskRadar` 第 4 维与 `D02` 负载热力图非阻塞告警，绝不在后台静默篡改非依赖关联任务的排期槽位。
3. **不做小时/分钟级排班打卡**：最小时间分辨率锁定为 `0.5` 个日历日（AM 上午槽 / PM 下午槽），彻底消灭跨时区夏令时与浮点数累计截断误差。

---

## 2. 需求追踪（Traceability Matrix）

| 上游来源 | 核心架构要求 / 冻结契约条款 | 本文落点章节 |
| :--- | :--- | :--- |
| **`《02》§1 R1` / `《03》§2`** | 纯 Go `CGO_ENABLED=0`；`internal/domain/cpm` 零 I/O 纯函数隔离 | `§1.2` 纯净包导入白名单、`§5.3` 纯值对象出入参接口 |
| **`《02》§1 R2` / `《03》§4.4`** | 松手改期仅增量返回变更任务差量集合 `changedTasks[]` 与 `criticalTaskIds[]` | `§5.2.2` 改期增量响应载荷、`§6.5` 新旧排期差量提取 |
| **`《02》§1 R3` / `§6 D1`** | 半天整数槽位（`1 工作日 = 2 槽`）、`FS/SS/FF/SF` + 正负 `lag_half_days`、中国调休日历、2,000 任务 + 3,000 边重算 `P99 < 2.0 ms`、显式与隐式祖先环 100% 检出 | `§4.3` 2026–2027 调休表、`§6.1–§6.5` 完整数学推导与伪代码、`§9.1` 微秒级耗时拆解 |
| **`《02》§1 R8`** | 无外部 LLM Key 时 100% 本地运行 8 维确定性排期风险审计；AI `L2` 动作先产出 `Dry-Run` 影响面预览 | `§5.2.4` `cpm/recompute?mode=dry_run`、`§6.6` `RiskRadar` 8 维精确判定公式 |
| **`《04》§3` 隐式环防御** | 将“父任务包络 = 所有子任务开始后开始、结束后结束”拆解纳入同一有向图做统一 Kahn 环检测 | `§6.4` `2N` 裂点（`In(i) / Out(i)`）统一有向图与最短环提取算法 |
| **`《03》§4.1–§4.4`** | `cal_` / `dep_` 20 位 Crockford-Base32 ID、双库兼容 DDL、`PHG_CPM_CYCLE_DETECTED` 精确 `cyclePath` 响应结构 | `§4.1` DDL、`§5.2.3` 环路拦截 JSON 示例、`§8.1` 全量错误码表 |

---

## 3. 领域模型与状态机

### 3.1 日历、依赖与内存计算核 ER 模型

```mermaid
erDiagram
    PHG_TENANTS ||--o{ PHG_CALENDARS : "owns (含系统内置模板)"
    PHG_CALENDARS ||--o{ PHG_PROJECTS : "governs (calendar_id)"
    PHG_PROJECTS ||--o{ PHG_DEPENDENCIES : "contains (project_id)"
    PHG_TASKS ||--o{ PHG_DEPENDENCIES : "pred_task_id (前驱)"
    PHG_TASKS ||--o{ PHG_DEPENDENCIES : "succ_task_id (后继)"

    PHG_CALENDARS {
        string id PK "cal_<20_crockford_b32>"
        string tenant_id "tnt_... (内置公共日历为系统租户或各租户克隆)"
        string code "cn-statutory-2026-2027 等"
        string name "日历显示名称"
        string timezone_iana "默认 Asia/Shanghai"
        int workweek_mask "7位星期掩码 bit0=周日..bit6=周六 默认62(周一至五)"
        string overrides_json "节假日off与调休补班work日期数组"
        int is_builtin "0|1 系统内置只读模板标志"
        int is_default "0|1 租户默认新建项目日历"
        bigint version "日历规则版本号(驱动BitsetCalendar内存缓存失效)"
    }

    PHG_DEPENDENCIES {
        string id PK "dep_<20_crockford_b32>"
        string tenant_id "tnt_..."
        string project_id FK "prj_..."
        string pred_task_id FK "前驱任务 tsk_..."
        string succ_task_id FK "后继任务 tsk_..."
        string dep_type "FS|SS|FF|SF"
        int lag_half_days "-1460..+1460 正数为延隔Lag 负数为提前重叠Lead"
    }
```

### 3.2 工作日历编译与演化状态机（Calendar Lifecycle）

```mermaid
stateDiagram-v2
    [*] --> raw_definition : 新建日历或加载内置 JSON
    raw_definition --> compiled_cached : CompileCalendar() 校验每年>=30工作半天通过
    raw_definition --> invalid_rejected : 全年无工作日或日期越界 (PHG_CPM_EMPTY_WORKING_CALENDAR)

    compiled_cached --> bound_to_projects : 被 1..N 个项目引用 (calendar_id)
    bound_to_projects --> recompiled_cascaded : PATCH 更新节假日表 -> version+1 -> 重编译位图 -> 级联重算关联活跃项目
    compiled_cached --> deleted : DELETE (仅当 is_builtin==0 且引用项目数==0)
    bound_to_projects --> delete_blocked : DELETE 拦截 (PHG_CPM_CALENDAR_IN_USE)
```

### 3.3 依赖关系验证生命周期与类型×节点约束矩阵

```mermaid
stateDiagram-v2
    [*] --> candidate_edge : POST/PATCH /dependencies 或 WBS 节点移动
    candidate_edge --> rejected_invalid : 自环 / 跨项目 / 重复边 / 汇总前驱 SS·SF 或汇总后继 FF·SF
    candidate_edge --> unified_graph_check : 注入 2N 裂点拓扑图执行正逆向 Kahn 剥离

    unified_graph_check --> rejected_explicit_cycle : 检出纯依赖边有向环 (EXPLICIT_DEPENDENCY_CYCLE)
    unified_graph_check --> rejected_implicit_cycle : 检出含 WBS 父子包络隐式环 (IMPLICIT_WBS_ANCESTOR_CYCLE)
    unified_graph_check --> solved_and_persisted : DAG 与纪元上下界校验通过 -> 正逆推重算 ES/EF/LS/LF -> 原子落盘 rev+1
```

#### 依赖连线合法性约束矩阵（前驱节点类型 × 后继节点类型 × 依赖类型）

> **凸合取可解性数学准则**：汇总父任务 $P$ 的包络由活跃子任务极值决定：$ES_P = \min_c ES_c$，$EF_P = \max_c EF_c$。
> - 当 $P$ 作为**前驱（`pred`）**时，依赖 $EF_P = \max_c EF_c$ 的 `FS / FF` 等价于凸合取约束（$\forall c,\ EF_c \le \text{bound}$），正逆推严格可解；而依赖 $ES_P = \min_c ES_c$ 的 `SS / SF` 对应“至少存在某一个子任务在阈值前启动”的**非凸析取约束**，会导致逆向关键路径失真，故**物理拒绝汇总前驱使用 `SS / SF`**。
> - 当 $P$ 作为**后继（`succ`）**时，约束 $ES_P = \min_c ES_c \ge \text{bound}$ 的 `FS / SS` 等价于凸合取下传（$\forall c,\ ES_c \ge \text{bound}$）；而约束 $EF_P = \max_c EF_c \ge \text{bound}$ 的 `FF / SF` 同样是非凸析取且破坏包络不变量，故**物理拒绝汇总后继使用 `FF / SF`**。
> - 两准则求交可得：**汇总任务 $\to$ 汇总任务**仅允许标准阶段接续 **`FS`**。此外，当叶任务因挂载首个子任务升格为汇总节点时，同步校验其存量出入边不违反下表约束。

| 前驱节点 (`pred`) | 后继节点 (`succ`) | 允许的 `dep_type` | 拓扑约束语义与拦截规则 | 违规错误码 / `details.reason` |
| :---: | :---: | :---: | :--- | :--- |
| 叶任务 (`is_summary=0`) | 叶任务 (`is_summary=0`) | `FS / SS / FF / SF` | 标准四类依赖 + `lag_half_days ∈ [-1460, +1460]`（前提：不构成有向环且 `pred ≠ succ`） | 自环：`422 PHG_CPM_SELF_DEPENDENCY` |
| 汇总任务 (`is_summary=1`) | 叶任务 (`is_summary=0`) | **仅允许 `FS / FF`** | 基于汇总前驱完工上界 $EF_{\text{pred}} = \max_c EF_c$ 约束后继叶任务；**严禁非凸析取 `SS / SF` 从汇总节点发出**（且 `succ` 不得为 `pred` 子孙） | `SS/SF` 自汇总发出：`422 PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED` (`SS_SF_FROM_SUMMARY_DISALLOWED`)；父指子：`PHG_CPM_CYCLE_DETECTED` |
| 叶任务 (`is_summary=0`) | 汇总任务 (`is_summary=1`) | **仅允许 `FS / SS`** | 推高汇总后继下属**全体活跃子孙叶任务**的最早开始下界；**严禁 `FF / SF` 指向汇总任务** | `FF/SF` 指汇总：`422 PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN` (`FF_SF_TO_SUMMARY_DISALLOWED`) |
| 汇总任务 (`is_summary=1`) | 汇总任务 (`is_summary=1`) | **仅允许 `FS`** | 前驱 `{FS, FF}` 与后继 `{FS, SS}` 的唯一凸交集（即“前一阶段全部完工后启动下一阶段”），两汇总树须互不嵌套且无回环 | `SS/SF` 报 `PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED`；`FF` 报 `PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN` |
| 任意任务 `A` | 同一任务 `B`（已存在 `A -> B`） | 任意 | 同一 `(project_id, pred_task_id, succ_task_id)` 仅允许存在 1 条有向依赖边（修改类型或 Lag 走 `PATCH`） | `409 PHG_CPM_DUPLICATE_DEPENDENCY` |

---

## 4. 数据与存储设计

### 4.1 双库严格兼容物理表 DDL（`phg_calendars` & `phg_dependencies`）

遵循 `《03》§4.2` 与跨文档收口 `G-01`：以下 DDL 与 `D02` 共享同一套数据库迁移管线，由 `internal/domain/project` 仓储读写。**建表迁移拓扑序硬约束**：由于 `D02` 的 `phg_projects.calendar_id` 声明了 `FOREIGN KEY REFERENCES phg_calendars(id) ON DELETE RESTRICT`，而本文件的 `phg_dependencies` 又引用 `phg_projects(id)` 与 `phg_tasks(id)`，数据库迁移序号严格固定为：`0001_auth_foundation.sql`（`D01`）$\to$ **`0002_calendars.sql`（本文表 1：`phg_calendars`）** $\to$ `0003_projects_and_wbs.sql`（`D02`：`phg_projects / phg_milestones / phg_tasks / phg_baselines`）$\to$ **`0004_dependencies.sql`（本文表 2：`phg_dependencies`）**。

```sql
-- ============================================================================
-- 1. 工作日历表 (phg_calendars)
-- workweek_mask: 7-bit 整数，bit0=周日(1), bit1=周一(2), ..., bit5=周五(32), bit6=周六(64)
-- 标准周一至周五双休 = 2 + 4 + 8 + 16 + 32 = 62 (0b0111110)
-- 研发/活动六天制(周六上班) = 62 + 64 = 126 (0b1111110)
-- ============================================================================
CREATE TABLE IF NOT EXISTS phg_calendars (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    code            TEXT    NOT NULL,
    name            TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    timezone_iana   TEXT    NOT NULL DEFAULT 'Asia/Shanghai',
    workweek_mask   INTEGER NOT NULL DEFAULT 62 CHECK (workweek_mask BETWEEN 0 AND 127),
    overrides_json  TEXT    NOT NULL DEFAULT '[]',
    is_builtin      INTEGER NOT NULL DEFAULT 0 CHECK (is_builtin IN (0, 1)),
    is_default      INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    version         BIGINT  NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT uq_phg_calendars_tenant_code UNIQUE (tenant_id, code)
);

CREATE INDEX IF NOT EXISTS idx_phg_calendars_tenant_default
    ON phg_calendars (tenant_id, is_default DESC, created_at_ms ASC);

-- ============================================================================
-- 2. 任务前置依赖边表 (phg_dependencies)
-- ============================================================================
CREATE TABLE IF NOT EXISTS phg_dependencies (
    id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id       TEXT    NOT NULL,
    project_id      TEXT    NOT NULL,
    pred_task_id    TEXT    NOT NULL,
    succ_task_id    TEXT    NOT NULL,
    dep_type        TEXT    NOT NULL DEFAULT 'FS'
                    CHECK (dep_type IN ('FS', 'SS', 'FF', 'SF')),
    lag_half_days   INTEGER NOT NULL DEFAULT 0
                    CHECK (lag_half_days BETWEEN -1460 AND 1460),
    created_at_ms   BIGINT  NOT NULL,
    updated_at_ms   BIGINT  NOT NULL,
    CONSTRAINT fk_phg_deps_project
        FOREIGN KEY (project_id) REFERENCES phg_projects(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_deps_pred
        FOREIGN KEY (pred_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT fk_phg_deps_succ
        FOREIGN KEY (succ_task_id) REFERENCES phg_tasks(id) ON DELETE CASCADE,
    CONSTRAINT chk_phg_deps_no_self_loop
        CHECK (pred_task_id <> succ_task_id),
    CONSTRAINT uq_phg_deps_proj_pair
        UNIQUE (project_id, pred_task_id, succ_task_id)
);

CREATE INDEX IF NOT EXISTS idx_phg_deps_tenant_project
    ON phg_dependencies (tenant_id, project_id);
CREATE INDEX IF NOT EXISTS idx_phg_deps_succ_lookup
    ON phg_dependencies (tenant_id, project_id, succ_task_id);
```

### 4.2 纯内存核心数据结构与字节级内存布局（`internal/domain/cpm`）

为在 2,000 任务 + 3,000 边压测中做到 **零 GC 抖动且 `P99 < 2.0 ms`**，`cpm` 包内部彻底摒弃指针链表与字符串 `map[string]`，全部在扁平连续整数切片（Arena）上运算：

```go
package cpm

const (
    EpochYear    = 2020
    HorizonYears = 30                      // 覆盖 2020-01-01 至 2049-12-31 (共 10,958 自然日)
    MaxDays      = 10958                   // 含 8 个闰年：2020,2024,2028,2032,2036,2040,2044,2048
    MaxSlots     = MaxDays * 2             // 21,916 个半天槽位 (slot 索引 0 .. 21915)
    BitsetWords  = (MaxSlots + 63) / 64    // 343 个 uint64 字 (仅占 2,744 Bytes!)
)

// BitsetCalendar 预编译不可变工作日历结构（按 (calendarID, version) 全局并发安全共享，总内存约 78 KB）
type BitsetCalendar struct {
    ID           string
    Version      int64
    WorkweekMask uint8
    workBits     [BitsetWords]uint64   // 2,744 B: bit=1 表示工作半天槽，bit=0 表示休息半天槽
    prefixSum    [MaxSlots + 1]uint16  // 43,834 B: prefixSum[s] = 区间 [0, s) 内的累计工作半天槽数 (最大值 <= 21916 < 65535)
    workToSlot   []uint16              // ~31,300 B: workToSlot[rank] = 第 rank 个工作半天对应的真实日历槽 slot (O(1) 反查!)
    totalWork    int                   // 全纪元总工作半天数 len(workToSlot)
}

// OverrideRule 单日特殊覆盖规则 (序列化于 overrides_json)
type OverrideRule struct {
    Date  string `json:"date"`  // YYYY-MM-DD (2020-01-01 .. 2049-12-31)
    Mode  string `json:"mode"`  // "off" (全天休) | "work" (全天补班) | "am_work_pm_off" (上午班下午休) | "am_off_pm_work"
    Label string `json:"label"` // 如 "春节放假"、"国庆调休补班"
}
```
> **关键加速洞察**：除了用 `prefixSum` 支持 `O(1)` 区间工作半天计数与 `O(log N)` 任意槽位二分定位外，`BitsetCalendar` 在编译时同步生成紧凑单调表 `workToSlot []uint16`（约 `31 KB`），使排期热循环中最高频的 `SlotAtWorkRank(rank)` 从 `15` 次二分比较进一步降为 **单次数组下标读取 `O(1)`（`< 1 ns`）**！

### 4.3 预置 2026–2027 中国国务院法定节假日与周末调休补班完整规则表

系统默认内置 3 套标准日历模板：
1. **`cn-statutory-2026-2027`（默认推荐）**：周一至周五工作（`workweek_mask = 62`）+ 完整预置 **2026–2027 年中国国务院法定节假日放假（`off`）与周末调休补班（`work`）覆盖表**（管理员亦可在每年底国务院发布新通知后通过 UI/API 一键增补后续年份）；
2. **`standard-5day-intl`**：纯周一至周五双休制（`workweek_mask = 62`，无周末调休补班，适合跨国/开源项目）；
3. **`sprint-6day-cn`**：周一至周六工作制（`workweek_mask = 126`）+ 法定节假日放假（适合硬件打样与会展冲刺项目）。

#### `cn-statutory-2026-2027` 预置覆盖规则全表（精确校验自然星期）

| 年份 & 节日 | 法定放假区间（`mode = "off"`，覆盖原工作日为休息） | 周末调休补班日期（`mode = "work"`，覆盖原周六/周日为上班） | 放假半天槽区间 (`[startSlot, endSlot)`) |
| :--- | :--- | :--- | :---: |
| **2026 元旦** | `2026-01-01`（周四）至 `2026-01-03`（周六），共 3 天 | `2026-01-04`（周日补班，`slots 4390..4392`） | `[4384, 4390)` |
| **2026 春节** | `2026-02-15`（周日·腊月廿八）至 `2026-02-23`（周一·正月初七），共 9 天 | `2026-02-14`（周六补班）、`2026-02-28`（周六补班） | `[4474, 4492)` |
| **2026 清明节** | `2026-04-04`（周六）至 `2026-04-06`（周一），共 3 天 | 无调休补班 | `[4570, 4576)` |
| **2026 劳动节** | `2026-05-01`（周五）至 `2026-05-05`（周二），共 5 天 | `2026-05-09`（周六补班） | `[4624, 4634)` |
| **2026 端午节** | `2026-06-19`（周五·五月初五）至 `2026-06-21`（周日），共 3 天 | 无调休补班 | `[4722, 4728)` |
| **2026 中秋节** | `2026-09-25`（周五·八月十五）至 `2026-09-27`（周日），共 3 天 | 无调休补班 | `[4918, 4924)` |
| **2026 国庆节** | `2026-10-01`（周四）至 `2026-10-07`（周三），共 7 天 | `2026-09-20`（周日补班）、`2026-10-10`（周六补班） | `[4930, 4944)` |
| **2027 元旦** | `2027-01-01`（周五）至 `2027-01-03`（周日），共 3 天 | 无调休补班 | `[5114, 5120)` |
| **2027 春节** | `2027-02-05`（周五·除夕）至 `2027-02-12`（周五·正月初七），共 8 天 | `2027-01-31`（周日补班）、`2027-02-13`（周六补班） | `[5184, 5200)` |
| **2027 清明节** | `2027-04-03`（周六）至 `2027-04-05`（周一），共 3 天 | 无调休补班 | `[5298, 5304)` |
| **2027 劳动节** | `2027-05-01`（周六）至 `2027-05-05`（周三），共 5 天 | `2027-05-08`（周六补班） | `[5354, 5364)` |
| **2027 端午节** | `2027-06-07`（周一）至 `2027-06-09`（周三·五月初五），共 3 天 | `2027-06-05`（周六补班） | `[5428, 5434)` |
| **2027 中秋节** | `2027-09-15`（周三·八月十五）至 `2027-09-17`（周五），共 3 天 | `2027-09-18`（周六补班） | `[5628, 5634)` |
| **2027 国庆节** | `2027-10-01`（周五）至 `2027-10-07`（周四），共 7 天 | `2027-09-26`（周日补班）、`2027-10-09`（周六补班） | `[5660, 5674)` |

> **优先级覆盖铁律**：编译 `BitsetCalendar` 时，先按 `workweek_mask` 铺设底色位图，再按 `overrides_json` 逐日覆盖——因此原为周六/周日的调休补班日（`mode="work"`）两个半天槽位被精确置为 `1`，原为周一至周五的法定假期（`mode="off"`）两个半天槽位被精确清零为 `0`。

---

## 5. 接口与协议设计

### 5.1 REST 端点全量清单

| HTTP 方法 & 路径 | Action / Op 标识 | 最低空间角色 / Scope | 风险等级 | 功能说明 |
| :--- | :--- | :---: | :---: | :--- |
| `GET /api/v1/calendars` | `calendar.list` | 登录用户 / `project:read` | `L0` | 查询当前租户可用工作日历列表（含内置调休日历与自定义日历） |
| `POST /api/v1/calendars` | `calendar.create` | `admin+` / `project:write` | `L1` | 创建自定义工作日历（或克隆内置日历追加企业司庆假/封网日） |
| `PATCH /api/v1/calendars/:calendarId` | `calendar.update` | `admin+` / `project:write` | `L1` | 修改星期掩码或节假日覆盖表，自动重编译位图并级联重算关联活跃项目 |
| `DELETE /api/v1/calendars/:calendarId` | `calendar.delete` | `admin+` / `project:write` | `L1` | 删除未被任何项目引用且非系统内置的自定义日历 |
| `POST /api/v1/projects/:projectId/tasks/:taskId/reschedule` | `task.reschedule` | `member+` / `task:write` | `L1` | 拖拽任务条改期或拉伸工期，执行全图 CPM 权威重算并返回增量变更集 |
| `POST /api/v1/projects/:projectId/dependencies` | `dependency.link` | `member+` / `task:write` | `L1` | 新建任务间依赖边（入库前执行 `2N` 统一图显式/隐式环拦截与 CPM 重算） |
| `PATCH /api/v1/projects/:projectId/dependencies/:depId` | `dependency.update` | `member+` / `task:write` | `L1` | 修改依赖边类型（`FS/SS/FF/SF`）或 `lagHalfDays` 并触发重算 |
| `DELETE /api/v1/projects/:projectId/dependencies/:depId` | `dependency.unlink` | `member+` / `task:write` | `L1` | 删除依赖边并执行 CPM 重算（下游受约束任务自动紧凑前移或保持 `SNET` 锚点） |
| `POST /api/v1/projects/:projectId/cpm/recompute` | `cpm.recompute` | `member+` (`commit`) / `viewer+` (`dry_run`) | `L1 / L0` | 手动触发全图权威重算，或传入假设变更执行零副作用 `Dry-Run` 排期推演 |
| `GET /api/v1/projects/:projectId/risks` | `cpm.audit_risks` | `viewer+` / `project:read` | `L0` | 运行零 Key 8 维确定性排期风险雷达审计，返回健康得分与逐条风险诊断 |

### 5.2 核心接口精确请求与响应载荷示例

#### 5.2.1 创建/定制企业工作日历 `POST /api/v1/calendars`

**Request**：
```json
{
  "code": "corp-rd-2026",
  "name": "研发中心2026日历（含司庆半天假）",
  "baseCalendarId": "cal_01j9x8k7c0d2e4f6g8h0",
  "workweekMask": 62,
  "extraOverrides": [
    {"date": "2026-08-18", "mode": "am_work_pm_off", "label": "司庆十周年下午放假"}
  ],
  "setAsDefault": false
}
```

**Response（HTTP `201 Created`）**：
```json
{
  "ok": true,
  "requestId": "req_3d91a044e8b2c715",
  "data": {
    "calendar": {
      "id": "cal_01j9x8n1f2g4h6j8k0m2",
      "code": "corp-rd-2026",
      "name": "研发中心2026日历（含司庆半天假）",
      "timezone": "Asia/Shanghai",
      "workweekMask": 62,
      "overrideCount": 59,
      "isBuiltin": false,
      "isDefault": false,
      "version": 1
    }
  }
}
```

#### 5.2.2 单任务拖拽改期与增量级联重算 `POST /api/v1/projects/:projectId/tasks/:taskId/reschedule`

**Request**（将叶任务手工拖至 `2026-09-29 AM` 槽 `4926` 并调整工期为 `8` 个工作半天 = 4 工作日，自动横跨 10 月 1 日–7 日国庆长假与 10 月 10 日周六补班！）：
```json
{
  "baseRev": 13,
  "constraintStartSlot": 4926,
  "durationHalfDays": 8
}
```

**Response（HTTP `200 OK`）**：
```json
{
  "ok": true,
  "requestId": "req_6e20b519c3d8f104",
  "data": {
    "newRev": 14,
    "projectStartSlot": 4924,
    "projectEndSlot": 4956,
    "healthStatus": "at_risk",
    "healthScore": 72,
    "changedTasks": [
      {
        "id": "tsk_01j9x8m0y6z8a0b2c4d6",
        "constraintStartSlot": 4926,
        "startSlot": 4926,
        "endSlot": 4948,
        "lsSlot": 4926,
        "lfSlot": 4948,
        "durationHalfDays": 8,
        "totalFloatHalfDays": 0,
        "freeFloatHalfDays": 0,
        "isCritical": 1
      },
      {
        "id": "tsk_01j9x8m1e8f0g2h4j6k8",
        "constraintStartSlot": -1,
        "startSlot": 4948,
        "endSlot": 4956,
        "lsSlot": 4948,
        "lfSlot": 4956,
        "durationHalfDays": 8,
        "totalFloatHalfDays": 0,
        "freeFloatHalfDays": 0,
        "isCritical": 1
      },
      {
        "id": "tsk_01j9x8k9r4s6t8v0w2x4",
        "constraintStartSlot": -1,
        "startSlot": 4926,
        "endSlot": 4956,
        "lsSlot": 4926,
        "lfSlot": 4956,
        "durationHalfDays": 16,
        "totalFloatHalfDays": 0,
        "freeFloatHalfDays": 0,
        "isCritical": 1
      }
    ],
    "criticalTaskIds": [
      "tsk_01j9x8k9r4s6t8v0w2x4",
      "tsk_01j9x8m0y6z8a0b2c4d6",
      "tsk_01j9x8m1e8f0g2h4j6k8"
    ]
  }
}
```
> **跨国庆调休槽位精确验证**：`4926..4930` 为 `09-29, 09-30`（4 个工作半天），`4930..4944` 为 `10-01..10-07` 国庆 7 天假（`0` 个工作半天），`4944..4948` 为 `10-08, 10-09`（4 个工作半天），累计恰好 `8` 个工作半天在 `4948` 结束；后继任务从 `4948`（即 **`2026-10-10` 周六调休补班日上午 AM**！）无缝接续启动！

#### 5.2.3 新建依赖触发隐式祖先环拦截 `POST /api/v1/projects/:projectId/dependencies`

**Request**（尝试从外部任务 `tsk_X` 连一条 `FS` 边回到 `tsk_A.1` 的汇总父阶段 `tsk_A`，而此前已有 `tsk_A.1 -> tsk_X`）：
```json
{
  "baseRev": 14,
  "predTaskId": "tsk_01j9x8p2q4r6s8t0v2w4",
  "succTaskId": "tsk_01j9x8k9r4s6t8v0w2x4",
  "depType": "FS",
  "lagHalfDays": 0
}
```

**Error Response（HTTP `422 Unprocessable Entity`，严格对齐 `《03》§4.4.2`）**：
```json
{
  "ok": false,
  "requestId": "req_9f81c204a1b3e710",
  "error": {
    "code": "PHG_CPM_CYCLE_DETECTED",
    "message": "添加该依赖将与 WBS 父子层级包络形成循环依赖环路",
    "retryable": false,
    "details": {
      "reason": "IMPLICIT_WBS_ANCESTOR_CYCLE",
      "cyclePath": [
        "tsk_01j9x8k9r4s6t8v0w2x4",
        "tsk_01j9x8m0y6z8a0b2c4d6",
        "tsk_01j9x8p2q4r6s8t0v2w4",
        "tsk_01j9x8k9r4s6t8v0w2x4"
      ]
    }
  }
}
```

#### 5.2.4 8 维确定性风险雷达审计 `GET /api/v1/projects/:projectId/risks?evalSlot=4928`

**Response（HTTP `200 OK`）**：
```json
{
  "ok": true,
  "requestId": "req_1c58d723a9e0b412",
  "data": {
    "projectId": "prj_01j9x8k6w8x0y2z4a6b8",
    "evaluatedRev": 14,
    "evalSlot": 4928,
    "healthScore": 64,
    "healthStatus": "at_risk",
    "dimensionCounts": {
      "critical": 1,
      "high": 2,
      "medium": 1,
      "low": 0
    },
    "risks": [
      {
        "ruleCode": "RISK_MILESTONE_INVERSION",
        "dimension": 2,
        "severity": "critical",
        "title": "里程碑「M1 差距评估与加固方案冻结」预计延期 2.0 个工作日",
        "targetIds": ["mls_01j9x8k8j2k4m6n8p0q2", "tsk_01j9x8m1e8f0g2h4j6k8"],
        "metrics": {
          "targetSlot": 4952,
          "predictedSlot": 4956,
          "slipWorkingHalfDays": 4
        },
        "recommendation": "建议压缩关键路径任务「全量漏洞扫描与高危基线核查」工期，或将该任务部分前置工作改为 SS+2 并行推进。"
      },
      {
        "ruleCode": "RISK_ASSIGNEE_COLLISION",
        "dimension": 4,
        "severity": "high",
        "title": "负责人「苏婉」在关键路径任务上存在连续 2.0 个工作日 200% 超载撞期",
        "targetIds": ["usr_01j9x8k5p7q9r1s3t5v7", "tsk_01j9x8m1e8f0g2h4j6k8", "tsk_01j9x8m9a2b4c6d8e0f2"],
        "metrics": {
          "fromSlot": 4948,
          "toSlot": 4952,
          "peakLoadPct": 200,
          "touchesCriticalPath": 1
        },
        "recommendation": "建议将非关键并行任务转交其他成员，或在两项任务间补充 FS 串行依赖以反映真实执行顺序。"
      }
    ]
  }
}
```

### 5.3 纯计算核 Go API 签名与事件清单

```go
package cpm

// SolverError 结构化确定性排期错误（实现标准 error 接口，覆盖环路、汇总依赖违例与纪元上下界越界）
type SolverError struct {
    Code      string   // 如 "PHG_CPM_CYCLE_DETECTED", "PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED", "PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW", "PHG_CPM_HORIZON_OVERFLOW"
    Reason    string   // 对应 details.reason 枚举值
    CyclePath []string // 仅当 Code == "PHG_CPM_CYCLE_DETECTED" 时非空（保证 >= 2 个节点构成闭环）
}

func (e *SolverError) Error() string { return e.Code + ": " + e.Reason }

// 1. 日历编译与半天槽算术（100% 纯函数）
func CivilToSlot(year, month, day int, isPM bool) (int, error)
func SlotToCivil(slot int) (year, month, day int, isPM bool)
func CompileCalendar(cfg CalendarConfig) (*BitsetCalendar, error)

// 2. 统一环路校验、纪元边界守卫与正逆推关键路径求解（100% 纯函数，零 I/O，绝不吞错或越界 panic）
func ValidateAndSolve(input SolverInput) (*ScheduleResult, error)

// 3. 零 Key 8 维确定性项目风险审计（100% 纯函数，显式传入 evalSlot）
func AuditProjectRisks(input RiskAuditInput) RiskAuditReport
```

- **发出的领域事件（由 `project` 协调层在落盘后投递）**：
  - `phg.project.rescheduled`（`@sync` 房间内增量广播 + `@async` 触发里程碑偏差复核）：携带 `projectId, newRev, projectEndSlot, criticalTaskCount`；
  - `phg.calendar.updated`（`@async`）：携带 `calendarId, newVersion, recomputedProjectCount`；
  - `phg.dependency.linked` / `phg.dependency.unlinked`（`@async`）。

---

## 6. 核心流程与算法

### 6.1 半天整数槽位（`half_day_slot`）纪元映射数学定义

#### 6.1.1 时间公理与区间代数
1. **基准纪元（Epoch）**：定于公历 `2020-01-01`（星期三），记其自然日序号 $\text{dayIdx}(2020\text{-}01\text{-}01) = 0$。
2. **半天槽位映射**：每个公历自然日切分为两个离散原子槽位：上午槽 $\text{half} = 0$（`AM`）与下午槽 $\text{half} = 1$（`PM`）：
   $$
   \text{slot}(y, m, d, \text{half}) = 2 \cdot \text{dayIdx}(y, m, d) + \text{half}, \quad \text{half} \in \{0, 1\}
   $$
   反演公式（整除与模 2）：
   $$
   \text{dayIdx} = \lfloor \text{slot} / 2 \rfloor = \text{slot} \gg 1, \quad \text{half} = \text{slot} \bmod 2 = \text{slot} \ \& \ 1
   $$
3. **星期几 `O(1)` 判定**：因 `2020-01-01`（`dayIdx = 0`）为周三（记周日 `= 0`，周一 `= 1`，…，周六 `= 6`），故任意 `dayIdx` 的星期索引为：
   $$
   \text{weekday}(\text{dayIdx}) = (\text{dayIdx} + 3) \bmod 7
   $$
4. **左闭右开区间约定 `[start_slot, end_slot)`**：
   - 一个占据 `2026-01-05 AM`（`slot = 4392`）共 `1` 个工作半天的任务，其排期区间为 `[4392, 4393)`，即 `start_slot = 4392, end_slot = 4393`。
   - `duration_half_days == 0` 的零工期里程碑检查点任务，其区间为退化空集 `[s, s)`，即 `end_slot = start_slot = s`。

#### 6.1.2 零 `time.LoadLocation` 纯整数公历双向转换（Howard Hinnant 算法）

```go
const epochDays1970To2020 = 18262 // 1970-01-01 至 2020-01-01 精确相隔 18,262 天

// CivilToDayIdx 使用纯整数公历算法将 (year, month, day) 转换为相对 2020-01-01 的天数索引
func CivilToDayIdx(y, m, d int) (int, error) {
    if y < 2020 || y > 2049 || m < 1 || m > 12 || d < 1 || d > daysInMonth(y, m) {
        return 0, ErrDateOutOfHorizon
    }
    yr := y
    if m <= 2 {
        yr--
    }
    era := yr / 400
    yoe := yr - era*400                                     // [0, 399]
    mp := m + 9
    if m > 2 {
        mp = m - 3
    }
    doy := (153*mp+2)/5 + d - 1                             // [0, 365]
    doe := yoe*365 + yoe/4 - yoe/100 + doy                  // [0, 146096]
    daysSince1970 := era*146097 + doe - 719468
    return daysSince1970 - epochDays1970To2020, nil
}
```

### 6.2 `BitsetCalendar` 位图编译、`O(1)` 判定与工作秩（Working-Rank）映射

#### 6.2.1 编译与安全性校验伪代码

```go
func CompileCalendar(cfg CalendarConfig) (*BitsetCalendar, error) {
    cal := &BitsetCalendar{ID: cfg.ID, Version: cfg.Version, WorkweekMask: cfg.WorkweekMask}

    // Step 1: 按 7 位星期掩码初始化 30 年底色位图
    for day := 0; day < MaxDays; day++ {
        wd := (day + 3) % 7 // 0=Sun .. 6=Sat
        if (cfg.WorkweekMask & (1 << wd)) != 0 {
            cal.setSlot(day*2, true)
            cal.setSlot(day*2+1, true)
        }
    }

    // Step 2: 应用法定放假与周末调休补班覆盖表
    for _, ov := range cfg.Overrides {
        dayIdx, err := parseISODateToDayIdx(ov.Date)
        if err != nil {
            return nil, err
        }
        switch ov.Mode {
        case "off":
            cal.setSlot(dayIdx*2, false)
            cal.setSlot(dayIdx*2+1, false)
        case "work":
            cal.setSlot(dayIdx*2, true)
            cal.setSlot(dayIdx*2+1, true)
        case "am_work_pm_off":
            cal.setSlot(dayIdx*2, true)
            cal.setSlot(dayIdx*2+1, false)
        case "am_off_pm_work":
            cal.setSlot(dayIdx*2, false)
            cal.setSlot(dayIdx*2+1, true)
        default:
            return nil, ErrInvalidOverrideMode
        }
    }

    // Step 3: 构建单调前缀和数组 prefixSum 与正向工作秩映射表 workToSlot
    workToSlot := make([]uint16, 0, 16000)
    sum := uint16(0)
    for s := 0; s < MaxSlots; s++ {
        cal.prefixSum[s] = sum
        if cal.IsWorkingSlot(s) {
            workToSlot = append(workToSlot, uint16(s))
            sum++
        }
    }
    cal.prefixSum[MaxSlots] = sum
    cal.workToSlot = workToSlot
    cal.totalWork = int(sum)

    // Step 4: 防死循环硬守卫 —— 任意连续 730 槽 (365 天) 至少包含 30 个工作半天！
    for s := 0; s+730 <= MaxSlots; s += 365 {
        if int(cal.prefixSum[s+730])-int(cal.prefixSum[s]) < 30 {
            return nil, ErrEmptyWorkingCalendar
        }
    }
    return cal, nil
}
```

#### 6.2.2 `O(1)` 判定、`O(1)` 下一工作槽与 `O(log N) / O(1)` 工作半天加减原语

```go
// IsWorkingSlot O(1) 寄存器位测试判定半天槽是否为工作时间
func (c *BitsetCalendar) IsWorkingSlot(slot int) bool {
    if uint(slot) >= MaxSlots {
        return false
    }
    return (c.workBits[slot>>6]>>(uint(slot)&63))&1 == 1
}

// WorkingSlotsBetween O(1) 计算左闭右开区间 [startSlot, endSlot) 内的工作半天数
func (c *BitsetCalendar) WorkingSlotsBetween(startSlot, endSlot int) int {
    s := clamp(startSlot, 0, MaxSlots)
    e := clamp(endSlot, s, MaxSlots)
    return int(c.prefixSum[e]) - int(c.prefixSum[s])
}

// NextWorkingSlot O(1) 利用硬件指令 TZCNT 查找 >= slot 的首个工作半天槽
func (c *BitsetCalendar) NextWorkingSlot(slot int) (int, error) {
    if slot < 0 {
        slot = 0
    }
    if slot >= MaxSlots {
        return 0, ErrHorizonOverflow
    }
    wIdx := slot >> 6
    mask := c.workBits[wIdx] & (^uint64(0) << (uint(slot) & 63))
    for {
        if mask != 0 {
            res := (wIdx << 6) + bits.TrailingZeros64(mask)
            if res >= MaxSlots {
                return 0, ErrHorizonOverflow
            }
            return res, nil
        }
        wIdx++
        if wIdx >= BitsetWords {
            return 0, ErrHorizonOverflow
        }
        mask = c.workBits[wIdx]
    }
}

// AddWorkingHalfDays 支持对任意日历槽加减正负 delta 个工作半天：
// 原理：通过 prefixSum 将日历槽投射到连续工作秩 rank = prefixSum[slot]，加减 delta 后：
// 若通过二分查找 prefixSum 则为严格 O(log MaxSlots) <= 15 次比较；配合 workToSlot 索引直达 O(1)！
func (c *BitsetCalendar) AddWorkingHalfDays(slot int, delta int) (int, error) {
    normSlot, err := c.NextWorkingSlot(slot)
    if err != nil {
        return 0, err
    }
    targetRank := int(c.prefixSum[normSlot]) + delta
    if targetRank < 0 || targetRank >= c.totalWork {
        return 0, ErrHorizonOverflow
    }
    // 等价于二分查找 upper_bound(c.prefixSum[:], targetRank) - 1：
    return int(c.workToSlot[targetRank]), nil
}

// FinishSlotFromStartRank 给定起始工作秩 startRank 与正工期 durHalfDays (>= 1)，返回左闭右开结束槽 end_slot
// 关键性质：精确落在第 (startRank + dur - 1) 个工作半天槽的右边界 (+1)，绝不把尾随周末或长假吞入任务条！
func (c *BitsetCalendar) FinishSlotFromStartRank(startRank int, durHalfDays int) (int, error) {
    if durHalfDays <= 0 {
        return c.ZeroDurSlotFromRank(startRank, false)
    }
    if startRank < 0 || startRank+durHalfDays > c.totalWork {
        return 0, ErrHorizonOverflow
    }
    lastWorkRank := startRank + durHalfDays - 1
    return int(c.workToSlot[lastWorkRank]) + 1, nil
}

// ZeroDurSlotFromRank 将零工期里程碑检查点任务 (effDur == 0) 的工作秩还原为精确日历槽 [s, s)：
// 1) 当 finishAnchored == true 且 rank > 0（由前序完工边界经 FS(0)/FF(0) 紧邻驱动）或 rank == c.totalWork 时，
//    精确锚定在第 (rank - 1) 个工作槽的紧邻完工右边界 workToSlot[rank-1] + 1，绝不平白跳过春节/国庆长假造成里程碑伪倒挂，
//    亦绝不越界访问 workToSlot[c.totalWork]；
// 2) 当 finishAnchored == false（起始驱动型检查点，此时必有 rank < c.totalWork）时，落在第 rank 个工作槽起点 workToSlot[rank]。
// 恒等式保障：两种分支均严格满足 c.prefixSum[s] == rank！
func (c *BitsetCalendar) ZeroDurSlotFromRank(rank int, finishAnchored bool) (int, error) {
    if rank < 0 || rank > c.totalWork {
        return 0, ErrHorizonOverflow
    }
    if finishAnchored && rank > 0 {
        return int(c.workToSlot[rank-1]) + 1, nil
    }
    if rank >= c.totalWork {
        return 0, ErrHorizonOverflow
    }
    return int(c.workToSlot[rank]), nil
}
```

### 6.3 `FS / SS / FF / SF` 四种依赖 + 正负 `lag_half_days` 精确转移不等式推导

#### 6.3.1 工作秩空间（Working-Rank Space）精确对偶定理
若直接在自然日历槽上做加减，任务在周五下午结束再经过双休日时，正推 `EF` 与逆推 `LF` 极易产生 4 个休息槽的非对称漂移（导致关键路径任务被误算为拥有 2 天伪浮动时间）。

为此，本引擎建立**工作秩同构映射**：对任意活跃叶任务 $i$（工期 $d_i \ge 0$ 个工作半天），令其**最早开始工作秩**为 $S_i = \text{prefixSum}[ES_i]$，则其**最早完成工作秩**恒为：
$$
F_i = S_i + d_i = \text{prefixSum}[EF_i]
$$
同理，令其**最晚开始工作秩**为 $\hat{S}_i = \text{prefixSum}[LS_i]$，**最晚完成工作秩**为 $\hat{F}_i = \hat{S}_i + d_i = \text{prefixSum}[LF_i]$。对活跃汇总父任务 $P$，显式区分入端口最晚开始秩 $\text{inLS}[P] = \min_{c \in \text{ActChild}(P)} \text{inLS}[c]$ 与出端口最晚完成秩 $\text{outLF}[P]$（下传约束 $\text{outLF}[c] \le \text{outLF}[P]$）。

对于任意两端均为活跃任务的有向依赖边 $e = (u \to v, \text{type} \in \{\text{FS}, \text{SS}, \text{FF}, \text{SF}\}, L = \text{lag\_half\_days} \in \mathbb{Z})$（受 `§3.3` 约束：$u$ 为汇总时仅 `FS/FF`，$v$ 为汇总时仅 `FS/SS`）：

| 依赖类型 | 业务物理含义 | 工作秩原始不等式 | 统一差分约束（叶对叶） | 正推转移下界（先检裸值 $<0$ 下溢） | 双端口逆推转移上界 $\text{outLF}[u] \le \dots$ |
| :---: | :--- | :---: | :---: | :---: | :---: |
| **`FS`**<br>（完成-开始） | $u$ 完工后经过 $L$ 个工作半天，$v$ 方可开始（$L < 0$ 表示提前 $|L|$ 个工作半天重叠启动） | $S_v \ge F_u + L$ | $\Delta = d_u + L$ | $\text{req} = F_u + L$ | $\text{outLF}[u] \le \text{inLS}[v] - L$ |
| **`SS`**<br>（开始-开始，仅叶前驱） | 叶任务 $u$ 开始后经过 $L$ 个工作半天，$v$ 方可开始 | $S_v \ge S_u + L$ | $\Delta = L$ | $\text{req} = S_u + L$ | $\text{outLF}[u] \le \text{inLS}[v] - L + d_u$ |
| **`FF`**<br>（完成-完成，仅叶后继） | $u$ 完工后经过 $L$ 个工作半天，叶任务 $v$ 方可完工 | $F_v \ge F_u + L$ | $\Delta = d_u - d_v + L$ | $\text{req} = F_u + L - d_v$ | $\text{outLF}[u] \le \text{outLF}[v] - L$ |
| **`SF`**<br>（开始-完成，仅叶对叶） | 叶任务 $u$ 开始后经过 $L$ 个工作半天，叶任务 $v$ 方可完工 | $F_v \ge S_u + L$ | $\Delta = -d_v + L$ | $\text{req} = S_u + L - d_v$ | $\text{outLF}[u] \le \text{outLF}[v] - L + d_u$ |

#### 6.3.2 零伪浮动恒等式、跨长假零工期锚定与祖先钳制 `FreeFloat` 证明
由上表正逆推完全对称的双端口不等式，严格满足以下三条核心定理：
1. **日历槽精确还原与 `dur == 0` 跨长假防倒挂**：
   - 当叶任务 $d_i \ge 1$ 时（校验 $S_i + d_i \le W_{\text{total}}$）：
     $$
     ES_i = \text{workToSlot}[S_i], \quad EF_i = \text{workToSlot}[S_i + d_i - 1] + 1, \quad LS_i = \text{workToSlot}[\hat{S}_i], \quad LF_i = \text{workToSlot}[\hat{S}_i + d_i - 1] + 1
     $$
   - 当叶任务 $d_i = 0$（零工期里程碑检查点）时：若其最早秩 $S_i > 0$ 由前序紧邻完工边界经 `FS(0)` 或 `FF(0)` 驱动（记 $\text{finishAnchored}_i = \text{true}$），则紧贴前序末个工作槽右边界还原，绝不跨越春节/国庆长假平白跳至节后首个工作槽：
     $$
     ES_i = EF_i = \begin{cases} \text{workToSlot}[S_i - 1] + 1, & \text{finishAnchored}_i \land S_i > 0 \\ \text{workToSlot}[S_i], & \neg\text{finishAnchored}_i \ (S_i < W_{\text{total}}) \end{cases}
     $$
     逆推还原同理（当 $(\text{finishAnchored}_i \land \hat{S}_i > 0) \lor \hat{S}_i = W_{\text{total}}$ 时取 $\text{workToSlot}[\hat{S}_i - 1] + 1$，否则取 $\text{workToSlot}[\hat{S}_i]$），既彻底杜绝访问 `workToSlot[totalWork]` 越界，又保证关键零工期节点恒有 $ES_i = EF_i = LS_i = LF_i$。
2. **叶任务总浮动恒等式**：
   $$
   \text{TotalFloat}(i) = \hat{S}_i - S_i \equiv \hat{F}_i - F_i \equiv \text{prefixSum}[LS_i] - \text{prefixSum}[ES_i] \equiv \text{prefixSum}[LF_i] - \text{prefixSum}[EF_i] \ge 0
   $$
3. **祖先出边联合钳制的叶任务自由浮动（`FreeFloat`）精确公式**：
   叶任务 $u$ 在不推迟任何紧后任务最早开始（或最早完成）及项目总完工秩 $R_{\text{projectFinish}}$ 的前提下，不仅受 $u$ **自身直接出边** $\text{OutDeps}(u)$ 约束，还同时受 $u$ **所有祖先汇总节点** $A \in \text{Ancestors}(u)$ 上的阶段级出边 $\text{OutDeps}(A)$（仅含 `FS / FF`）约束！定义祖先阶段早开完工帽：
   $$
   \text{ancFinishCap}(u) = \min\left( R_{\text{projectFinish}},\ \min_{A \in \text{Ancestors}(u)}\ \min_{e=(A \to v) \in \text{OutDeps}_{\text{act}}(A)} \text{earlyCap}(e) \right), \quad \text{earlyCap}(A \to v) = \begin{cases} S_v - L, & \text{FS} \\ F_v - L, & \text{FF} \end{cases}
   $$
   则活跃叶任务 $u$ 的自由浮动定义为：
   $$
   \text{FreeFloat}(u) = \min\left(\ \text{ancFinishCap}(u) - F_u,\ \min_{e=(u \to v) \in \text{OutDeps}_{\text{act}}(u)} \text{directSlack}(u, e)\ \right)
   $$
   其中 $\text{directSlack}(u, e)$ 对 `FS / SS / FF / SF` 分别为 $S_v - F_u - L$、$S_v - S_u - L$、$F_v - F_u - L$、$F_v - S_u - L$（当 $v$ 为汇总节点时 $S_v = \text{esRank}[v] = \min_{c \in \text{Leaves}(v)} S_c$）。
   - **严格上下界证明（$0 \le \text{FreeFloat}(u) \le \text{TotalFloat}(u)$）**：正向传递保证了集合内每一项早开余量均 $\ge 0$；逆向传递中 $\hat{F}_u = \text{outLF}[u]$ 恰在**完全相同的约束指标集**（项目终点 $\cup$ $u$ 直接出边 $\cup$ 全部祖先 $A$ 出边下传 $\text{outLF}[A]$）上取最小值，且对每个后继恒有 $S_v \le \text{inLS}[v]$、$F_v \le \text{outLF}[v]$，故最小值逐项保序，严格保证 **`0 <= FreeFloat(u) <= TotalFloat(u)` 100% 恒成立**！
   - **汇总任务派生浮动与关键标记**：对活跃汇总节点 $P$，自底向上聚合活跃子任务 $\text{LS}_P = \min_c \text{LS}_c$、$\text{LF}_P = \max_c \text{LF}_c$、$\text{TotalFloat}(P) = \min_c \text{TotalFloat}(c)$、$\text{FreeFloat}(P) = \min_c \text{FreeFloat}(c)$，且 $\text{is\_critical}(P) = (\text{TotalFloat}(P) == 0)$；对 `cancelled` 节点强制置 $\text{TotalFloat} = \text{FreeFloat} = 0$ 且 $\text{is\_critical} = 0$。

### 6.4 显式有向环 + WBS 父子祖先隐式依赖环统一图建模与最短环提取

#### 6.4.1 为什么朴素单节点图无法同时表达父子双向包络？
若将每个任务仅建模为 1 个图顶点，而汇总父任务 $P$ 与子任务 $C$ 既要表达“外部指向 $P$ 的约束下传给 $C$（$P \to C$）”，又要表达“$P$ 的完工包络汇总自 $C$（$C \to P$）”，单节点图会立刻产生 $P \leftrightarrow C$ 伪二元死循环。

#### 6.4.2 `2N` 裂点有向图（Split `In / Out` Graph）精确构造法则
对项目中 $N$ 个任务（下标 $i \in [0, N-1]$），构造包含 $2N$ 个顶点的扁平有向图 $G = (V, E)$，其中每个任务 $i$ 裂变为两个因果端口顶点：
- **入向约束汇聚点 $\text{In}(i) = 2i$**；
- **出向排期就绪点 $\text{Out}(i) = 2i + 1$**。

向 $G$ 中注入以下且仅以下 **4 类有向边**：
1. **叶任务内部执行边**：若任务 $L$ 无子任务（叶任务），添加有向边 $\text{In}(L) \to \text{Out}(L)$；
2. **WBS 父子顶层约束下传边（结构边）**：对每对直接父子 $(P, C)$，添加有向边 $\text{In}(P) \to \text{In}(C)$；
3. **WBS 子父包络汇聚上卷边（结构边）**：对每对直接父子 $(P, C)$，添加有向边 $\text{Out}(C) \to \text{Out}(P)$；
4. **用户显式依赖边**：对每条依赖边 $e = (u \to v)$，添加有向边 $\text{Out}(u) \to \text{In}(v)$（注意：汇总任务**不**添加直接的 $\text{In}(P) \to \text{Out}(P)$ 边，其因果通路必然穿过子孙叶任务 $\text{In}(P) \to \text{In}(C) \to \dots \to \text{Out}(C) \to \text{Out}(P)$）。

```mermaid
flowchart LR
    subgraph PhaseA["汇总阶段 A (Summary)"]
        InA["In(A)"] --> InA1["In(A.1)"]
        InA --> InA2["In(A.2)"]
        InA1 --> OutA1["Out(A.1)"]
        InA2 --> OutA2["Out(A.2)"]
        OutA1 --> OutA["Out(A)"]
        OutA2 --> OutA
    end
    OutA1 -->|"合法兄弟依赖"| InA2
    OutA -->|"合法跨阶段依赖"| InX["In(Task X)"]
    InX --> OutX["Out(Task X)"]
    OutX -.->|"非法连回祖先 A -> 形成红虚线闭环!"| InA
```

**完备性定理**：
- 任意无环 WBS 树叠加合法兄弟依赖（`A.1 -> A.2`）与跨阶段汇总依赖（`Phase A -> Phase B`）在 $G$ 中恒为严格有向无环图（DAG），且 $G$ 的任意拓扑序天然给出了**叶任务正推与汇总任务包络交错求值的精确单趟顺序**！
- 任意显式依赖环（`X -> Y -> X`）、直接父子倒挂（`A -> A.1` 或 `A.1 -> A`）及任意多跳跨分支隐式祖先环（`A -> X -> A.1` 或 `A.1 -> X -> A`）在 $G$ 中 **100% 形成有向强连通闭环**！

#### 6.4.3 正逆向 Kahn `O(V + E)` 汇点剥离 + BFS 最短非空环路径提取伪代码

```go
type edgeKind uint8
const (
    edgeInternalLeaf edgeKind = iota
    edgeWBSDown               // In(P) -> In(C)
    edgeWBSUp                 // Out(C) -> Out(P)
    edgeExplicitDep           // Out(u) -> In(v)
)

// BuildAndToposort 构造 2N 裂点图并执行正向 Kahn 剥离；若有环则继续执行逆向 outDeg==0 汇点树剥离并提取最短非空环
func BuildAndToposort(tasks []TaskNodeInput, isSummary []bool, deps []DependencyEdgeInput) ([]int32, *SolverError) {
    n := len(tasks)
    vCount := 2 * n
    adj := make([][]adjEdge, vCount)
    inDeg := make([]int32, vCount)

    addEdge := func(from, to int, kind edgeKind) {
        adj[from] = append(adj[from], adjEdge{to: int32(to), kind: kind})
        inDeg[to]++
    }

    // 1. 注入 WBS 结构边与叶节点内部边
    for i := 0; i < n; i++ {
        if !isSummary[i] {
            addEdge(2*i, 2*i+1, edgeInternalLeaf)
        }
        if pIdx := tasks[i].ParentIdx; pIdx >= 0 {
            addEdge(2*pIdx, 2*i, edgeWBSDown)   // In(Parent) -> In(Child)
            addEdge(2*i+1, 2*pIdx+1, edgeWBSUp) // Out(Child) -> Out(Parent)
        }
    }
    // 2. 注入显式依赖边 Out(pred) -> In(succ)
    for _, d := range deps {
        addEdge(2*d.PredIdx+1, 2*d.SuccIdx, edgeExplicitDep)
    }

    // 3. 正向 Kahn 队列剥离所有无环前驱树 (inDeg == 0)
    topo := make([]int32, 0, vCount)
    for v := 0; v < vCount; v++ {
        if inDeg[v] == 0 {
            topo = append(topo, int32(v))
        }
    }
    for head := 0; head < len(topo); head++ {
        u := topo[head]
        for _, e := range adj[u] {
            inDeg[e.to]--
            if inDeg[e.to] == 0 {
                topo = append(topo, e.to)
            }
        }
    }

    if len(topo) == vCount {
        return topo, nil // 100% 无环，返回精确交错求值拓扑序
    }

    // 4. 检出有向环：先逆向剥离 outDeg == 0 的下游汇点树锁定纯环核，再搜索最短有向环（100% 保证 cyclePath 非空！）
    return nil, extractShortestDeterministicCycle(tasks, adj, inDeg)
}

// extractShortestDeterministicCycle 先剥离残留图中的下游汇点树，锁定 inDeg>0 && outDeg>0 核心后再执行有界 BFS + 鸽巢兜底
func extractShortestDeterministicCycle(tasks []TaskNodeInput, adj [][]adjEdge, inDeg []int32) *SolverError {
    vCount := len(inDeg)
    inCore := make([]bool, vCount)
    outDeg := make([]int32, vCount)
    revAdj := make([][]int32, vCount)

    for u := 0; u < vCount; u++ {
        if inDeg[u] > 0 {
            inCore[u] = true
        }
    }
    for u := 0; u < vCount; u++ {
        if !inCore[u] {
            continue
        }
        for _, e := range adj[u] {
            if inCore[e.to] {
                outDeg[u]++
                revAdj[e.to] = append(revAdj[e.to], int32(u))
            }
        }
    }

    // 逆向 Kahn 队列剥离所有环下游悬空汇点树 (outDeg == 0)，避免前 64 次 BFS 被下游死胡同节点耗尽！
    sinkQ := make([]int32, 0, vCount)
    for u := 0; u < vCount; u++ {
        if inCore[u] && outDeg[u] == 0 {
            sinkQ = append(sinkQ, int32(u))
        }
    }
    for head := 0; head < len(sinkQ); head++ {
        w := sinkQ[head]
        inCore[w] = false
        for _, p := range revAdj[w] {
            if inCore[p] {
                outDeg[p]--
                if outDeg[p] == 0 {
                    sinkQ = append(sinkQ, p)
                }
            }
        }
    }

    bestVertexLoop := []int(nil)
    probed := 0
    for startV := 1; startV < vCount && probed < 64; startV += 2 {
        if !inCore[startV] {
            continue
        }
        probed++
        loop := bfsShortestLoopFrom(startV, adj, inCore)
        if len(loop) > 0 && (bestVertexLoop == nil || len(loop) < len(bestVertexLoop)) {
            bestVertexLoop = loop
            if len(bestVertexLoop) <= 5 {
                break // 已命中极短二元环，提前短路
            }
        }
    }

    // 鸽巢原理确定性兜底：若双环桥接极端图使前 64 次探测均落在环间桥上，沿 outDeg >= 1 步进 <= V 步必踏入纯环顶点！
    if len(bestVertexLoop) == 0 {
        seen := make([]bool, vCount)
        curr := -1
        for v := 0; v < vCount; v++ {
            if inCore[v] {
                curr = v
                break
            }
        }
        for curr >= 0 && !seen[curr] {
            seen[curr] = true
            for _, e := range adj[curr] {
                if inCore[e.to] {
                    curr = int(e.to)
                    break
                }
            }
        }
        if curr >= 0 {
            bestVertexLoop = bfsShortestLoopFrom(curr, adj, inCore)
        }
    }

    // 将 2N 顶点环折叠为去重相邻重复后的任务 ID 闭环 ["tsk_A", "tsk_B", ..., "tsk_A"]，并判断是否穿过 WBS 结构边
    taskPath := make([]string, 0, len(bestVertexLoop))
    usedWBSEdge := false
    for i := 0; i < len(bestVertexLoop); i++ {
        v := bestVertexLoop[i]
        tID := tasks[v>>1].ID
        if len(taskPath) == 0 || taskPath[len(taskPath)-1] != tID {
            taskPath = append(taskPath, tID)
        }
        if i+1 < len(bestVertexLoop) && edgeBetweenIsWBS(adj[v], int32(bestVertexLoop[i+1])) {
            usedWBSEdge = true
        }
    }
    if len(taskPath) > 0 && taskPath[len(taskPath)-1] != taskPath[0] {
        taskPath = append(taskPath, taskPath[0])
    }

    reason := "EXPLICIT_DEPENDENCY_CYCLE"
    if usedWBSEdge {
        reason = "IMPLICIT_WBS_ANCESTOR_CYCLE"
    }
    return &SolverError{Code: "PHG_CPM_CYCLE_DETECTED", Reason: reason, CyclePath: taskPath}
}
```

### 6.5 正逆推整数 CPM 关键路径求解器完整伪代码（`ValidateAndSolve`）

```go
func ValidateAndSolve(in SolverInput) (*ScheduleResult, error) {
    cal := in.Calendar
    n := len(in.Tasks)
    anchorSlot, err := cal.NextWorkingSlot(in.AnchorStartSlot)
    if err != nil {
        return nil, &SolverError{Code: "PHG_CPM_HORIZON_OVERFLOW", Reason: "SCHEDULE_EXCEEDS_2049_12_31"}
    }
    if n == 0 {
        return &ScheduleResult{ProjectStartSlot: anchorSlot, ProjectEndSlot: anchorSlot}, nil
    }

    // 0a. 自底向上预归一化：拥有子节点的任务强制升格为汇总节点并清零刚升格遗留的 ConstraintStartSlot = -1；
    //     若某汇总节点的全体子节点均为 cancelled，则在进入 CPM 前预先推导该父节点亦为 cancelled 彻底隔离！
    isSummary := make([]bool, n)
    isCancelled := make([]bool, n)
    constraintSlot := make([]int, n)
    for i := 0; i < n; i++ {
        isSummary[i] = len(in.Tasks[i].ChildIndices) > 0
        if isSummary[i] {
            constraintSlot[i] = -1 // 刚升格或存量汇总节点一律清零人工 SNET 锚点
        } else {
            constraintSlot[i] = in.Tasks[i].ConstraintStartSlot
            isCancelled[i] = (in.Tasks[i].Status == "cancelled")
        }
    }
    for depth := 5; depth >= 1; depth-- {
        for i := 0; i < n; i++ {
            if isSummary[i] && in.Tasks[i].WBSDepth == depth {
                allKidsCancelled := true
                for _, cIdx := range in.Tasks[i].ChildIndices {
                    if !isCancelled[cIdx] {
                        allKidsCancelled = false
                        break
                    }
                }
                isCancelled[i] = allKidsCancelled
            }
        }
    }

    // 0b. 预校验汇总节点依赖类型合法性：前驱汇总仅允许 FS/FF（禁 SS/SF），后继汇总仅允许 FS/SS（禁 FF/SF）
    for _, d := range in.Deps {
        if isSummary[d.PredIdx] && (d.Type == DepSS || d.Type == DepSF) {
            return nil, &SolverError{
                Code:   "PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED",
                Reason: "SS_SF_FROM_SUMMARY_DISALLOWED",
            }
        }
        if isSummary[d.SuccIdx] && (d.Type == DepFF || d.Type == DepSF) {
            return nil, &SolverError{
                Code:   "PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN",
                Reason: "FF_SF_TO_SUMMARY_DISALLOWED",
            }
        }
    }

    // 1. 构造 2N 裂点图并获取交错拓扑序 topo[0 .. 2N-1]
    topo, cycErr := BuildAndToposort(in.Tasks, isSummary, in.Deps)
    if cycErr != nil {
        return nil, cycErr
    }

    anchorRank := int(cal.prefixSum[anchorSlot])
    esRank := make([]int, n)
    efRank := make([]int, n)
    esSlot := make([]int, n)
    efSlot := make([]int, n)
    effDur := make([]int, n)
    finishAnchored := make([]bool, n) // 标记 dur==0 任务是否紧贴前序完工边界 (防跨长假倒挂)

    for i := 0; i < n; i++ {
        esRank[i] = anchorRank
        if !isSummary[i] && !isCancelled[i] {
            effDur[i] = in.Tasks[i].DurationHalfDays
            if constraintSlot[i] >= 0 {
                cs, csErr := cal.NextWorkingSlot(constraintSlot[i])
                if csErr != nil {
                    return nil, &SolverError{Code: "PHG_CPM_HORIZON_OVERFLOW", Reason: "SCHEDULE_EXCEEDS_2049_12_31"}
                }
                if r := int(cal.prefixSum[cs]); r > esRank[i] {
                    esRank[i] = r
                }
            }
        }
    }

    // 2. 正向递推 (Forward Pass)：cancelled 节点完全隔离，严检裸 reqStartRank < 0 下溢与 totalWork 上溢
    for _, v := range topo {
        tIdx := int(v >> 1)
        if isCancelled[tIdx] {
            continue // cancelled 节点不参与父子下传、汇总包络与依赖推移
        }
        isOut := (v & 1) == 1
        t := &in.Tasks[tIdx]

        if !isOut {
            // 到达 In(tIdx)：将顶层早开约束下传给全部活跃直接子任务 In(child)
            for _, cIdx := range t.ChildIndices {
                if isCancelled[cIdx] {
                    continue
                }
                if esRank[tIdx] > esRank[cIdx] {
                    esRank[cIdx] = esRank[tIdx]
                    finishAnchored[cIdx] = finishAnchored[tIdx]
                } else if esRank[tIdx] == esRank[cIdx] && !finishAnchored[tIdx] {
                    finishAnchored[cIdx] = false
                }
            }
        } else {
            // 到达 Out(tIdx)：还原当前活跃节点槽位，并沿活跃显式依赖边推高后继 In(succ)
            if !isSummary[tIdx] {
                if esRank[tIdx] < 0 {
                    return nil, &SolverError{Code: "PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW", Reason: "SCHEDULE_PRECEDES_2020_01_01"}
                }
                efRank[tIdx] = esRank[tIdx] + effDur[tIdx]
                if effDur[tIdx] > 0 {
                    if efRank[tIdx] > cal.totalWork {
                        return nil, &SolverError{Code: "PHG_CPM_HORIZON_OVERFLOW", Reason: "SCHEDULE_EXCEEDS_2049_12_31"}
                    }
                    esSlot[tIdx] = int(cal.workToSlot[esRank[tIdx]])
                    efSlot[tIdx], err = cal.FinishSlotFromStartRank(esRank[tIdx], effDur[tIdx])
                    if err != nil {
                        return nil, &SolverError{Code: "PHG_CPM_HORIZON_OVERFLOW", Reason: "SCHEDULE_EXCEEDS_2049_12_31"}
                    }
                } else {
                    // effDur == 0：若由 FS/FF(lag==0) 紧邻完工驱动且 esRank > 0，锚定在前序工作槽右边界！
                    zSlot, zErr := cal.ZeroDurSlotFromRank(esRank[tIdx], finishAnchored[tIdx])
                    if zErr != nil {
                        return nil, &SolverError{Code: "PHG_CPM_HORIZON_OVERFLOW", Reason: "SCHEDULE_EXCEEDS_2049_12_31"}
                    }
                    esSlot[tIdx], efSlot[tIdx] = zSlot, zSlot
                }
            } else {
                // 活跃汇总父任务：聚合非 cancelled 活跃子任务包络
                minS, maxE := computeActiveSummarySlotEnvelope(t.ChildIndices, isCancelled, esSlot, efSlot)
                esSlot[tIdx], efSlot[tIdx] = minS, maxE
                esRank[tIdx] = int(cal.prefixSum[minS])
                efRank[tIdx] = int(cal.prefixSum[maxE])
                effDur[tIdx] = efRank[tIdx] - esRank[tIdx]
            }

            predTightFinish := (efRank[tIdx] > 0) && (efSlot[tIdx] == int(cal.workToSlot[efRank[tIdx]-1])+1)
            for _, edge := range in.OutDeps[tIdx] {
                succ := edge.SuccIdx
                if isCancelled[succ] {
                    continue // 指向 cancelled 节点的边不参与推移
                }
                reqStartRank := transferForwardRank(esRank[tIdx], efRank[tIdx], effDur[succ], edge.Type, edge.LagHalfDays)
                // 必须在与 anchorRank 比较前先检查裸 reqStartRank < 0，彻底消灭被 anchorRank 掩盖的下溢死代码！
                if reqStartRank < 0 {
                    return nil, &SolverError{Code: "PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW", Reason: "SCHEDULE_PRECEDES_2020_01_01"}
                }
                edgeTight := (edge.Type == DepFS || edge.Type == DepFF) && edge.LagHalfDays == 0 && predTightFinish
                if reqStartRank > esRank[succ] {
                    esRank[succ] = reqStartRank
                    finishAnchored[succ] = edgeTight
                } else if reqStartRank == esRank[succ] && !edgeTight {
                    finishAnchored[succ] = false
                }
            }
        }
    }

    // 3. 确定活跃项目完工总秩 ProjectFinishRank
    projFinishRank := anchorRank
    for i := 0; i < n; i++ {
        if !isCancelled[i] && efRank[i] > projFinishRank {
            projFinishRank = efRank[i]
        }
    }

    // 4. 逆向递推 (Backward Pass)：显式维护双端口 inLS[i] (In端口) 与 outLF[i] (Out端口) 严格对偶回传
    inLS := make([]int, n)
    outLF := make([]int, n)
    for i := 0; i < n; i++ {
        inLS[i] = projFinishRank
        outLF[i] = projFinishRank
    }

    for k := len(topo) - 1; k >= 0; k-- {
        v := topo[k]
        tIdx := int(v >> 1)
        if isCancelled[tIdx] {
            continue
        }
        isOut := (v & 1) == 1
        t := &in.Tasks[tIdx]

        if isOut {
            // 到达 Out(tIdx)：1) 聚合当前节点直接活跃出边约束至 outLF[tIdx]
            for _, edge := range in.OutDeps[tIdx] {
                succ := edge.SuccIdx
                if isCancelled[succ] {
                    continue
                }
                boundLF := transferBackwardOutLF(inLS[succ], outLF[succ], effDur[tIdx], edge.Type, edge.LagHalfDays)
                if boundLF < outLF[tIdx] {
                    outLF[tIdx] = boundLF
                }
            }
            // 2) 若为汇总节点 Out(P)，沿 Out(c) -> Out(P) 逆向将完工上界下传给所有活跃子任务：outLF[c] = min(outLF[c], outLF[P])
            if isSummary[tIdx] {
                for _, cIdx := range t.ChildIndices {
                    if !isCancelled[cIdx] && outLF[tIdx] < outLF[cIdx] {
                        outLF[cIdx] = outLF[tIdx]
                    }
                }
            }
        } else {
            // 到达 In(tIdx)：
            if !isSummary[tIdx] {
                // 叶节点沿 In(L) -> Out(L) 逆推：inLS[L] = outLF[L] - effDur[L]
                inLS[tIdx] = outLF[tIdx] - effDur[tIdx]
            } else {
                // 汇总节点沿 In(P) -> In(c) 逆向上卷：inLS[P] = min_c inLS[c]，随后供指向 In(P) 的入边前驱读取回传！
                for _, cIdx := range t.ChildIndices {
                    if !isCancelled[cIdx] && inLS[cIdx] < inLS[tIdx] {
                        inLS[tIdx] = inLS[cIdx]
                    }
                }
            }
        }
    }

    // 5. 自顶向下计算祖先汇总出边早开帽 ancFinishCap，精确求解叶任务 FreeFloat/TotalFloat，再自底向上包络汇总任务并隔离 cancelled 节点
    return assembleScheduleResult(in, cal, isSummary, isCancelled, constraintSlot, finishAnchored, esRank, efRank, inLS, outLF, esSlot, efSlot, effDur, anchorSlot, projFinishRank)
}
```

### 6.6 8 维确定性项目风险审计核（`RiskRadar`）精确规则规范

`AuditProjectRisks(input)` 在 **0 毫秒级外部依赖、0 大模型开销** 下执行全部 8 个正交维度的排期拓扑体检（灵感源自国防工业标准 DCMA 14-Point Schedule Assessment 并针对敏捷/政企实务裁剪优化）：

| 维度 | 规则编码 (`ruleCode`) | 精确数学触发谓词（Deterministic Predicate） | 严重度分级 (`severity`) | 扣分权重 |
| :---: | :--- | :--- | :--- | :---: |
| **D1** | `RISK_CRITICAL_BOTTLENECK` | 叶任务 `is_critical == 1 && status ∉ {'done','cancelled'}`，且满足：**a)** 出度 `outDeg(i) ≥ 3`（关键路径扇出咽喉）；或 **b)** 单任务工期 `dur(i) > max(10, 0.20 * projectWorkHalfDays)` | `outDeg ≥ 5` 或工期占比 `>35%` 为 `critical`，其余为 `high` | `-8 / 条`（封顶 `-16`） |
| **D2** | `RISK_MILESTONE_INVERSION` | 里程碑 `m.status != 'achieved'`，且关联非取消叶任务最大完成槽 `predictedSlot > m.targetSlot`（排期倒挂），或当前评估槽 `evalSlot > m.targetSlot`（实质逾期） | `evalSlot > targetSlot` 或倒挂 `≥ 6` 半天为 `critical`，`< 6` 半天为 `high` | `-15 / 条`（封顶 `-30`） |
| **D3** | `RISK_DANGLING_LOGIC` | 项目活跃叶任务总数 `≥ 5` 时：非首任务无任何前驱约束且 `constraint_start_slot == -1`，或非收尾阶段叶任务既无后继依赖又未挂载任何 `milestone_id`（断头悬空导致 `TotalFloat` 虚高失真） | 断头叶任务占比 `> 20%` 为 `medium`，否则为 `low` | `-4 / 簇`（封顶 `-12`） |
| **D4** | `RISK_ASSIGNEE_COLLISION` | 同一 `assignee_id` 在 `[evalSlot, projectEndSlot)` 区间内存在连续 `≥ 2` 个工作半天槽并行负载 `loadPct > warnThresholdPct (100%)` | 碰撞任务含 `is_critical == 1` 或 `peakLoadPct ≥ 200%` 为 `high`，否则为 `medium` | `-8 / 人`（封顶 `-20`） |
| **D5** | `RISK_OVERDUE_STALLED` | 未完叶任务满足：**a)** `ef_slot ≤ evalSlot`（计划应完未完）；或 **b)** `status == 'blocked'`；或 **c)** 已开工区间经过的工作半天占比 `elapsedRatio - progressPct/100 ≥ 0.35`（严重进度滞后） | 命中关键路径任务为 `critical`，非关键路径为 `high / medium` | `-10 / 条`（封顶 `-25`） |
| **D6** | `RISK_NEAR_CRITICAL_DENSITY` | 次关键叶任务（`0 < total_float_half_days ≤ 4`，即缓冲 `≤ 2` 个工作日）占全体未完叶任务比例 `> 25%`（高密度次关键网，任一点抖动即触发关键路径易主雪崩） | 占比 `> 40%` 为 `high`，`25%..40%` 为 `medium` | `-8` |
| **D7** | `RISK_HIGH_LEAD_OR_LONG_LAG` | 依赖边存在：**a)** 激进负延隔提前量 `lag_half_days < 0 && -lag_half_days ≥ (pred.dur + 1) / 2`；或 **b)** 超长黑盒纯等待 `lag_half_days > 20`（`> 10` 工作日未建跟进任务） | 关键路径上的激进负 Lag 为 `medium`，其余为 `low` | `-3 / 条`（封顶 `-9`） |
| **D8** | `RISK_UNASSIGNED_OR_GIANT_LEAF` | 未完叶任务满足：**a)**（`is_critical == 1` 或 `es_slot - evalSlot ≤ 10` 即将启动）且 `assignee_id == NULL`（无人认领）；或 **b)** 叶任务 `duration_half_days > 30`（`> 15` 工作日未拆解黑盒巨石任务） | 关键路径无人认领为 `high`，巨石任务为 `medium` | `-5 / 条`（封顶 `-15`） |

#### 项目健康分（`healthScore`）与三色灯（`healthStatus`）确定性合成公式
1. 初始基准分 `score = 100`，累加 8 维扣分后钳制于 `[0, 100]`。
2. **一票否决红灯守卫（Hard Override）**：
   - 若存在任意 `severity == "critical"` 的 **D2（里程碑倒挂/逾期）** 或 **D5（关键路径任务实质逾期）**，无论总分高低，`healthStatus` 强制锁定为 **`off_track`**（且 `score = min(score, 49)`）；
   - 否则：`score ≥ 80` $\implies$ `on_track`；`50 ≤ score ≤ 79` $\implies$ `at_risk`；`score < 50` $\implies$ `off_track`。

---

## 7. 权限与安全设计

### 7.1 计算核与排期接口攻击面防御矩阵

| 编号 | 攻击面 / 异常边界场景 | 刚性拦截规则与数值硬上限 | 拦截返回码 |
| :---: | :--- | :--- | :--- |
| **SEC-CPM-01** | **“零工作日”恶意日历死循环 DoS**（将 `workweek_mask` 设为 `0` 或把整年全部标为 `off`，诱使 `NextWorkingSlot` 无限循环） | `CompileCalendar` 强制校验 `workweek_mask` + `overrides` 编译后，**任意滑动 365 天窗口内工作半天数必须 `≥ 30`**，否则拒绝保存日历；`NextWorkingSlot` 到达 `MaxSlots (21,916)` 确定性返回 `ErrHorizonOverflow`，绝对零无限循环。 | `422 PHG_CPM_EMPTY_WORKING_CALENDAR` |
| **SEC-CPM-02** | **超远期排期越界溢出**（串接 100 个工期 `1460` 半天的任务超出 `2049-12-31` 纪元上界，或 `2049-12-31 PM` 后挂 `0` 工期节点访问 `workToSlot[totalWork]`） | `ValidateAndSolve` 显式返回 `(*ScheduleResult, error)`，严查 `esRank[i] + effDur[i] > cal.totalWork` 及 `ZeroDurSlotFromRank` 上界，一旦越界立即返回错误，**绝不吞错、绝不越界访问 `workToSlot[cal.totalWork]`**。 | `422 PHG_CPM_HORIZON_OVERFLOW` |
| **SEC-CPM-03** | **极端负 `lag_half_days` 下溢至纪元前**（构造多级 `SS -1460` 将任务推向 `2020-01-01` 之前） | 单边 `lag_half_days` 限制于 `[-1460, +1460]`；正推求得裸 `reqStartRank` 后**必须在与 `esRank[succ]`（含 `anchorRank`）比较前先检查 `reqStartRank < 0`**，命中立即终止并返回错误，杜绝被 `anchorRank` 静默覆盖。 | `422 PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW` |
| **SEC-CPM-04** | **稠密环图与环接长汇点树复杂度爆炸 / 空环路径 DoS**（恶意构造强连通稠密团，或在二元小环下游挂接数百个悬空汇点任务耗尽 BFS 探测配额） | 正向 Kahn 剥离后，**先运行逆向 `outDeg == 0` 队列剥离全部下游汇点树**锁定纯环核，再对前 `64` 个核顶点执行单源 BFS + 鸽巢步进兜底，既将最坏耗时锁死在 `< 3.0 ms`，又 **100% 保证返回的 `cyclePath` 非空**。 | `422 PHG_CPM_CYCLE_DETECTED` |
| **SEC-CPM-05** | **跨租户 / 跨项目依赖边缝合攻击**（`predTaskId` 属于本项目，但 `succTaskId` 传入其他租户或其他项目的任务 ID） | 在 `project` 仓储事务内强制执行：`SELECT count(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id IN (?, ?)` 必须严格等于 `2`（因 `pred <> succ`），不满足立即拒绝。 | `422 PHG_CPM_CROSS_PROJECT_DEPENDENCY` |
| **SEC-CPM-06** | **删除或篡改系统内置法定调休日历** | `phg_calendars.is_builtin == 1` 的公共基准日历对普通租户只读（仅允许以其为 `baseCalendarId` 克隆出租户自有日历修改），直接 `PATCH / DELETE` 内置日历硬拦截。 | `403 PHG_CPM_BUILTIN_CALENDAR_READONLY` |

---

## 8. 错误码与故障处理

### 8.1 `PHG_CPM_*` 全量错误码登记表

| 错误码 | HTTP 状态 | `details.reason` 枚举值 | 触发条件 | `retryable` | 客户端推荐处理方式 |
| :--- | :---: | :--- | :--- | :---: | :--- |
| `PHG_CPM_CYCLE_DETECTED` | `422` | `EXPLICIT_DEPENDENCY_CYCLE` / `IMPLICIT_WBS_ANCESTOR_CYCLE` | 添加/修改依赖或移动 WBS 父子层级导致显式环或父子包络隐式环 | `false` | 在甘特图上高亮闪烁 `details.cyclePath` 中的环路任务链并撤销连线 |
| `PHG_CPM_SELF_DEPENDENCY` | `422` | `TASK_CANNOT_DEPEND_ON_SELF` | `predTaskId == succTaskId` 自环依赖 | `false` | 连线拖拽悬停自身时禁止落点 |
| `PHG_CPM_DUPLICATE_DEPENDENCY` | `409` | `DEPENDENCY_PAIR_ALREADY_EXISTS` | 同一对 `(predTaskId, succTaskId)` 已存在依赖边 | `false` | 提示已存在连线，引导点击现有连线修改类型或延隔量 |
| `PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED` | `422` | `SS_SF_FROM_SUMMARY_DISALLOWED` | 将汇总父任务作为前驱（`predTaskId`）建立非凸析取 `SS` 或 `SF` 依赖，或向已有出向 `SS/SF` 的叶任务首次挂载子任务 | `false` | 提示汇总阶段作为前驱仅支持 `FS/FF` 完工依赖，请从具体子任务连出 `SS/SF` |
| `PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN` | `422` | `FF_SF_TO_SUMMARY_DISALLOWED` | 将 `FF` 或 `SF` 依赖指向汇总父任务，或向已有入向 `FF/SF` 的叶任务首次挂载子任务 | `false` | 提示汇总阶段作为后继仅支持 `FS/SS` 起始依赖，请连接到具体子任务 |
| `PHG_CPM_SUMMARY_DIRECT_RESCHEDULE` | `422` | `SUMMARY_TASK_AUTO_ENVELOPED` | 对 `is_summary == 1` 的汇总任务直接调用 `/reschedule` 手工设定槽位或工期 | `false` | 引导拖拽内部具体叶任务或使用整阶段平移工具 |
| `PHG_CPM_CROSS_PROJECT_DEPENDENCY` | `422` | `DEPENDENCY_ENDPOINTS_PROJECT_MISMATCH` | 依赖边两端任务不存在或不属于当前 `(tenant_id, project_id)` | `false` | 阻断请求并刷新快照 |
| `PHG_CPM_DEPENDENCY_NOT_FOUND` | `404` | `DEPENDENCY_NOT_FOUND` | 指定 `depId` 不存在或不属于当前项目 | `false` | 本地移除失效连线 |
| `PHG_CPM_CALENDAR_NOT_FOUND` | `404` | `CALENDAR_NOT_FOUND` | 指定 `calendarId` 不存在或无权访问 | `false` | 回退使用租户默认日历 |
| `PHG_CPM_BUILTIN_CALENDAR_READONLY` | `403` | `CANNOT_MUTATE_BUILTIN_CALENDAR` | 尝试直接修改或删除 `is_builtin == 1` 的系统预置日历 | `false` | 引导点击“复制为自定义日历”后编辑 |
| `PHG_CPM_CALENDAR_IN_USE` | `409` | `CALENDAR_BOUND_TO_PROJECTS` | 尝试删除仍被至少 1 个项目（含归档项目）引用的自定义日历 | `false` | 提示先将关联项目切换至其他日历 |
| `PHG_CPM_EMPTY_WORKING_CALENDAR` | `422` | `INSUFFICIENT_WORKING_SLOTS_IN_YEAR` | 自定义日历存在连续 365 天工作半天数 `< 30`（如全休掩码 `workweekMask=0` 且无补班） | `false` | 提示至少勾选每周常规工作日 |
| `PHG_CPM_INVALID_OVERRIDE_DATE` | `422` | `DATE_OUT_OF_HORIZON_2020_2049` / `INVALID_OVERRIDE_MODE` | 节假日覆盖日期不在 `2020-01-01..2049-12-31` 内或 `mode` 非法 | `false` | 修正日期格式与年份范围 |
| `PHG_CPM_HORIZON_OVERFLOW` | `422` | `SCHEDULE_EXCEEDS_2049_12_31` | 排期链累加后完工时间超出 `2049-12-31 PM` 纪元上限 | `false` | 检查是否存在异常超大工期或过长串行延隔 |
| `PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW` | `422` | `SCHEDULE_PRECEDES_2020_01_01` | 负 `lag_half_days` 导致任务理论起始槽早于 `2020-01-01 AM` | `false` | 减小负提前量绝对值或推后前置任务锚点 |
| `PHG_CPM_INVALID_LAG_RANGE` | `422` | `LAG_OUT_OF_BOUNDS_1460` | `lagHalfDays` 超出 `[-1460, +1460]`（`±2` 年工作半天）合理边界 | `false` | 限制输入框范围 |

---

## 9. 性能目标、容量预算与可观测性

### 9.1 `POC-2` 2,000 任务 + 3,000 边全图重算微秒级预算拆解（`P99 < 2.0 ms`）

在标准单核 `AMD EPYC / Intel Xeon @ 2.6 GHz`（Go 1.26，`CGO_ENABLED=0`）环境下，单次 `ValidateAndSolve`（2,000 任务 · 4 层 WBS · 3,000 混合依赖 · 国务院调休日历）各阶段性能预算如下：

| 流水线阶段 | 算法复杂度 | P50 耗时预算 | P99 硬上限预算 | 零分配/加速关键设计 |
| :--- | :---: | :---: | :---: | :--- |
| **1. `2N` 裂点扁平图构建**（`V=4,000`, `E≈7,000`） | `O(N + M)` | `0.11 ms` | `0.30 ms` | 预计算边数一次性分配连续 CSR 切片，零散碎 `append` 扩容 |
| **2. Kahn 拓扑排序与环检测** | `O(V + E)` | `0.09 ms` | `0.25 ms` | 固定长 `[]int32` 环形队列扫描，CPU L1/L2 Cache 顺序命中率 `> 98%` |
| **3. 交错正向递推（Forward Pass + 包络 + 调休查表）** | `O(V + E)` | `0.12 ms` | `0.35 ms` | `workToSlot[rank]` 与 `prefixSum[slot]` 均为 `O(1)` 栈/静态数组索引 |
| **4. 交错逆向递推与 `TotalFloat / FreeFloat` 汇总** | `O(V + E)` | `0.11 ms` | `0.35 ms` | 复用同一 `topo` 数组逆序扫描，零二次建图 |
| **5. 变更差量比对（`changedTasks[]` 生成）** | `O(N)` | `0.05 ms` | `0.15 ms` | 整数槽位逐字段比较，仅拷贝发生变化的任务节点 |
| **全链路合计（`ValidateAndSolve`）** | **`O(N + M)`** | **`~0.48 ms`** | **`< 1.40 ms`（严守 `< 2.0 ms` 红线）** | 单次调用总堆内存分配 **`< 220 KB`** |

- **`AuditProjectRisks`（8 维风险雷达）性能预算**：2,000 任务规模 `P50 < 0.35 ms`、**`P99 < 1.20 ms`**。
- **`CompileCalendar`（30 年位图预编译）性能预算**：单次编译 `< 0.18 ms`，编译产物按 `(calendar_id, version)` 常驻内存 LRU（容量 256 个日历仅占 `~20 MB`），日常排期热路径命中率 **100%**（编译开销 `0 ns`）。

### 9.2 可观测性指标

- `phg_cpm_solve_duration_microseconds`（Histogram：桶分布 `100, 250, 500, 1000, 1500, 2000, 5000 μs`，持续守护 `R3` `2ms` 红线）；
- `phg_cpm_cycle_rejected_total{type="explicit|implicit_wbs"}`（Counter：区分统计用户触发的显式环与隐式父子环）；
- `phg_cpm_risk_audit_findings_total{rule_code, severity}`（Counter：统计线上项目高频命中的风险维度）。

---

## 10. 测试要点与验收用例矩阵

### 10.1 功能与数学精度验收用例（`T-01 ~ T-16`）

| 用例编号 | 测试场景 | 输入与拓扑构造 | 期望输出与精确数学断言 |
| :---: | :--- | :--- | :--- |
| **`T-01`** | 纪元起点与闰年边界半天槽双向可逆 | 遍历 `2020-01-01 AM (0)` 至 `2049-12-31 PM (21915)` 全部 `21,916` 个槽位执行 `SlotToCivil -> CivilToSlot` | 21,916 个槽位双向往返 **100% 恒等**；`2020-02-29`、`2024-02-29`、`2028-02-29` 均合法映射，非闰年 `2026-02-29` 返回错误。 |
| **`T-02`** | 2026 春节 9 天假与双周六补班精确跨假推演 | 绑定 `cn-statutory-2026-2027`；任务 `A` 从 `2026-02-13`（周五 PM，1 槽）开始，工期 `4` 个工作半天（2 工作日） | 第 1 工作槽为 `02-13 PM`，第 2、3 工作槽精准命中 **`02-14`（周六补班 AM+PM）**，跳过 `02-15..02-23` 九天春节假，第 4 工作槽命中 `02-24`（周二 AM），`end_slot` 精确等于 `02-24 AM` 右边界 `4493`！ |
| **`T-03`** | 2026 国庆前后周日/周六双补班顺延验证 | 任务 `A` 于 `2026-09-18`（周五 AM）开始，工期 `6` 个工作半天（3 工作日） | 跳过 `09-19`（周六休），精准计入 **`09-20`（周日国庆补班 AM+PM）**，于 `09-20 PM` 结束（而非推迟到周一 `09-21`）！ |
| **`T-04`** | 半天特例覆盖（`am_work_pm_off` 司庆半天假） | 设置 `2026-08-18` 为 `am_work_pm_off`；工期 `2` 半天的任务于当日 AM 启动 | 第 1 半天消耗 `08-18 AM`，跳过下午半天假，第 2 半天消耗 `08-19 AM`，`end_slot` 落在 `08-19 AM` 右边界。 |
| **`T-05`** | 周五下午完工任务绝不吞入双休日且零伪浮动 | 单链关键路径 `A(周五PM, dur=1) --FS(0)--> B(周一AM, dur=1)` | `A` 区间为 `[109, 110)`（不延伸至 `114`）；逆推 `LF_A == 110 == EF_A`，`LS_A == 109 == ES_A`，`TotalFloat(A) == 0`，`is_critical(A) == 1`。 |
| **`T-06`** | `FS / SS / FF / SF` 四类依赖 + 正负 `Lag` 精确求解 | 构造 5 节点基准图覆盖 `FS+2`、`FS-1`（重叠半天）、`SS+3`、`FF+2`、`SF+0` | 所有节点的 `ES, EF, LS, LF, TotalFloat, FreeFloat` 与手工工作秩公式计算值 100% 逐槽相等，且 `0 ≤ FreeFloat ≤ TotalFloat` 恒成立。 |
| **`T-07`** | 多分支菱形图关键路径与次关键路径浮动时间区分 | `Start(2) -> {Branch1(10), Branch2(7)} -> End(2)` | `Start -> Branch1 -> End` 的 `TotalFloat == 0, is_critical == 1`；`Branch2` 的 `TotalFloat == 3, FreeFloat == 3, is_critical == 0`。 |
| **`T-08`** | 跨汇总阶段双端口 `inLS/outLF` 对偶逆推与祖先出边钳制 `FreeFloat` | `Kickoff(dur=2) --FS(0)--> Phase 1`（含 `1.1(dur=4), 1.2(dur=8)`），且 `Phase 1 --FS(0)--> Phase 2`（含 `2.1(dur=4)`） | `inLS[Phase 1]` 经 `1.2` 上卷精准回传给 `Kickoff`，使 `Kickoff, Phase 1, 1.2, Phase 2, 2.1` 全部 `TotalFloat == 0, FreeFloat == 0, is_critical == 1`；`1.1` 受祖先 `Phase 1` 出边钳制精确得到 `TotalFloat == 4, FreeFloat == 4`（严守 `FreeFloat <= TotalFloat`）！ |
| **`T-09`** | 手工 `SNET` 起始锚点与升格汇总自动清零 | 将无前驱叶任务 `B` 拖至槽位 `5000`（`constraint_start_slot=5000`）；随后一分支测试重置 `-1`，另一分支向 `B` 下挂载子任务 `B.1` | 设锚点时 `ES_B == 5000`；重置 `-1` 后回弹至 `anchorStartSlot`；向 `B` 挂载 `B.1` 升格汇总时 `B.constraint_start_slot` 自动清零为 `-1`，`B.1` 不受陈旧 `5000` 幽灵锁死！ |
| **`T-10`** | `cancelled` 任务彻底隔离与全子集取消父任务预推导 | 1) 链 `A(dur=4) --FS--> B(dur=10, status=cancelled) --FS--> C(dur=4)`；2) 汇总阶段 `P` 下子任务 `P.1, P.2` 全为 `cancelled` 且 `P --FS--> D` | `B` 与预推导取消的 `P` 均完全隔离（不推迟 `C` 与 `D`、不计入活跃父包络与项目总工期），且 `B, P, P.1, P.2` 强制 `is_critical == 0, TotalFloat == 0, FreeFloat == 0`。 |
| **`T-11`** | 显式三元环检测与精确闭环路径返回 | 已存在 `T1 -> T2 -> T3`，请求新增 `T3 -> T1` | 返回 `422 PHG_CPM_CYCLE_DETECTED`，`reason == "EXPLICIT_DEPENDENCY_CYCLE"`，`cyclePath` 包含 `[T1, T2, T3, T1]`（循环同构等价）。 |
| **`T-12`** | 直接父子倒挂与 3 层跨分支隐式祖先环 100% 拦截 | 构造 `PhaseA -> SubA1 -> LeafA1a`，测试：1) `LeafA1a -> PhaseA`；2) `PhaseA -> LeafA1a`；3) `PhaseA -> ExtX` 再连 `ExtX -> LeafA1a` | 3 组测试 **100% 拦截**并返回 `PHG_CPM_CYCLE_DETECTED`（`reason == "IMPLICIT_WBS_ANCESTOR_CYCLE"`）及完整可读闭环路径！ |
| **`T-13`** | `cpm/recompute?mode=dry_run` 零落盘假设推演 | 传入“将关键任务 `T2` 工期延长 6 半天”执行 `dry_run` | 精确返回项目总工期延长 `+6` 半天及新增风险里程碑预览，数据库 `phg_tasks` 与 `rev` 完全未变。 |
| **`T-14`** | `RiskRadar` 8 维规则全覆盖精确命中测试 | 构造包含关键瓶颈(`outDeg=4`)、里程碑倒挂、孤立断头任务、成员 200% 撞期、逾期任务、次关键密集、激进负 Lag(`FS-4` on `dur=6`)、关键无负责人及 `dur=40` 巨石任务的夹具项目 | `AuditProjectRisks` 一次性精确检出全部 `D1..D8` 共 8 类风险项，里程碑倒挂触发红灯一票否决使 `healthStatus == "off_track"`。 |
| **`T-15`** | 零浮点确定性跨平台一致性 | 在 Windows `amd64` 与 Linux `amd64/arm64` 上对同一随机种子生成的 100 组复杂 DAG 求解 | 输出的所有槽位、浮动时间与健康得分字节级 100% 完全相同。 |
| **`T-16`** | `dur == 0` 完工驱动型里程碑跨春节长假零倒挂 | 任务 `A(dur=2)` 在 2026 春节前补班日 `02-14` 执行（`slots [4472, 4474)`），连边 `A --FS(0)--> M(dur=0)`，且阶段里程碑 `target_slot = 4474` | `M` 精确锚定在节前紧邻完工边界 `[4474, 4474)`（`LS == LF == 4474`），绝不跳至节后 `02-24 AM (4492)` 产生 9 天伪逾期倒挂！ |

### 10.2 安全与边界防御用例（`X-01 ~ X-08`）

| 用例编号 | 攻击/违规场景 | 载荷构造 | 期望拦截结果与断言 |
| :---: | :--- | :--- | :--- |
| **`X-01`** | 全零工作日恶意日历注入防死循环 | `POST /api/v1/calendars` 传入 `workweekMask: 0, extraOverrides: []` | 立即拦截返回 `422 PHG_CPM_EMPTY_WORKING_CALENDAR`，耗时 `< 1 ms`，零死循环。 |
| **`X-02`** | 整年涂黑放假覆盖表防死循环 | `workweekMask: 62`，但 `overrides` 将 2027 全年 261 个工作日全部标为 `"off"` | `CompileCalendar` 滑动窗口检查拦截，返回 `422 PHG_CPM_EMPTY_WORKING_CALENDAR`。 |
| **`X-03`** | 跨租户 / 跨项目依赖缝合攻击 | 在项目 `P1` 调用 `POST /dependencies`，将 `succTaskId` 指向租户 B 或同租户项目 `P2` 的任务 | 返回 `422 PHG_CPM_CROSS_PROJECT_DEPENDENCY`，零数据写入。 |
| **`X-04`** | 篡改或删除系统内置国务院调休日历 | 管理员令牌请求 `DELETE /api/v1/calendars/cal_01j9x8k7c0d2e4f6g8h0` | 返回 `403 PHG_CPM_BUILTIN_CALENDAR_READONLY`。 |
| **`X-05`** | 汇总父任务非法前驱 `SS/SF` 与非法后继 `FF/SF` 注入 | 1) 建立 `SummaryPhaseA --SS/SF--> LeafX` 或向含出向 `SS` 的 `LeafA` 挂子任务；2) 建立 `LeafX --FF/SF--> SummaryPhaseA` 或向含入向 `FF` 的 `LeafB` 挂子任务 | 场景 1 拦截返回 `422 PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED`；场景 2 拦截返回 `422 PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN`。 |
| **`X-06`** | 恶意稠密环图 + 小环接 200 个下游汇点树探测耗尽对抗 | 1) 500 节点强连通团；2) 末尾二元环 `T299<->T300` 指向前序下标 `T0..T199` 共 200 个悬空下游汇点任务 | 逆向 `outDeg == 0` 剥离瞬间清空 200 个汇点树，`< 3.0 ms` 内返回 `422 PHG_CPM_CYCLE_DETECTED` 且 **`len(cyclePath) >= 2` 100% 非空**！ |
| **`X-07`** | 突破 2049 纪元上界与 `workToSlot[totalWork]` 边界攻击 | 1) 30 个串行任务各 `1460` 半天；2) 任务恰在 `2049-12-31 PM` 末工作槽完工后接 `FS(+1)` 零工期节点 | 两组均由 `ValidateAndSolve` 显式返回 `422 PHG_CPM_HORIZON_OVERFLOW`，进程零数组越界 `panic`。 |
| **`X-08`** | 远期锚点下的负延隔下溢覆盖绕过攻击 | 项目锚定在 `2020-01-10`（`anchorRank > 0`），首任务挂载 `SS` 且 `lagHalfDays = -100` 使裸 `reqStartRank < 0` | 不被 `anchorRank` 静默吞没，立即拦截返回 `422 PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW`。 |

### 10.3 并发与极限规模压测用例（`C-01 ~ C-08`）

| 用例编号 | 极限/并发场景 | 压测条件构造 | 期望通过阈值与断言 |
| :---: | :--- | :--- | :--- |
| **`C-01`** | **`POC-2` 核心基准：2,000 任务 + 3,000 边全图重算延迟** | 4 层 WBS（200 个汇总节点 + 1,800 个叶节点）+ 3,000 条 `FS/SS/FF/SF` 边 + 国务院调休日历，预热后连续采样 10,000 次 | **`P50 < 0.8 ms`，`P95 < 1.5 ms`，`P99 < 2.0 ms`**；零堆内存泄漏。 |
| **`C-02`** | 企业版极限上限：20,000 任务 + 30,000 边线性扩展验证 | 构造 20,000 任务大型工程图（对应 `《02》§7` EE 上限）执行单次全图重算 | 算法严格保持 `O(N+M)` 线性扩展（绝不出现 `O(N²)` 退化），单次耗时 **`< 22 ms`**，内存峰值 `< 4 MB`。 |
| **`C-03`** | 100 并发 Goroutine 共享同一 `*BitsetCalendar` 读压测 | `go test -race` 下 100 个协程并发对同一日历执行百万次 `ValidateAndSolve` | 零 Data Race（`BitsetCalendar` 编译后 100% 只读不可变）。 |
| **`C-04`** | 在线热更新自定义日历并级联重算 10 个活跃项目 | 修改企业自定义日历新增 3 天假期，同时有协程读取旧版本快照 | 采用 Copy-On-Write 生成新 `version` 的 `*BitsetCalendar` 原子替换缓存引用，正在运行的旧计算零冲突，10 个关联项目全部平滑推进 `rev+1`。 |
| **`C-05`** | 单节点孤立全离散图（2,000 个无依赖并行任务） | 2,000 个叶任务零依赖边，同时在锚点日启动 | 正逆推耗时 `< 0.4 ms`，最长任务 `is_critical == 1`，其余较短任务精确获得对应 `TotalFloat == FreeFloat > 0`。 |
| **`C-06`** | 超深链式单线串行图（1,500 个任务首尾相连 `T1->T2->...->T1500`） | 深度为 `1,500`（裂点图深度 `3,000`）的退化长链 | 因采用非递归队列 Kahn 拓扑序迭代（零递归调用栈），无任何栈溢出风险，`P99 < 1.2 ms`，1,500 个节点全部 `is_critical == 1`。 |
| **`C-07`** | 删除已被引用的自定义日历并发保护 | 协程 A 尝试删除自定义日历 `C1`，协程 B 同时创建绑定 `C1` 的新项目 | 数据库外键与事务检查保证要么项目创建成功且删除返回 `409 PHG_CPM_CALENDAR_IN_USE`，要么日历先删且项目创建返回 `404`，绝不产生悬空 `calendar_id`。 |
| **`C-08`** | 移动 WBS 子树引发隐式环的原子回滚 | 已存在 `PhaseA -> TaskX` 与 `TaskX -> StandaloneLeaf`；尝试调用 `MoveTask` 将 `StandaloneLeaf` 缩进挂载到 `PhaseA` 之下 | `MoveTask` 内部调用 `cpm.ValidateAndSolve` 瞬时检出 `IMPLICIT_WBS_ANCESTOR_CYCLE`，移动事务 100% 回滚，`StandaloneLeaf` 保持原位。 |

---

## 11. 缺口收口、假设与待定事项（G / Q 追踪表）

### 11.1 已消解的跨文档契约缺口（Gap Closure `G-01 ~ G-05`）

| 编号 | 早期潜在歧义点 | 对齐收口结论 | 关联对齐文档 |
| :---: | :--- | :--- | :---: |
| **`G-01`** | `cpm` 包零 I/O 红线与 `phg_calendars / phg_dependencies` 归属问题 | **已收口**：本文完整定义两张表的双库兼容 DDL、索引与约束；SQL 落库代码归入 `internal/domain/project` 仓储，`internal/domain/cpm` 维持 100% 纯内存函数，彻底满足 `《03》§2` 依赖红线。 | `《03》§2/§5`、`D02 §11.1` |
| **`G-02`** | 周五下午结束任务跨越双休日时，自然槽差与工作半天浮动时间的潜在不一致 | **已收口**：`§6.3` 引入工作秩映射 $S_i = \text{prefixSum}[ES_i]$ 与 `FinishSlotFromStartRank` 左闭右开紧贴右边界规则，严格证明 $\text{prefixSum}[LS_i] - \text{prefixSum}[ES_i] \equiv \text{prefixSum}[LF_i] - \text{prefixSum}[EF_i]$，实现跨双休/跨长假零伪浮动。 | `D02 §6.3`、`D07` |
| **`G-03`** | `《04》§3` 要求的“父子双向辅助约束统一 Kahn 环检测”在单顶点图上会产生直接二元自锁 | **已收口**：`§6.4` 将每个任务裂变为 `In(i) = 2i` 与 `Out(i) = 2i+1` 两个端口顶点（顶层继承 `In(P)->In(C)` + 底层包络 `Out(C)->Out(P)`），既零误报支持 `Phase 1 -> Phase 2`，又 100% 捕获一切直接与多跳父子隐式环。 | `《04》§3` |
| **`G-04`** | 公开 `RiskRadar` 评估需基于“当前时间”判断逾期，但 `cpm` 禁止调用 `time.Now()` | **已收口**：`AuditProjectRisks` 强制接收调用方显式传入的 `evalSlot int` 参数（线上网关层将当前服务器 `Asia/Shanghai` 时间转为半天槽传入，单测与历史快照回放传入固定槽位）。 | `《02》§3.2`、`D06` |
| **`G-05`** | 汇总任务作为前驱/后继时的非凸析取与包络不变量冲突 | **已收口**：`§3.3` 确立凸合取边界——汇总前驱仅允许 `FS / FF`（禁 `SS / SF` 报 `PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED`），汇总后继仅允许 `FS / SS`（禁 `FF / SF` 报 `PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN`），汇总间仅允许 `FS`，并在叶转汇总时同步复核。 | `D02 §6.1.3` |

### 11.2 待 M0 POC 验证与后续演进事项（Open Questions `Q-01 ~ Q-04`）

| 编号 | 待验证命题 / 演进边界 | 当前 v1 冻结策略与 M0 验证计划 | 目标收口阶段 |
| :---: | :--- | :--- | :---: |
| **`Q-01`** | 2028 年及以后中国国务院法定节假日调休具体日期尚未由官方公布 | `BitsetCalendar` 支持至 `2049-12-31`；2026–2027 调休全表已内置，2028+ 默认按 `workweek_mask` 工作日运行，支持空间管理员在每年底通过 `/api/v1/calendars/:id` 动态热更新 `overrides_json`。 | **v1 已支持热配** |
| **`Q-02`** | `POC-2` 中 CSR 扁平邻接表 vs `[][]adjEdge` 二维切片在 2,000 任务规模下的 GC 与延迟实测对比 | 在 M0 `POC-2` 中同时跑两组基准压测，若单切片 CSR 预分配能将分配次数从 `4,000` 次降为 `1` 次，则直接锁死单切片 CSR 实现。 | **M0 (`POC-2`)** |
| **`Q-03`** | 依赖边延隔量 `lag_half_days` 采用“工作半天（Working Lag）”还是“自然日历半天（Elapsed/Calendar Lag，如水泥养护 7 自然天）” | v1 统一采用占项目管理 95% 场景的**工作半天延隔**；后续版本可在 `phg_dependencies` 扩展可选布尔位 `is_elapsed_lag` 支持自然日等待。 | **v1.2 演进预留** |
| **`Q-04`** | 多条并列关键路径（Multiple Critical Paths）按哪条主链在 PDF 一页纸周报中置顶展示 | `is_critical == 1` 全量标记所有 `TotalFloat == 0` 节点；当存在并列关键分支时，周报摘要优先按“关联最近里程碑 $\to$ 工期最长分支 $\to$ `sort_key` 字典序”确定性排序。 | **M2 (`D04` 协同对齐)** |
