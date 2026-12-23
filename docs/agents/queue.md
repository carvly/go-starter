# 队列：事件、消费者、定时任务

事实来源：`internal/platform/queue/`、`internal/modules/*/events/`、`internal/modules/*/jobs/`、`internal/app/worker.go`

发布或消费事件、新增定时任务之前读这篇。

## 选型

`riverqueue/river`（Postgres 上的任务队列）。入队和业务写入在同一个事务里提交，
语义上替代手写 outbox 表；重试（指数退避）、唯一性、定时任务都用 river 自带能力，
不另接 cron 库。river 的表由 river 自己的迁移器（`rivermigrate`）随 `api migrate up` 创建，见 [database.md](database.md) 的"选型"。

不在 river 之外另写 outbox 表或自己的轮询消费者：两套投递机制并存，重试和幂等要各自保证一遍。

river 不做逐任务的心跳续租：`Work` 的 ctx 在任务超时后取消（`internal/platform/queue/` 没有配置
`JobTimeout`，用 river 的默认值 1 分钟），返回的错误按重试处理。单个任务要在这个时间内做完，耗时更长的
拆成多个任务，或者在 worker 上实现 `Timeout()`。

## 事件契约

- 事件类型放在发布方模块的 `events/` 包（`internal/modules/user/events/user_deleted.go`），
  只有纯数据类型，只依赖标准库，其它模块可以直接 import。
- **`Kind()` 发布后不能改名**：队列里的存量任务按它找 worker，改名后这些任务永远没人
  消费。每个事件都要在消费它的 `jobs/` 测试里用字面量锁死 `Kind()`：
  `internal/modules/user/jobs/user_deleted_test.go` 锁死 `user_deleted`。`internal/app` 的测试只检查
  每个 Kind 都有 worker，不检查值。
- JSON 字段名同样是存量任务的格式：只能新增可选字段，不能改名或删除。
- **入站事件**是例外：多个发布方、唯一的消费方时，事件类型放在**消费方**的 `events/` 包
  （`internal/modules/billing/events/events.go` 的 `GrantRequested`，kind `billing_grant_requested`：业务模块请求给用户
  发放一段会员），发布方只依赖自己
  domain 的端口，由组合根适配器在发布方的事务里入队。做法和理由见 [modules.md](modules.md) 的"跨模块协作"。
  `Kind()` 同样由消费方 `jobs/` 的测试锁死（`internal/modules/billing/jobs/jobs_test.go`）。
- 日志关联字段和 trace 由 `internal/platform/queue` 的中间件统一处理，事件和 worker 都不用管：otelriver 在最外层，入队时
  把入队 span 的 `traceparent` 写进任务 metadata，执行时建这次执行的 span 并以 link 指向入队方；里面的执行中间件在 ctx
  里写入 `job_kind`、`job_id`、`attempt` 和 `link_trace_id`（入队时所在 trace 的 trace_id），任务返回的错误和 panic 也由它
  用这个 ctx 记录（见 [observability.md](observability.md) 的"每条日志都带的字段"和"tracing"）。事件不声明 trace 字段。

## 发布

- 在 domain 里定义 `Publisher` 端口，`Publish...` 必须在 `UnitOfWork.Run` 里调用；
- 实现用 `internal/platform/queue` 的 `Inserter.InsertTx`（与业务无关，只接收
  `river.JobArgs`），适配代码放在发布方模块的根包（`internal/modules/user/publisher.go`）。

## 消费

- 业务规则写在 domain 的 Service 方法里，用内存 fake 覆盖全部分支；`jobs/` 里的 `river.Worker` 只做参数转换并调用它
  （`internal/modules/billing/jobs/award_revoke.go` 的 `AwardRevokeWorker` 调 `RevokeAwardFromBatch`）。日志关联字段、
  失败和 panic 的记录由队列中间件统一处理，worker 不自己 recover：转成普通错误会让 river
  丢掉写进 `river_job.errors` 的堆栈，还会重复记录。
- **必须幂等**：至少一次投递下同一事件可能被处理多次。状态置位天然幂等，扣库存这类
  计数操作不是，要用去重表（`order_processed_events`，`INSERT ... ON CONFLICT DO NOTHING`）
  和业务写在同一个事务里。
