# 文件：直传、检查与发布

事实来源：`internal/modules/file/`、`internal/platform/objectstore/`、`internal/app/adapters_file_user.go`、`internal/app/adapters_user_file.go`、`web/admin/src/features/file/`

新增一个上传用途、改上传流程或清理、接新的对象存储服务商之前读这篇。

## 是什么

客户端把文件直传到对象存储，服务端不经手文件字节：只签发上传表单、事后检查、发布对象、拼公开地址。上传和业务使用分开：
file 只负责"把一个文件安全地放上去并发布"，不知道谁在用它；业务模块拿到 `file_id` 后在自己的接口、自己的表里写入。
file 不保存引用关系，也不按引用回收：被换掉的旧头像、上传了却没被用上的文件，保留到上传者注销；员工上传的文件永久保留。

上传者有两类：前台用户（`POST /v1/files/...`）和后台员工（`POST /admin/v1/files/...`，见下面的"员工上传"），流程和规则
相同。客户端的调用方式写在 `api/openapi.yaml` 和 `api/admin.yaml` 的 `file` tag 描述里，这里只写服务端的规则。

## 不变量

每条都有持久测试（`internal/modules/file/domain/service_test.go`，端到端在 `internal/modules/file/module_test.go`）：

1. **已发布的内容不可变，且与数据库一致**：`ready` 文件的正式对象就是确认时检查过的那一份，ETag 等于 `files.etag`；
   客户端之后无论怎样使用上传表单、怎样并发确认，都改变不了它；
2. **未经检查的内容不公开**：公开 Bucket 只有检查通过的正式对象，业务接口只解析 `ready` 文件的地址；
3. **上传与业务使用分开**：业务写 `file_id` 之前经只读端口校验，file 不参与业务写入；
4. **已注销用户的文件一定被删除**：即时清理加每日清扫。

## 流程

1. **申请**（`POST /v1/files/uploads`）：按用途校验上传者类型、MIME 白名单、`1 <= size <= MaxBytes`；同一事务建 `pending`
   行、计入 `file_upload_counters`（每人每 UTC 日次数与字节、全站字节预算，各是一条带条件的 upsert，超限整体回滚）。
   事务外生成表单：只能写私有 Bucket 的 `staging/<file_id>`，policy 锁死 key、大小（`content-length-range` 上下限相等）
   和 `success_action_status`，10 分钟过期。正式 key `<purpose>/<yyyy>/<mm>/<file_id><ext>` 在这一步就确定；
2. **确认**（`POST /v1/files/{id}/complete`，`domain.Service.Complete`）：
   1. 行锁内检查上传者、状态（`ready` 直接返回，`deleting/deleted` 视为不存在）、申请后 1 小时内、确认次数 < 10，然后
      次数加一并写 `last_attempt_at`。上限和登记在同一把锁里，并发绕不过去；
   2. **恢复优先**：正式对象已存在（只有检查通过的复制能建出它），直接用它自己的 HEAD 写库，不再看暂存内容；
   3. 检查暂存：HEAD 的大小、类型与声明一致，记下源 ETag；带 `If-Match` 读前 512 字节，`http.DetectContentType` 嗅探。
      不符时只有 `pending → deleting` 的条件更新成功才返回 `file_content_rejected`；
   4. 复制：`x-oss-copy-source-if-match` 锁定源 ETag，`x-oss-forbid-overwrite` 禁止覆盖正式 key，同时替换
      `Content-Type` 和 `Cache-Control`。源 ETag 不符返回 409 `file_content_changed`；目标已存在说明另一个请求先发布，
      HEAD 正式对象后写库；
   5. 条件更新 `pending → ready`，写入的 ETag、类型、大小一律是正式对象自己的（复制成功时取应答和本次检查值，恢复和
      冲突路径取正式对象的 HEAD）。
   对象存储的调用在登记后 1 分钟的截止时间内完成；
3. **业务使用**：业务接口在自己的事务之前经只读端口校验（归属、用途、`ready`），再在自己的事务里写 `file_id`，写入条件
   限定行仍可写（头像：`status = 'active'`），与注销串行。头像见 [user.md](../../user/docs/user.md) 的"头像"。

