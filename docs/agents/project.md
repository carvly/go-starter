# 业务项目：创建、开发与修改 starter

事实来源：`starter-shared.txt`、`tools/starter/`、`scripts/starter-upgrade-entry.sh`、`project/`

## 开启新项目

1. 必须 clone 保留共同历史，从最新 starter tag 开始，不能用模板复制文件：
   ```bash
   git clone <starter> myshop && cd myshop && git checkout -B main <tag>
   git remote rename origin starter
   git remote add origin <项目仓库>
   git push -u origin main
   ```
   `git remote rename` 会把 `main` 的跟踪目标一起改成 starter，必须用 `push -u` 改回项目自己的 origin，
   否则之后的 `git push` 会把项目提交推进 starter 仓库；`git config branch.main.remote` 应输出 `origin`。
   Go module path 保持 `app.local`，避免全仓 import 冲突。
2. 按需执行 `make remove-modules M="user"` 或 `make remove-modules M="staff"`。工具自动带上
   依赖闭包、删除 spec/前端/迁移并写 `starter-removed.yaml`；已上线项目的表不会自动删除。
3. 项目身份只改 `README.md`（改写成项目自己的说明；starter 的使用说明在 starter 所有的 `docs/STARTER.md`）、
   `AGENTS.project.md`、`docs/PROJECT.md`、`docs/diagrams/`，以及两份 spec 的 `info.title`（`/docs` 页面顶部和导航显示的
   名字，starter 写的是 `go-starter API`、`go-starter Admin API`；spec 是共享文件，改这一行升级时照常三方合并）；项目自己的变更记录写在根目录
   `CHANGELOG.md`（项目所有，starter 不提供也不覆盖；starter 的发版说明是 `starter-changelog.md`）。
   项目规则不要写进 starter 的 `AGENTS.md` 或 `docs/ARCHITECTURE.md`。
4. 照 `configs/.env.example` 写 `.env`，只填保留模块的必需配置。执行 `make setup`、
   `go run ./cmd/api migrate up`；保留 staff 时执行 `api staff create -username <名字>`。
5. 保留 billing 时，按产品修改业务能力清单 `internal/app/capabilities_billing.go`（项目所有）：starter 预置了一份示例
   （几级会员和几条常用的资格条件，以文件本身为准），后台搭好就能建商品、试用和优惠；会员分几级（1 到 3 级）、叫什么、条件的口径照产品改，不需要的删掉。之后每加一个免费试用、优惠要用的资格条件，
   都在这里加一行，运营才能在后台选到它。功能按会员级别判断写在业务代码里（`Level`），billing 不认识功能。写法见文件注释和
   [billing.md](../../internal/modules/billing/docs/billing.md) 的"业务登记的名字"。项目币种用 `BILLING_CURRENCY` 配置（默认 `CNY`）。
6. 项目模块的 CI 配置放 `project/ci/env`，业务冒烟放 `project/ci/smoke.sh`，E2E 放
   `web/admin/e2e/project/`。最后跑 `make ci`、`make check-modules` 并提交项目起点。

## 开发业务模块

按“配置 → 已有扩展点 → 已有业务模块 → 新模块”的顺序选择。新模块在生成器适用时用生成器（适用范围见
[generator.md](generator.md) 的“什么时候用、什么时候不用”），否则按 [modules.md](modules.md) 手写；不能和 starter
模块重名。每个模块都应有独立的迁移、配置和 `module.yaml` 前端归属，能被干净删除。

- 用户数据按 `user_id` 存在业务模块，不建外键；经 `GetPublicProfiles` 读取公开资料，
  登记 `userM.AddDataCleaner(...)` 并提供每日清扫。后台要在"一个用户"的视角下展示本模块的数据时，给用户详情挂一个页签
  （`routes/_authed/users/$id/<m>.tsx`，`order` 50 起，登记到本模块的 `web_paths`），不另开按用户 ID 查看的页面，也不改 user 的文件
  （[admin.md](admin.md) 的"详情页的子页签"）。
- 必须登录的前台接口挂 `userM.Middleware()`；敏感操作（†）和只给会员的操作在 spec 的 `security` 写门槛（`recent_auth`、
  `member`），模块代码不加东西；登录可选的（只限 GET，没登录给通用内容、
  登录了给个性化内容）什么都不挂、handler 用 `OptionalUserSessionFrom`，见 [auth.md](auth.md) 的"给操作加鉴权"；后台操作写
  `x-permission`。
  前台路径放在模块自己的命名空间下，当前用户的资料写成 `/<模块>/x`，不放进 user 的 `/me/`（[http.md](http.md)）。