- 业务规则用内存 fake 覆盖全部分支；涉及事务回滚和真实入队的性质由组合根在真实
  Postgres 上的集成测试验证。
- 一批记录需要分别加锁或发放时，不在一个 HTTP 请求的长事务里逐个处理：在同一事务里按记录逐个入队，每个任务只处理一条并幂等。
  例如兑换码批次作废用 `billing_award_revoke` 每次收回一个授予，批次统计按 `award_id` 认定已兑换，避免单码作废后进度分母倒退。
- **区分永久失败和临时故障**：永久失败要在同一事务里把业务状态收口并返回 nil；
  临时故障返回错误交给 river 重试。跨模块错误由组合根适配器翻译成消费方自己的 sentinel。
- 在消费模块的 `RegisterJobs` 里 `queue.AddWorker`，并把模块加进
  `internal/app/modules.go` 的 `jobRegistrars`。`internal/app` 的测试会检查每个
  `events` 包里的 `Kind()` 都有 worker。
- **一个事件牵动多个模块的写操作**（如 `user_deleted` 要各模块清理自己的数据）：
  发布方在 `events/` 里定义事件并在业务事务里入队；**worker 放在发布方的 `jobs/`
  包、经它的 `RegisterJobs` 注册**（删除演练要求 worker 随发布方模块一起消失），
  但它是编排角色——被调用的模块实现 `user.DataCleaner`，在全部模块构造完成后
  由组合根用一行 `userM.AddDataCleaner(memberM.UserDataCleaner())` 登记，不把编排塞进
  发布方的 domain。登记行不是构造依赖；业务模块的每日清扫经适配器调用 user 时才形成
  真实依赖。worker 逐个调用，任一失败整体重试，每个实现必须幂等。每个持有用户数据的
  模块还必须有每日清扫，补偿滚动部署和重试耗尽造成的遗漏。
- **一个事件有多个模块关心**时同样由发布方编排：river 一个 kind 只能注册一个 worker，各模块不能各自注册。
  billing 的 `billing_membership_changed`（`events.MembershipChanged`，会员级别变化）由 billing 的
  `jobs.MembershipChangedWorker` 消费，逐个调用组合根用 `billingM.AddMembershipListener(...)` 登记的监听方，任一失败整体重试；
  没有登记监听方时任务直接完成。

## 定时任务

定时任务由模块提供，`internal/app` 不写具体任务：

1. 模块实现 `PeriodicJobs() []queue.Periodic`，每项给出 `Schedule`（如
   `river.PeriodicInterval(time.Hour)`）和每次入队都相同的 `Args`，需要时再给 `Opts`
   （`*river.PeriodicJobOpts`，如 `RunOnStart: true` 让进程启动时先跑一次）。截止时间之类在
   `Work` 里按当前时间计算，不放进参数；
2. 在同一个模块的 `RegisterJobs` 里 `queue.AddWorker` 注册它的 worker；
3. 在 `internal/app/modules.go` 的 `periodicJobRegistrars` 里加一行 `m.<M>.PeriodicJobs`，
   模块也要在 `jobRegistrars` 里。

`internal/app` 的测试会检查模块提供的定时任务都已登记、每个都有 worker。多实例部署时
river 只在选出的 leader 上调度，不会重复入队。例子：

- `internal/modules/staff/module.go` 的 `PeriodicJobs()`：每天清理超过保留期的操作日志，
  worker 在 `internal/modules/staff/jobs/`；
- `internal/modules/user/module.go` 的 `PeriodicJobs()`：每小时清理过期的 `oauth_states`、
  `verification_codes`、`verification_counters` 和 `user_sessions`，worker 在 `internal/modules/user/jobs/cleanup.go`。

两者都设了 `RunOnStart`。

**批量处理的定时任务，单条失败不挡住其它条**：每条一个事务，失败的记一条带记录标识的错误日志后跳过，全部处理完再返回
一条只带失败条数的错误（交给 river 记录和重试）。不要遇到第一个失败就整体返回：出错的那条按排序下次还在最前面，后面的
永远轮不到；也不要用 `errors.Join` 把每条的错误再返回一遍，river 会把它们重复记进日志。每次取的条数有上限时，一直失败的
记录积到上限以上同样会挡住后面的，所以每轮都要报告失败条数，持续出现就要人工处理。例子是
`internal/modules/billing/domain/service.go` 的 `sweep`。