表单里也带 `x-oss-forbid-overwrite=true` 和 `x-oss-content-type`，只作纵深防御：客户端可以不带它们，正确性靠服务端复制
时的请求头和事后 HEAD。

## 用途

用途是"谁可以上传、传什么、传多大、公开还是私有"的唯一声明，由使用它的业务模块用**自己的类型**声明（模块之间不能
import），组合根翻译后登记，每个声明方一行：

```go
// internal/app/modules.go
fileM.AddPurposes("user", fileUserPurposes(userM)...)
userM.SetFiles(userFiles{fileM.Service})
```

- `Uploader` 是上传者类型：`file.OwnerUser`（前台用户）或 `file.OwnerStaff`（后台员工），各自只能用自己类型的用途；
- 名字以声明它的模块名加下划线开头（`user_avatar`），进正式 key 前缀和 `files.purpose`，发布后不能改名；
- MIME 只能取 `domain.Purposes` 允许的表（jpeg、png、webp、gif），可执行类型（SVG、HTML）登记不了；新增类型时同时确认
  `http.DetectContentType` 能识别它；
- 重复、前缀不符、类型不允许时 `AddPurposes` panic。

## 员工上传

后台的图片等业务内容（CMS 配图之类）由员工上传，接口是 `api/admin.yaml` 的 `createFileUpload`、`completeFileUpload`
（`internal/modules/file/adminapi/`），权限码 `file:upload`，和其它后台操作一样由后台 server 统一检查会话和权限。

- **用途**：业务模块声明 `Uploader: file.OwnerStaff` 的用途，决定类型、大小和公开与否。用途不带权限码：上传本身改不了
  内容，图片要经业务接口写进内容，那个接口有自己的权限码；多传的文件只占存储，由配额兜底；
- **配额**：和前台用户一样按上传者计数（`staff:<id>`），共用 `FILE_USER_DAILY_*` 和全站预算；
- **归属**：业务接口经只读端口校验时，`Owner` 是 `{staff, 员工 ID}`：只能写自己上传的文件；
- **保留**：员工上传的文件是业务内容，不随员工账号删除（注销清理和每日清扫只处理 `owner_kind = 'user'`），被换掉的旧图
  也不删除，存储会随内容更新一直增长。需要回收时做"按引用回收"（见"没有实现的"）；
- **前端**：`web/admin/src/features/file/image-field.tsx` 的 `ImageField` 在表单里上传图片，字段的值是 `file_id`，预览
  跟着字段的值走（表单重置后显示已保存的图片）；三步调用在 `upload.ts`。浏览器直传对象存储，所以后台页面的 CSP 要放行
  直传地址和公开域名：file 的 `AdminContentSources` 按配置算出这两个来源，组合根经 `adminContentSources` 加进后台
  server 的 CSP（`httpserver.AdminDeps.ContentSources`）；私有 Bucket 的 CORS 还要允许后台来源（见"部署"）。

删除 file 模块时 `userM.SetFiles(...)` 那一行随之删除：user 没有文件能力时，`PATCH /v1/me` 带 `avatar_file_id` 返回
`avatar_upload_unavailable`，已有的上传头像退回外链。

## 清理

| 任务 | 时机 | 做什么 |
|---|---|---|
| `file_cleanup` | 每小时（启动时先跑） | 只执行 SQL：申请超过 1 小时、且最近 1 小时没有确认登记的 `pending` 置为 `deleting`（每次至多 1000 行）；物理删除 `deleted` 超过 30 天的行、7 天前的上传计数；然后入队 `file_delete{after_id: ""}` |
| `file_delete` | 由上面入队 | 按主键游标取 `deleting` 且确认保护期已过的文件，每批 20 个；取满一批时**先**入队下一批，再逐个删正式 key 和暂存 key，置 `deleted` |
| `file_purge` | 注销时、每日清扫 | 一条 `UPDATE ... RETURNING` 把该用户至多 20 个 `pending/ready` 置为 `deleting`，标满时同一事务里续入下一批；本批里确认保护期已过的直接删对象，保护期内的留给 `file_delete` |
| `file_sweep` | 每日（启动时先跑） | 分批找出有未删除文件、但已注销或不存在的用户（经组合根用 user 的 `GetPublicProfiles` 查），入队 `file_purge`；检查 Bucket 版本控制 |

