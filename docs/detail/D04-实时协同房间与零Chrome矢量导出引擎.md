# D04 · 实时协同房间与零 Chrome 矢量导出引擎详细设计

| 文档属性 | 内容 |
| :--- | :--- |
| **文档编号** | `PHG-DOC-D04` |
| **版本号** | `v1.1.0` |
| **状态** | R-P2 红队收口冻结基线 |
| **所属模块短名** | `CLB`（实时协同） & `EXP`（矢量导出） |
| **代码包路径** | `internal/service/collab` · `internal/service/export` · `internal/platform/ext` |
| **归属物理存储** | 无独立新增物理表；内存态 `ProjectRoom` / `ExportByteCache`，事务读写 `PRJ`（`phg_projects`, `phg_milestones`, `phg_tasks`, `phg_baselines`）与 `CPM`（`phg_calendars`, `phg_dependencies`），审计事件投递 `GOV`（`phg_audit_logs`） |
| **错误码命名空间** | `PHG_CLB_*` · `PHG_EXP_*` |
| **上游依据** | [02-系统设计.md](../02-系统设计.md) `§1 (R1–R6)`、`§3.1`、`§5.1`、`§5.2`、`§6 (D1/D3/D5)`；[03-技术方案.md](../03-技术方案.md) `§1`、`§2`、`§3`、`§4.1–§4.5`、`§5`、`§6 (POC-1/POC-3)`；[04-开发计划.md](../04-开发计划.md) `§2 (M0/M2)`、`§3`；[05-SaaS商业模式与多租户架构方案.md](../05-SaaS商业模式与多租户架构方案.md) `§1.1`、`§3` |
| **关联兄弟文档** | `D01`（鉴权上下文、权限交集与实时会话吊销回调）、`D02`（WBS `task.move` 排序与里程碑/基线模型）、`D03`（`BitsetCalendar`、纯整数 `ValidateAndSolve` 与 `AuditProjectRisks`）、`D05`（安全 Webhook 投递触发）、`D06`（`L2` AI 提案不可变拓扑快照与原子确认合入）、`D07`（双层 Canvas 甘特与前端协同状态源）、`D08`（配额限流守卫与不可变审计） |
| **本文归属跨文档契约** | 1. WebSocket 实时端点 `GET /ws/v1/projects/:projectId` 握手鉴权、48B 二进制瞬态预览帧（`≤ 64B`）、`≤ 256B` 权威意图帧（含服务端生成 `sort_key` 的 `task.move`）、增量差量广播帧、每写命令 `exp` 复核与 `ext.CollabSessionRevoker` 毫秒级踢出/降权协议；<br>2. `ProjectRoom` 单协程 Actor 生命周期、`CollabCoordinator`（含 `GetImmutableTopologySnapshot` 与 `ApplyConfirmedProposal`）、HLC 混合逻辑时钟、`15ms` Write-Behind 按 `wbs_depth` 外键安全序合批事务、非阻塞 `persistNotifyCh` 防反向死锁与 `Per-User Inverse Op` 撤销/重做栈；<br>3. `CollabBroadcastBus` 与 `CollabSessionRevoker` 能力扩展接缝 Go Interface；<br>4. 零 Chrome 矢量 PDF 导出端点 `GET /api/v1/projects/:projectId/export/pdf`（含 `baselineId` 防跨项目 IDOR 校验）、`go:embed` `~600 KB` SIL OFL-1.1 纯 TrueType（`glyf/loca`）兜底子集 + 宿主机递归过滤 `OTTO/CFF` 动态子集化管线（彻底消灭无字体容器 `503`）、A3/A4 甘特与一页纸周报几何布局算法及内存字节缓存。 |

### 版本修订台账

| 版本 | 日期 | 修订说明 | 作者 / 审核状态 |
| :--- | :--- | :--- | :--- |
| `v1.0.0` | 2026-12-06 | 初版工业级详细设计：完整定义 `ProjectRoom` Actor 状态机、48B 瞬态帧与差量广播字节契约、HLC + 15ms 合批零锁死持久化、Per-User 逆操作撤销栈，以及纯 Go `gopdf + sfnt` 动态子集化甘特/一页纸周报矢量渲染引擎。 | 协同与导出架构组 |
| `v1.1.0` | 2026-12-06 | **R-P2 五路红队外科手术收口**：① `CollabCoordinator` 实现 `ext.CollabSessionRevoker`（`RevokeActor`/`DowngradeActorToViewer`/`RevokeAPIKey`）并在每次写命令与瞬态帧复核令牌 `exp`，杜绝成员移出或 Key 吊销后存量 WS 继续写库或收增量；② 废除带客户端 `sortKey` 的 `task.reorder`，统一为对齐 `D02` 的 `task.move`（`targetParentId/afterTaskId/beforeTaskId`），排期字段与 `cpm` 签名对齐 `D03`（`constraintStartSlot`、`BitsetCalendar`、`ValidateAndSolve`、`AuditProjectRisks`），里程碑字段对齐 `D02`（`name`/`predictedSlot`），暴露 `GetImmutableTopologySnapshot` 与 `ApplyConfirmedProposal` 对接 `D06`；③ `DBWriteCoalescer` 强制按 `wbs_depth ASC` 插入、`wbs_depth DESC` 删除防 `fk_phg_tasks_parent` 报错，回投改用 `atomic.Int64` + 非阻塞 `persistNotifyCh` 根除 `cmdCh` 满载反向死锁；④ `go:embed` 内置 Gzip `~600 KB` 的 SIL OFL-1.1 纯 TrueType 汉字兜底子集消灭 `503`，递归扫描 `/usr/share/fonts` 显式校验 `glyf/loca` 表跳过 `OTTO/CFF` 字面，并校验导出 `baselineId` 归属 `(tenant_id, project_id)` 防 IDOR。 | 协同与导出架构组（R-P2 冻结） |

---

## 1. 范围与职责

### 1.1 分阶段能力演进矩阵

| 演进阶段 | 子系统 | 核心交付能力 | 验收量化指标 |
| :---: | :---: | :--- | :--- |
| **M0 (POC)** | `CLB` | 单活跃项目单协程 `ProjectRoom` 原型、SQLite WAL 单写池 `15ms` Write-Behind 合批事务压测（`POC-1`）。 | 50 并发协作者拖拽 `SQLITE_BUSY == 0`，广播 `P99 < 25 ms` |
| **M0 (POC)** | `EXP` | `gopdf + sfnt` TrueType/TTC 动态字形提取、子集表重组、矢量甘特图块与折线绘制基准压测（`POC-3`）。 | 300 汉字 + 100 任务 PDF `< 350 KB`，热态 `P99 < 150 ms` |
| **M2 (核心闭环)** | `CLB` | `/ws/v1/projects/:projectId` 完整网关（Origin 校验、RBAC 交集守卫、48B 瞬态拖拽转发、权威 CPM 级联重算差量广播、Per-User `Ctrl+Z` 逆操作栈、`lastSeenRev` 断线增量补齐、空闲 `300s` 自动刷盘回收）。 | 单活跃房间常驻内存 `< 350 KB`；跨客户端撤销零误伤 |
| **M2 (核心闭环)** | `EXP` | A3/A4 横向矢量甘特 PDF（WBS 缩进表 + 日历底纹 + 基线虚影 + 关键路径红线 + 里程碑菱形 + 跨页分页）与《项目里程碑及关键风险一页纸周报》PDF 导出、`singleflight` 防击穿与字节 LRU 缓存。 | 零外部浏览器进程依赖；重复导出命中缓存耗时 `< 1 ms` |
| **SaaS / EE** | `CLB` & `EXP` | 注入 `CollabBroadcastBus`（Redis/NATS 分片路由）实现多副本水平扩展；PDF 页眉/页脚按套餐切换 `PortalBrandingProvider` 裂变条或企业 OEM 自定义签章。 | 免费租户 `6次/分` 限流精准拦截返回 `429/402` |

### 1.2 明确的非目标与模块物理边界

1. **不包含底层排期拓扑数学求解（归属 `D03`）**：`internal/service/collab` 与 `internal/service/export` 绝不自行编写正向/逆向时间递推、环路检测或风险打分逻辑，统一调用无状态纯函数 `cpm.ValidateAndSolve(solverInput)` 与 `cpm.AuditProjectRisks(riskAuditInput)`（日历统一采用不可变 `*cpm.BitsetCalendar`）。
2. **不包含富文本/大字段协同与 CRDT 字符级合并（归属 `D02`）**：任务标题、内部备注（`internal_note`）及外部交付物链接采用 REST `PATCH` 提交后由服务端路由至 `ProjectRoom` 串行落库并广播字段摘要，不引入 Yjs/Automerge 重型字节流。
3. **不包含 CSV 流式导入导出编解码（归属 `D02`）**：CSV 文件解析、4 MB 体积拦截与 OWASP 公式注入前缀消毒收口在 `internal/domain/project`，本文 `EXP` 专注纯 Go 零 Chrome 矢量 PDF 管线。
4. **不包含公开免登录门户 HTTP 路由与脱敏 DTO（归属 `D05`）**：免登录甲方门户仅走只读脱敏快照投影，不允许建立 `/ws/v1/projects/:projectId` WebSocket 实时写/读会话。
5. **物理禁止调用任何外部渲染进程**：严禁通过 `os/exec` 唤起 `chromium`、`wkhtmltopdf`、`libreoffice` 或 `fc-list` 外部子进程，100% 字体解析与矢量路径输出在 Go 进程内存内完成。

---

## 2. 需求追踪（Traceability Matrix）

| 上游来源 | 原始刚性约束与决策要求 | 本文落点章节 |
| :--- | :--- | :--- |
| **`《02》R1` / `《03》§3`** | `CGO_ENABLED=0` 纯 Go 编译 `≤ 18 MiB`（含内嵌 `~600 KB` SIL OFL-1.1 纯 TrueType 汉字兜底子集），仅使用白名单库 `coder/websocket`、`signintech/gopdf`、`x/image/font/sfnt`，冷启动 `< 50 ms`，空闲 RSS `< 25 MB`。 | `§4.3`, `§6.4`, `§9.2` |
| **`《02》R2` / `《03》§4.4.3`** | WebSocket 甘特拖拽瞬态预览帧 `≤ 64 Bytes`（默认 48B 二进制帧，0 落盘），松手权威排期意图帧 `≤ 256 Bytes`（`task.move` 仅传锚点 ID 禁客户端 `sortKey`），仅下发增量变更节点。 | `§5.2`, `§5.3`, `§5.4` |
| **`《02》R3` & `D5`** | 单协程权威调用整数 CPM `cpm.ValidateAndSolve` 重算（`P99 < 2.0 ms`），显式/隐式环 `100%` 原子回滚内存态并单播 `PHG_CPM_CYCLE_DETECTED`，不污染房间状态。 | `§6.1`, `§6.2` |
| **`《02》R4` & `D3`** | 零 Chrome 动态 TrueType 子集化直出中文矢量甘特与一页纸周报 PDF，300 汉字 + 100 任务体积 `< 350 KB`、热缓存 `P99 < 150 ms`，极简无字体容器零 `503`。 | `§5.5`, `§6.4`, `§6.5`, `§6.6` |
| **`《02》R5`** | Per-User 逆操作撤销/重做栈，`Ctrl+Z` 精准回退本人上次变更（含 `L2` AI 提案整包单步撤回）并触发权威 CPM 级联重算，绝不误撤队友修改。 | `§4.1.4`, `§6.3` |
| **`《02》R6` / `《03》§1`** | 单项目单 Goroutine `ProjectRoom` + HLC 混合逻辑时钟 + `15ms` Write-Behind 按 `wbs_depth` 外键安全序合批写入 SQLite 单写池（`MaxOpenConns=1, WAL`），50 并发广播 `P99 < 25 ms`、`SQLITE_BUSY == 0`，重启 Hash 100% 一致。 | `§3.2`, `§4.2`, `§6.2` |
| **`《02》§5.2`** | 定义 `CollabBroadcastBus` 与 `CollabSessionRevoker` 能力扩展接缝（CE 内存直发 vs SaaS/EE 多节点分片路由总线，以及毫秒级权限吊销同步）。 | `§5.6` |
| **`《03》§4.3` & `§4.5`** | 强制校验 `RequestContext` 与 API Key 实时权限交集，每次写命令复核 `exp` 并响应 `CollabSessionRevoker` 实时踢出/降权；`L2` AI 提案经 `ApplyConfirmedProposal` 串行核销落盘，`L3`/CSV 导入经 `NotifyBulkSnapshotReload` 刷新权威快照。 | `§5.1`, `§5.6`, `§6.1`, `§7.1` |
| **`《04》§3` / `《05》§1.1, §3`** | 活跃房间空闲 `300s` 自动刷盘卸载（内存 `< 350 KB`/热房间）；宿主机递归探测 `glyf/loca` 纯 TrueType 字体 + 内嵌 `~600 KB` OFL-1.1 兜底子集；PDF 导出校验 `baselineId` 防 IDOR 并按套餐配额限流（`free` 6次/分）。 | `§3.2`, `§4.3`, `§6.4`, `§7.1` |

---

## 3. 领域模型与状态机

### 3.1 协同与导出子系统核心实体关系（ER 图）

```mermaid
erDiagram
    ROOM_HUB ||--o{ PROJECT_ROOM : manages
    ROOM_HUB ||--|| DB_WRITE_COALESCER : batches_to
    PROJECT_ROOM ||--o{ CLIENT_SESSION : hosts
    PROJECT_ROOM ||--|| HLC_CLOCK : advances
    PROJECT_ROOM ||--|| WRITE_BEHIND_BUFFER : stages
    PROJECT_ROOM ||--o{ DELTA_LOG_RING : caches_recent
    PROJECT_ROOM ||--o{ USER_UNDO_STACK : isolates_per_actor
    USER_UNDO_STACK ||--o{ INVERSE_OP_ENTRY : records

    EXPORT_ENGINE ||--|| FONT_RESOLVER : locates_ttf
    FONT_RESOLVER ||--o{ FONT_SUBSET_CACHE : caches_glyph_metrics
    EXPORT_ENGINE ||--o{ PDF_BYTE_LRU_CACHE : memoizes
    EXPORT_ENGINE }o--|| PROJECT_ROOM : reads_consistent_rev
```

