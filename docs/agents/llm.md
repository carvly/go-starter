# 调用大模型

事实来源：`internal/platform/llm/`、`internal/platform/httpclient/`、`internal/config/config.go`、`internal/app/infra.go`

模块要"把结构化事实交给大模型、拿回一段文案"（解读、摘要、文案生成、分类）时读这篇。

## 是什么

`internal/platform/llm` 是 OpenAI 兼容的 Chat Completions 客户端，非流式。OpenAI、火山方舟（豆包）、DeepSeek、阿里云百炼
（兼容模式）、Moonshot、智谱都提供这个协议，换服务商只改配置。它不认识业务：模型、消息和参数都由调用方给。

- 出站经 `internal/platform/httpclient`，span、出站指标、错误不带 URL、应答上限与其它外部服务相同；不引入厂商 SDK；
- 不重试，由调用方（通常是 river 任务）按 `llm.Retryable` 决定；
- 不做流式、工具调用、多模态、向量、`json_schema` 结构化输出、服务商私有参数（如方舟的 `thinking` 开关）、多服务商路由、
  缓存、限流和预算控制、提示词管理。有真实调用方时按同样的形态加显式字段，不加任意 JSON 透传。

## 配置

| 环境变量 | 说明 |
|---|---|
| `LLM_BASE_URL` | 含 API 前缀，如 `https://ark.cn-beijing.volces.com/api/v3`，请求发到它加 `/chat/completions`。为空时不启用，`Infra.LLM` 为 nil；也可写在 `CONFIG_FILE` 的 `llm.base_url` |
| `LLM_API_KEY` | 配了 `LLM_BASE_URL` 时必填，只从环境变量读，启动日志脱敏 |

地址和密钥只配一个、地址不是 http(s) 或带查询串、fragment 时拒绝启动。它是基础设施配置（`internal/config`），不是模块配置：一个项目通常只有一个
服务商账号，多个模块共用同一个客户端。**没有超时配置**：时限属于调用方，见下文。

## 时限

时限只有一份事实：调用方 ctx 的截止时间。

- `Chat` 要求 ctx 带截止时间，没有时返回 `llm.ErrNoDeadline`、不发请求。客户端内部只有一个不可配置的兜底上限（10 分钟），
  正常的截止时间都先于它生效；
- **只在 river 任务里调用**，不在 HTTP 请求路径上同步调用：`HTTP_REQUEST_TIMEOUT` 默认 10s，一次生成常要 5–60s。这条靠
  约定，`ErrNoDeadline` 拦不住（请求的 ctx 也带截止时间）；
- 任务默认时限 1 分钟（[queue.md](queue.md) 的"选型"），生成耗时接近它时在 worker 上实现 `Timeout()`，超过 10 分钟时兜底
  上限先生效；
- 调用之后还要做别的（写库、内容检测）的，在任务里给这次调用单独 `context.WithTimeout`，留出的余量由模块定义并测试；
- worker 关停时进行中的任务最多再等 10s 就被取消（[queue.md](queue.md) 的"进程"），长生成以 `canceled` 结束、重试时重新计费。

## 结果与错误

只有 `finish_reason=stop` 且文本非空才算成功；其余情况都返回错误，不把文本交给调用方。

调用方缺陷：`llm.ErrNoDeadline`、`llm.ErrInvalidRequest`（模型或消息为空、角色不是 system / user / assistant、`MaxTokens`
为负、温度不是有限数）。不发请求、不记指标、没有类别，不可重试。

发出请求之后的错误都带类别，`httpclient.ErrorType(err)` 读取，与出站指标的 `error_type` 同值，取值固定：

| `error_type` | 来源 | `llm.Retryable` |
|---|---|---|
| `timeout` | ctx 截止或网络超时 | 是 |
| `canceled` | 调用方取消（如 worker 关停） | 是 |
| `transport` | 连接失败等其它网络错误 | 是 |
| `response_too_large` | 应答体超过 1 MiB | 否 |
| `rate_limited` | 429 | 是 |
| `server` | 5xx | 是 |
| `auth` | 401、403 | 否 |
| `bad_request` | 其它非 2xx（模型不存在、参数错误、输入审核不通过、地址配错导致的 3xx） | 否 |
| `truncated` | `finish_reason=length`，`max_tokens` 不够 | 否 |
| `content_filter` | `finish_reason=content_filter` | 否 |
| `unexpected_finish` | 其它 `finish_reason`（含空值） | 否 |
| `empty` | 没有候选，或 `stop` 但文本为空 | 是 |
| `decode` | 应答不是预期的 JSON | 否 |

