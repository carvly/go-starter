# 已知的摩擦

还没解决的摩擦：AI 做事时遇到、但没能在当次改动里修掉的问题。遇到环境、工具或检查的问题时
先看这里，不是每个任务都要读。怎么记、什么时候删见 [workflow.md](workflow.md) 的“任务后的
摩擦回顾”。

每条写：发现日期、信号（见 workflow.md 的信号表）、影响（会让人或 AI 在哪一步出错）、建议的
反哺去向（文档、检查、报错文字、脚本）。解决后删掉条目，解决的结果留在文档和检查里，不在这里
留记录。条目超过三个月还没处理的，重新判断：要么定下反哺去向，要么写明为什么接受它。

## 条目

- **cursor 分页的代码有四份，limit 兜底不一致**（2026-11-28，信号：文档和代码对不上）。billing 的订单、用量和 user 的
  身份、会话各自写了一遍"解析 cursor → 多取一行 → 生成下一页 cursor"；`database.md` 要求 Repository 里再兜底一次 limit，
  billing 两处已补（`internal/modules/billing/postgres/tx.go` 的 `pageLimit`），user 的两处还没有，limit 为 0 时会越界 panic。
  影响：新增 cursor 分页时照着抄，兜底又会漏。建议的反哺去向：在 `internal/platform/postgres/pagination.go` 提供一个
  cursor 分页的通用函数（含 limit 兜底），四处改用它，同时改 `database.md` 的写法；涉及 user 模块，单独做一次改动。

- **多个项目共用观测后端时 `service_name` 相同**（2026-11-23，信号：文档和代码对不上的潜在风险）。`process.New` 的服务名固定是
  `api`/`worker`，tracing 有意不读 `OTEL_SERVICE_NAME`/`OTEL_RESOURCE_ATTRIBUTES`。裸机的同机多项目靠 Alloy 给指标和日志加
  `project` 标签、`INSTANCE_ID` 带项目名区分，但 trace 的资源属性里没有项目维度，Tempo 里不同项目的 api 会混在同一个
  service 下。影响：多项目共用 Tempo 时按服务筛 trace 会看到别的项目。建议的反哺去向：给进程身份加一个可配置的项目名
  （进日志字段、`service_info` 标签和 trace 资源属性），属于可观测性的设计改动，需要单独决定。
- **后台 spec 的请求体不能有数组对象和嵌套对象**（2026-11-28，信号：规范没找到 / 流程互相矛盾）。`tools/gen/meta` 只为
  字符串、整数、金额、枚举、日期、布尔和标量数组生成表单规则，请求体里出现 `type: array` 的对象元素或嵌套的 `object`
  时报"表单校验不支持"。billing 的商品（`grants`）、上架项（价格、可见范围）都是这种形状，所以它们的后台接口还没写。
  影响：带结构化配置的后台资源写不进 `api/admin.yaml`，要么把结构压成字符串（破坏契约），要么推迟。建议的反哺去向：
  给 `tools/gen/meta` 和 `web/admin/src/components/form` 补数组对象、嵌套对象的表单规则与组件，同时补 meta 的测试。
- **`tools/starter` 的升级集成测试耗时随模块数增长**（2026-11-29，信号：违规发现得晚）。每个走完整升级的测试都会
  进入校验阶段，在仓库副本上跑 `go test ./...`，再对每个模块做一次删除演练（各自 vet、全量测试、后台前端类型检查），
  耗时约为"（1 + 模块数）× 全量测试"，五次完整升级还要再乘上。加入 billing 后 CI 里从 426 秒涨到超过 Go 默认的 10
  分钟，推送后才发现。现在把集成测试的超时调到 25 分钟（`.github/workflows/ci.yml` 与
  `scripts/test-integration.sh` 一致）。影响：每加一个模块还会再慢一截，超时要跟着调。建议的反哺去向（要决定取舍）：
  一是测试给升级工具传一个只做 `go build ./...` 的校验方式，状态机的测试不必每次重复全量测试和删除演练，完整校验留给
  一个测试；二是校验阶段的删除演练只编译、不跑全量测试，CI 的 `modules.yml` 已经跑完整的删除演练。
- **入库文本引用本地提案的分期、章节编号没有检查**（2026-11-29，信号：违规发现得晚 / 用户纠正了结果）。workflow.md
  的"文档"一节要求入库的文本不用编号提及提案，但 `scripts/check-docs.sh` 只拦链接和路径指向 `docs/proposals/`，拦不住
  "P1a""P2""§6.6"这类写法；billing 的代码注释、`api/openapi.yaml` 的接口说明和 `starter-changelog.md` 都漏进过，到
  review 才发现。影响：读者看不懂这些编号，changelog 还会被升级工具原样打印给业务项目。建议的反哺去向：
  `scripts/check-docs.sh` 对代码注释、spec 和 Markdown 加一条检查，拦"P1a/P2…""§数字""修订 数字"，并在
  `tools/internal/scripttest/check_docs_test.go` 补用例；改检查脚本属于规则变更，按 workflow.md 的"规则变更的标记"处理。