| 运行时核心实体 | 所属包 | 职责与核心不变量约束 |
| :--- | :--- | :--- |
| **`RoomHub`** | `service/collab` | 进程级房间注册表（`sync.Map` 窄锁管理 `projectKey -> *ProjectRoom`），保障同一 `(tenantID, projectID)` 在任意时刻至多存在 **1 个活跃 `ProjectRoom` 实例**，并维护 `(tenantID, actorID)` / `(tenantID, keyID)` 反向会话索引支撑 `CollabSessionRevoker` `O(1)` 精确吊销与降权。 |
| **`ProjectRoom`** | `service/collab` | 单项目单 Goroutine 事件循环 Actor，持有内存态权威 `RoomSnapshot`、当前乐观锁修订号 `memRev`、原子已落盘水位 `persistedRev (atomic.Int64)`、独立非阻塞刷盘通知通道 `persistNotifyCh (cap=1)`、在线成员槽位表 `peers` 与增量环缓冲 `DeltaLogRing`。**除该专属协程外，任何外部协程严禁直接读写 `RoomSnapshot` 内部字段。** |
| **`ClientSession`** | `service/collab` | 单个 WebSocket 连接封装，绑定鉴权 `RequestContext`、凭证标识 `keyID`、令牌硬过期时间 `tokenExpMs`、房间内紧凑 2 字节槽位号 `peerSlot (1..65535)`、只读/读写能力标志 `canWrite`、有界发送队列 `sendCh (cap=64)` 及瞬态帧令牌桶。 |
| **`DBWriteCoalescer`** | `service/collab` | 全局单写池事务合批器，汇聚各活跃房间 `15ms` 窗口到期的 `WriteBehindBatch`，按 `wbs_depth ASC` 插入、`wbs_depth DESC` 删除自引用外键安全序在 SQLite `WriteDB (MaxOpenConns=1)` 上合并为单次 `BEGIN IMMEDIATE ... COMMIT` 原子事务提交，并通过原子水位 + 非阻塞 `persistNotifyCh` 回传确认。 |
| **`UserUndoStack`** | `service/collab` | 按 `actorID` 物理隔离的双栈结构（`undo[]` + `redo[]`，单用户上限 `50` 步），记录用户显式输入的**逆向意图（Inverse Op / Compound Inverse Op）**与目标字段应用版本号 `appliedRev`，不静态固化下游级联计算值。 |
| **`ExportEngine`** | `service/export` | 零 Chrome 矢量 PDF 渲染编排器，整合 `baselineId` 归属校验、`singleflight.Group` 并发合并、`PDFByteLRUCache` 短时内存缓存、纯 TrueType（`glyf/loca`）4 级探测 + 内嵌 OFL 兜底子集化器与甘特/周报两套版式几何布局引擎。 |

### 3.2 `ProjectRoom` 房间生命周期状态机

```mermaid
stateDiagram-v2
    [*] --> loading : 首个 WS 握手或写请求路由命中冷项目
    loading --> active : ReadDB 加载快照 + 获取预编译 BitsetCalendar 成功
    loading --> idle_evicted : 项目不存在或 DB 读取失败 (清理注册槽位)

    active --> active : 串行处理瞬态预览 / 权威重算 / AI 提案合入 / Undo / 成员踢出或降权
    active --> flushing : 15ms 脏批定时器触发 或 最后连接断开满 300s 或 进程优雅停机

    flushing --> active : persistNotifyCh 确认落盘成功 且 (在线连接数 > 0 或 空闲未满 300s)
    flushing --> idle_evicted : 脏批落盘成功 且 在线连接数 == 0 且 空闲已满 300s
    flushing --> active : 落盘瞬时失败触发退避重试 (< 3 次，冻结新写命令或回退快照)
    flushing --> idle_evicted : 连续 3 次致命落盘失败 (广播 resync_required 并强制卸载自愈)

    idle_evicted --> [*]
```

#### `ProjectRoom` 状态转换约束矩阵

| 当前状态 | 触发事件 / 请求行为 | 目标状态 | 允许性与动作语义 | 失败返回码 / `details.reason` |
| :---: | :--- | :---: | :--- | :--- |
| `loading` | 其他并发 WS 握手 / 写请求到达 | `loading` -> `active` | 阻塞等待 `readyCh` 信号（最长 `3s`），复用同一加载结果，严禁重复查询 DB | 超时返回 `PHG_CLB_ROOM_LOAD_TIMEOUT` / `LOAD_DEADLINE_EXCEEDED` |
| `active` | 收到 `48B` 瞬态拖拽帧 (`canWrite=true`) | `active` | 复核 `tokenExpMs > nowMs`、校验帧长 `≤ 64B` 与节流窗口，纯内存扇出转发给房间内其余在线会话，**不递增 `rev`、不触发刷盘** | 过期 Close `4401`；越权返回 `PHG_CLB_READ_ONLY_MEMBER`；超长返回 `PHG_CLB_FRAME_TOO_LARGE` |
| `active` | 收到 `≤ 256B` 权威排期意图 / `collab.undo` | `active` | 复核 `tokenExpMs > nowMs` 与 `canWrite` → 推进 HLC → 内存克隆试算 `cpm.ValidateAndSolve` → 无环则提交内存态、`memRev++`、写 `DeltaLogRing`、挂起 `15ms` 脏批定时器并立即广播 `delta` | 令牌过期返回 `PHG_CLB_TOKEN_EXPIRED` 并 Close `4401`；成环返回 `PHG_CPM_CYCLE_DETECTED`；滞后超窗返回 `PHG_CLB_REV_TOO_OLD` |
| `active` | 收到 `D06` 已核销 `L2` AI 提案 (`ApplyConfirmedProposal`) | `active` | 房间单协程内严格校验 `memRev == expectedRev`、配额与 `cpm.ValidateAndSolve`，同步通过 `DBWriteCoalescer` 落盘推进 `memRev` 与 `persistedRev`、压入单步 Compound Undo 并广播 `delta` | 版本漂移返回 `ErrRevConflict`（由 `D06` 置为 `superseded`） |
| `active` | 收到 CSV 全量导入或 `L3` 管理动作已落库通知 (`NotifyBulkSnapshotReload`) | `active` | 重新加载 DB 最新权威行，清空跨大版本失效的 `DeltaLogRing` 与冲突 Undo 项，向全员广播 `room.snapshot_changed` | 房间已删除时广播 `PHG_CLB_PROJECT_DELETED` 并关闭全部 WS |
| `active` | 收到 `CollabSessionRevoker` 吊销/降权指令 | `active` | `RevokeActor` / `RevokeAPIKey` 立即从 `sessions` 摘除会话并发送 Close `4403/4401`（彻底终止后续写与 `delta` 订阅）；`DowngradeActorToViewer` 置 `canWrite=false` 并单播 `session.perm_updated` | — |
| `active` | `dirty == true` 且距首次标脏满 `15ms` | `flushing` | 打包 `[persistedRev.Load()+1 .. memRev]` 合并后的最终行状态投递给 `DBWriteCoalescer` | — |
| `active` | `len(sessions) == 0` 持续满 `300s`（空闲驱逐计时器） | `flushing` | 若 `dirty == true` 先同步刷盘；在 `RoomHub` 摘除路由指针后转 `idle_evicted` 释放 `< 350 KB` 房间内存 | 新连接恰在摘除瞬间到达时，等待摘除完成后重新走 `loading` |
| `flushing` | 落盘期间到达新的客户端写命令 / 刷盘结果回传 | `flushing` -> `active` | 客户端命令在 `cmdCh (cap=128)` 有界排队（饱和快速拒绝）；而 `DBWriteCoalescer` 通过原子更新 `persistedRev` + 独立非阻塞 `persistNotifyCh (cap=1)` 唤醒房间，**与 `cmdCh` 物理分离绝不互锁** | 队列饱和返回 `PHG_CLB_ROOM_BUSY` (`retryable: true`) |
| `idle_evicted` | 任意延迟闭包消息投递 | `idle_evicted` | 丢弃并返回 `errRoomEvicted`，调用方由 `RoomHub.GetOrCreate` 透明重路由至新实例 | — |

### 3.3 WebSocket `ClientSession` 会话状态机

```mermaid
stateDiagram-v2
    [*] --> handshaking : HTTP Upgrade GET /ws/v1/projects/:projectId
    handshaking --> syncing : Origin + JWT/Key + RBAC 校验通过 (记录 keyID 与 tokenExpMs)
    handshaking --> closed : 401 / 403 / 404 / 429 握手拒绝

    syncing --> joined : 比对 lastSeenRev 下发 room.welcome (含增量差量或快照回退指令)
    joined --> joined : 收发瞬态帧 / 排期命令 (每写复核 tokenExpMs) / delta 广播 / DowngradeActorToViewer 实时降为只读
    joined --> closing : 慢消费者溢出 (4408) 或 RevokeActor (4403) 或 RevokeAPIKey / 令牌 exp 到期 (4401) 或 收到 Close
    closing --> closed : 从房间 sessions 表摘除停止收发 delta + 发送 WS Close Frame 并回收 peerSlot
    closed --> [*]
```

### 3.4 零 Chrome PDF 导出管线状态机

```mermaid
stateDiagram-v2
    [*] --> quota_and_acl : GET /api/v1/projects/:projectId/export/pdf
    quota_and_acl --> baseline_check : RBAC export:read/project:read + 套餐导出限流通过
    quota_and_acl --> rejected : 404 项目不存在或越权 / 403 权限不足 / 429 速率超限 / 402 配额引导

    baseline_check --> cache_lookup : baselineId 为空/none 或已校验归属同一 (tenant_id, project_id)
    baseline_check --> rejected : baselineId 跨项目或不存在 (404 PHG_PRJ_BASELINE_NOT_FOUND)

    cache_lookup --> stream_response : 命中 PDFByteLRUCache (X-PhaseGrid-Export-Cache: HIT)
    cache_lookup --> singleflight_render : 缓存未命中，按安全绑定 cacheKey 合并并发渲染

    singleflight_render --> font_subsetting : 提取权威快照 (优先活跃 ProjectRoom 一致性读) + 扫描唯一字符集
    font_subsetting --> vector_drawing : 4 级纯 TrueType (glyf/loca) 探测 + 内嵌 ~600KB OFL-1.1 汉字子集保底 (零 503!)
    vector_drawing --> stream_response : gopdf 输出压缩字节流 (< 350KB) 并写入 PDFByteLRUCache
```

---

## 4. 数据与存储设计

### 4.1 内存态核心数据结构 Schema

#### 4.1.1 HLC 混合逻辑时钟（`internal/platform/hlc`）

| 字段名 | Go 类型 | 约束与位宽 | 作用说明 |
| :--- | :--- | :--- | :--- |
| `WallTimeMs` | `int64` | `> 1700000000000` (UTC Unix ms) | 物理单调壁钟毫秒，绝不随 NTP 回拨倒退；客户端携带时间超前服务端 `> 60,000 ms` 时强制钳制为服务端当前毫秒 |
| `Logical` | `uint16` | `0 .. 65535` | 同一物理毫秒内的单调递增序号；溢出 `65535` 时推进 `WallTimeMs + 1` 并归零 |
| `NodeID` | `uint16` | `0 .. 65535` | 单机模式固定为 `1`；多副本模式由节点注册号注入，用于同毫秒同逻辑序确定性打破平局 |

- **紧凑字符串编码**：`<13位十进制WallTimeMs>:<4位hex Logical>:<4位hex NodeID>`（固定 `23 Bytes` ASCII，字典序与因果偏序 100% 同构）。

#### 4.1.2 `ProjectRoom` 与任务字段级水位结构（`internal/service/collab`）

```go
type FieldKind uint8

const (
    FieldSchedule FieldKind = iota + 1 // constraintStartSlot / durationHalfDays（严格对齐 D03 排期输入域）
    FieldStatus                        // status / progressPct
    FieldOrder                         // parentTaskID / wbsDepth / sortKey（由 task.move 服务端生成）
    FieldMeta                          // title / assigneeID / milestoneID
)

type FieldStamp struct {
    AppliedRev int64
    HLC        hlc.Timestamp
    ActorID    string // usr_<20chars>
}

type RoomTaskState struct {
    Task       project.Task              // 权威任务实体（含最新 CPM ValidateAndSolve 计算出的 startSlot/endSlot/lsSlot/lfSlot/totalFloatHalfDays/freeFloatHalfDays/isCritical）
    FieldMarks [5]FieldStamp             // 按 FieldKind 索引的最后人工修改水位，支撑防误撤队友修改与细粒度冲突仲裁
    DirtyFlags uint8                     // 标记待刷盘列集合（bit0: 新建, bit1: 更新排期/状态/排序, bit2: 删除）
}

type ClientSession struct {
    peerSlot      uint16
    actorID       string // usr_<20chars>
    principalType string // user_jwt | api_key
    keyID         string // phg_key 调用时绑定 key_<20chars>，供 RevokeAPIKey O(1) 精准踢出
    tokenExpMs    int64  // JWT exp*1000 或 API Key expires_at_ms；每次写命令、瞬态帧与 25s 心跳强制复核
    canWrite      bool   // 仅房间协程读写；DowngradeActorToViewer 时实时置 false
    sendCh        chan outboundFrame // cap=64
}

type persistSignal struct {
    toRev    int64
    fatalErr error
}

type ProjectRoom struct {
    tenantID        string
    workspaceID     string
    projectID       string
    anchorStartSlot int
    memRev          int64                           // 内存最新权威修订号（仅房间单协程修改）
    persistedRev    atomic.Int64                    // SQLite/PG 已确认落盘原子水位（DBWriteCoalescer 无锁推进）
    persistNotifyCh chan persistSignal              // cap=1 独立非阻塞唤醒通道，彻底解耦 cmdCh 防反向死锁
    clock           hlc.Clock
    calendar        *cpm.BitsetCalendar             // O(1) 位图编译不可变日历（对齐 D03）
    tasks           map[string]*RoomTaskState       // key: tsk_... (单项目上限由套餐配额守卫约束)
    deps            map[string]cpm.DependencyEdge   // key: dep_...
    milestones      map[string]project.Milestone    // key: mls_... (含 name / targetSlot / predictedSlot / status)
    criticalIDs     []string                        // 当前关键路径有序任务 ID 切片
    sessions        map[uint16]*ClientSession       // key: peerSlot (1..65535)，单房间默认并发上限 200 连接
    undoStacks      map[string]*UserUndoStack       // key: actorID，LRU 上限 64 个活跃用户栈
    deltaRing       *DeltaLogRing                   // 固定容量 256 槽位的环形增量广播日志
    dirtyBatch      *WriteBehindBatch               // 当前 15ms 窗口累积脏集合
    cmdCh           chan roomEnvelope               // 单协程串行信箱 (cap=128)
    idleTimer       *time.Timer                     // 300s 零连接自动卸载计时器
}
```

#### 4.1.3 `WriteBehindBatch` 合批缓冲契约

