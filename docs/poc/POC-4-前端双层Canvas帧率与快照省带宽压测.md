# POC-4：前端双层 Canvas 60FPS 甘特渲染与紧凑列式快照省带宽压测报告

- **文档编号**：`PHG-POC-04`
- **版本**：`v1.1.0`
- **对应设计基线**：`docs/03-技术方案.md` §3.2、`docs/detail/D02-项目领域模型与WBS元数据引擎.md` §4.4、`docs/detail/D07-前端四视图工作台与60FPS甘特交互协议.md`
- **压测代码位置**：`web/src/__tests__/ganttPerf.test.ts`、`internal/domain/project/project_test.go`、`internal/transport/httpserver/server_test.go`

---

## 1. 压测目标与架构红线对照

| 指标维度 | 架构红线 (`R2 / R5`) | 实测结果 | 判定 |
| --- | --- | --- | --- |
| **前端构建全量静态产物体积（Gzip）** | `< 220 KB` | **`176.61 KB`** (React 19 + Tailwind v4 + 四视图引擎) | **PASS** |
| **3,000 任务 + 4,000 依赖边视口单帧渲染耗时 (`P50 / P95 / P99`)** | `P95 < 16.6 ms` (`60 FPS`) | **`P50 = 0.110 ms` / `P95 = 0.365 ms` / `P99 = 0.831 ms`** | **PASS** |
| **2,000 任务完整项目列式快照体积（Gzip L6）** | `<= 35.00 KB` | **`34.84 KB`** (`35,678 Bytes`) | **PASS** |
| **常规中型研发项目（~45 任务 + 里程碑 + 基线）快照体积（Gzip）** | `< 8.00 KB` | **`4.03 KB`** (`4,125 Bytes`，原始 JSON `13,562 Bytes`) | **PASS** |
| **WebSocket 瞬态拖拽预览二进制帧长** | `== 48 Bytes` | **`48 Bytes`** (`0x50 0x47` 魔数 + 16B 紧凑 ULID + 槽位偏移) | **PASS** |

---

## 2. 关键性能优化验证结论

1. **双层全屏视口 Canvas + 空间索引裁剪 (`spatialIndex.ts`)**：
   - 画布物理像素严格锁定屏幕视口尺寸（`viewportWidth × viewportHeight × DPR`），彻底杜绝长周期项目触发浏览器 `32,767 px` Canvas 纹理崩溃；利用二分查找行区间裁剪与边包围盒（AABB）预过滤，3,000 任务滚动帧耗稳定低于 `1 ms`。
2. **列式字符串驻留快照 (`CompactSnapshot`)**：
   - 将重复度极高的 `assigneeId`、`status`、`priority`、`depType` 字典化为小整数下标，并将时间戳转换为相对 `anchorStartSlot` 的小整数偏移，使 2,000 任务全量快照压缩至 **`34.84 KB`**，免费公有云 `5 Mbps` 带宽每秒可并发支撑近 18 个千级任务项目秒开。

---

## 3. 复现命令

```powershell
# 前端 3,000 任务视口渲染基准与产物体积核验
cd web
pnpm test -- --run
pnpm run build

# 后端 2,000 任务列式快照 Gzip 体积基准核验
cd ..
$env:CGO_ENABLED = "0"
go test -v -run TestCompactSnapshot2000TasksUnder35KB ./internal/domain/project/...
```