要点：

- **确认保护期**：最近一次确认登记后 1 小时内不删对象，让超时前已经发出的复制有余量在对象存储端完成。进入 `deleting`
  后业务立即读不到，不必等对象删除；
- **在途判断与状态迁移在同一条 SQL 里**：注销清理的在途判断取 `RETURNING` 的 `last_attempt_at`。先查后改时，确认可能夹在
  中间提交，清理删掉对象后在途的复制又建出正式对象，留下没有任务会删的公开孤儿。`file_delete` 选的行已经是
  `deleting`，不会再有确认登记，先读后删是安全的；
- **批次与超时**：调用对象存储删除的任务每个至多 20 个文件、顺序删除，最坏 20 × 2 次 × 10 秒（`httpclient.DefaultTimeout`）；
  worker 实现 `Timeout()` 返回 `jobs.DeleteTimeout`（10 分钟），关系由 `TestDeleteTimeout_CoversWorstCaseBatch` 检查；
- **失败**：单个文件删除失败只记 error 日志，不挡住同批其它文件和后续批次，任务最后报告失败条数；失败的行仍是
  `deleting`，游标已越过它，由下一小时从头开始的新链重试；
- `file_purge` **不用 river 唯一任务**：唯一状态必须包含 `running`，运行中的任务会挡住它自己续入的下一批。重复入队、
  并发执行都是幂等的；
- `ready` 文件的暂存对象不由应用删除，交给私有 Bucket 的 `staging/` 生命周期规则（1 天）；
- 只清理 `owner_kind = 'user'` 的文件：员工上传的文件属于业务内容，不随账号删除。

## 删除多久后读不到

文件进入 `deleting` 时业务接口立即解析不到。公开对象要等保护期过去、删除任务实际删掉源站对象后，才开始退出 CDN 和
浏览器缓存（正式对象带 `Cache-Control: public, max-age=86400`）。正常运行、删除成功时：

- 没有在途确认：约一个清理周期（1 小时）+ 1 天缓存；有在途确认：再加 1 小时保护期；
- 注销前已通过鉴权的在途请求在即时清理之后才建出或确认的文件，要等每日清扫：再加最多约 1 天。

这不是硬上限：worker 停机、队列积压、对象存储删除失败都会延长，每日清扫负责最终补偿。违规内容要紧急下架时，先确认源站
对象已删除，再刷新 CDN（刷新 API 未接入）；只刷新 CDN 而源站还在，会重新缓存同一内容。

## 配置

见 `configs/.env.example` 的 `FILE_*`，服务商二选一：阿里云 OSS（`ALIYUN_OSS_*`）或 S3 兼容服务（`S3_*`）。
`file.LoadConfig` 在两个都配、服务商只配一部分、公开 Bucket 与 `FILE_PUBLIC_BASE_URL` 没有成对配置、`S3_ENDPOINT` 不是
`scheme://host[:port]` 时启动失败。登记用途和带会话的页面要在组合根之后才知道，所以下面这些在 api 挂接口、worker 注册
任务时检查（`Module.checkStartup`），失败就启动失败：

- 登记了公开用途，却没有公开 Bucket 和公开域名；
- `FILE_PUBLIC_BASE_URL` 与前台网页（`CORS_ALLOW_ORIGINS`）或后台（`HTTP_ADMIN_ORIGIN`）同站：用户上传的内容和带会话的
  页面同站，就有 XSS、cookie 注入的风险；