| 字段名 | 类型 | 容量 / 约束 | 合批折叠规则（Coalescing Rules）与外键序约束 |
| :--- | :--- | :--- | :--- |
| `TenantID` | `string` | `^tnt_[0-9a-hjkmnp-tv-z]{20}$` | 强绑定租户隔离条件 |
| `ProjectID` | `string` | `^prj_[0-9a-hjkmnp-tv-z]{20}$` | 强绑定项目主键 |
| `FromRev` | `int64` | `== persistedRev.Load()` | 事务前置乐观锁断言基准版本 |
| `ToRev` | `int64` | `== memRev (> FromRev)` | 落盘成功后写回 `phg_projects.rev` 的目标版本 |
| `UpsertTasks` | `map[string]project.TaskRow` | `≤ 20,000` | 15ms 内同一 `tsk_...` 被连续改期或级联重算 10 次，仅保留 `ToRev` 最终态 **1 次落盘**；若同窗口内先新建后删除，直接互相抵消零 SQL。**落盘前强制提取切片按 `(WBSDepth ASC, ID ASC)` 升序排序**，保证父任务恒先于子任务插入/更新 |
| `DeleteTasks` | `map[string]DeletedTaskMeta` | 含 `{ID, WBSDepth}` | 批量删除任务集合（带 `tenant_id` 与 `project_id` 复合过滤）。**落盘前强制按 `(WBSDepth DESC, ID ASC)` 降序排序**，保证子孙任务恒先于父任务删除 |
| `UpsertDeps` | `map[string]cpm.DependencyEdge` | — | 新增/更新依赖边集合（在 `UpsertTasks` 之后执行） |
| `DeleteDepIDs` | `map[string]struct{}` | — | 移除依赖边集合（在 `DeleteTasks` 之前执行） |
| `UpsertMilestones`| `map[string]project.Milestone` | — | 里程碑 `predictedSlot` / `status` 联动更新集合（在 `UpsertTasks` 之前执行，满足 `fk_phg_tasks_milestone`） |
| `ProjectHealth` | `string` | `on_track \| at_risk \| off_track` | 项目汇总健康度与 `calc_start_slot / calc_end_slot` 同步更新 |
| `FirstDirtyAt` | `time.Time` | 单窗口最长驻留 `15 ms` | 首个脏变更启动 `15ms` 单次定时器（非滑动重置，防高频拖拽无限饿死刷盘！） |

#### 4.1.4 `Per-User Inverse Op` 撤销/重做栈结构

| 字段名 | 类型 | 必填 / 上限 | 说明 |
| :--- | :--- | :--- | :--- |
| `EntryID` | `uint64` | 房间内单调递增 | 撤销条目唯一序号 |
| `ActorID` | `string` | `^usr_[0-9a-hjkmnp-tv-z]{20}$` | 归属操作人，严格隔离在 `undoStacks[ActorID]` |
| `AppliedAtRev` | `int64` | `>= 1` | 正向操作生效时的房间修订号 |
| `FieldKind` | `FieldKind` | 枚举 `1..4`（复合提案为 `0`） | 本次变更触碰的输入字段域 |
| `TargetID` | `string` | `tsk_...` / `dep_...` / `prp_...` | 目标任务、依赖边或 `L2` 提案 ID |
| `ForwardIntent` | `AuthoritativeCmd` | 单步或 `CompoundOps[]` | 供 `Ctrl+Shift+Z`（Redo）重新执行的正向输入意图 |
| `InverseIntent` | `AuthoritativeCmd` | 单步或 `CompoundOps[]` | 供 `Ctrl+Z`（Undo）执行的逆向输入意图（如原 `constraintStartSlot`、原 `durationHalfDays`、原 `task.move` 父节点与兄弟锚点、反向 `dependency.unlink/link`，或 `L2` AI 提案整包原子逆向删除/还原指令集） |

- **容量与淘汰边界**：每个 `(ProjectRoom, ActorID)` 维护 `MaxUndoDepth = 50` 步环形栈（超限自动挤出最老第 1 步）与 `MaxRedoDepth = 50` 步栈；单用户双栈内存占用 `< 12 KB`；单房间最多保留最近活跃的 `64` 名用户撤销栈，房间空闲 `300s` 进入 `idle_evicted` 时随房间一并释放。

### 4.2 双库兼容持久化 SQL 规范与自引用外键安全序（零新增未登记表）

`DBWriteCoalescer` 在单次数据库事务中将 `1..M` 个活跃房间的 `WriteBehindBatch` 原子刷入 `PRJ / CPM` 既有物理表，严格遵守《03》§4.2 双库兼容铁律：

1. **连接池隔离与同事务句柄传播**：
   - SQLite 模式：强制走全局唯一 `WriteDB`（`MaxOpenConns=1`, `MaxIdleConns=1`, 启动开启 `_txlock=immediate` 及 `PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;`）；任何需在同一写事务内联动写入不可变审计表的同步操作必须通过 `db.ContextWithTx(ctx, tx)` 传递事务句柄，严禁在事务内二次向 `WriteDB` 申请连接触发自我死锁；
   - PostgreSQL 模式：走 `pgxpool` 标准 `READ COMMITTED` 事务。
2. **乐观锁版本防脑裂校验（Step 1）**：
   ```sql
   UPDATE phg_projects
      SET rev = ?,
          health_status = ?,
          calc_start_slot = ?,
          calc_end_slot = ?,
          updated_at_ms = ?
    WHERE tenant_id = ?
      AND id = ?
      AND rev = ?;
   ```
   若受影响行数 `rowsAffected != 1`，说明外部存在绕过 `RoomHub` 的异常写冲突，立即 `ROLLBACK` 事务并通过非阻塞通道通知该 `ProjectRoom` 从数据库重新加载权威快照。
3. **严格防外键冲突 6 步确定性落盘序（根绝 Go `map` 随机遍历触发 `fk_phg_tasks_parent` 报错）**：
   由于 SQLite（`foreign_keys=ON`）与 PostgreSQL 均为语句级立即外键检查，若直接遍历 Go `map[string]TaskRow` 随机先插入 `wbs_depth=2` 的子任务而后插入 `wbs_depth=1` 的新建父任务（或先删父任务再删子任务），将立即触发 `fk_phg_tasks_parent` 自引用外键报错！因此每个房间批次在同一事务内**强制按以下 6 步确定性拓扑序执行**：
   - **Step 1**：`UPDATE phg_projects ... WHERE rev = ?`（乐观锁版本推进）；
   - **Step 2**：`UpsertMilestones`（按 `ID ASC` 排序执行 `INSERT INTO phg_milestones ... ON CONFLICT(id) DO UPDATE`，确保任务引用的 `milestone_id` 已存在）；
   - **Step 3**：`DeleteDepIDs`（按 `ID ASC` 排序执行 `DELETE FROM phg_dependencies WHERE tenant_id = ? AND project_id = ? AND id = ?`）；
   - **Step 4**：**`UpsertTasks` 强制提取切片按 `(WBSDepth ASC, ID ASC)` 升序排序后执行**：确保 `wbs_depth=1` 根任务恒先于 `wbs_depth=2..5` 子孙任务执行 `INSERT ... ON CONFLICT(id) DO UPDATE SET ... WHERE phg_tasks.tenant_id = excluded.tenant_id AND phg_tasks.project_id = excluded.project_id`（即使同窗口发生父子对调，新根 `parent_task_id = NULL` 亦恒先更新）；
   - **Step 5**：`UpsertDeps`（按 `ID ASC` 排序执行 `INSERT INTO phg_dependencies ... ON CONFLICT(id) DO UPDATE`）；
   - **Step 6**：**`DeleteTasks` 强制提取切片按 `(WBSDepth DESC, ID ASC)` 降序排序后执行**：从最深叶节点（`depth=5`）逐层向上删至顶层父节点（`depth=1`），100% 零外键冲突兼容 SQLite 3.24+ 与 PostgreSQL 15+。

### 4.3 导出引擎字体子集与 PDF 字节缓存结构

| 缓存组件 | 键结构 | 单项上限 | 全局总容量上限 | 淘汰与失效策略 |
| :--- | :--- | :---: | :---: | :--- |
| **`FontParsedHandle`** | `fontSourceID + fileMtimeNs` | 只读 `mmap`/共享视图（宿主机纯 TrueType 零堆拷贝；无字体容器首次导出时 `sync.Once` 解压内嵌 `~600 KB` OFL 兜底子集占 `~1.4 MiB`） | 最多持有 `2` 个主备纯 TrueType（`glyf/loca`）字体句柄 | 启动探测显式校验 `glyf` 表存在性并缓存字面偏移，宿主机命中时常驻堆开销 `< 400 KB` |
| **`FontGlyphLRUCache`** | `(fontID uint8, r rune)` | `32 Bytes`（存 `sfnt.GlyphIndex` + `advanceWidth` + `bbox`） | `4,096` 个常用字形槽位（`~128 KB`） | 标准线程安全分片 LRU，避免每次导出重复查 `cmap` 与 `hmtx` |
| **`PDFByteLRUCache`** | `tenantID:projectID:r<rev>:b<validatedBslID>:<layout>:<paper>:<scale>:<brandHash>` | 单份 PDF `≤ 1,024 KB`（超 1MB 大图直接流式响应不入缓存） | 全局硬上限 **`16 MiB`**（约 60~100 份 PDF） | 双重淘汰：`TTL = 300s` + 字节总大小超 `16 MiB` 按 LRU 驱逐；必须在校验项目权限与 `baselineId` 归属 `(tenantID, projectID)` 通过后方可读写缓存 |

---

## 5. 接口与协议设计

### 5.1 WebSocket 实时协同握手契约

- **端点签名**：`GET /ws/v1/projects/:projectId?lastSeenRev=<int64>`
- **路径与查询参数**：
  - `projectId`（必填）：严格匹配 `^prj_[0-9a-hjkmnp-tv-z]{20}$`；
  - `lastSeenRev`（选填，默认 `0`）：客户端本地持有的最后权威版本号，用于断线增量补齐判定。
- **握手鉴权（严禁 URL Query 明文传 Token）**：
  1. 浏览器工作台优先通过同源 `HttpOnly; SameSite=Strict` 会话 Cookie，或通过标准 WebSocket 子协议头 `Sec-WebSocket-Protocol: phg.collab.v1, phg.auth.<short_ws_ticket_or_jwt>` 传递凭证；
  2. CLI / 桌面集成客户端支持标准 `Authorization: Bearer <jwt_or_phg_key>` 或 `X-PhaseGrid-Key` 请求头；
  3. **安全硬拦截**：若检测到 URL Query 中包含 `token=`、`key=`、`jwt=` 参数，网关直接返回 `400 PHG_CLB_TOKEN_IN_QUERY_FORBIDDEN`，阻断凭证写入反代 Access Log 的泄密路径。
- **`Origin` 防跨站劫持（CSWSH）校验**：
  - 若请求携带 `Origin` 头，必须严格匹配服务端配置的 `AllowedOrigins` 白名单或与当前 `Host` 同源（协议 + 主机名 + 端口完全一致）；缺失（浏览器必带）或不匹配立即拒绝升级并返回 `403 PHG_CLB_ORIGIN_FORBIDDEN`。
- **RBAC、实时权限交集与会话过期锚定**：
  - 解析 `RequestContext` 后校验 `(TenantID, WorkspaceID, ActorID)` 成员身份并与 API Key `AllowedScopes`、`AllowedProjects` 求交集（遵守《03》§4.3），跨租户或无 `project:read` 权限统一返回 `404 PHG_PRJ_NOT_FOUND`；
  - 有效权限含 `project:read` 即可入房订阅；仅当有效权限同时含 `task:write`（角色 `owner / admin / member`）时，`session.canWrite = true`；
  - 握手成功构造 `ClientSession` 时强制记录凭证 `keyID` 与过期毫秒时间戳 `tokenExpMs`（JWT `exp * 1000` 或 API Key `expires_at_ms`），注册入 `RoomHub` 反向会话表以接受 `ext.CollabSessionRevoker` 实时踢出/降权管理。

### 5.2 紧凑瞬态拖拽预览帧（Transient Frame · 固定 `48 Bytes` 二进制，`≤ 64 Bytes`）

在用户按住鼠标拖动甘特条或拉伸工期过程中，客户端以最高 `30 Hz`（间隔 `≥ 33 ms`）节流发送瞬态预览帧，服务端**先校验 `session.canWrite == true` 且未超 `tokenExpMs`，再纯内存校验并扇出转发，0 落盘、0 触发 CPM 全图重算**。

- **逻辑语义模型（对齐《03》§4.4.3）**：`{"t":"p","u":"usr_...","k":"tsk_...","s":8124,"e":8130}`
- **生产级线缆二进制布局（WebSocket `MessageBinary` Opcode `0x02`，定长 `48 Bytes`）**：
  因完整 `usr_<20chars>` + `tsk_<20chars>` 若以冗长 ASCII JSON 传输将达 `89 Bytes` 击穿 `R2 (≤ 64 Bytes)` 红线，线缆层将 20 位小写 Crockford-Base32 ID（`20 × 5 = 100 bits`）无损双向编解码为定长 `16 Bytes`（高 28 位补零），实现 **100% 无损且无状态字典依赖的 `48 Bytes` 极速帧**：

```text
 0                   1                   2                   3
 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|  Magic (0x50) |OpType |DragMod|       PeerSlot (uint16)       |  Bytes 0..3
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                                                               |
+               ActorID Raw 100-bit (16 Bytes BE)               +  Bytes 4..19
|         (无损双向还原 "usr_" + 20位 Crockford-Base32)           |
|                                                               |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                                                               |
+               TaskID Raw 100-bit (16 Bytes BE)                +  Bytes 20..35
|         (无损双向还原 "tsk_" + 20位 Crockford-Base32)           |
|                                                               |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                  PreviewStartSlot (int32 BE)                  |  Bytes 36..39
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                   PreviewEndSlot (int32 BE)                   |  Bytes 40..43
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                   ClientTransientSeq (uint32)                 |  Bytes 44..47
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
Total = 48 Bytes (严格 <= 64 Bytes)
```

| 字节偏移 | 字段名 | 类型 | 取值与安全校验规则 |
| :---: | :--- | :---: | :--- |
| `0` | `Magic` | `uint8` | 固定 `0x50`（ASCII `'P'`，标识 PhaseGrid 紧凑瞬态协议 v1） |
| `1` | `OpType & DragMod` | `uint8` | 高 4 位：`0x1` 任务拖拽预览，`0x2` 悬停/选中焦点释放；低 4 位：`0x1` 平移，`0x2` 改左端，`0x3` 改右端 |
| `2..3` | `PeerSlot` | `uint16` | 上行客户端填 `0`（**服务端强制覆写为会话真实 `peerSlot` 与 `ActorID`，严防客户端伪造他人身份！**） |
| `4..19` | `ActorIDBits` | `[16]byte` | 上行忽略并由服务端强制覆写为当前 `session.ActorID` 的 100-bit 编码 |
| `20..35` | `TaskIDBits` | `[16]byte` | 解码后校验属于当前 `ProjectRoom.tasks`，不存在则静默丢弃 |
| `36..39` | `PreviewStartSlot` | `int32` | 合法范围 `[-36500, 146000]`，`PreviewStartSlot <= PreviewEndSlot` |
| `40..43` | `PreviewEndSlot` | `int32` | 合法范围 `[-36500, 146000]` |
| `44..47` | `ClientTransientSeq` | `uint32` | 客户端单调序号，接收端丢弃 `<= lastSeq` 的乱序包 |

