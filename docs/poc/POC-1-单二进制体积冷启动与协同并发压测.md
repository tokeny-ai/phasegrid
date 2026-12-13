# POC-1：纯 Go 单二进制体积、冷启动空载内存与 50 并发协同写压测报告

- **文档编号**：`PHG-POC-01`
- **版本**：`v1.1.0`
- **对应设计基线**：`docs/03-技术方案.md` §3.1、`docs/detail/D01-核心底座与身份权限设计.md` §4.1、`docs/detail/D04-实时协同房间与零Chrome矢量导出引擎.md` §4
- **压测代码位置**：`internal/transport/httpserver/server_test.go` (`TestPOC1_ColdStartRSSAndCollabConcurrency`)

---

## 1. 压测目标与架构红线对照

| 指标维度 | 架构红线 (`R1 / R6`) | 实测结果 | 判定 |
| --- | --- | --- | --- |
| **`CGO_ENABLED=0` 全栈内嵌单二进制体积 (`phasegrid.exe`)** | `<= 18.00 MiB` (`18,874,368 B`) | **`13.42 MiB`** (`14,073,856 Bytes`，含前端构建产物 + SQLite + PDF 引擎) | **PASS** |
| **独立进程空载常驻物理内存 (`WorkingSet64 / RSS`)** | `< 25.00 MiB` | **`16.11 MiB`** (`16,891,904 Bytes`；压测进程峰值 `18.30 MiB`) | **PASS** |
| **引擎冷启动 + 14 张 `phg_*` 拓扑建表迁移 + `/readyz` 就绪耗时** | `P95 <= 50.0 ms` | **`P50 = 23.39 ms` / `P95 = 28.89 ms` / `P99 = 28.89 ms`** (注：Windows 新编译未签名 PE 首次 `Start-Process` 含系统 Defender 扫描总计 `735.64 ms`) | **PASS** |
| **50 并发 WebSocket 客户端高频 `48B` 拖拽帧 + 15 并发排期写事务** | `SQLITE_BUSY == 0` | **`SQLITE_BUSY = 0`**（总耗时 `81.27 ms`） | **PASS** |
| **吊销活跃 `api_key` 后在线 WebSocket 会话踢出延迟 (`4401`)** | `< 50.0 ms` | **`0.55 ms`** (`554.5 µs`) | **PASS** |

---

## 2. 关键架构机制验证

1. **零启动期 Argon2id 内存尖峰 + 按需字体头嗅探**：
   - 将防枚举常量时间 Dummy Argon2id 盐值初始化优化为零堆分配随机摘要，并将宿主 CJK `.ttf` 字体检测收敛为 `12 Bytes + TableDirectory` 文件头读取（延迟至首次导出 PDF 时按需加载子集化），使空载 RSS 稳定压降至 **`16.11 MiB`**。
2. **SQLite WAL 读写双池物理隔离 (`_txlock=immediate`)**：
   - 写池强制 `MaxOpenConns=1` + `_txlock=immediate`，读池独立并发 `query_only=1`，配合 `ProjectRoom` 单协程 Actor 串行仲裁，在 50 并发协同压力下实现 **`0` 次 `SQLITE_BUSY`**。
3. **跨层权限吊销瞬时收敛**：
   - `DELETE /api/v1/api-keys/:id` 事务提交后同步回调 `CollabCoordinator.KickByKeyID`，`554.5 µs` 内向受影响连接下发 `4401` 关闭帧，消除吊销后残留写权限窗口。

---

## 3. 复现命令

```powershell
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w" -o phasegrid.exe ./cmd/phasegrid
go test -count=1 -v -run TestPOC1_ColdStartRSSAndCollabConcurrency ./internal/transport/httpserver/...
```