**处理外部输入的任务，重试用完时把结果落到可见的状态**：比如渠道通知，最后一次执行（`job.Attempt >= job.MaxAttempts`）
仍然失败时，把最后的错误记到业务表里给人工处理，不要只让 river 丢弃任务，否则这条输入停在"处理中"，谁也看不到。
`MaxAttempts` 显式设置，与业务里的等待时限有关时用测试把关系固定下来。例子是
`internal/modules/billing/jobs/jobs.go` 的 `ChannelNotificationWorker`。

**间隔每次 worker 重启都重新计时**：`river.PeriodicInterval` 从新 leader 启动时开始计时，不记得上一次执行的时间
（river 的 `NewPeriodicJob` 文档："without regard for the state of the last scheduler"）。发布会重启 worker，
发布比间隔更频繁时，没设 `RunOnStart` 的任务一次也跑不到，而且没有任何报错。所以间隔可能长于发布周期的任务（按天、
按周）必须设 `RunOnStart`，任务本身要能接受每次发布后多跑一次。

## 进程

worker 进程（`internal/app/worker.go`）运行两个组件：river 消费 client 和只有
`/healthz`、`/metrics` 的内部 server，由 `internal/kit/lifecycle` 统一启停。任一组件
异常退出，整个进程以非零退出码结束。收到 SIGTERM 时 river 先优雅停止，等正在执行的
任务最多 10 秒（`internal/platform/queue/client.go` 的 `SoftStopTimeout`），之后取消它们的
ctx；整个进程的关停上限是 20 秒（`internal/app/api.go` 的 `shutdownTimeout`），到期还没
停完就调用 `StopAndCancel`，再最多等 5 秒（`internal/platform/queue/component.go` 的
`hardStopTimeout`）。

## 发布顺序：worker 先于 api，回滚反过来

发布期间新旧版本并存。顺序是迁移 → worker → api；回滚是 api → worker（跳过迁移）：仍在线的新 api 入队的任务同样不能交给
旧 worker。裸机的 `deploy/baremetal/rollout.sh` 按这个顺序执行（见 [deploy-ci.md](deploy-ci.md) 的"裸机发布"）。

- 新 api 入队的任务必须由新 worker 处理。反过来，旧 worker 会忽略事件新增的字段、按旧逻辑把任务做完，
  新字段的效果静默丢失；不认识的新事件类型报 `UnknownJobKindError`，按退避重试到 worker 升级；
- 新 worker 处理旧 api 入队的任务时没有新字段：这正是"只能新增可选字段"的原因（见"事件契约"）；
- api 的入队 client 不注册 worker，river 入队时不校验任务类型，新 worker 先上线不影响旧 api 入队；
- worker 重启期间任务在库里排队，只延迟不丢；被中断的任务按重试再执行一次（见"进程"）。`kill -9` 或崩溃留下的
  `running` 任务要等 river 的 rescuer 在 1 小时后（`RescueStuckJobsAfter` 的默认值）救回。

## 删除模块后的存量任务

模块用 `queue.AddWorker` 注册 worker，`queue.Workers` 同时记下 kind：实际注册的 worker 是"本二进制能
处理哪些任务"的唯一来源，没有另一份需要手工同步的清单。worker 启动时用它找出没有 worker 的非终态任务并
打 Warn。所有实例都换成新版本后，执行 `api queue cancel-orphans`：它和 worker 进程一样构造模块、注册
worker（需要完整配置，部署环境里本来就有），取消所有 `finalized_at IS NULL` 且当前二进制没有 worker 的
任务（包括崩溃旧实例留下的 `running`），并按 kind 输出取消数量。终态任务不受影响。

## 外部消息队列

只有出现独立部署、需要订阅这里事件的其它服务时，才引入外部 MQ（默认推荐 NATS
JetStream）。做法是新增一个 river worker 作为 relay，把事件转发出去；relay 自己也
必须幂等。不预先接入。