前四个由 `httpclient` 定义（`httpclient.ErrorType*` 常量），其余由 `llm` 定义（`llm.ErrorType*` 常量）。

错误信息只带类别、状态码，以及形如标识符（字母、数字和 `_.-`，最长 64）的服务商错误码或未知的 `finish_reason`。服务商的
错误说明会回显输入片段，不进错误信息。提示词和输出文本不进错误、日志、span 和指标，调用方记日志时同样不要写它们。

## 指标

- 出站耗时：`http_client_request_duration_seconds{peer="llm", operation="chat"}`（[observability.md](observability.md) 的"出站
  HTTP 指标"），分桶到 300s；
- token 用量：`llm_tokens_total{model, type}`，`type` 是 `prompt` / `completion`，`model` 是请求里的模型名。服务商没返回用量时
  不记；被截断、被拦截的应答同样计费，照记。`NewInfra` 始终注册它，没配置 `LLM_BASE_URL` 时也在，指标名在所有部署里稳定。

思考类模型（如方舟默认开启深度思考的型号）的推理也计入 `max_tokens` 和耗时，`truncated` 和超时会明显增多，选型时按思考模式
估算 `max_tokens` 和任务时限。

## 模块怎么接

domain 不 import `platform/llm`：模块在 domain 定义自己的窄端口，组合根的适配器把 `Infra.LLM` 包成它，并在这里翻译错误
（[modules.md](modules.md) 的"依赖规则"）。

```go
// internal/modules/<m>/domain：模块自己的端口和错误。
type Writer interface {
	Write(ctx context.Context, facts Facts) (string, error)
}

var (
	ErrWriterUnavailable = errors.New("<m>: writer unavailable") // 可重试
	ErrWriterRejected    = errors.New("<m>: writer rejected")    // 重试也是同样的结果
)

// internal/app/adapters_<m>_llm.go：唯一同时看到 Infra.LLM 和模块配置的地方。
type <m>LLMWriter struct {
	client *llm.Client
	model  string
}

func (w <m>LLMWriter) Write(ctx context.Context, facts domain.Facts) (string, error) {
	resp, err := w.client.Chat(ctx, llm.Request{Model: w.model, Messages: []llm.Message{
		{Role: "system", Content: systemPrompt}, {Role: "user", Content: facts.Prompt()},
	}})
	switch {
	case err == nil:
		return resp.Text, nil
	case llm.Retryable(err):
		return "", fmt.Errorf("%w: %w", domain.ErrWriterUnavailable, err)
	default:
		return "", fmt.Errorf("%w: %w", domain.ErrWriterRejected, err)
	}
}

// internal/modules/<m>/jobs：任务里给调用单独设时限，留出写库的余量。
callCtx, cancel := context.WithTimeout(ctx, generateTimeout-persistMargin)
defer cancel()
text, err := w.writer.Write(callCtx, facts)
```

- 错误一律翻译成模块自己的错误，domain 只按它判断（重试、记进生成记录）；需要区分 `truncated` 这类类别时在适配器里按
  `httpclient.ErrorType(err)` 映射成模块的错误，不让 domain 认识 `llm` 的类别；
- `Infra.LLM` 为 nil 时由模块决定不启用该功能还是启动失败，判断写在适配器里；
- 本地开发和 CI 的替身属于使用它的模块（生成规则各不相同），开关是模块自己的配置（`<M>_` 前缀）。"替身与真实客户端不能
  同时启用"这类同时涉及 `Infra.LLM` 和模块配置的校验放在适配器里，模块不读 `LLM_*`；
- 模型名属于模块配置（不同功能可以用不同模型），由适配器传入。