- 整个接口只给会员时，在 spec 的 `security` 写 `member`（不分级别）；按级别区分时，经组合根适配器读 billing 的
  `Level`，按自己的产品规则判断；会员级别和资格条件加进
  `internal/app/capabilities_billing.go`。starter 不做积分、不预留扩展点，项目自建时能用的事实（`Level`、级别变化事件）见
  [billing.md](../../internal/modules/billing/docs/billing.md) 的"业务模块怎么接入"里"需要积分的项目"一条。
- 跨模块同步调用经 `internal/app/adapters_*.go`；构造行推导不出的必需依赖写在可选的 `moduleRequires` 里（只在有这类依赖时写）。
- 模块配置在自己的包里定义 `Config` / `LoadConfig`，在组合根加一行；CI 配置写 `project/ci/env`。
- 集成测试传本模块 `Migrations`；业务链路放项目冒烟，项目文档更新 `docs/PROJECT.md`。

## 所有权

starter 仓库里的文件默认都归 starter，升级时取目标版本；只有 `starter-shared.txt` 列出的共享文件（每行按路径匹配，以 `/`
结尾的是目录前缀，其余按路径段）三方合并，项目可以改。派生文件（`*.gen.*`、`schema.d.ts`）、锁文件（`go.sum`、
`pnpm-lock.yaml`）和项目自己的 CI 工作流（业务项目新增的工作流命名为 `.github/workflows/project-*.yml`）也不按 starter
版本覆盖。项目自己新增的文件不在 starter 仓库里，升级不会碰它们；starter 新加的文件不用登记就归 starter。共享清单以目标
版本为准（`tools/starter/ownership_paths.go` 的 `starterOwnedPaths`）。

starter 新增一个文件时，只要问一句"业务项目会不会改它"：会改的（加依赖、加配置、加构建步骤、组合根里加行）写进
`starter-shared.txt`，否则什么都不用做。合并前的漂移检查会列出项目改过的 starter 文件，以及和目标版本新增的 starter 文件
同路径的项目文件，确认后才合并，不会静默覆盖。

项目身份文件（`README.md`、`AGENTS.project.md`、`docs/PROJECT.md`、`docs/diagrams/`）归项目所有，starter 仓库里也各有一份，
描述的是 starter 自己。它们在共享清单里，升级时三方合并（不取目标版本），所以两边的改动按内容来源分开：

- 描述 starter 模块的内容（模块清单和链路里的 starter 模块、架构图里的 starter 模块和它们之间的连线）先在 starter 改、
  提交、发版，业务项目经 `make starter-upgrade` 合并进来，急需时 `git cherry-pick` 那个提交；不在项目里另写一份，
  否则两边改同一段，升级时冲突，项目的说法也会和 starter 分叉；
- 项目模块的内容只写在项目里，不提交到 starter；
- 合并冲突时保留项目新增的内容，采纳 starter 对 starter 模块的修改。`docs/diagrams/` 是整张 SVG，按行合并不了：以项目
  版本为准，对照 starter 这次对图的改动，把 starter 模块的变化画进项目的图。

两份 spec 是共享文件，其中 starter 模块的 tag 下的操作、它们引用的 schema 和 tag 定义（含描述里的场景指南）归 starter
所有；starter 模块的子 tag 也归 starter，业务项目不给 starter 模块加子 tag，只给自己的模块分组（见 [http.md](http.md) 的"子 tag"）。业务场景写在业务模块自己的 tag 描述里，需要时链接到 starter 的场景，不改 starter tag 的描述。

## 需要改 starter 时

按“配置 → 扩展点 → 业务模块 → 向 starter 提改动 → 临时本地补丁”的顺序处理。
业务项目默认不改 starter 所有的文件（不在 `starter-shared.txt` 里的 starter 文件）。临时补丁必须同时向 starter 提改动，并在
`project/starter-patches.md` 记录文件、原因和上游 PR/issue；升级预检会列出这些漂移，合并后它们恢复为
starter 版本，仍需要的补丁在升级完成后重新应用。
只需某个修复时优先 `git cherry-pick`，后续正常升级会自然合并它。