> **紧凑文本调试兼容模式**：同时支持房间槽位索引压缩 JSON 帧 `{"t":"p","u":2,"k":"tsk_01j9x8k2m4n6p8q0r2s4","s":8124,"e":8130}`（**`64 Bytes`**，其中 `u` 为 `room.welcome` 下发的整型 `peerSlot`），任意瞬态帧总长度 `> 64 Bytes` 一律硬拦截。

### 5.3 权威排期意图命令帧（Authoritative Command Frame · `≤ 256 Bytes`）

当用户拖拽甘特条松手、在看板拖卡片流转状态、移动 WBS 层级/排序、连线创建依赖或按下 `Ctrl+Z / Ctrl+Shift+Z` 时，通过 WebSocket `MessageText` 发送紧凑 JSON 命令帧（硬上限 **`256 Bytes`**）：

#### 支持的 WS 实时 `Op` 清单（全面对齐 `D02` 与 `D03` 契约）

| `op` 标识 | 风险分级 | 必填载荷字段 | 字节数典型值 | 语义说明 |
| :--- | :---: | :--- | :---: | :--- |
| `task.reschedule` | `L1` | `taskId`, `constraintStartSlot`, `baseRev` (可选 `durationHalfDays`) | `~132 B` | 严格对齐 `D03`：设定或清除（`-1`）叶任务 `SNET` 约束槽位或同时调整 `durationHalfDays`，自动顺延调休节假日并调用 `cpm.ValidateAndSolve` 重算全图 |
| `task.status_change` | `L1` | `taskId`, `status`, `progressPct`, `baseRev` | `~124 B` | 敏捷看板/树表快速流转 7 态状态与完成度百分比（`cancelled` 互转同步重算 CPM） |
| `task.move` | `L1` | `taskId`, `targetParentId`, `afterTaskId`, `beforeTaskId`, `baseRev` (可选 `mode`, `targetStatus`) | `~186 B` | **已废除带客户端 `sortKey` 的 `task.reorder`**，统一对齐 `D02`：仅接收锚点任务 ID（`targetParentId=""` 代表根级），由服务端生成 Base62 `sort_key`（`>32B` 自动局部重平衡）并校验 5 层深度与父子祖先隐式环 |
| `dependency.link` | `L1` | `predTaskId`, `succTaskId`, `depType`, `lagHalfDays`, `baseRev` | `~166 B` | 创建 `FS / SS / FF / SF` 依赖边并经 `2N` 裂点图校验无环 |
| `dependency.unlink` | `L1` | `depId`, `baseRev` | `~102 B` | 删除指定前置依赖边并重算下游最早开始槽位 |
| `collab.undo` | `L1` | `baseRev`（兼容别名 `undo.step`） | `~68 B` | 弹出当前 `ActorID` 专属撤销栈顶逆操作（支持单步或 `L2` 提案整包撤回）并重跑 CPM |
| `collab.redo` | `L1` | `baseRev`（兼容别名 `redo.step`） | `~68 B` | 弹出当前 `ActorID` 专属重做栈顶正向操作并重跑 CPM |

> **安全边界硬拦截**：解码 `task.move` 时开启严格字段白名单，**物理拒绝客户端直接传入 `sortKey` / `kanbanSortKey` 字符串**（防止恶意客户端构造 64 字节退化排序键触发索引膨胀，对齐 `D02 SEC-06`）。

#### 请求与单播 Ack/Nack 完整 JSON 示例

```json
// [Client -> Server] 拖拽松手排期命令 (131 Bytes <= 256 Bytes，字段严格对齐 D03 constraintStartSlot)
{"t":"cmd","reqId":"c_9f81a2","op":"task.reschedule","baseRev":104,"taskId":"tsk_01j9x8k2m4n6p8q0r2s4","constraintStartSlot":1642}
```

```json
// [Client -> Server] WBS 移动/升降级命令 (200 Bytes <= 256 Bytes，严格对齐 D02 锚点传参，服务端生成 sort_key)
{"t":"cmd","reqId":"c_9f81a9","op":"task.move","baseRev":104,"taskId":"tsk_01j9x8k2m4n6p8q0r2s4","targetParentId":"tsk_01j9x8k9r4s6t8v0w2x4","afterTaskId":"tsk_01j9x8m0y6z8a0b2c4d6","beforeTaskId":""}
```

```json
// [Server -> Sender] 环路拦截错误单播响应 (Nack，房间内存态零污染，rev 保持 104)
{
  "t": "nack",
  "reqId": "c_9f81a3",
  "ok": false,
  "error": {
    "code": "PHG_CPM_CYCLE_DETECTED",
    "message": "添加该依赖将引发任务循环依赖环路",
    "retryable": false,
    "details": {
      "reason": "EXPLICIT_DEPENDENCY_CYCLE",
      "cyclePath": [
        "tsk_01j9x8k2m4n6p8q0r2s4",
        "tsk_01j9x8k2m4n6p8q0r2t5",
        "tsk_01j9x8k2m4n6p8q0r2s4"
      ],
      "authoritativeRev": 104
    }
  }
}
```

### 5.4 入房欢迎帧与增量差量广播协议（`room.welcome` & `delta`）

#### 5.4.1 握手同步完成帧（`room.welcome`）

```json
{
  "t": "room.welcome",
  "projectId": "prj_01j9x8k2m4n6p8q0r2s4",
  "selfPeerSlot": 3,
  "canWrite": true,
  "currentRev": 105,
  "persistedRev": 105,
  "syncMode": "incremental_delta",
  "undoDepth": 2,
  "redoDepth": 0,
  "peers": [
    {"u": 1, "actorId": "usr_01j9x8k2m4n6p8q0r2v6", "displayName": "林知序", "canWrite": true},
    {"u": 3, "actorId": "usr_01j9x8k2m4n6p8q0r2w7", "displayName": "周景行", "canWrite": true}
  ],
  "catchupDeltas": [
    {
      "baseRev": 104,
      "newRev": 105,
      "hlc": "1765008120045:0000:0001",
      "actorId": "usr_01j9x8k2m4n6p8q0r2v6",
      "causeOp": "task.reschedule",
      "changedTasks": [
        {
          "id": "tsk_01j9x8k2m4n6p8q0r2s4",
          "constraintStartSlot": 1642,
          "startSlot": 1642,
          "endSlot": 1648,
          "lsSlot": 1642,
          "lfSlot": 1648,
          "durationHalfDays": 6,
          "totalFloatHalfDays": 0,
          "freeFloatHalfDays": 0,
          "isCritical": 1,
          "status": "in_progress",
          "progressPct": 40
        }
      ],
      "criticalTaskIds": ["tsk_01j9x8k2m4n6p8q0r2s4", "tsk_01j9x8k2m4n6p8q0r2t5"],
      "projectHealth": "on_track"
    }
  ]
}
```

#### 5.4.2 实时增量差量广播帧（`delta`）

服务端完成 `cpm.ValidateAndSolve` 重算后，对比变更前后内存快照，**仅序列化字段值发生实质变化的 `changedTasks[]`**（未受波及的其余 1,990 个任务零字节传输！），连同最新 `criticalTaskIds[]`、对齐 `D02` 的 `changedMilestones[]`（`name / predictedSlot / status`）与 `newRev` 广播给房间全体有效成员（发起方凭 `originReqId` 同时完成本地乐观事务确认与服务端级联结果对齐）：

```json
{
  "t": "delta",
  "projectId": "prj_01j9x8k2m4n6p8q0r2s4",
  "originReqId": "c_9f81a2",
  "actorId": "usr_01j9x8k2m4n6p8q0r2v6",
  "causeOp": "task.reschedule",
  "baseRev": 104,
  "newRev": 105,
  "hlc": "1765008120045:0000:0001",
  "undoDepth": 3,
  "redoDepth": 0,
  "changedTasks": [
    {
      "id": "tsk_01j9x8k2m4n6p8q0r2s4",
      "constraintStartSlot": 1642,
      "startSlot": 1642,
      "endSlot": 1648,
      "lsSlot": 1642,
      "lfSlot": 1648,
      "durationHalfDays": 6,
      "totalFloatHalfDays": 0,
      "freeFloatHalfDays": 0,
      "isCritical": 1,
      "status": "in_progress",
      "progressPct": 40
    },
    {
      "id": "tsk_01j9x8k2m4n6p8q0r2t5",
      "constraintStartSlot": -1,
      "startSlot": 1648,
      "endSlot": 1656,
      "lsSlot": 1648,
      "lfSlot": 1656,
      "durationHalfDays": 8,
      "totalFloatHalfDays": 0,
      "freeFloatHalfDays": 0,
      "isCritical": 1,
      "status": "todo",
      "progressPct": 0
    }
  ],
  "criticalTaskIds": [
    "tsk_01j9x8k2m4n6p8q0r2s4",
    "tsk_01j9x8k2m4n6p8q0r2t5"
  ],
  "changedMilestones": [
    {
      "id": "mls_01j9x8k2m4n6p8q0r2z0",
      "name": "M2 联调与性能压测签收",
      "targetSlot": 1652,
      "predictedSlot": 1656,
      "status": "at_risk"
    }
  ],
  "projectHealth": "at_risk"
}
```

> **注意**：`undoDepth` / `redoDepth` 仅对当前 `actorId` 本人的连接填充真实个人栈深（或随单播 `ack` 附带），对房间其余协作者恒省略或置 `-1`，不泄露他人操作栈隐私且避免前端误刷新本人撤销按钮可用态。

### 5.5 零 Chrome 矢量 PDF 导出 REST 契约

- **端点签名**：`GET /api/v1/projects/:projectId/export/pdf`
- **认证与权限**：要求有效 `RequestContext`，具备当前项目所在空间的 `export:read` / `project:read` 权限（`L0` 只读动作，受 `QuotaPolicyGuard` 导出频控约束；无该项目访问权统一返回 `404 PHG_PRJ_NOT_FOUND`）。
- **Query 参数契约**：

| 参数名 | 类型 | 必填 | 默认值 | 合法枚举 / 校验正则 | 说明 |
| :--- | :---: | :---: | :---: | :--- | :--- |
| `layout` | `string` | 否 | `gantt` | `gantt \| weekly_report` | `gantt` 为完整矢量甘特图；`weekly_report` 为《项目里程碑及关键风险一页纸周报》 |
| `paper` | `string` | 否 | `a3_landscape` (`gantt`) / `a4_landscape` (`weekly_report`) | `a3_landscape \| a4_landscape` | A3 横向（`420×297mm`）或 A4 横向（`297×210mm`） |
| `baselineId` | `string` | 否 | 项目默认激活基线 | `^bsl_[0-9a-hjkmnp-tv-z]{20}$` 或 `none` | 指定渲染 Ghost-Diff 基线对照虚影与里程碑偏差的基线快照。**强制执行 `WHERE tenant_id = ? AND project_id = ? AND id = ?` 归属校验，传入跨项目或跨租户 `bsl_...` 一律拦截返回 `404 PHG_PRJ_BASELINE_NOT_FOUND` 防 IDOR！** |
| `timeScale` | `string` | 否 | `auto` | `auto \| day \| week \| month` | 甘特时间轴顶栏刻度密度（仅 `layout=gantt` 生效） |

- **成功响应（HTTP `200 OK` 二进制流）**：
  - `Content-Type: application/pdf`
  - `Content-Length: <bytes>`
  - `Content-Disposition: attachment; filename="phasegrid-prj_01j9x8-gantt-r105.pdf"; filename*=UTF-8''%E5%BA%8F%E6%A0%BC-...pdf`
  - `X-PhaseGrid-Export-Cache: HIT | MISS`
  - `X-PhaseGrid-Snapshot-Rev: 105`
  - `Cache-Control: private, no-cache`
- **失败响应（统一 JSON 错误信封）**：当参数非法（`400`）、项目或指定基线不属于当前租户项目（`404`）、无导出权限（`403`）、触发套餐导出速率上限（`429` / `402`）或全局渲染并发排队超时（`503 PHG_EXP_RENDER_BUSY`）时，返回《03》§4.4 标准 JSON 错误体（注：因编译期内嵌 `~600 KB` SIL OFL-1.1 纯 TrueType 汉字兜底字库，极简无字体容器亦 **100% 不会产生字体缺失 `503`**）。

### 5.6 模块内部 Go SPI、领域事件与能力扩展接缝

#### 5.6.1 协同与导出内部服务接口（`internal/service/collab` & `export`）

```go
var ErrRevConflict = errors.New("collab: base project rev conflict")

type ImmutableTopologySnapshot struct {
    TenantID        string
    WorkspaceID     string
    ProjectID       string
    Rev             int64
    AnchorStartSlot int
    Tasks           []project.Task         // 深拷贝扁平只读切片，零房间内部指针共享
    Deps            []cpm.DependencyEdge
    Milestones      []project.Milestone
    Graph           cpm.SolverInput        // 可直接喂入 cpm.ValidateAndSolve 沙箱推演
}

type ApplyProposalCmd struct {
    TenantID           string
    ProjectID          string
    ActorID            string
    ProposalID         string
    ExpectedRev        int64
    ProposalType       string
    AnchorSlot         int
    PayloadJSON        string
    RecordCompoundUndo bool // true 时打包进操作人专属单步 Compound Inverse Op，支持一次 Ctrl+Z 整包撤回
}

type ApplyProposalResult struct {
    NewRev              int64
    CreatedTaskIDs      []string
    CreatedMilestoneIDs []string
}

// CollabCoordinator 供 AUTH / PRJ / AI / MCP / EXP 统一调用，内嵌实现 ext.CollabSessionRevoker，确保活跃项目内存、WS 权限与 DB 100% 串行零脑裂
type CollabCoordinator interface {
    ext.CollabSessionRevoker

    // ApplyExternalMutation 在房间单协程内执行外部 REST/MCP L1 单点变更并广播差量（若房间未激活则直接事务写库）
    ApplyExternalMutation(ctx context.Context, tenantID, projectID string, fn MutationFunc) (newRev int64, err error)
    // GetImmutableTopologySnapshot 供 D06 AI/MCP L2 提案沙箱获取当前最新不可变拓扑副本与预编译 BitsetCalendar（优先读热房间内存，零 I/O 脏裂）
    GetImmutableTopologySnapshot(ctx context.Context, tenantID, projectID string) (*ImmutableTopologySnapshot, *cpm.BitsetCalendar, error)
    // ApplyConfirmedProposal 供 D06 提案 CAS 核销后在房间单协程内校验 ExpectedRev、执行 cpm.ValidateAndSolve、同步合批落盘并广播差量
    ApplyConfirmedProposal(ctx context.Context, cmd ApplyProposalCmd) (*ApplyProposalResult, error)
    // NotifyBulkSnapshotReload 在 CSV 全量流式导入或 L3 管理动作落库后，强制刷新活跃房间内存快照并通知在线客户端重拉
    NotifyBulkSnapshotReload(ctx context.Context, tenantID, projectID string) error
    // ReadConsistentSnapshot 供 PDF 导出器读取最新一致性内存快照（含尚未满 15ms 刷盘的最新拖拽结果！）
    ReadConsistentSnapshot(ctx context.Context, tenantID, projectID string) (*ConsistentProjectView, error)
}
```

