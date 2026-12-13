# POC-3：零 Chrome 纯 Go 动态子集矢量中文甘特图与高层周报 PDF 压测报告

- **文档编号**：`PHG-POC-03`
- **版本**：`v1.1.0`
- **对应设计基线**：`docs/03-技术方案.md` §5.2、`docs/detail/D04-实时协同房间与零Chrome矢量导出引擎.md` §6
- **压测代码位置**：`internal/service/export/pdf.go`、`internal/transport/httpserver/server_test.go` (`TestPOC3_ZeroChromeVectorPDFExportAndAntiIDOR`)

---

## 1. 压测目标与架构红线对照

| 指标维度 | 架构红线 (`R4`) | 实测结果 | 判定 |
| --- | --- | --- | --- |
| **外部 Headless Chrome / Chromium / Node 进程依赖** | `0` 外部进程 | **`0` 外部依赖（100% 纯 Go `gopdf` + 自研 SFNT 子集器）** | **PASS** |
| **中型中文 WBS 项目（含关键路径红线与基线对照）A4 横向矢量甘特 PDF 体积** | `< 350 KB` (`358,400 B`) | **`61.20 KB`** (`62,671 Bytes`，含真实 TrueType 中文矢量字形轮廓) | **PASS** |
| **一页纸里程碑达成与 8 维风险高层周报 PDF 体积** | `< 350 KB` | **`39.01 KB`** (`39,948 Bytes`) | **PASS** |
| **无宿主字体的 `FROM scratch` 纯净容器矢量 PDF 降级体积** | `< 350 KB` 且不崩溃 | **`18.94 KB`** (`19,397 Bytes`) | **PASS** |
| **PDF 矢量生成耗时（首次子集化冷渲染 / 热渲染 `P50 / P95 / P99`）** | `< 150 ms` | **甘特冷渲染 `13.23 ms`（首次读盘含解析 `96.89 ms`）；周报冷渲染 `8.51 ms`；热路径 `P95 = 9.55 ms`** | **PASS** |
| **跨项目 `baselineId` 越权拼装防护 (`Anti-IDOR`)** | 拦截并返回 `404` | **`404 PHG_PRJ_BASELINE_NOT_FOUND`** | **PASS** |

---

## 2. 关键技术实现亮点

1. **纯 Go TrueType (`glyf` + `loca` + 复合字形闭包) 动态子集化**：
   - 自动拒绝 `.otf` (`OTTO` CFF) 与 `.ttc` 合集字体，仅提取当前项目名称、WBS 任务标题、里程碑与风险建议实际出现的 ~200–400 个汉字轮廓及复合部件闭包，重算 `cmap Format 4`、`hmtx`、`loca (32-bit)` 与 `head.checkSumAdjustment`，将原本 `10 MB` 的全量中文字体压缩为 ~`40 KB` 内嵌子集，彻底解决开源 PDF 导出“要么乱码方块、要么单文件膨胀超 10MB”的顽疾。
2. **双模兜底保障**：
   - 在完全不含任何系统字体的极简容器环境中，自动回退至纯 Go 几何矢量轮廓生成器 (`buildDynamicSubsetVectorTTF`)，确保任何部署形态下导出接口 `100%` 可用。

---

## 3. 复现命令

```powershell
$env:CGO_ENABLED = "0"
go test -count=1 -v -run TestPOC3_ZeroChromeVectorPDFExportAndAntiIDOR ./internal/transport/httpserver/...
```