- 任一已配置 Bucket 的版本控制是开启或暂停，或者查询失败；
- 服务商没有真的执行"目标已存在就不复制"（`domain.Service.CheckStorage`）：在私有 Bucket 写 `staging/probe-<id>-src`
  和 `-dst` 两个对象，把前者禁止覆盖地复制到后者上，必须报已存在，之后删掉（不复制到自身：有的服务商把它当作改元数据，
  不受禁止覆盖约束）。有的服务商接受条件头却静默覆盖（实测 MinIO 社区版如此），
  协议层看不出来，正式对象就不再不可变，只能实测。

没配服务商时不启动失败：上传接口返回 503 `file_storage_unavailable`，已有文件解析为"不存在"。

`file_sweep` 每天再跑一次这两项（版本控制和复制探测），结果是指标 `file_storage_precondition_ok`（1 通过，0 不通过或查询
失败），不通过时任务报错。它只能发现运维误改，改变不了其它进程的状态，也拦不住两次检查之间的变更，所以云账号侧要限制
能修改 Bucket 版本控制的人员和角色。

换服务商：`files.object_key` 不带服务商和 Bucket，新服务商的 Bucket 里要先有同 key 的对象（原样迁移，公开域名不变或
CDN 回源改到新 Bucket），再改配置重启；暂存区和 pending 的申请不用迁，过期后照常清理。

## 服务商

只支持同时具备以下能力的服务商：POST policy 表单直传（锁死 key、`content-length-range`）、带 `If-Match` 的 Range 读、
带源 ETag 条件且目标已存在就失败的服务端复制（复制时替换 `Content-Type`、`Cache-Control`）、查询版本控制状态。按官方
文档和实测逐家核对的结论：

| 服务商 | 结论 | 依据 |
|---|---|---|
| 阿里云 OSS | 支持（`ALIYUN_OSS_*`） | `x-oss-forbid-overwrite` 在从未开启版本控制的 Bucket 上生效 |
| AWS S3 | 支持（`S3_*`） | CopyObject 自 2025 年 10 月起支持目标 `If-None-Match: *`（已存在返回 412） |
| MinIO 社区版 | 不支持 | 官方最后一个版本 `RELEASE.2025-09-07` 和社区分支 SILO（`pgsty/silo`）`RELEASE.2026-12-07` 实测都在 CopyObject 上忽略 `If-None-Match`，直接覆盖目标；启动检查会拒绝 |
| Cloudflare R2 | 不支持 | 不支持 POST 表单上传，没有 GetBucketVersioning |
| 腾讯云 COS | 未核对通过 | 官方文档没有 SigV4 的 POST 表单；目标禁止覆盖只有原生头 `x-cos-forbid-overwrite`。要用需按下面的 `s3live` 实测 |

S3 的 412 不区分"源 ETag 不符"和"目标已存在"，`s3.Client.Copy` 收到 412 后 HEAD 一次目标来区分；两次请求之间目标被另一
个确认创建时同样报"已存在"，domain 据此按正式对象自己的值写库，结果一致。

## 部署

两家通用：

- **两个 Bucket 同账号同地域**（复制要求），都必须**从未开启过版本控制**：开启或暂停都会让禁止覆盖失效，删除也只加删除
  标记、旧版本仍在。开启后只能暂停、回不到未启用，所以开过版本控制的 Bucket 永远不能用，只能新建；
- **私有 Bucket**：私有读写；CORS 允许网页的来源（有员工上传时加上 `HTTP_ADMIN_ORIGIN`）、`POST` 方法；生命周期规则 `staging/` 前缀 1 天过期（也清掉删除失败
  遗留的探测对象）；
- **公开 Bucket**：公共读、关闭列举；绑定自定义域名或 CDN 并开 HTTPS，CDN 缓存遵循源站 `Cache-Control`；公开地址一律走
  `FILE_PUBLIC_BASE_URL`；
- **小程序**：私有 Bucket 的直传域名加进 uploadFile 合法域名，公开域名加进 downloadFile 合法域名。

阿里云 OSS：