#### 5.6.2 `CollabSessionRevoker` 与 `CollabBroadcastBus` 能力扩展接缝（`internal/platform/ext`）

```go
// CollabSessionRevoker 供 D01 AUTH 在成员移出、角色降级、账号禁用或 API Key 吊销事务提交后同步回调，0ms 阻断存量 WS 越权改库或继续窃听增量
type CollabSessionRevoker interface {
    // RevokeActor 当用户被移出空间 (workspaceID != "") 或全租户禁用/登出 (workspaceID == "") 时，立即以 WS Close 4403/4401 断开并移出 sessions，停止一切读写与 delta 下发
    RevokeActor(ctx context.Context, tenantID, workspaceID, actorID, reason string) error
    // DowngradeActorToViewer 当成员角色降级为 viewer 时，立即在房间单协程内将 canWrite 置 false 并单播 session.perm_updated，0ms 阻断写命令与 48B 瞬态帧
    DowngradeActorToViewer(ctx context.Context, tenantID, workspaceID, actorID string) error
    // RevokeAPIKey 当 phg_key_... 被吊销时，立即以 WS Close 4401 断开所有绑定该 keyID 的存量 WS 会话并从房间摘除，杜绝继续改库或收增量
    RevokeAPIKey(ctx context.Context, tenantID, keyID string) error
}

// CollabBroadcastBus 对应《02》§5.2 扩展接缝：CE 默认单进程内存直发，SaaS/EE 支持 Redis/NATS 跨节点路由
type CollabBroadcastBus interface {
    PublishRoomFrame(ctx context.Context, tenantID, projectID string, rawFrame []byte, isTransient bool) error
    SubscribeRoom(ctx context.Context, tenantID, projectID string, handler func(rawFrame []byte, isTransient bool)) (unsubscribe func(), err error)
}
```

#### 5.6.3 发布的领域事件清单

| 事件名 | 分发语义 | 触发时机 | 订阅消费者 |
| :--- | :---: | :--- | :--- |
| `phg.project.rescheduled` | `@async`（Write-Behind 落盘成功后投递） | 任务改期/依赖变更导致关键路径结束槽位变化 | `PTL` 出站 Webhook 投递器 |
| `phg.milestone.delayed` | `@async`（状态由未延期首次翻转为延期时去重触发） | CPM 重算后 `predictedSlot > milestone.targetSlot`（对齐 `D02`） | `PTL` 出站 Webhook 投递器、`GOV` 审计 |
| `phg.task.status_changed` | `@async` | 看板/树表流转任务状态（如进入 `done` 或 `blocked`） | `PTL` 出站 Webhook 投递器 |
| `phg.export.pdf_generated` | `@async_sampled` | 矢量 PDF 渲染完成 | `GOV` 租户配额计量与 Prometheus 指标 |

---

## 6. 核心流程与算法

### 6.1 `ProjectRoom` 串行仲裁、令牌 `exp` 复核、原子试算与增量差量提取算法

```go
func (r *ProjectRoom) handleAuthoritativeCmd(sess *ClientSession, cmd AuthoritativeCmd) {
    // 0. 实时会话有效性复核：先检查令牌硬过期时间 tokenExpMs（杜绝 JWT/API Key 过期后存量长连接继续改库或收增量）
    nowWallMs := r.clock.WallNowMs()
    if sess.tokenExpMs > 0 && nowWallMs >= sess.tokenExpMs {
        sess.SendNack(cmd.ReqID, ErrSessionTokenExpired)
        r.closeAndEvictSession(sess.peerSlot, 4401, "SESSION_TOKEN_EXPIRED")
        return
    }
    if !sess.canWrite {
        sess.SendNack(cmd.ReqID, ErrReadOnlyMember)
        return
    }

    // 1. 乐观锁窗口校验：允许最多落后 64 个 rev 的并发非冲突操作自动变基（Rebase），超出则要求先增量补齐
    if cmd.BaseRev > r.memRev || r.memRev-cmd.BaseRev > 64 {
        sess.SendNack(cmd.ReqID, NewRevTooOldError(r.memRev))
        return
    }

    // 2. 细粒度并发写保护：若在 (cmd.BaseRev, r.memRev] 区间内已有其他协作者修改了同一实体的同一字段域，拒绝盲目覆盖
    targetID, fieldKind := cmd.TargetEntityAndField()
    if st, ok := r.tasks[targetID]; ok && fieldKind != 0 {
        lastMark := st.FieldMarks[fieldKind]
        if lastMark.AppliedRev > cmd.BaseRev && lastMark.ActorID != sess.actorID {
            sess.SendNack(cmd.ReqID, NewConcurrentFieldConflictError(lastMark.ActorID, r.memRev))
            return
        }
    }

    // 3. 在轻量写时复制（Copy-on-Write）拓扑输入视图上试应用变更（如 task.move 服务端生成 Base62 sort_key）
    //    并调用 D03 纯函数 cpm.ValidateAndSolve (P99 < 2.0ms)
    draftInput, inverseIntent, err := r.stageCandidateMutation(sess.actorID, cmd)
    if err != nil {
        sess.SendNack(cmd.ReqID, err)
        return
    }
    solved, cpmErr := cpm.ValidateAndSolve(draftInput)
    if cpmErr != nil {
        // 显式环或 WBS 父子祖先隐式环：draftInput 直接丢弃，房间内存态 0 副作用！
        sess.SendNack(cmd.ReqID, cpmErr)
        return
    }

    // 4. 试算通过：推进 HLC 与房间修订号，重算里程碑 predictedSlot，提取最小 changedTasks[] 差量集合
    nowHLC := r.clock.Now()
    prevRev := r.memRev
    r.memRev++
    delta := r.commitSolvedStateAndDiff(prevRev, r.memRev, nowHLC, sess.actorID, cmd, solved)

    // 5. 压入操作人专属撤销栈（非 Undo/Redo 命令本身时压入 undoStack 并清空其 redoStack）
    r.recordUndoTransition(sess.actorID, r.memRev, fieldKind, targetID, cmd, inverseIntent)

    // 6. 累积进 15ms Write-Behind 脏批（若定时器未激活则启动 15ms 一次性触发器）
    r.enqueueWriteBehind(delta, nowHLC)

    // 7. 立即向房间内全体有效会话扇出广播增量帧 (P99 < 25ms)
    r.deltaRing.Append(delta)
    r.broadcastDelta(delta, sess.peerSlot)
}
```

- **复杂度分析**：设项目任务数为 $V$、依赖边数为 $E$。`stageCandidateMutation` 仅复制扁平值数组切片（2,000 任务仅 `~96 KB` 连续栈/池化切片复用 `sync.Pool`，零指针图深拷贝 GC 抖动），`cpm.ValidateAndSolve` 为 `2N` 裂点图严格线性拓扑序 $O(V + E)$，差量比对遍历一次扁平数组为 $O(V)$（耗时 `< 0.08 ms`），广播仅序列化平均 $k \ll V$ 个实际发生位移的任务节点。

### 6.2 Write-Behind `15ms` 全局单写池合批事务、外键安全序与非阻塞 `persistNotifyCh` 零死锁保证

```text
[Room A (15ms timer)] ──┐
[Room B (15ms timer)] ──┼──► batchCh (cap=256) ──► DBWriteCoalescer 单守护协程 ──► WriteDB (MaxOpenConns=1)
[Room C (idle flush)] ──┘            │             (1..16 房间合入 1 个 BEGIN IMMEDIATE 事务；
                                     │              UpsertTasks 按 wbs_depth ASC，DeleteTasks 按 wbs_depth DESC)
                                     ▼
          原子 r.persistedRev.Store(toRev) + select { case r.persistNotifyCh <- sig: default: } (绝不阻塞向 cmdCh 发送！)
```

1. **为什么 `SQLITE_BUSY` 恒等于 `0` 且 `fk_phg_tasks_parent` 零报错**：
   - 全进程仅存在 **1 条物理写连接**（`WriteDB.SetMaxOpenConns(1)`），且所有高频协同写由 `DBWriteCoalescer` 聚合为每 `15ms` 约 1 次批量事务；
   - 刷盘前对每个房间的 `UpsertTasks` 切片执行 `slices.SortFunc` 按 `(WBSDepth ASC, ID ASC)` 排序插入，对 `DeleteTasks` 按 `(WBSDepth DESC, ID ASC)` 排序删除（详见 `§4.2` 6 步确定性拓扑序），100% 免疫 Go `map` 随机遍历引发的自引用外键报错；
   - 所有查询走 `ReadDB`（`query_only=1` + WAL 快照隔离），SQLite WAL 模式下读写完全互不阻塞。
2. **为什么根除了 `cmdCh` 满载时的反向死锁（Non-Blocking Watermark Ack）**：
   - 倘若 `DBWriteCoalescer` 在事务提交后向 `r.cmdCh (cap=128)` 同步发送 `persistAck`，一旦某个热点房间在刷盘瞬间恰好涌入 128 条客户端命令填满 `cmdCh`，`DBWriteCoalescer` 将被该房间阻塞，而该房间随后尝试向 `batchCh` 投递下一脏批时又等待 `DBWriteCoalescer` 消费，形成致命**跨通道环路死锁**并拖死全站所有房间！
   - **架构铁律**：`DBWriteCoalescer` **物理禁止向 `r.cmdCh` 发送任何消息**。每批事务提交成功后，`DBWriteCoalescer` 直接无锁执行 `r.persistedRev.Store(toRev)` 原子推进落盘水位、异步派发 `@async` 领域事件，并通过独立缓冲通道执行非阻塞唤醒：`select { case r.persistNotifyCh <- persistSignal{toRev: toRev}: default: }`；`ProjectRoom` 主循环优先消费 `persistNotifyCh`，从而实现 **0 纳秒反向阻塞、100% 免疫信箱饱和死锁**。
3. **刷盘失败自愈与优雅停机闭环**：
   - 若遇到瞬时 I/O 错误，按 `20ms -> 50ms -> 100ms` 退避重试最多 3 次；若仍失败，通过 `persistNotifyCh` 非阻塞注入 `fatalErr`，房间从数据库重载 `persistedRev.Load()` 权威态并向客户端广播 `room.resync_required`；
   - 收到 `SIGTERM / SIGINT` 时，网关先停止接受新请求，通知所有活跃 `ProjectRoom` 立即触发 `flushNow` 并阻塞等待 `DBWriteCoalescer` 队列清零后关闭 `WriteDB`，确保**进程重启前后数据库状态哈希 100% 一致**。

### 6.3 `Per-User Inverse Op` 撤销/重做冲突防护算法

当用户 `U` 发送 `{"op": "collab.undo", "baseRev": 108}` 时，避免“快照回滚误撤队友修改”的四步精确判定：

1. **栈定位隔离**：仅访问 `stack := r.undoStacks[U]`。若栈为空，单播返回 `PHG_CLB_UNDO_EMPTY`（无任何广播）。
2. **目标存活与同字段覆盖检测（防误撤队友）**：
   - 弹出栈顶条目 `entry`（支持单点操作与 `ApplyConfirmedProposal` 录制的单步 `CompoundOps`）；
   - 若 `entry.TargetID` 已被其他协作者删除，返回 `PHG_CLB_UNDO_SUPERSEDED`（`reason: "TARGET_TASK_DELETED"`）；
   - 读取目标任务在 `entry.FieldKind` 上的最新人工修改戳 `mark := taskState.FieldMarks[entry.FieldKind]`：
     - **情况 A（队友改了其他任务，或改了同一任务的其他字段，如队友改了 `status` 而 `U` 撤销的是 `schedule`）**：此时 `mark.AppliedRev == entry.AppliedAtRev && mark.ActorID == U`，**100% 安全放行**！执行 `entry.InverseIntent` 还原 `U` 修改前的输入参数，保留队友在所有其他字段与任务上的修改，重新调用 `cpm.ValidateAndSolve` 计算最新级联起止时间与关键路径！
     - **情况 B（队友在 `rev > entry.AppliedAtRev` 时显式覆写了同一任务的同一字段域，如队友随后又把该任务拖到了新日期）**：此时 `mark.AppliedRev > entry.AppliedAtRev && mark.ActorID != U`。系统**严禁回退该字段**（否则即篡改队友最新排期决策！），直接拒绝本次撤销并返回 `PHG_CLB_UNDO_SUPERSEDED`（`reason: "FIELD_SUPERSEDED_BY_PEER"`, `peerActorId: mark.ActorID`）。
3. **逆操作拓扑环路校验**：例如 `U` 先删了一条依赖边 `A -> B`，队友随后新增了 `B -> A`，此时 `U` 按 `Ctrl+Z` 试图恢复 `A -> B` 会形成环路。因逆操作同样走 `cpm.ValidateAndSolve` 试算，环路被 100% 拦截并返回 `PHG_CPM_CYCLE_DETECTED`，撤销条目保留不破坏数据。
4. **Redo 对偶流转**：Undo 生效后将该条目压入 `stack.redo[]`；用户执行任何新的正向 `L1/L2` 命令时立即清空本人的 `stack.redo[]`。

### 6.4 纯 Go `gopdf + sfnt` 纯 TrueType（`glyf/loca`）探测、内嵌 OFL 保底与动态子集化算法

社区大量 `.ttc / .otf` 字体（如 macOS `PingFang.ttc`、Linux `NotoSansCJK-Regular.ttc`）底层采用 OpenType `OTTO` 魔数与 `CFF / CFF2` 三次贝塞尔轮廓，**物理不含 `glyf` 与 `loca` 表**，若直接送入 `gopdf` 或 TrueType 子集器将立即崩溃；同时 `FROM scratch` 极简容器无宿主机字库。为此，`EXP` 利用《03》§3 预留的资产余量建立 **「显式 `glyf` 表过滤 + 4 级零 `503` 纯 TrueType 保底探测链」**：

