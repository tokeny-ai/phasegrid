# reactagent — Pure-Go Zero-Dependency ReAct Agent Engine

`github.com/tokeny-ai/phasegrid/internal/reactagent` 是面向 Tokeny 生态所有 Go 微服务（绘界 `DiagramForge`、墨格 `InkGrid`、光格 `LumaGrid`、序格 `PhaseGrid`、`tokeny-go-server` 等）共用的**零第三方依赖、纯 Go（`CGO_ENABLED=0`）内嵌式 ReAct Agent 执行内核**。

核心事件与钩子状态机参考 `@earendil-works/pi-agent-core` 设计，直接编译进各 Go 单体二进制中运行，无需任何 Node.js / Python Sidecar。

## 核心特性

- **零外部依赖**：100% Go 标准库实现，不膨胀单二进制体积，兼容 `CGO_ENABLED=0` 静态编译。
- **多协议流式 Tool Calling**：
  - `openai` / `openai_compat` / `deepseek` / `qwen`（原生兼容 Tokeny AI 网关 `/v1/chat/completions`，含流式 `tool_calls` 分片拼装、`reasoning_content` 推理流、HTTP 400 极简参数自动降级重试与 `<tool_call>` 文本块兜底提取）；
  - `anthropic`（`/v1/messages` 原生 `tool_use` + `input_json_delta` + 连续 `tool_result` 合并；推理级别开启 extended thinking 并回放签名；system 与工具定义带 prompt caching）；
  - `openai_responses`（`/v1/responses`：函数调用、推理摘要流、加密推理条目回放）；
  - `ollama`（`/api/chat` NDJSON 流式工具调用）。
  - 工具结果可携带图片（`ToolResult.ImageURLs`），按各协议规则发送。
- **完整生命周期流式事件**：`agent_start` → `turn_start` → `reasoning_delta` / `text_delta` / `tool_call_delta` → `tool_execution_start` / `tool_execution_update` / `tool_execution_end` → `turn_end` → `agent_end`，另有 `compaction_start` / `compaction_end` 与 `assistant_retry`，可直接桥接为前端 SSE 实时编排轨迹与画布实时预览。
- **上下文压缩**（`Config.Compaction`）：接近模型上下文窗口时，把较早的对话交给模型生成结构化摘要、保留最近消息原文；只保留最近 N 张图片；服务商以"超出上下文"拒绝请求时自动压缩一次并重试。
- **稳定运行**：`ProviderConfig.IdleTimeout` 在上游长时间无数据时中止（`ErrStreamIdle`）；流在没有结束事件时断开返回 `io.ErrUnexpectedEOF`；`Config.MaxStreamRetries` + `IsRetryable` 重试中途断开的模型调用；`WrapUpPrompt` 在步数用尽时追加一次不调用工具的收尾回复。
- **泛型强类型工具注册 & 自愈闭环**：`NewTypedTool[T]` 自动清理代码块包裹、解析参数并把参数/领域质检错误转为 `IsError: true` 或质检反馈喂回下一轮 ReAct 自动修正；支持 `Terminate: true` 提前收敛减少多余模型轮次。
- **安全与网关无缝注入**：支持注入宿主的 SSRF 防护 `*http.Client`、`PrepareContext`（如受信任网关 IP 绑定）与 `MapHTTPError`（如 Tokeny 402 积分余额不足错误透传）。