- 新建的 Bucket 默认"阻止公共访问"，公开 Bucket 要显式关闭；默认域名访问部分类型会强制下载；
- **RAM 最小权限**：私有 Bucket 的 `oss:PutObject`（表单直传以签名者身份写入；复制写私有正式对象；启动探测）、
  `oss:GetObject`、`oss:DeleteObject`；公开 Bucket 的 `oss:PutObject`、`oss:GetObject`（确认时 HEAD 正式 key）、
  `oss:DeleteObject`；两个 Bucket 的 `oss:GetBucketVersioning`。不给 `ListObjects`（没有它时 HEAD 不存在的对象仍返回
  404，实测），不给其它 Bucket 管理权限（尤其是 `PutBucketVersioning`）；
- 公开 Bucket 的 ACL 保持私有，用 Bucket 策略只给匿名 `oss:GetObject`（`<bucket>/*`）：对象能匿名读，目录不能匿名列。

AWS S3：

- `S3_REGION` 是 Bucket 所在区域，`S3_ENDPOINT` 留空（`https://s3.<region>.amazonaws.com`，虚拟主机风格）；Bucket 名
  不要带点号，否则虚拟主机风格的 HTTPS 证书不匹配；
- 公开 Bucket 要关闭"阻止公共访问"并用 Bucket 策略给 `s3:GetObject` 公共读（或只给 CloudFront 的 OAC），Object
  Ownership 保持默认的"Bucket 拥有者强制"；
- **IAM 最小权限**：两个 Bucket 的 `s3:PutObject`（直传、复制、启动探测）、`s3:GetObject`（HEAD、读前缀、复制源）、
  `s3:DeleteObject`、`s3:GetBucketVersioning`，以及 `s3:ListBucket`：没有它时 HEAD 不存在的对象返回 403 而不是 404，
  确认第一步查正式 key 就会失败。不给 `s3:PutBucketVersioning` 和其它 Bucket 管理权限。

## 协议实现与测试

两个服务商都手写签名，不引入 SDK（理由见 ARCHITECTURE.md 的"技术选型"），都实现 `internal/platform/objectstore` 的
`Client`，file 只有一个适配器（`store`）：

- `aliyunoss`：V4 签名由 `signer_test.go` 里摘自官方 Go SDK v2 的用例固定；`aliyunosstest` 是假服务器，独立重算签名、
  校验 policy，实现源 ETag 条件、禁止覆盖和可设置的版本控制状态，file 的单元测试用它跑整条链路；
- `s3`：SigV4 由 `signer_test.go` 里摘自 AWS 文档的用例固定；集成测试（`make test-integration`）在 MinIO 容器
  （`s3test`，社区分支 SILO 的 `pgsty/silo`：官方镜像已不能公开拉取）上验证直传与 policy 拒绝、带条件的读、源 ETag 条件、删除、版本控制，以及 file 经 `S3_*` 的整条链路和
  启动检查拒绝 MinIO。412 后区分"已存在"和 200 里带错误用桩测；
- 真实服务测试不进 CI，发版前、服务商协议变更时、核对一家新的服务商时手动跑：
  `go test -tags osslive ./internal/platform/objectstore/aliyunoss/...`（`ALIYUN_OSS_TEST_*`）、
  `go test -tags s3live ./internal/platform/objectstore/s3/...`（`S3_TEST_*`，非 AWS 时加 `S3_TEST_ENDPOINT`、
  `S3_TEST_PATH_STYLE`），都指向一套从未开启过版本控制的测试 Bucket。覆盖直传与 policy 拒绝、源 ETag 条件、复制返回目标
  ETag、第二次复制被拒绝、启动探测。`s3live` 通过的服务商才能加进上面的表。

## 没有实现的

- 私有文件的下载地址（预签名 GET）、CDN 刷新、后台文件列表；
- 按引用自动回收（被换掉的旧头像、员工换下的旧图都永久保留）：要回收"没人用"的文件，需要业务模块在写入 `file_id` 时带截止时间条件，并用 `transaction_timeout` 给
  "写入到提交"设上限，否则会删掉即将被引用的文件。有存储成本压力时再做；
- 分片上传（PostObject 单文件上限 5 GB）、服务端代理上传、图片处理、内容安全审核。小程序"头像昵称填写"组件的检测只在
  客户端，不是服务端保证，需要时在服务端接微信的内容安全接口。