1. **纯 TrueType 4 级探测与 `go:embed` SIL OFL-1.1 兜底链（100% 根除 `OTTO/CFF` 崩溃与 `503`）**：
   - **`Tier 1`（显式配置）**：启动参数 `--font-path` 或环境变量 `PHG_FONT_PATH` 指定字体文件（经 `selectPureTrueTypeCJKFace` 校验通过后锁定；若误指 `OTTO/CFF` 字体则打印启动告警并自动向下回退）；
   - **`Tier 2`（数据目录挂载）**：扫描 `<data-dir>/fonts/` 下的 `.ttf / .ttc` 文件，筛选含 `glyf/loca` 表且具备汉字字形的纯 TrueType 字面；
   - **`Tier 3`（宿主机纯 TrueType 递归扫描，显式跳过 `OTTO/CFF`）**：
     - Windows：按序探测纯 TrueType 二次曲线字库 `C:\Windows\Fonts\msyh.ttc` → `C:\Windows\Fonts\simhei.ttf` → `C:\Windows\Fonts\simsun.ttc`；
     - macOS：探测 `/System/Library/Fonts/Supplemental/Songti.ttc` → `/System/Library/Fonts/STHeiti Light.ttc` → `/Library/Fonts/`（**自动识别并跳过 `PingFang.ttc`、`Hiragino Sans GB.ttc` 等 `OTTO/CFF` 集合字面**）；
     - Linux：通过有界 `io/fs.WalkDir` **递归扫描 `/usr/share/fonts` 与 `/usr/local/share/fonts`**（最大目录深度 `6`、最多检查前 `512` 个 `.ttf/.ttc` 文件，耗时 `< 8 ms`），自动命中 `wqy-zenhei.ttc`、`wqy-microhei.ttc`、`DroidSansFallbackFull.ttf`、`uming.ttc` 等纯 TrueType 字库，**自动过滤跳过 `NotoSansCJK-Regular.ttc` 等 `OTTO/CFF` 字面**；
   - **`Tier 4`（编译期内嵌保底：`//go:embed assets/phg-fallback-cjk-ofl.ttf.gz`，彻底消灭 `503`！）**：
     - 内置一份遵循 **SIL Open Font License 1.1（OFL-1.1）** 开源授权（随附 `OFL.txt`）预裁剪生成的**纯 TrueType（`0x00010000` + `glyf/loca` 表）常用汉字兜底子集字体**，覆盖 GB2312 一二级常用汉字（6,763 字）、通用规范高频字、ASCII 数字与项目管理符号（`◆▸✓⚠□…`）共 `~7,100` 个字形；
     - Gzip 最高压缩嵌入二进制仅占 **`~600 KB`**（单二进制总体积保持 `~14.9 MiB ≤ 18 MiB`，严格符合《03》§3）；当 `Tier 1~3` 均无可用纯 TrueType 字体（如 `FROM scratch` / `distroless` 空容器）时，首次导出经 `sync.Once` 流式解压加载，**100% 开箱直出中文矢量 PDF，彻底消灭 `503`**；
     - **生僻字双层回退**：若主选字体缺失个别字形，先查 `Tier 4` 内嵌子集，仍缺失（如罕见古籍扩展区）则平滑渲染几何占位符 `□ (U+25A1)`，零 panic。

   ```go
   // selectPureTrueTypeCJKFace 解析 .ttf/.ttc 并显式校验 TrueType sfnt 头与 glyf/loca 表，严格跳过 OTTO/CFF 字面
   func selectPureTrueTypeCJKFace(raw []byte) (*sfnt.Font, int, error) {
       if len(raw) < 12 {
           return nil, -1, ErrInvalidFontHeader
       }
       tag := binary.BigEndian.Uint32(raw[0:4])
       if tag == 0x4F54544F { // 'OTTO': OpenType CFF/PostScript 轮廓，无 glyf 表，直接跳过！
           return nil, -1, ErrCFFOutlineUnsupported
       }
       if tag == 0x74746366 { // 'ttcf': TrueType Collection (.ttc)，逐个字面检查偏移处 sfnt 头与表目录
           col, err := sfnt.ParseCollection(raw)
           if err != nil {
               return nil, -1, err
           }
           for i := 0; i < col.NumFonts(); i++ {
               if !ttcFaceHasGlyfAndLocaTables(raw, i) { // 检查该 face sfntVersion != 'OTTO' 且含非空 'glyf' & 'loca' 表记录
                   continue
               }
               f, err := col.Font(i)
               if err == nil && probesCJKGlyphs(f) { // 验证含 '项','目','排','期' 有效 GID > 0
                   return f, i, nil
               }
           }
           return nil, -1, ErrNoTrueTypeCJKFaceInTTC
       }
       if !singleFontHasGlyfAndLocaTables(raw) {
           return nil, -1, ErrMissingGlyfTable
       }
       f, err := sfnt.Parse(raw)
       if err != nil || !probesCJKGlyphs(f) {
           return nil, -1, ErrNoCJKGlyphs
       }
       return f, 0, nil
   }
   ```

2. **唯一字符集（Rune Set）提取与复合字形闭包**：
   - 扫描本次待渲染的项目标题、WBS 编码、任务名称、负责人显示名、里程碑 `name` 及周报固定表头，去重得到有序字符切片 `runes[]`（始终预置 `.notdef (GID 0)` 与基础 ASCII 数字标点，常规 100 任务项目互异汉字约 `180 ~ 350` 个）；
   - 通过 `sfnt.Font.GlyphIndex(&buf, r)`（优先查 `FontGlyphLRUCache`）映射为原始 `origGIDs`；
   - 解析原始 `glyf` 表：若某个字形的 `numberOfContours < 0`（复合字形 Composite Glyph），循环解析标志位 `0x0020 (MORE_COMPONENTS)` 递归将其引用的部件 `componentGID` 加入子集闭包，防止合体字缺笔画。
3. **精简 TrueType 子集字节流内存重构**：
   - 将收集到的 `K` 个（通常 `K < 500`）字形重编号为紧凑连续新索引 `newGID = 0 .. K-1`（重建紧凑 `cmap` format 4/12 映射），仅拷贝被选中字形的 `glyf` 轮廓切片、重算短/长偏移 `loca` 表、裁剪 `hmtx` 水平度量数组，并装配最小合法单字面 `.ttf` 表集合（`head, hhea, maxp, OS/2, name, cmap, loca, glyf, hmtx, post`），生成约 **`35 KB ~ 85 KB`** 的内存 `subsetTTFBytes []byte`。
4. **流式矢量绘制与 Flate 压缩**：
   - 将 `subsetTTFBytes` 喂入 `gopdf.GoPdf.AddTTFFontData`，开启 PDF 内容流 Flate 压缩，绘制完毕写入 `bytes.Buffer`。100 任务 + 300 汉字实测体积稳定在 **`120 KB ~ 240 KB`**（远低于 `350 KB` 红线）。

### 6.5 矢量甘特长图自适应缩放与二维网格分页几何算法（`layout=gantt`）

| 版面几何常量 | `a4_landscape` (`841.89 × 595.28 pt`) | `a3_landscape` (`1190.55 × 841.89 pt`) | 说明 |
| :--- | :---: | :---: | :--- |
| 四周安全页边距 `M` | `24 pt` | `28 pt` | 适配办公激光打印机物理出血边 |
| 顶栏项目横幅与图例高 `H_top` | `46 pt` | `50 pt` | 项目名、健康度徽标、基线名、红线/虚影图例、页码 `(rPage, cPage)` |
| 双层时间刻度表头高 `H_axis` | `26 pt` | `28 pt` | 上层 `YYYY-MM` / 周次，下层自然日与 `休/补` 标记 |
| 左侧 WBS 树表总宽 `W_table` | `276 pt` | `336 pt` | 列宽分配：`WBS(38) + 任务名称(136/176) + 工期(34) + 负责人(42/56) + 进度(26)` |
| 单任务行高 `H_row` / 底栏 `H_foot` | `18 pt` / `20 pt` | `18 pt` / `22 pt` | 单页可容纳任务行数：A4 为 **`25` 行/页**，A3 为 **`39` 行/页** |

1. **水平时间轴自适应缩放与防挤扁分页规则**：
   - 设项目总跨度半天槽数为 $S = \max(20, \text{maxEndSlot} - \text{minStartSlot} + 4)$，单页右侧可用时间轴净宽 $W_{\text{tl}} = W_{\text{page}} - 2M - W_{\text{table}}$（A4 为 `517.89 pt`，A3 为 `798.55 pt`）；
   - 计算单页自适应槽宽 $w_{\text{fit}} = W_{\text{tl}} / S$：
     - 若 $w_{\text{fit}} \ge 2.5\text{ pt}$（即 A4 约 `≤ 103` 自然日、A3 约 `≤ 160` 自然日）：采用 **单列横向一页收拢（`colPages = 1`）**，仅在任务超过单页行数时做纵向分页；
     - 若超长跨年项目导致 $w_{\text{fit}} < 2.5\text{ pt}$：锁定最小可读半天槽宽 $w_{\text{slot}} = 2.5\text{ pt}$，自动沿时间轴切分为 $C = \lceil (S \cdot 2.5) / W_{\text{tl}} \rceil$ 个水平时间分片，每个纵向行分片每页重复打印左侧 WBS 表头以便横向拼接阅读；单次导出总页数硬上限 **`24` 页**（超限自动切换为周/月宏观压缩槽宽保底，杜绝生成百页内存炸弹）。
2. **5 层矢量图元严格 Z-Order 绘制顺序**：
   - `Layer 1`（日历底纹）：遍历当前页时间槽，周末及法定放假槽填充冷灰 `#F1F5F9`，国务院调休补班槽顶部绘制浅琥珀角标 `补`，今日槽绘制 `0.8 pt` `#EF4444` 虚线贯穿线；
   - `Layer 2`（表格与斑马纹）：绘制左侧 WBS 缩进文本（按 `depth * 8pt` 缩进，利用 `sfnt` 字宽累加器精确裁剪超宽中文并补 `…`，绝不溢出列框）与行分隔细线 `#E2E8F0`；
   - `Layer 3`（基线虚影 Ghost-Diff）：若存在关联基线，在行内下部 `y + 11.5pt` 处绘制高 `3.5 pt` 的原计划起止灰条 `#CBD5E1`（延期部分以斜线/浅红底高亮偏移量）；
   - `Layer 4`（任务条、汇总卡尺与里程碑菱形）：
     - 普通叶任务：`y + 3.5pt` 高 `7 pt` 矢量矩形（非关键路径 `#2563EB`，**关键路径 `isCritical==1` 强制使用 `#DC2626` 鲜红**），内部按 `progressPct` 叠加深色进度条；
     - WBS 汇总父任务：绘制上沿包络卡尺多边形（两端向下折角尖齿）；
     - 里程碑节点：以目标槽为中心绘制旋转 `45°` 菱形四点闭合路径 `(cx, cy-4.5) → (cx+4.5, cy) → (cx, cy+4.5) → (cx-4.5, cy)`；
   - `Layer 5`（正交依赖折线与关键路径红线置顶）：先画非关键依赖边（`0.55 pt` `#94A3B8`），最后画两端均在关键路径且零自由浮动的**关键路径红线（`1.1 pt` `#DC2626` + 实心三角箭头）**，确保红线始终不被浅灰网格遮盖；跨页依赖边在源/宿端旁标注紧凑页码索引徽标 `▸P2`。

### 6.6 《项目里程碑及关键风险一页纸周报》版式算法（`layout=weekly_report`）

专为乙方 PM 周五发甲方或周一高管例会投屏/打印设计，**强制单页（1 Page Strict）定高分区排版**（以 `a4_landscape` `841.89 × 595.28 pt` 为基准，`a3_landscape` 按 `1.414×` 等比放大字号与间距）：

```text
+-----------------------------------------------------------------------------------+
| [Zone A: 58pt] 项目标题 · 汇报周期 · 红绿灯总健康度徽章 · 总进度% · 关键路径完工日(基线偏差) |
+-------------------------------------------------+---------------------------------+
| [Zone B: 214pt · 左 58% 宽]                      | [Zone C: 214pt · 右 42% 宽]      |
| 核心阶段里程碑达成与基线偏差表 (Top 8 按目标日排序)    | 8 维确定性排期风险雷达摘要 (Top 6)  |
| 里程碑名 | 原基线日 | 现预计日 | 偏差(d) | 达成率 | 状态 | [高危] 关键路径瓶颈 / 里程碑倒挂     |
+-------------------------------------------------+---------------------------------+
| [Zone D1: 196pt · 左 58% 宽]                     | [Zone D2: 196pt · 右 42% 宽]     |
| 宏观关键路径与里程碑时间轴缩略矢量图 (含今日红线)     | 本周已完成关键交付 (Top 5)         |
| ◆立项 ────■核心研发(红线)────▶ ◆联调 ──▶ ◆上线     | 下周关键路径待推进动作 (Top 5)     |
+-------------------------------------------------+---------------------------------+
| [Zone E: 22pt] Powered by Tokeny · 序格 PhaseGrid (或 EE 白标签章) | Rev#105 · Hash |
+-----------------------------------------------------------------------------------+
```

- **与 `D02 / D03` 确定性引擎无缝对接与溢出收敛保证**：
  1. `Zone B` 里程碑偏差表直接读取 `D02` 权威字段 `milestone.Name`、`milestone.TargetSlot`、`milestone.PredictedSlot` 及 `milestone.Status`（最多 `8` 行 + 超出汇总提示行 `其余 N 个里程碑均正常推进`）；
  2. `Zone C` 风险摘要直接调用 `D03` 无状态纯函数 `cpm.AuditProjectRisks(cpm.RiskAuditInput{Calendar: view.Calendar, EvalSlot: evalSlot, ...})` 获取 8 维确定性 `RiskAuditReport`，按严重度 `critical > high > medium > low` 取前 `6` 条；
  3. 本周/下周清单各取前 `5` 条关键任务，单行文本基于 `sfnt` 字形真实宽度裁剪，从数学上保证 **100% 永远精准落在一张纸内，绝不产生第 2 页孤行**。

---

## 7. 权限与安全设计

### 7.1 攻击面逐项防御矩阵

