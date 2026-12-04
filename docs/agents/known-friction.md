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
- **入库文本引用本地提案的分期、章节编号没有检查**（2026-11-29，信号：违规发现得晚 / 用户纠正了结果）。workflow.md
  的"文档"一节要求入库的文本不用编号提及提案，但 `scripts/check-docs.sh` 只拦链接和路径指向 `docs/proposals/`，拦不住
  "P1a""P2""§6.6"这类写法；billing 的代码注释、`api/openapi.yaml` 的接口说明和 `starter-changelog.md` 都漏进过，到
  review 才发现。影响：读者看不懂这些编号，changelog 还会被升级工具原样打印给业务项目。建议的反哺去向：
  `scripts/check-docs.sh` 对代码注释、spec 和 Markdown 加一条检查，拦"P1a/P2…""§数字""修订 数字"，并在
  `tools/internal/scripttest/check_docs_test.go` 补用例；改检查脚本属于规则变更，按 workflow.md 的"规则变更的标记"处理。
- **`specmap` 不处理块标量的显式缩进指示符**（2026-12-03，信号：读代码时发现的潜在缺陷）。`tools/internal/specmap` 按第一个
  非空行的缩进判断块标量（`|`、`>`）的内容范围；写成 `|2` 这类显式缩进、且第一行比指示的缩进更深时，后面缩进较浅的内容行
  会被当作块标量之外，其中以 `#` 开头的行又会被当成注释，生成器插入位置和删除模块的范围随之错位。两份 spec 目前没有这种
  写法。影响：将来有人写 `|2` 时，生成器或删除模块的结果错位，到 diff 里才发现。建议的反哺去向：`specmap` 解析块标量头部
  的缩进指示符，`tools/internal/specmap/specmap_test.go` 补用例；或在 `http.md` 写明 spec 里不用显式缩进指示符。
- **colima 下 `make test-integration` 起不来 ryuk**（2026-12-04，信号：环境问题导致检查跑不起来）。`scripts/test-integration.sh`
  把 colima 的 docker context 地址（`~/.colima/default/docker.sock`）设成 `DOCKER_HOST`，testcontainers 再把这个宿主机路径
  挂进 ryuk 容器，colima 虚拟机里没有这个路径，所有用 `pgtest` 的包都报 `mkdir ... docker.sock: operation not supported`。
  手动设置环境变量 TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE（值为 /var/run/docker.sock）就能跑。影响：在 colima 上跑集成测试的人或 AI 会以为
  改动把测试弄坏了。建议的反哺去向：脚本识别 colima 的 context 时自动设置这个变量，`database.md` 的容器引擎说明补一句。
- **colima 下 `TestGateway` 读不到挂载的配置**（2026-12-04，信号：环境问题导致检查失败）。`deploy/baremetal/gatewaytest`
  把宿主机临时目录 bind mount 进 openresty 容器，colima 默认只共享 home 目录，`/var/folders/...` 下的文件在容器里看不到，
  报 `cp: can't stat '/gw/http.conf'`。影响：colima 上 `make test-integration` 必然有这一个失败，容易和真正的回归混在一起。
  建议的反哺去向：测试把配置放进 home 下的临时目录或改用 `Files` 拷贝进容器，而不是 bind mount。
