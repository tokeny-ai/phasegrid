# POC-2：千级任务整数半日槽 CPM 关键路径与中国法定调休日历压测报告

- **文档编号**：`PHG-POC-02`
- **版本**：`v1.1.0`
- **对应设计基线**：`docs/03-技术方案.md` §5.1、`docs/detail/D03-工作日历与CPM关键路径排期引擎.md` §9
- **压测代码位置**：`internal/domain/cpm/cpm_bench_test.go`、`internal/domain/cpm/cpm_test.go`
- **测试环境**：Windows (`windows/amd64`), Go `1.26.4` (`CGO_ENABLED=0`), 纯内存零 I/O 求解器

---

## 1. 压测目标与架构红线对照

| 指标维度 | 架构红线 (`R3`) | 实测结果 | 判定 |
| --- | --- | --- | --- |
| **2,000 任务 + 3,000 依赖边（含 FS/SS/FF/SF、负延迟与 5 层 WBS 汇总）单次求解均值** | `< 1.0 ms` | **`0.292 ms / op`** (`3 allocs/op`) | **PASS** |
| **2,000 任务 CPM 重算延迟分位数 (`P50 / P95 / P99`)** | `P99 < 2.0 ms` | **`P50 = 0.307 ms` / `P95 = 1.013 ms` / `P99 = 1.527 ms`** | **PASS** |
| **WBS 祖先-后代隐式环路拦截（如父任务依赖孙任务）** | `100%` 阻断并返回 `PHG_CPM_CYCLE_DETECTED` | **`100%` 确定性拦截（含紧凑闭环路径溯源）** | **PASS** |
| **中国国务院 2026–2027 法定节假日与周六/周日调休补班对齐** | `O(1)` 硬件位运算精确跳过长假、命中补班周末 | **`343 × uint64` 位图 + `prefixSum[22000]` `O(1)` 零误差通过** | **PASS** |

---

## 2. 核心算法与内存池工程实现

1. **`2N` 拆点拓扑图（Split-Node Arena Graph）**：
   - 将每个任务拆分为入点 `In(i)` 与出点 `Out(i)`，统一承载显式 `FS / SS / FF / SF` 依赖（含正负 `lagHalfDays`）与 WBS 父子双向包络边（`In(Parent) -> In(Child)` 与 `Out(Child) -> Out(Parent)`），彻底消除多级汇总任务与显式依赖混排时的隐式死锁盲区。
2. **`sync.Pool` 连续整数 Arena 复用**：
   - `solverScratch` 池化 `int32Arena` 与 `intArena` 连续切片，使 2,000 节点正向/反向拓扑扫描与 `TotalFloat` / `FreeFloat` 计算仅产生 **`3 allocs/op`**（仅最终返回切片分配），零中间 GC 抖动。
3. **30 年半日槽位图日历 (`BitsetCalendar`)**：
   - 以 `2020-01-01 AM = Slot 0` 为纪元，`343` 个 `uint64` 字与 `int32` 前缀和表常驻体积 `< 92 KB`，通过 `bits.TrailingZeros64` 硬件指令实现 `O(1)` `NextWorkingSlot` 与跨春节/国庆调休补班工期推演。

---

## 3. 复现命令

```powershell
$env:CGO_ENABLED = "0"
go test -v -run "Test|Benchmark" -bench=BenchmarkCPM2000Tasks -benchmem ./internal/domain/cpm/...
```