| 编号 | 攻击面与威胁场景 | 硬拦截规则与数值上限 | 拦截返回码 |
| :---: | :--- | :--- | :---: |
| **S-01** | **跨站 WebSocket 劫持（CSWSH）** | 握手阶段强制校验 `Origin` 头与配置的 `AllowedOrigins` / 同源 `Host` 完全一致；拒绝空 `Origin` 的浏览器 Cookie 升级请求。 | `403 PHG_CLB_ORIGIN_FORBIDDEN` |
| **S-02** | **跨租户房间越权订阅 / 跨项目 `baselineId` IDOR** | 1) 握手与导出均从服务端验签后的 `RequestContext.TenantID` 出发查询项目及空间成员可见性，跨租户或无可见权统一返回 `404`；<br>2) **PDF 导出传入 `baselineId` 时强制校验 `WHERE tenant_id = ? AND project_id = ? AND id = ?`**，严禁传入同租户其他项目或跨租户 `bsl_...` 窃取他人基线偏移数据！ | `404 PHG_PRJ_NOT_FOUND` / `404 PHG_PRJ_BASELINE_NOT_FOUND` |
| **S-03** | **成员移出 / 降级 / API Key 吊销 / 令牌 `exp` 过期后存量 WS 越权滞留** | 1) `CollabCoordinator` 实现 `ext.CollabSessionRevoker`：`RevokeActor` 与 `RevokeAPIKey` 在成员移出、账号禁用或密钥吊销同毫秒向房间投递踢出指令，发送 WS Close `4403 / 4401` 并从 `sessions` 摘除，**彻底阻断后续写操作与增量 `delta` 窃听**；<br>2) `DowngradeActorToViewer` 即刻置 `canWrite=false` 并单播 `session.perm_updated`；<br>3) 每条写命令与瞬态预览帧及 `25s` 心跳均强制复核 `nowMs < session.tokenExpMs`，过期立即返回 `PHG_CLB_TOKEN_EXPIRED` 并 Close `4401`；<br>4) `task.move` 拒绝客户端自传 `sortKey`。 | `PHG_CLB_READ_ONLY_MEMBER` / `PHG_CLB_TOKEN_EXPIRED` / Close `4401, 4403` |
| **S-04** | **瞬态帧身份冒充（Spoofing `ActorID`）** | 服务端接收 `48B` 二进制瞬态帧后，**无条件用 `session.peerSlot` 和 `session.ActorID` 覆写帧偏移 `2..19` 字节**后再转发，客户端填入任何他人 ID 均无效。 | 服务端静默纠偏覆写 |
| **S-05** | **超大 WebSocket 载荷与高频发包 DoS** | 底层 `websocket.Accept` 设置 `SetReadLimit(512)` 字节级硬熔断（超 `512B` 帧直接由协议栈断开连接，零大内存分配！）；应用层瞬态帧限 `≤ 64B`（速率桶 `40 frames/sec` 超出静默丢弃），命令帧限 `≤ 256B`（速率桶 `15 cmds/sec` 超出返回 `PHG_CLB_RATE_LIMITED`）。 | `PHG_CLB_FRAME_TOO_LARGE` / `PHG_CLB_RATE_LIMITED` |
| **S-06** | **慢消费者阻塞房间广播协程（Slowloris WS）** | 每个 `ClientSession` 独立拥有 `sendCh (cap=64)`；`ProjectRoom` 广播一律采用非阻塞 `select { case s.sendCh <- msg: default: ... }`——对于瞬态帧满则丢弃，对于权威 `delta` 帧满则立即判定慢消费者，异步发送 Close `4408` 踢出重连，**绝不阻塞房间主协程 1 微秒**。 | WS Close `4408 (Slow Consumer)` |
| **S-07** | **恶意客户端伪造未来时间污染 HLC** | 客户端不直接指定权威 HLC；若多节点总线消息携带远端 HLC 超前本机物理时钟 `> 60,000 ms`，拒绝合入或钳制至本地时钟并记录告警指标。 | 钳制保护 + 指标计数 |
| **S-08** | **高频并发请求 PDF 导出打满 CPU / 内存耗尽** | 1) 按租户套餐实施滑动窗口限流（`free: 6次/分`, `ce: 20次/分`, `team: 30次/分`）；<br>2) `singleflight` 合并同一 `(projectId, rev, options)` 并发请求；<br>3) 全局渲染并发信号量 `maxConcurrentRenders = runtime.NumCPU()`（等待超 `5s` 快速返回 `503 PHG_EXP_RENDER_BUSY`）；<br>4) 单次导出最多 `24` 页硬上限，`--font-path` 仅允许管理员 CLI/环境变量静态配置，**严禁从 HTTP 参数传入字体路径（根绝路径穿越读取任意文件漏洞）**。 | `429 PHG_GOV_RATE_LIMITED` / `503 PHG_EXP_RENDER_BUSY` |
| **S-09** | **文件名 HTTP 响应头 CRLF 注入** | `Content-Disposition` 中的项目导出文件名仅保留安全字符并经 `url.PathEscape` RFC 5987 编码，彻底剥离 `\r`、`\n`、`"`、`/`、`\`。 | 安全清洗转义 |

---

## 8. 错误码与故障处理

### 8.1 `CLB` 与 `EXP` 全量错误码登记表

| 错误码 | HTTP / WS 状态 | `details.reason` 枚举 | 触发条件 | 客户端处理建议 / `retryable` |
| :--- | :---: | :--- | :--- | :--- |
| `PHG_CLB_ORIGIN_FORBIDDEN` | HTTP `403` | `ORIGIN_MISMATCH \| ORIGIN_MISSING` | WebSocket 握手 `Origin` 不在受信白名单或与 `Host` 不同源 | 检查反代域名与 `AllowedOrigins` 配置（`false`） |
| `PHG_CLB_TOKEN_IN_QUERY_FORBIDDEN` | HTTP `400` | `QUERY_CREDENTIAL_REJECTED` | 握手 URL Query 携带敏感认证参数 | 改用同源 Cookie、Header 或子协议传参（`false`） |
| `PHG_CLB_TOKEN_EXPIRED` | WS `nack` + Close `4401` | `SESSION_TOKEN_EXPIRED \| API_KEY_REVOKED` | 在线连接期间 JWT `exp` 到期或绑定的 `phg_key` 已过期/被吊销 | 刷新登录令牌后重新建立 WS 连接（`true`） |
| `PHG_CLB_ROOM_CAPACITY_EXCEEDED` | HTTP `429` / WS `4429` | `MAX_PEERS_IN_ROOM` | 单项目同时在线连接数超过上限（默认 `200`） | 降级为只读定时轮询或稍后重试（`true`） |
| `PHG_CLB_ROOM_LOAD_TIMEOUT` | HTTP `503` | `LOAD_DEADLINE_EXCEEDED` | 冷启动加载项目快照超过 `3s` | 指数退避重连（`true`） |
| `PHG_CLB_FRAME_TOO_LARGE` | WS `nack` / Close `1009` | `TRANSIENT_OVER_64B \| CMD_OVER_256B` | 瞬态帧 `> 64B` 或命令帧 `> 256B` | 大文本字段改走 REST `PATCH` 接口（`false`） |
| `PHG_CLB_INVALID_FRAME` | WS `nack` | `MALFORMED_PAYLOAD \| UNKNOWN_OP \| CLIENT_SORTKEY_FORBIDDEN` | 二进制魔数不符、JSON 语法错误、未知 `op` 或 `task.move` 非法夹带客户端 `sortKey` | 使用服务端标准锚点协议（`false`） |
| `PHG_CLB_READ_ONLY_MEMBER` | WS `nack` | `INSUFFICIENT_WRITE_SCOPE` | `viewer` 角色（含在线实时降级后）或只读 API Key 尝试发送拖拽/修改帧 | 前端切回只读视图禁用拖拽手柄（`false`） |
| `PHG_CLB_REV_TOO_OLD` | WS `nack` | `BASE_REV_OUT_OF_WINDOW` | 命令 `baseRev` 落后当前 `memRev` 超过 `64` 步或大于 `memRev` | 按返回的 `authoritativeRev` 重连增量补齐或拉取全量快照（`true`） |
| `PHG_CLB_CONCURRENT_CONFLICT` | WS `nack` | `FIELD_MODIFIED_BY_PEER` | 在 `(baseRev, memRev]` 期间队友刚修改了同一任务的同一字段域 | 放弃本地乐观覆盖，展示轻提示对齐队友最新值（`false`） |
| `PHG_CLB_UNDO_EMPTY` | WS `nack` | `NO_UNDOABLE_ACTION \| NO_REDOABLE_ACTION` | 当前用户个人撤销栈或重做栈已空 | 置灰撤销/重做按钮（`false`） |
| `PHG_CLB_UNDO_SUPERSEDED` | WS `nack` | `FIELD_SUPERSEDED_BY_PEER \| TARGET_TASK_DELETED` | 待撤销字段已被队友后续操作覆盖，或目标任务已被删除 | 弹出提示“该项已被协作者更新，已跳过覆盖以保护队友修改”（`false`） |
| `PHG_CLB_RATE_LIMITED` | WS `nack` | `CMD_RATE_EXCEEDED` | 单连接排期命令速率超过 `15 cmds/sec` | 客户端合并高频操作后重试（`true`） |
| `PHG_CLB_ROOM_BUSY` | WS `nack` | `MAILBOX_FULL` | 房间命令信箱 `cmdCh (128)` 瞬时饱和 | `100ms` 退避重试（`true`） |
| `PHG_EXP_INVALID_OPTIONS` | HTTP `400` | `UNSUPPORTED_LAYOUT \| UNSUPPORTED_PAPER \| INVALID_BASELINE_ID` | `layout`、`paper`、`timeScale` 或 `baselineId` 格式非法 | 修正导出参数（`false`） |
| `PHG_PRJ_BASELINE_NOT_FOUND` | HTTP `404` | `BASELINE_NOT_IN_PROJECT` | PDF 导出传入的 `baselineId` 不存在或不属于当前 `(tenant_id, project_id)` | 切换为项目当前有效基线或 `none`（`false`） |
| `PHG_EXP_RENDER_BUSY` | HTTP `503` | `RENDER_SEMAPHORE_TIMEOUT` | 全局 PDF 渲染并发信号量排队超过 `5s` | 根据 `Retry-After: 3` 稍后重试（`true`） |
| `PHG_EXP_RENDER_FAILED` | HTTP `500` | `SFNT_SUBSET_ERROR \| PDF_STREAM_ERROR` | 字体文件损坏或底层矢量流组装异常 | 记录错误日志与 `requestId` 排查（`false`） |

---

## 9. 性能目标、容量预算与可观测性

### 9.1 核心性能 SLA 与分位数预算

| 指标项 | 基准场景规模 | P50 目标 | P95 目标 | P99 硬红线 |
| :--- | :--- | :---: | :---: | :---: |
| **瞬态拖拽预览转发延迟** | 单房间 50 在线客户端，`48B` 二进制帧 | `< 0.8 ms` | `< 2.5 ms` | **`< 8.0 ms`** |
| **松手权威 CPM 重算 + 差量广播** | 50 并发协作者，500~2,000 任务项目 | `< 3.5 ms` | `< 12.0 ms` | **`< 25.0 ms` (`R6`)** |
| **Write-Behind 批量刷盘事务耗时** | 单事务合并 10 房间 × 20 脏任务行 (SQLite WAL) | `< 1.2 ms` | `< 4.0 ms` | **`< 10.0 ms` (`SQLITE_BUSY=0`)** |
| **矢量 PDF 导出耗时（热字形缓存）** | 100 任务 + 300 互异汉字（`gantt` / `weekly_report`） | `< 22 ms` | `< 65 ms` | **`< 150 ms` (`R4`)** |
| **矢量 PDF 导出耗时（命中字节缓存）** | 同一 `(projectId, rev, layout, paper)` 重复下载 | `< 0.2 ms` | `< 0.5 ms` | **`< 1.5 ms`** |
| **导出矢量 PDF 文件字节体积** | 100 任务 + 120 依赖边 + 300 互异汉字 + 基线虚影 | `~145 KB` | `~230 KB` | **`< 350 KB` (`R4`)** |

### 9.2 内存容量预算（对齐 2C4G 轻量云承载 3,000 活跃房间目标）

- **单个 150 任务常规活跃 `ProjectRoom` 内存构成**：
  - `tasks` + `deps` + `milestones` 紧凑结构：`~64 KB`
  - 预编译 `BitsetCalendar` 位图（按 `(calendarID, version)` 全局共享不可变实例）：房间内仅持 8B 指针引用
  - `DeltaLogRing`（最近 64~256 条稀疏增量，按需扩容）：`~48 KB`
  - 在线 `ClientSession`（平均 4 人 × `8 KB` 读写缓冲复用）+ `UserUndoStack`：`~64 KB`
  - **单常规热房间常驻合计：`~178 KB`（严格 `< 350 KB` 预算）**；空闲满 `300s` 后降至 **`0 KB`**。
- **导出引擎全局封顶内存**：宿主机字体模式 `FontParsedHandle (< 400 KB)`（无字体容器首次触发内嵌 OFL 解压时 `+1.4 MiB`）+ `FontGlyphLRUCache (~128 KB)` + `PDFByteLRUCache (≤ 16 MiB)` + 并发渲染缓冲池（`4 × 512 KB = 2 MiB`）≈ **峰值封顶 `< 20.5 MiB`**。

### 9.3 可观测性指标（Prometheus / `/metrics`）与日志契约

- `phg_collab_active_rooms`（Gauge）：当前内存常驻活跃 `ProjectRoom` 数量；
- `phg_collab_ws_connections`（Gauge）：当前在线 WebSocket 会话总数；
- `phg_collab_cmd_duration_milliseconds`（Histogram, labels: `op, outcome`）：权威命令端到端重算与广播延迟分布；
- `phg_collab_write_behind_batches_total` & `phg_collab_sqlite_busy_errors_total`（Counter）：合批刷盘次数与 `SQLITE_BUSY` 错误计数（监控告警阈值 `> 0` 立即告警）；
- `phg_export_pdf_duration_milliseconds` & `phg_export_pdf_bytes`（Histogram, labels: `layout, paper, cache_status, font_tier`）：PDF 渲染耗时、产物字节分布与命中字体层级。

---

## 10. 测试要点与验收用例矩阵

### 10.1 功能验收用例（`T-01 ~ T-08`）

| 用例编号 | 测试场景 | 输入与前置条件 | 预期可自动化断言结果 |
| :---: | :--- | :--- | :--- |
| **`T-01`** | `48B` 瞬态拖拽帧双向无损编解码与零落盘转发 | 客户端 A 向含客户端 B 的房间发送拖拽 `tsk_01j9x8k2m4n6p8q0r2s4` 至槽位 `[1640, 1646]` 的二进制帧 | 1) 线缆帧字节长度精确 `== 48`（`≤ 64`）；<br>2) 客户端 B 收到帧解码出的 `ActorID` 为 A 的真实 ID、`TaskID` 完全一致；<br>3) 房间 `memRev` 未递增、SQLite 写事务数 `== 0`。 |
| **`T-02`** | 松手排期 `constraintStartSlot` 与 `task.move` 权威重算差量广播 | 500 任务项目中 `A -> B -> C` 为关键路径，客户端发送 `task.reschedule`（`constraintStartSlot` 推迟 2 槽）及 `task.move`（`targetParentId, afterTaskId, beforeTaskId`） | 1) 命令帧均 `≤ 256B` 且 `task.move` 由服务端生成合法 Base62 `sortKey`；<br>2) 广播 `delta` 中 `changedTasks[]` 仅包含实际发生变化的节点，`changedMilestones[]` 精确输出 `name` 与 `predictedSlot`。 |
| **`T-03`** | **Per-User `Ctrl+Z` 跨用户交叉编辑与 `L2` 提案单步撤回** | 用户 A 改期 T1（`rev=2`）；用户 B 改 T2 为 `done`（`rev=3`）并改 T1 状态为 `in_review`（`rev=4`）；A 发 `collab.undo`；随后核销 `D06` 6 任务提案再发 1 次 `collab.undo` | 1) T1 排期精准回退，**用户 B 对 T2 (`done`) 及 T1 (`in_review`) 的修改 100% 保留零丢失**；<br>2) `ApplyConfirmedProposal` 新增的 6 个任务经 1 次 `collab.undo` 原子整包撤回。 |
| **`T-04`** | 断线重连基于 `lastSeenRev` 增量补齐与快照回退 | 房间当前 `rev=120`（`DeltaLogRing` 覆盖 `65..120`）；客户端 C1 带 `lastSeenRev=118` 重连，客户端 C2 带 `lastSeenRev=10` 重连 | 1) C1 收到 `room.welcome` 中 `syncMode == "incremental_delta"`，仅含 `119..120` 合并变更；<br>2) C2 收到 `syncMode == "snapshot_required"` 及 `currentRev == 120`。 |
| **`T-05`** | 房间空闲 `300s` 自动刷盘与内存驱逐回收 | 客户端修改排期后立即断开最后一条 WS 连接，推进测试虚拟时钟 `+300s` | 1) 断开后 `15ms` 内脏数据已落入 SQLite；<br>2) 满 `300s` 后 `RoomHub` 活跃房间数归 `0`；<br>3) 新连接再次连入时从 DB 加载出 `rev` 完全一致的快照。 |
| **`T-06`** | **零 Chrome 导出矢量甘特 PDF + 极简无字体环境与 `OTTO/CFF` 过滤验证** | 1) 模拟空字体目录（仅启用 `Tier 4` 内嵌 `~600 KB` OFL 纯 TrueType 兜底）；<br>2) 放入伪造 `OTTO` 头 `.ttc` 与真实 `glyf` `.ttc` 混合目录，分别导出 100 任务 + 300 汉字甘特 PDF | 1) 两种环境下均返回 HTTP `200`（**零 `503`、零 `OTTO` panic**），字节数 **`< 350 * 1024`**；<br>2) 解析 PDF 内容流包含子集化中文字形、关键路径 `#DC2626` 红线、基线虚影与里程碑菱形。 |
| **`T-07`** | 《一页纸关键风险周报》PDF 严格单页约束验证 | 构造含 20 个里程碑与 15 项风险告警的复杂延期项目，调用 `layout=weekly_report&paper=a4_landscape` | 生成有效矢量 PDF，解析 PDF 页树断言 **`PageCount == 1`**（绝不溢出至第 2 页），包含红绿灯状态、Top 8 里程碑（`name / predictedSlot`）偏差表与 `AuditProjectRisks` Top 6 风险摘要。 |
| **`T-08`** | 导出短时内存字节缓存命中与版本递增自动失效 | 连续 2 次请求同一 `rev=10` 的甘特 PDF；随后修改 1 个任务使 `rev=11` 再请求第 3 次 | 第 1 次响应头 `X-PhaseGrid-Export-Cache: MISS`；第 2 次为 `HIT` 且字节流 `100%` 相同、耗时 `< 2ms`；第 3 次为 `MISS` 且返回反映 `rev=11` 最新排期的 PDF。 |

### 10.2 安全与越权对抗用例（`X-01 ~ X-07`）

| 用例编号 | 攻击向量 | 对抗输入构造 | 预期硬拦截断言 |
| :---: | :--- | :--- | :--- |
| **`X-01`** | CSWSH 跨站 WebSocket 劫持 | 携带合法会话 Cookie 但 `Origin: https://evil.example.com` 请求升级 `/ws/v1/projects/:id` | 握手阶段直接返回 `403 PHG_CLB_ORIGIN_FORBIDDEN`，未进入 `RoomHub`。 |
| **`X-02`** | URL Query 明文携带令牌泄密 | 请求 `/ws/v1/projects/:id?token=phg_key_xxx` | 返回 `400 PHG_CLB_TOKEN_IN_QUERY_FORBIDDEN`。 |
| **`X-03`** | **跨租户房间订阅与跨项目 `baselineId` PDF 导出 IDOR** | 1) 租户 B 请求租户 A 的 `prj_A` WS 与 `/export/pdf`；<br>2) 租户 A 用户导出 `prj_A1` PDF 时传入同租户另一项目 `prj_A2` 的 `baselineId=bsl_A2` | 1) 跨租户均返回 `404 PHG_PRJ_NOT_FOUND`；<br>2) 跨项目基线拦截返回 `404 PHG_PRJ_BASELINE_NOT_FOUND`（`BASELINE_NOT_IN_PROJECT`），零跨项目基线泄露。 |
| **`X-04`** | **实时降权、成员移出、API Key 吊销与令牌 `exp` 过期全闭环拦截** | 1) `DowngradeActorToViewer` 后连接发 `task.reschedule` 与 `48B` 帧；<br>2) `RevokeActor`（移出空间）与 `RevokeAPIKey` 后同房间他人修改排期；<br>3) 推进测试时钟跨过会话 `tokenExpMs` 后发送写命令 | 1) 降级后立即拒写返回 `PHG_CLB_READ_ONLY_MEMBER`；<br>2) **移出或吊销 Key 后存量 WS 同一毫秒收到 Close `4403/4401` 断开，后续收到 `delta` 帧数 `== 0`**；<br>3) 过期连接返回 `PHG_CLB_TOKEN_EXPIRED` 并 Close `4401`。 |
| **`X-05`** | 瞬态帧伪造他人 `ActorID` 嫁祸 + `task.move` 注入客户端 `sortKey` | 1) `48B` 帧填入他人 `ActorID`；<br>2) 发送夹带 `"sortKey":"zzzz..."` 的 `task.move` 命令 | 1) 广播帧 `ActorID` 被强制覆写为真实发送者；<br>2) 夹带客户端 `sortKey` 直接返回 `PHG_CLB_INVALID_FRAME (CLIENT_SORTKEY_FORBIDDEN)`。 |
| **`X-06`** | 超长帧内存攻击（`10 KB` WS 帧 / `300B` 命令帧） | 1) 发送 `70B` 瞬态帧；2) 发送 `300B` 命令帧；3) 发送 `2 KB` 垃圾文本帧 | 1/2 返回 `PHG_CLB_FRAME_TOO_LARGE`；3 触发 `ReadLimit(512)` 立即以 `1009 Message Too Big` 断开底层连接。 |
| **`X-07`** | `Ctrl+Z` 企图覆盖队友刚更新的同一排期字段 | 用户 A 改 T1 至 `110`（`rev=2`），随后队友 B 改 T1 至 `130`（`rev=3`），用户 A 发送 `collab.undo` | 服务端返回 `nack: PHG_CLB_UNDO_SUPERSEDED`（`FIELD_SUPERSEDED_BY_PEER`），T1 排期保持 `130` 不变，队友修改零受损。 |

### 10.3 并发与极端边界用例（`C-01 ~ C-07`）

| 用例编号 | 极端并发 / 边界场景 | 压测与故障注入方法 | 预期收敛与稳定性断言 |
| :---: | :--- | :--- | :--- |
| **`C-01`** | 混沌多房间高并发拖拽与断连（`R6` 门禁） | `go test -race` 启动 10 个活跃房间 × 每房间 10 个并发客户端（共 100 连接），持续 30 秒随机发送拖拽预览、松手改期、`task.move`、创建依赖、`Ctrl+Z` 及随机断线重连 | 1) 广播延迟 `P99 < 25 ms`；<br>2) **`SQLITE_BUSY` 计数 `== 0`**；<br>3) 零 Goroutine 泄漏、零 Data Race；<br>4) 停止压测优雅关闭重启后，10 个项目内存快照与 SQLite 落盘数据 SHA-256 100% 一致。 |
| **`C-02`** | 并发连线诱发隐式祖先依赖环路回滚 | 客户端 A 通过 `task.move` 将 T2 移入 T1 作为子任务，同一毫秒客户端 B 发送 `T1 -> T2` 的 `dependency.link` 命令 | 单协程串行化执行后，后到达的操作触发 `PHG_CPM_CYCLE_DETECTED` 原子回滚，房间内存 DAG 无环且未污染 `WriteBehindBatch`。 |
| **`C-03`** | 慢消费者死锁隔离测试 | 将某连接的底层 TCP 接收窗口阻塞（停止读取），房间其余正常客户端连续发送 200 次改期命令 | 慢连接在 `sendCh (64)` 满后被立即异步 Close `4408` 剔除，其余正常客户端广播延迟保持 `< 5 ms`。 |
| **`C-04`** | 50 并发瞬间同时请求同一冷态大项目 PDF 导出 | 50 协程同时调用同一 `(projectId, rev=50)` 的 `GET .../export/pdf` | `singleflight` 合并为 **仅 1 次** `gopdf + sfnt` 实际渲染，50 个请求全部成功返回相同 PDF 字节，CPU 无惊群尖峰。 |
| **`C-05`** | 跨 3 年超宽项目 + 生僻字 / 超长中文任务名导出 | 构造跨度 1,000 天、含 200 字符超长中文标题及 Emoji/生僻字的 300 任务项目导出 PDF | 自动触发水平分页与安全页数封顶（`≤ 24 页`），长标题精准省略号截断不穿列，生僻字经 `Tier 4` 与 `□` 平滑降级零崩溃。 |
| **`C-06`** | 房间恰在 `idle_evicted` 临界瞬间涌入新连接 | 模拟 `idleTimer` 到期摘除房间与新客户端 `GetOrCreate` 在同一微秒竞争 `RoomHub` 锁 | 旧房间完整刷盘退出，新连接无缝阻塞在新建实例的 `loading -> active` 流程上，零空指针、零版本丢失。 |
| **`C-07`** | **5 层嵌套 WBS 同批增删外键序与 `cmdCh` 饱和防反向死锁压测** | 1) 同一 `15ms` 窗内批量创建 1~5 层父子任务树并批量删除另一棵 5 层子树（开启 SQLite `foreign_keys=ON` 连续跑 200 轮随机 Map 序）；<br>2) 压满某房间 `cmdCh (128)` 的同时触发 `DBWriteCoalescer` 提交刷盘 | 1) 200 轮随机 Map 序下 **`fk_phg_tasks_parent` 报错次数 `== 0`**；<br>2) `DBWriteCoalescer` 通过 `persistedRev.Store` + 非阻塞 `persistNotifyCh` 瞬时完成回调，**零反向死锁、其他房间刷盘耗时 `< 5 ms`**。 |

---

## 11. 缺口收口、假设与待定事项（G / Q 追踪表）

### 11.1 已消解的跨文档契约对齐项（`G1 ~ G5`）

| 编号 | 涉及上游文档 | 潜在差异或模糊点描述 | 本文确立的标准收口方案 |
| :---: | :--- | :--- | :--- |
| **`G1`** | `《02》R2/§3.1` (`48B` / `≤ 64B`) vs `《03》§4.4.3` JSON 示意 | 若直接按 ASCII 明文序列化含完整 24 字符 `usr_...` 与 24 字符 `tsk_...` 的 JSON 帧，总长为 `89 Bytes`，将超出 `R2` 的 `≤ 64 Bytes` 机器单测红线。 | 保留《03》逻辑字段模型 `{t, u, k, s, e}`，线缆层默认采用 **定长 `48 Bytes` 二进制帧**（将 20 位 Crockford-Base32 无损压入 16B），并兼容房间整型 `peerSlot` 紧凑 JSON（`≤ 64B`），同时满足《02》`48B`、《02》R2 `≤ 64B` 与《03》逻辑模型。 |
| **`G2`** | `《02》§5.1.2` (`changedTasks[]`) vs `《03》§4.4.3` (`tasksDelta[]`) | 两处总纲对增量广播帧中变更任务数组的散文代称略有不同。 | 冻结 JSON 协议字段名为 **`changedTasks`**（与 `D02 / D03` 严格一致），任务排期输入统一为 `constraintStartSlot`，排序移动统一为服务端生成 `sort_key` 的 `task.move`，里程碑统一为 `name / predictedSlot`。 |
| **`G3`** | `CLB` 未分配专属物理表 vs 持久化一致性与 `D06` 提案协同 | 《03》§5 规定 `CLB` 不新增未登记表，且 `D06` AI 提案需无脑裂落盘。 | `DBWriteCoalescer` 按 6 步外键安全序（`wbs_depth ASC` 插入、`DESC` 删除）合批写既有四张表；`CollabCoordinator` 暴露 `GetImmutableTopologySnapshot` 与 `ApplyConfirmedProposal` 统一收口 `D06` 提案。 |
| **`G4`** | 系统 `.ttc` 集合文件与 `OTTO/CFF` 轮廓字面崩溃风险 | `PingFang.ttc`、`NotoSansCJK-Regular.ttc` 等 `OTTO/CFF` 字体不含 `glyf/loca` 表会导致 `gopdf` 崩溃。 | `selectPureTrueTypeCJKFace` 递归扫描 `/usr/share/fonts` 并逐字面显式校验非 `OTTO` 头且包含非空 `glyf` 与 `loca` 表，精准跳过 `CFF` 字体并重构标准单字面精简 `.ttf` 送入 `gopdf`。 |
| **`G5`** | `FROM scratch` 极简无字体容器开箱导出中文与 `≤ 18 MiB` 约束 | 若无兜底字库在极简容器会报 `503`，若塞完整字库会突破 `18 MiB`。 | 利用《03》§3 体积余量，`go:embed` 内置一份 Gzip 压缩仅 `~600 KB` 的 SIL OFL-1.1 纯 TrueType（`glyf/loca`）常用汉字兜底子集作为 `Tier 4`，单二进制保持 `~14.9 MiB ≤ 18 MiB` 且 **100% 消灭 `503`**。 |

### 11.2 待 M0 POC 实测与后续演进确认项（`Q-1 ~ Q-2`）

| 编号 | 待定事项描述 | 当前基线假设与处理策略 | 计划收口节点 |
| :---: | :--- | :--- | :---: |
| **`Q-1`** | `Write-Behind` 最佳合批时间窗（`10ms` vs `15ms` vs `25ms`） | 当前基线设定为 **`15ms`** 固定上界窗口，在 `POC-1` 实测 NVMe 与普通云盘 IOPS 下的 `P99` 刷盘耗时后微调常量。 | **M0 (`POC-1`)** |
| **`Q-2`** | 多节点高可用模式下 `CollabBroadcastBus` 分片租约移交细节 | v1 默认主力形态为单机/轻量云单实例内存 `RoomHub`；多副本基于 Redis/NATS 的一致性哈希租约续期实现在企业集群扩展包落地。 | **v1.1 / Enterprise** |
