# 后台前端：web/admin

事实来源：`web/admin/`、`api/admin.yaml`、`internal/platform/httpserver/admin.go`、`internal/app/admin_ui.go`、`internal/app/admin_spec.go`、`internal/platform/apispec/admin.go`

改 `web/admin/` 或 `api/admin.yaml` 之前读这篇。后台接口、会话和权限见 [http.md](http.md) 的
“后台接入面”和 [staff.md](../../internal/modules/staff/docs/staff.md)。

## 工具链

`web/admin/` 是独立的 pnpm 项目（仓库根目录没有 `package.json`），工具链：Node 24、pnpm（`packageManager` 固定版本，`pnpm-workspace.yaml` 里
`minimumReleaseAge: 1440`、`allowBuilds` 白名单）、TypeScript 7、Vite 8、React 19、
Tailwind CSS 4、shadcn/ui 的 Base UI 风格（`components.json` 的 `style` 为 `base-vega`）、
TanStack Router / Query / Table（v9）/ Form、zod、openapi-fetch，检查用 oxlint、oxfmt、knip，
测试用 vitest + happy-dom 和 Playwright。

```bash
cd web/admin
pnpm install
pnpm dev            # 开发服务器，/admin/v1 代理到 ADMIN_SERVER（默认 http://127.0.0.1:8081）
pnpm gen:api        # 改了 api/admin.yaml 之后重新生成 src/api/schema.d.ts（meta.gen.ts 由仓库根目录的 make generate 生成）
pnpm format         # 格式化用 oxfmt（按 .oxfmtrc.json 跳过 components/ui、生成文件等），不用 prettier 等别的格式化工具
pnpm typecheck && pnpm lint && pnpm format:check && pnpm test && pnpm check:unused && pnpm ui:check
pnpm build          # 输出到 dist/，重新编译 api 后由后台 server 托管；先跑 vite（顺带重新生成路由树）再做类型检查
pnpm e2e            # 端到端测试，见下文“测试”
```

## API 客户端

- `pnpm gen:api`（`web/admin/scripts/gen-api.ts`）用 openapi-typescript 从 `api/admin.yaml`
  生成 `src/api/schema.d.ts`，只有类型，提交入库；请求用 openapi-fetch（`src/api/client.ts`），
  query hooks 手写。只生成类型而不是每个接口一个请求函数：运行时只有 openapi-fetch 一个很小的库，
  不随接口数量增长，spec 的改动也不会带来成片的生成代码 diff。数组查询参数按逗号分隔序列化（`?status=pending,failed`），和 `admin.yaml`
  里的 `explode: false` 一致；spec 里的数组查询参数都要这样写。
- 后台可能部署在明文 HTTP 上，只在安全上下文（HTTPS、localhost）里有的浏览器接口一律经 `src/lib/` 的封装用，`.oxlintrc.json`
  的 `no-restricted-properties` 在别处禁用它们：幂等键用 `newIdempotencyKey()`（`src/lib/idempotency.ts`，不用
  `crypto.randomUUID`），复制用 `copyText()`（`src/lib/clipboard.ts`，不用 `navigator.clipboard`，明文 HTTP 下退回
  `execCommand`）。以后用到新的这类接口，同样先加封装和禁用规则。
- 带 `Idempotency-Key` 的提交在打开表单时用 `newIdempotencyKey()` 生成一次，同一次打开里重试保留它。
- openapi-typescript 依赖 TypeScript 5 的编译器 API，在 TS 7 下跑不起来，所以生成脚本用
  `pnpm dlx --package=openapi-typescript@<版本> --package=typescript@5.x` 单独运行，项目本身
  仍用 TS 7。两个版本号写在 `gen-api.ts` 顶部，升级时一起改。

## 字段文案与校验（meta.gen.ts）

`src/api/meta.gen.ts` 由 `tools/gen/meta` 从 `api/admin.yaml` 生成（`make generate`，指令在
`api/embed.go`），提交入库，不手改。`go test ./tools/gen/...`（含在 `go test ./...` 里）检查它和
spec 一致，并检查 spec 符合下面依赖的约定（见 [http.md](http.md) 的"后台接入面"）。改字段的
文案、约束、枚举文案只改 spec，页面不用跟着改。

导出名是 lowerCamel：`<schema>` 和 `<operationId>` 的首字母小写再接 `Meta`，如 `userMeta`、
`orderStatusMeta`、`listUsersMeta`。

| 导出 | 来自 | 用法 |
|---|---|---|
| `<schema>Meta.fields.<字段>` | 每个 schema 的属性：`title`，`min` / `max`（字符数或数值），枚举的 `labels` | 表单的 `label`、表头、详情页的标签、徽标和筛选项的文案、说明文字里的数字（如"至少 12 个字符"） |
| `<枚举 schema>Meta.values` / `.labels` | 独立定义的枚举（如 `OrderStatus`）的取值和 `x-enum-labels` | `EnumFilter` 的选项、`EnumCell` 的文案 |
| `<请求体 schema>Meta.form` | 作为请求体的 schema 的约束 | 表单的 zod schema：`validators.onSubmit` 直接用，`parse` 的结果就是请求体 |
| `<operationId>Meta.search` / `.pageSize` | 带查询参数的 GET 操作 | 路由的 `validateSearch`；`pageSize` 是 `size` 参数的默认值，查询和 `PagePager` 都用它 |

- 表单的 key 就是请求体的字段名（如金额字段叫 `price_cents`，表单里的值是按元填的字符串，`parse`
  后是分）。spec 表达不了的规则在 feature 里补：对 `form` 用 `.extend()`（如用户名的格式）或
  `.refine()`（如增减量不能为 0、两次输入的新密码一致），不改生成的文件。
- `search` 里每页条数和 cursor 不进 URL；时间范围（`date-time` 的查询参数）在 URL 里是日期，
  请求前用 `dayRange` 换算。
- 请求体支持标量、标量数组、嵌套对象和对象数组。标量数组的元素复用对应标量规则：元素必填，整个数组仍可按
  spec 设为可选；对象递归生成 `z.object`，对象数组生成 `z.array(z.object(...))` 并保留 `minItems` / `maxItems`。
  表单用 `<f.ArrayField>` 增删和上下移动行，子字段名写成 `<数组字段>[0].<子字段>`；
  `format: uuid` 和 `format: currency` 分别用 `uuidInput`、`currencyInput`。不用 `oneOf` / `discriminator` 或 map
  表达后台表单；遇到其它不支持的写法时生成器报错，在 `tools/gen/meta` 补规则和测试，以及
  `src/lib/field-schemas.ts`、`src/lib/search.ts` 里的零件。

## 本地开发

1. 起后端，打开后台 server：`HTTP_ADMIN_ADDR=127.0.0.1:8081`、
   `HTTP_ADMIN_ORIGIN=http://localhost:5173`。前台登录的 `HTTP_PUBLIC_BASE_URL`（如
   `http://localhost:8080`）是必需项，缺了 api 起不来；`WECHAT_*` 只开发后台时不用配
   （变量见 `configs/.env.example`，compose 里已经给了默认值）。首个管理员用
   `api staff create -username root` 创建；
2. `cd web/admin && pnpm dev`，浏览器打开 `http://localhost:5173`。用 `localhost` 而不是
   `127.0.0.1`：写请求的 `Origin` 必须等于 `HTTP_ADMIN_ORIGIN`。

浏览器只访问 Vite，`/admin/v1` 由 Vite 代理到后台 server，同源，不需要 CORS；代理原样转发
`Set-Cookie`。会话 cookie 是 `__Host-admin_session`（后台 origin 是非本机的明文 HTTP 时是 `admin_session`，见
[deploy-ci.md](deploy-ci.md) 的"配置"），`__Host-` 前缀要求 `Secure`，各浏览器
在 `http://localhost` 上的表现（Playwright 1.64 实测，2026-11-08）：

| 浏览器 | 结果 |
|---|---|
| Chromium | 接受，后续请求带上 cookie；`document.cookie` 读不到（HttpOnly） |
| Firefox | 同上 |
| WebKit（Safari 的内核） | **不接受**：登录返回 200，但 cookie 没有保存，下一个请求 401 |

所以本地开发用 Chrome 或 Firefox。Safari 只在 HTTPS 下能用（生产环境本来就是 HTTPS）；
需要在本地用 Safari 调试时，给 Vite 配 HTTPS 证书，并把 `HTTP_ADMIN_ORIGIN` 改成
`https://localhost:5173`。

## 目录

```
web/admin/src/
  routes/          TanStack Router 文件路由，只做路由声明；_authed.tsx 是需要登录的布局
  features/<功能>/  页面、zod schema、query hooks，一个功能一个目录（auth 是员工登录，其余如 staff、roles、
                   audit-log、users、billing、file）
  components/      公共组件，按字段类型（generator.md 的"字段类型矩阵"）各提供表单字段、单元格、筛选控件：
                   form/（表单入口和字段）、data-table/（服务端分页表格、cells.tsx 单元格）、
                   filters/（筛选控件）、overlay/（表单容器、详情列表）、layout/（布局、
                   侧边栏）、confirm-button.tsx（危险操作的确认框）、date-range-picker.tsx
  components/ui/   shadcn CLI 生成，不手改
  hooks/           shadcn CLI 生成，不手改
  lib/             与界面无关的逻辑：权限判断、错误映射、日期换算、金额换算、表单字段的 zod
                   schema、URL search 的校验、User-Agent 展示
  api/             schema.d.ts、meta.gen.ts（生成）、client.ts、errors.ts
```

`src/features/**` 和 `src/routes/**` 不能直接 import `@base-ui/react`、`@tanstack/react-table`、
`@tanstack/react-form`、`react-day-picker`，只能经 `src/components/` 使用（oxlint 的
`no-restricted-imports`），外观和行为才统一。页面不设最大宽度，随侧边栏展开、收起占满内容区；内容区（`SidebarInset`）带 `min-w-0`，
比内容区宽的表格在表格自己的容器里横向滚动，不把整页撑宽。

## Feature 与状态边界

- 业务代码按 `web/admin/src/features/<feature>/` 和对应路由组织，页面、查询、表单和测试随 Feature 内聚；
- Feature 之间不深入对方内部目录引用组件、Hooks 或状态。Feature 确实需要对外提供能力时才建公开出口
  `features/<名字>/index.ts`（如 `features/roles/index.ts`、`features/staff/index.ts`），其它 Feature 只能
  `import ... from "@/features/<名字>"`；没有外部使用者的 Feature 不建。`routes/` 是页面组合点，可以引用
  Feature 的页面和路由所需查询，不属于跨 Feature 的业务复用；
- 当前员工、权限码、登出是后台外壳的会话契约，放在 `src/lib/session.ts`，布局、路由守卫和各 Feature
  都从这里读；
- 跨 Feature 复用先判断是否具有稳定的通用语义。“出现三次”是检查重复的信号，不是机械门槛；
  `components/`、`lib/` 等通用目录不得反向 import `features/`；
- 基础 UI 组件只负责展示和交互事件，不直接发起业务 API 请求或读取业务全局状态。Feature 组件可以承担
  页面组合和少量局部交互，不为了形式把所有逻辑都抽成 Hook；
- 数据查询、缓存失效和复杂异步流程集中在 Feature 的查询模块或 Custom Hooks 中。表单校验和局部状态靠近
  使用位置，只有真实复用或复杂度需要时才提取；不按机械行数制造细碎组件；
- 服务端状态由 TanStack Query 管理，URL 表达可导航、可分享的界面状态，局部状态就近使用 `useState`，
  只有跨路由、跨页面且确属客户端会话的状态才考虑全局 Store；
- TypeScript 类型从 OpenAPI 生成，不手工维护重复 DTO。不用 `any` 绕过检查，外部输入优先用 `unknown`
  加运行时校验，类型断言必须能说明依据；
- 兼容性按操作语义判断，不是新增字段一律可选：请求新增必需字段通常破坏兼容；响应新增字段要考虑
  客户端处理；删除、重命名、改变含义、收紧校验、修改权限和错误码都要显式评估。

两条依赖方向由 oxlint 的 `no-restricted-imports` 检查（`.oxlintrc.json`）：`src/features/**` 不能引用
`@/features/*/*`（只能经公开出口），`src/components/**`、`src/lib/**` 不能引用 `@/features`。

## 页面、权限与菜单

数据库里没有菜单和权限定义：权限码只有 `admin.yaml` 的 `x-permission` 一个来源，菜单写在前端路由里，
都随代码发布、可以 review，不会出现数据库配置和代码不一致；角色只存权限码字符串。

- 页面路由用 `page({ permission, nav })`（`src/lib/guard.ts`，后台外壳所有）生成 `staticData` 和
  `beforeLoad`：权限只写一处，路由守卫和侧边栏都从这里取。`permission` 取值同
  `x-permission`：不写或 `authenticated` 登录即可，`superadmin` 只有超级管理员，其余是权限码。
- 侧边栏从路由树收集带 `nav` 的路由，按当前员工的权限过滤、按 `group` / `order` 排列（分组的
  先后固定为常用、业务、系统，见 `permissions.ts` 的 `groupOrder`）
  （`src/lib/permissions.ts` 的 `visibleNav`）。新增页面只在路由上写 `nav`，不改共享的菜单数据。
  可选的 `section` 把同组页面收进二级折叠目录，目录按其中第一项的 `order` 排列；当前页面所在目录默认展开，
  手动折叠状态在页面跳转后保留；侧边栏收起成图标栏时，点击目录图标会先展开侧边栏和该目录。
  首页仍展示全部有权限的页面入口。
- 当前员工和权限码只来自 `meQuery`、`permissionsQuery`（`src/lib/session.ts`，后台外壳的会话契约），不用
  全局状态库。登录时清空全部缓存，换身份不会看到上一个人的数据。
- 员工和角色之间的引导：员工列表的"角色"列和顶部提示标出没有角色的启用员工（`needsRole`，
  接口的员工列表带 `role_ids`）和没勾选权限的角色；新建普通员工后，临时密码对话框引导去分配
  角色（还没有角色时去新建）；员工详情、角色页标出"未分配角色""未设置权限"；首页列出当前员工
  能进入的页面（和侧边栏同一份数据，`useVisibleNav`），一个都没有时说明原因、让他联系超级
  管理员。流程说明只写在 `src/features/roles/role-guide.tsx`，各处共用。
- 页面里的按钮按权限显隐用 `useCan(权限码)`（`src/lib/session.ts`），规则同路由守卫。页面内容里指向别的页面的链接用
  `GuardedLink`（`src/components/guarded-link.tsx`，参数与 `Link` 相同、有类型检查）：员工进不去目标页时只显示文字、去掉
  链接样式。能否进入按目标路由和每一层父路由声明的权限判断（`useCanVisit`、`permissions.ts` 的 `canVisit`），调用方不写
  权限码。

### 详情页的子页签

一个对象的详情页可以让别的模块挂上自己的内容，例如用户详情（`/users/$id`）挂 billing 的「会员」。宿主不认识挂靠的模块：

- 宿主的详情路由是布局（`routes/_authed/users/$id.tsx`）：头部、`<RouteTabs parent={Route.id} params={...} />`、`<Outlet />`；
  头部数据由布局的 loader 预加载，各页签共用。宿主自己的内容是 index 子路由（`$id/index.tsx`），详情页地址不变；
- 每个页签是宿主路由下的一个子路由文件（`routes/_authed/users/$id/billing.tsx`），写法与普通页面相同：
  `page({ permission, tab: { title, order } })` 加自己的 `loader`、`validateSearch`、`component`；页签不重复宿主的头部。
  组件里用 `useSuspenseQuery` 读的数据都要由 `loader` 预加载，否则首次切到页签时整块内容先挂起变空；页签里分页的列表
  和列表页一样用 `useQuery`（查询带 `placeholderData: keepPreviousData`）加加载状态，各自的页码都写进 `validateSearch`
  （例如 billing 的 `routes/_authed/users/$id/billing.tsx`）；
  `RouteTabs` 收集 `parent` 下带 `tab` 的子路由（`permissions.ts` 的 `visibleTabs`），按 `canVisit` 过滤，按 `order` 再按
  标题排序，只有一个页签时不显示页签栏。守卫逐层生效：进页签要同时满足布局和页签的权限；
- `order` 由宿主约定，写在宿主模块的文档里（用户详情见 `internal/modules/user/docs/user.md`）；
- 页签文件登记在提供它的模块的 `module.yaml`（`web_paths` 写具体文件），宿主也只登记自己的文件，不登记整个目录。
  删除宿主时挂在它下面的模块一起删除（依赖从路由树推导），没登记的页签会让删除计划报错——见 [modules.md](modules.md)
  的"前端文件的归属"。
- 前端的权限判断只决定显示什么，真正的拦截在后端。

## 错误处理

请求经 `call()`（`src/api/errors.ts`）把错误转成 `ApiError { status, code }`。`main.tsx` 的
QueryCache / MutationCache 统一处理（`src/lib/server-error.ts`）：会话失效跳登录页（带回跳
地址）、`password_change_required` 跳改密页、读数据 403 跳无权限页，其余弹提示。错误码到中文
提示的映射在 `server-error.ts` 的 `messages`，没有列出的用后端的 message，5xx 不透出细节。
自己在表单里显示错误的 mutation 设 `meta.handlesErrors`：`true` 跳过全部统一处理（登录、改密，
连会话失效跳登录也由表单自己处理）；错误码数组只跳过列出的码（如调库存的 `insufficient_stock`），
其余照常统一处理。

## 表单

表单只用 `src/components/form` 的 `useAppForm` 和字段组件（`<form.AppField>` 里的 `f.XxxField`，
`<form.AppForm>` 里的 `form.SubmitButton`）。字段组件按类型一种一个：

| 类型 | 字段组件 | 表单里的值 | zod |
|---|---|---|---|
| 短文本 / 长文本 | `TextField`（`PasswordField`）/ `TextareaField` | 字符串 | `textInput({ title, required, min, max })` |
| 整数 | `NumberField` | 字符串 | `intInput({ title, required, min, max })` |
| 金额 | `MoneyField`（按币种的主单位输入，人民币是元；`currency` 决定后面显示的单位） | 字符串 | `moneyInput({ title, required, min, max, currency })`，换成最小货币单位 |
| 开关 | `SwitchField` | 布尔 | `z.boolean()` |
| 枚举 | `SelectField`（`options`，用 `src/lib/enum-options.ts` 的 `enumOptions(<枚举>Meta)`；非必填的加 `clearable`，可以清回未选择） | 字符串，空表示没选 | `enumInput(values, { title, required })` |
| 日期 | `DateField` | `yyyy-mm-dd` | `dateInput({ title, required })` |
| 时长 | `PeriodField`（填数字、选天 / 周 / 个月 / 年；已存的组合写法如 `P1Y6M` 原样显示为文本框） | `P1M` 这样的 ISO 8601 时长，清空为空串 | `textInput`，格式由服务端校验；显示用 `src/lib/period.ts` 的 `formatPeriod` |
| 多个短文本 | `TagsField`（`suggestions` 给常用值，回车加入自定义值，`normalize` 规范化） | 字符串数组，空表示不限；`<form.AppField mode="array">` | 标量数组 |
| 从固定项里多选 | `ChecklistField`（`options` 带名称和说明，不能输入列表外的值；`empty` 是没有可选项时的提示；已选但不在列表里的值仍列出，可以取消；名称短、没有说明时加 `inline` 排成一行） | 字符串数组，空表示不限；`<form.AppField mode="array">` | 标量数组 |
| 选服务端的对象（如商品） | `PickerField`（`useSource` 是一个 hook：按搜索框的关键字返回结果，把已选的 ID 换成名称；同一字段一直传同一个，如 billing 的 `useCardProductSource`；`multiple` 时多选） | 单选是字符串（ID），多选是字符串数组 | `textInput` / 标量数组 |
| 时间点 | `DateTimeField`（浏览器时区选日期和时分） | RFC 3339 | `dateTimeInput({ title, required })` |
| 图片 | `ImageField`（`src/features/file/image-field.tsx`，属于 file 模块、随它删除，所以不在 `f.Xxx` 里，在 `<form.AppField>` 里直接写 `<ImageField purpose="…" url={已有图片地址} />`；选中即上传，失败原因显示在字段下面，见 [file.md](../../internal/modules/file/docs/file.md) 的"员工上传"） | 字符串（`file_id`），空表示没有图片 | `textInput` |

这些 zod 规则在 `src/lib/field-schemas.ts`（`required: true` 时输出类型不含 `undefined`）：输入框里的内容原样存成字符串，
提交时才校验和转换，所以能提示"库存要填整数"，金额也不经过浮点数；提示文字按字段的 `title` 和
约束生成，统一写在这里。表单的 zod schema 用 `meta.gen.ts` 的 `<请求体>Meta.form`（见上文），
直接作为 `validators.onSubmit`；表单的初始值写成 `z.input<typeof <请求体>Meta.form>` 类型（输入框里的
字符串），漏了字段或类型不对时编译报错。

表单放在 `src/components/overlay` 的两种容器里，按**操作的性质**选，不按字段多少选（字段会随需求增减，
按数量定的阈值既没有依据，结论也不稳定）：

| 操作 | 容器 | 怎么判断 | 例子 |
|---|---|---|---|
| 对已有对象做一个带输入的动作 | `FormDialog`（居中对话框，最宽 448px，窄屏左右各留 16px） | 提交的结果是"做了一件事"，通常从某一行或某个详情页发起 | 发起退款、作废兑换码、发放 / 收回会员、处理待处理事项 |
| 新建或编辑一个资源 | `FormDrawer`（右侧抽屉，`sm` 以上 672px、以下占满宽度，撑满视口高度） | 提交后保存的是一份以后还会查看、修改的配置 | 商品、上架项、优惠、兑换码批次、免费试用、员工、角色和角色权限 |

抽屉的遮罩比对话框浅、不模糊，背后的列表或详情仍能看清；它的头部（标题、说明、表单级提示）和底部
（取消、保存）固定，只有中间的字段滚动。不是表单的对话框（临时密码展示、`ConfirmButton` 的确认）不在
这个范围内。只有编辑状态需要能分享链接或刷新后还在、或者编辑时要对照页面上大块其它内容（如左右分栏
对比两个版本）时，才改成独立的表单页面；目前没有这样的表单。

两种容器的用法和行为相同，开关状态用 `useFormOpen()`：

- `onOpen` 在每次打开时把表单重置成当前数据或空白，提交成功后调 `close()`（不再确认放弃）；
- **表单状态就是全部的输入**：会被提交、或影响提交内容的输入（如只用来切换显示哪组字段的选择）都放进
  表单值，不放进组件自己的 `useState`；不提交的字段用 `<请求体>Meta.form.extend(...)` 加进校验用的 schema，
  提交时用请求体的 schema 解析去掉；
- **打开时的预填写进默认值**：`useAppForm` 的 `defaultValues` 和 `onOpen` 里的 `form.reset` 用同一个函数、
  同样的参数算出（如上架项只有一个可用渠道时直接选上），不在打开后再 `setFieldValue` 补；
- **预填或选项依赖的数据没取到时传 `loading`**（如业务能力 `defs.loaded`、渠道、权限目录）：容器显示"加载中…"，
  不显示字段、不能保存。数据到了以后默认值随之更新，管理员还没填过，表单内容跟着换；先让人填再补默认值，
  "有没有修改"就不准了；
- **多选的值是集合**（勾选的权限、端、条件规则）：界面按选项顺序显示勾选状态，看不出值的顺序，所以默认值和
  每次勾选都经过 `src/lib/selection.ts` 的 `selection` / `toggleSelection`（去重、排序），取消再勾回同一项时值和
  打开时一样；
- 这几条保证"有没有修改"可信：容器用 TanStack Form 的 `isDefaultValue` 判断（不用 `isDirty`，它在改了
  又改回、程序 `setFieldValue` 时也是 true）。有修改时点遮罩、按 Esc、点关闭或取消，先问"放弃未保存的修改？"；
  提交进行中不接受关闭（取消、关闭按钮不可用），请求可能已经生效，关掉表单不等于没保存；
- 编辑带乐观锁的数据时，表单值里带上 `version`，传 `onConflict`：保存时接口返回 409 `<资源>_conflict`
  （打开表单之后别人改过），容器调 `onConflict` 取回最新数据重置表单（直接读库的详情接口，`staleTime: 0`），
  保持打开并在固定的头部说明发生了什么；这个错误码写进 mutation 的 `meta.handlesErrors`。取回的最新数据要写回
  **表单默认值的来源**（如免费试用的设置），`fetchQuery` 会把结果写回这条查询的缓存；来源若是列表里的一行，要由数据层
  一起更新列表缓存，否则页面一重新渲染，没改过的表单就被换回旧版本。另外，全局的 mutation 错误
  处理遇到 `isConflict`（`src/lib/server-error.ts`）会让全部查询失效：本地缓存过期了，列表和详情也该换成最新的；
- 提交后有字段出错（前端校验或 `errorMap.onServer`），容器把第一个出错的字段滚到视口中间并聚焦它的输入控件
  （带 `aria-invalid` 的控件，没有时用标签指向的控件）。校验错误要落在看得见的字段上：只在某个选择之后才出现的
  字段（如先选了商品类型才出现的字段），前面那个选择本身要必填。

两列并排只用于语义上成对的字段（起止时间、级别 + 时长、最低 / 最高版本），
不为了省高度把无关字段凑成两列。并排按**容器**宽度换行：容器的主体带 `@container`，网格写
`grid gap-4 @md:grid-cols-2`，不写 `sm:grid-cols-2`（它看视口宽度，对话框窄了也照样分两列）。同一段字段
在对话框里是一列，在抽屉里是两列，手机上自动变一列。

不在容器里的表单（登录、改密等整页表单），`<form>` 写 `onSubmit={onFormSubmit(form)}`：`onSubmit` 里 await
的 mutation 失败时，TanStack Form 会把错误再抛出来，`onFormSubmit` 吞掉已经处理过的 `ApiError`，不让它变成
未捕获的异常（其它异常照常抛出）。容器内部也用它。

提交失败时，能归到某个字段的服务端错误（如改密时的 `wrong_password`）写进该字段的
`errorMap.onServer`，显示在字段下面，用户一改这个字段就消失：这些错误码写成常量（如
`<资源>_ERRORS`），同时放进 mutation 的 `meta.handlesErrors`，表单里用 `fieldError(e, 常量)`
取提示文案，取不到就重新抛出交给统一处理；一个表单有多个字段错误时写成"错误码 → 字段名"的映射，
用 `serverField(e, 映射)` 同时取出字段名和文案（生成的页面都这样写）；归不到字段的（如登录失败）用
`FormError` 显示在表单顶部。不要用裸的 `Alert` 显示表单错误：只有边框和红字时，看起来像一个
输入框。

## 页面规范：写给管理人员

后台的读者是运营和管理人员，不是开发者。新写或改一个页面，按下面几条检查；末尾的自查清单
用于 review。

### 文案

- 说清楚三件事：现在是什么状态、对用户有什么影响、管理员该怎么做（带上能直接点的入口）。不写
  "没有用"这类只有结论的话；不规定没有必要的先后顺序（权限每次请求实时检查，分配角色和给角色
  勾选权限谁先谁后都立即生效）。
- 不用开发者的词："并集""权限码""x-permission"说成"功能"；"验签、入队、幂等、事务、回调、桶、
  key、ISO 8601"这类实现用语换成用户能看到的结果（"已提交同步，稍后刷新查看结果"，而不是
  "已入队"；"会员时长"而不是"term"）。需要技术人员处理的，直接写"需要技术人员在服务端配置……"。
- 接口返回的编码值不直接显示：枚举用 `meta.gen.ts` 的 `labels`（`EnumCell`）；时长用
  `formatPeriod`（"1 个月"，不显示 `P1M`）；渠道等由接口给出显示名的用显示名（如渠道能力接口的
  `title`）；商品内容、条件这类结构化的值拼成一句话（`products/help.tsx` 的 `productContent`、
  `shared/conditions.tsx` 的 `conditionsText`）。必须让管理员输入编码的字段，在说明里给出白话解释和例子。
- 结论要具体：不说"用户买不到，去添加或上架"这种可能与实际情况不符的泛泛提示，按条件算出真实
  原因（`listingAvailability`）逐条列出；条件都满足时明确说"用户可以购买"。
- 提交后的提示说结果和下一步：异步生效的写"已提交……，稍后刷新查看结果"；新建后还要继续配置的，
  进入详情页并提示下一步（新建商品后提示添加上架项）。

### 说明放在哪里

- 补充说明和操作指引放进标题、表头、字段旁的 ⓘ（`src/components/info-tip.tsx` 的 `InfoTip`、
  `TitleWithTip`；表单字段用字段组件的 `tip`，ⓘ 不放进 `<label>`，点它不会聚焦输入框）。`InfoTip`
  用 Popover：悬停、点按、键盘聚焦都能打开，里面可以放链接；不用 Tooltip：触屏上打不开。
- 页面上直接显示的只有必须一直看到的提示：影响用户的异常状态用页面顶部的提示条（如"N 个员工还没有
  分配角色""用户现在还买不到这个商品，原因：……"），草稿等普通状态用中性提示条，异常用琥珀色；
  字段的 `description` 只放填写时必须一直看到的提示。
- 一个功能区的多个页面共用的说明集中写在一个文件里，页面只引用：员工与角色的关系在
  `src/features/roles/role-guide.tsx`，billing 各列表页的标题、一句话说明和 ⓘ 在
  `src/features/billing/shared/guides.tsx`（`BillingPageHeader`），商品与上架项各字段的说明和
  显示用的换算在 `src/features/billing/products/help.tsx`，订单与售后各页的换算（渠道名、来源、会员变动的起因、待处理的处理办法）在
  `src/features/billing/shared/display.tsx`。

### 表单

- 只显示当前情况下有意义的字段：随类型变化的字段按类型显隐（一次性商品不显示计费周期），
  换类型时清掉不再适用的值；选项按能力过滤（上架项的渠道只列能卖这种商品的，退款处理只列适用于
  这种授予的）。暂时不能用的选项标出原因（"（未开通）"）而不是直接隐藏，让管理员知道它存在。
- 能从别处推出来的不让管理员填：由渠道决定的价格来源、币种、需要的渠道标识，选了渠道就带出来，
  只读显示并配 ⓘ。必填的下拉只有一个可选值时自动选上（渠道；billing 的会员级别，见
  `src/features/billing/shared/definitions.ts` 的 `only`）；留空有含义的不选（条件里的最低会员级别空着是不限）。
- 不让管理员填只有开发知道的编码：值来自代码登记的（billing 的会员级别、资格条件、端、系统，支付渠道）由接口
  返回名称和说明，表单里选（`ChecklistField`、`SelectField`），详情里显示名称。没有可选项时指向能看到全部可选项的页面
  （billing 是「系统 › 业务能力」），不要每处都写“请联系开发”；需要开发改代码的事由那一页的“复制给开发的说明”转达，
  运营不用懂文件和代码。可选值以后端为准，
  前端不写死一份清单，后端保存时也校验。
- 不让管理员填 ID：引用别的对象（商品等）用 `PickerField` 搜索选择，列表和详情里把 ID 显示成名称并链接过去。选项接口
  只返回选择需要的字段，权限跟随使用它的操作（通常登录即可读取，如 `/billing/product-options`），不要求对象列表页的权限，
  否则没有列表权限的员工只能去要 ID。
- 从详情页发起的新建带上当前对象：商品详情里新建优惠、生成兑换码时商品已选好；详情页列出引用它的配置（商品的优惠、
  兑换码批次、订单），列表按它筛选时显示名称和"看全部"，让管理员顺着关系走，而不是在几个页面之间对 ID。预填的值写进
  `useAppForm` 的 `defaultValues`，不能只在 `form.reset` 里给（见下面 `reset` 那条）。
- 不用"填 0 表示不限"这类约定：不限是一个显式的选择（按钮或开关），选了限制才出现数字框。
- 表单的每个字段都写 ⓘ：是什么、填了对用户有什么影响、空着表示什么。
- 输入方式贴近管理员的说法：时长用"数字 + 单位"（`PeriodField`），多个短值用标签（`TagsField`，
  带常用值），金额按元等主单位（`MoneyField`），时间用 `DateTimeField`，空值说明含义（placeholder 写
  "不限"）。
- 管理员改了一个字段、要联动改其它字段时（换渠道带出价格来源），用 `setFieldValue` 逐个改，不用
  `form.reset(values)`：`reset` 会换掉表单的默认值，下一次渲染又被 `useAppForm` 的 `defaultValues` 改回来。
  打开时就要有的值不走这条，写进默认值（见上文"表单"）。

### 列表、详情与空状态

- 列表的主名称列链接到详情；编码作为次要信息灰色显示。需要管理员关注的状态在列表里就标出来（如商品
  列表的"上架项"列"在售 N / 共 M""用户买不到：查看原因"），点进去能看到原因。
- 表格里的状态说明用短句并 `whitespace-nowrap`，不折行挤进相邻列；完整原因放到详情的提示条或 ⓘ。
- 空状态说明这意味着什么、下一步做什么（"还没有上架项，用户买不到这个商品"，旁边就是添加按钮）。
- 没有值时显示有含义的词（"不限""所有用户""不提供"），只有确实是空的才显示"—"。
- 详情页按状态在顶部说明现在的处境和下一步（订单待支付、已关闭，退款失败、异常，订阅宽限期、核对失败），和这个状态无关的字段
  不显示（已关闭的订单不显示支付时间）。
- 指向别的页面的链接按权限显示：用 `GuardedLink`，没有目标页权限时只显示文字（如 `src/features/billing/shared/display.tsx`
  的 `UserRef`、`ProductRef`、`SourceLink`），不把人带到无权限页。多个页面都要用的显示数据（如渠道名）不挂在某个业务权限后面，接口用 `authenticated`。
- 取值有限的筛选用下拉（渠道用 `ChannelFilter`），不让管理员手输编码；内部 ID 不当作链接文字，写"查看订单"。
- 只有技术人员才看得懂的原始内容（如渠道原始消息）收进折叠的"原始内容"，配 ⓘ 说明用途。

### 自查清单

1. 页面上有没有直接出现原始编码、英文枚举值、ISO 时长、技术词？内部 ID 只在需要复制时显示。
2. 每个不能一眼看懂的标题、表头、字段，旁边有没有 ⓘ，说明里有没有影响和例子？
3. 异常状态是否给出了具体原因和处理入口，结论是否与实际数据一致？
4. 表单是否只显示适用的字段和选项，能推出来的值是否自动带出？
5. 提交、同步、重试之后，管理员是否知道结果和下一步？
6. 链接和按钮在没有对应权限时是否隐藏或降级为文字？
7. 窄屏和长文本下，表格单元格有没有折行串列（happy-dom 不做布局，用 e2e 或截图检查）？

## 表格与危险操作

- 单元格用 `src/components/data-table/cells.tsx`：`TextCell`（`truncate` 截断长文本）、`NumberCell`、
  `MoneyCell`、`BoolCell`、`EnumCell`（中文文案徽标，`variants` 按取值区分颜色）、`DateCell`、
  `DateTimeCell`，空值统一显示"—"；行末的按钮用 `actionsColumn(row => …)`，按钮用 `useCan` 显隐，
  一个都没有时不加这一列。`DataTable` 把列定义的 `cell` 当普通函数调用（不像 `FlexRender` 那样当
  组件渲染），所以在组件里按权限拼列定义时，列表刷新也不会重新挂载单元格、关掉里面打开的对话框；
  代价是 `cell` 函数里不能用 hook，需要状态的放进它返回的组件里。详情页的"标签：值"用 `overlay` 的 `DescriptionList` / `DescriptionItem`。
- 筛选控件用 `src/components/filters`，放进 `FilterBar`：`SearchInput`（只用于 `q` 关键字，回车或点搜索才查，一页最多一个）、
  `TextFilter`（按单个字段等值筛选的文本，如订单号、用户 ID、注册来源：带标签、没有按钮，回车或离开输入框生效）、
  `EnumFilter`（枚举多选，接口参数逗号分隔）、`BoolFilter`（全部 / 是 / 否）、`DateRangeFilter`、
  `SelectFilter`（选项来自数据，如操作日志的员工）、`SortSelect`（排序方式，选回默认排序时回调
  `undefined`，默认排序不进 URL）。没选等于不筛选，回调 `undefined`。
- 列表用 `src/components/data-table` 的 `DataTable`、`DataTableColumn`（列定义）。后台列表默认是页码分页（见下一条和
  [http.md](http.md) 的"后台接入面"）；后端是 cursor 分页的少数列表（操作日志、员工）用
  `useCursorPager` + `Pager`：只给下一页的 cursor，上一页靠记住走过的
  cursor；把序列化的筛选条件作为 `useCursorPager(resetKey)` 的参数，条件一变就在同一次渲染里
  回到第一页（不要在 `useEffect` 里重置：那样会先用旧 cursor 配新条件发一次请求）。筛选条件放在 URL 的 search 里（路由的
  `validateSearch`，不合法的值丢掉），刷新和分享链接时保留。
- 页码分页的列表（后端返回 `total` / `total_capped`）用 `PagePager`，页码和筛选条件一起放在
  URL 的 search 里，筛选条件一变就去掉页码回到第一页；`total_capped` 时显示"10000+ 条"。
  路由的 `validateSearch` 用 `meta.gen.ts` 的 `<operationId>Meta.search`，由 `src/lib/search.ts`
  的 `pageSearch`（不超过能翻到的最后一页）、`daySearch`（真实存在的日期）、`enumListSearch`
  （枚举多选，去掉不认识的取值）、`textSearch`、`uuidSearch` 组成，不合法的值丢掉：URL 可能被
  手改。
- 金额在接口里是整数的最小货币单位（人民币是"分"，JPY 没有小数）。币种的小数位只在 `src/lib/money.ts` 的 `minorDigits`
  定义（按 ISO 4217），显示和输入都经它换算，只做字符串处理，不经过浮点数；不传币种一律按人民币：
  - 显示用 `MoneyCell`（`formatMoney`），传金额所属的币种（订单、退款用自己的 `currency`，上架价、优惠、兑换码结算价用
    项目币种，billing 的 `useCurrency()`）；
  - 输入用 `MoneyField` 传 `currency`，输入框后面显示单位（`currencyUnit`：人民币是"元"，其它币种写代码，如"USD"），
    标签里不再拼币种；`meta.gen.ts` 生成的 `moneyInput` 不带币种，表单用 `.extend()` 换成
    `moneyInput({ ...<请求体>Meta.fields.<字段>, currency })`（如 `products/listing-form.tsx` 的 `listingSchema`），
    能填几位小数、错误提示里的金额都按这个币种；编辑时用 `moneyToInput(金额, currency)` 回填。
- 停用、重设密码、删除这类不可撤销或影响他人的操作用 `ConfirmButton`，先弹确认框。shadcn 的
  `AlertDialogAction` 不会自己关闭对话框，`ConfirmButton` 已经处理。
- 时间显示用 `DateTimeCell`（`src/lib/format.ts` 的 `formatDateTime`，浏览器时区）。按日期筛选用
  `DateRangeFilter`（包着 `DateRangePicker`：shadcn 的 Calendar + Popover），值是含两端的 `yyyy-mm-dd`，放进 URL；
  请求时用 `dayRange` 换成后端的半开区间 `[from, to)`；`format: date` 的字段（不带时区）用
  `dateRange`，只把止日加一天。不用 `<input type="date">`：各浏览器
  外观不一，和其它控件不统一。

## 已有页面

| 路由 | 权限 | 说明 |
|---|---|---|
| `/login`、`/change-password` | 公开 / 登录 | 登录；首次登录或密码被重设后强制改密，改完回到原来要去的页面 |
| `/accounts`、`/accounts/$id` | superadmin | 员工列表（只剩一个启用的超级管理员时提示）、新建（一次性显示临时密码）、停用 / 启用、重设密码、踢下线、超级管理员标记、分配角色 |
| `/roles` | superadmin | 角色增删改、按模块勾选权限码（每项显示它允许的操作，取自 `admin.yaml` 的 tag 和操作的 `summary`；挂在子 tag 下的操作仍归模块的根 tag 那一组；spec 里已删除的权限码标为"已失效"）。超级管理员是员工上的标记、不是角色，所以没建角色时列表是空的，页面上写明了这一点 |
| `/audit-logs` | superadmin | 操作日志，按员工和日期筛选 |
| `/users`、`/users/$id` | user:read | 前台用户（生成器生成，见 [generator.md](generator.md) 的"后台页面"）：按昵称或完整用户 ID 搜索、按状态和注册日期筛选；详情是带页签的布局（见上文"详情页的子页签"），头部有停用（user:disable，同时吊销对方的全部会话）、启用（user:enable）；"基本信息"页签是资料、生成后手写加的登录方式列表、登录会话列表（user:read）和踢下线（user:kick，吊销指定会话） |
| `/settings` | 登录 | 个人设置：修改密码、登录设备，从用户菜单进入。登录设备是最近 50 次登录的历史，含已退出、已过期的（不认识的登录即使已失效也值得看到）；状态用接口返回的 `status`（空闲超时只有服务端知道），设备名由 `src/lib/user-agent.ts` 从 User-Agent 换算，只用于展示 |
| `/billing/orders`、`/billing/orders/$id` | billing_order:read | 订单筛选（渠道下拉）、待支付 / 已关闭 / 测试环境提示、发放 / 退款 / 通知 / 待处理 / 会员变动记录；`billing_order:operate` 同步，`billing_refund:write` 退款（显示最多可退金额；Apple 订单说明只能由用户向 Apple 申请） |
| `/billing/subscriptions`、`/billing/subscriptions/$id` | billing_subscription:read | 订阅筛选、订单 / 家庭共享撤销 / 通知 / 相关待处理 / 订阅时段与会员变动记录；`billing_order:operate` 入队同步 |
| `/billing/refunds`、`/billing/refunds/$id` | billing_refund:read | 退款列表、渠道结果同步和每笔退款引起的会员变动记录 |
| `/billing/issues` | billing_issue:read | 待处理筛选、卡住通知入口，每种类型的 ⓘ 说明含义和处理办法，链接到相关订单、退款、通知和用户；`billing_issue:write` 处理 |
| `/users/$id/billing` | user:read + billing_membership:read | 用户详情的「会员」页签：现在的级别、时间线（正在生效和排队的时长）、全部时段、授予记录和变动记录（后三者各自分页，页码分别在 `segment_page`、`award_page`、`change_page`）；`billing_grant:write` 选级别、填时长发放（运营发放或补偿）和收回 |
| `/billing/products`、`/billing/products/$id` | billing_catalog:read | 商品（会员卡或订阅、级别、会员卡的时长）与上架项（一个价格，项目币种）；列表标出用户还买不到的商品，详情说明每个上架项现在能不能买；上架项的渠道从渠道能力接口选；`billing_catalog:write` 新建（保存后进入详情添加上架项）、编辑、发布 |
| `/billing/trial` | billing_catalog:read | 免费试用的一份设置（启用、级别、时长、资格条件）和领取人数；`billing_catalog:write` 保存 |
| `/billing/capabilities` | billing_catalog:read | 业务能力：开发登记的会员级别和资格条件，每项被哪些商品、免费试用、兑换码批次、优惠用到，以及给开发的说明 |
| `/billing/promotions`、`/billing/promotions/$id` | billing_promotion:read | 优惠筛选、减价方式（百分比或每件减多少）、适用商品和条件；`billing_promotion:write` 新建、编辑、停用 |
| `/billing/redeem`、`/billing/redeem/$id` | billing_redeem:read | 兑换码批次（级别 + 时长）、一次性 CSV、查码、作废与收回进度；`billing_redeem:write` 新建、作废 |
| `/billing/notifications`、`/billing/notifications/$id` | billing_notification:read | 渠道通知收件箱与卡住筛选；`billing_order:operate` 重试 |

## shadcn/ui

`components.json` 由 `shadcn init -b base -p vega` 生成。shadcn CLI 写入的文件
（`src/components/ui/`、`src/hooks/`、`src/lib/utils.ts`）不手改，只经下面两个命令修改，
`ui.lock.json` 记录它们的 sha256：

```bash
pnpm ui:add <组件...>   # 安装组件（及依赖），重写 ui.lock.json
pnpm ui:update          # 重新生成全部已安装组件，重写 ui.lock.json
pnpm ui:check           # 校验没有被改动
```

`pnpm ui:check` 在提交钩子和 CI 里都会运行。

oxlint、oxfmt、knip 都忽略这些文件。主题改 `src/index.css` 里的 CSS 变量，其它定制在
`src/components/` 里包一层。Base UI 的菜单要求 `DropdownMenuLabel` 放在 `DropdownMenuGroup`
里，否则打开菜单时报错。

## 测试

- `pnpm test`：vitest + happy-dom，测逻辑和组件行为（权限过滤、错误映射、表单 schema、字段和
  表单容器的交互），文件放在被测代码旁边（`*.test.ts(x)`）。happy-dom 不做布局，宽度、溢出这类
  问题放进 e2e；
- `pnpm e2e`：Playwright（只用 Chromium）跑在真实后端上，访问嵌入了前端的后台 server，不经
  Vite。`e2e/admin.spec.ts` 覆盖首次登录强制改密、员工创建与权限、窄屏宽表格；`e2e/billing.spec.ts`
  覆盖建商品、上架、发布、表单容器的布局（抽屉和对话框的宽度、成对字段换行、长表单的头部和保存栏、冲突提示和
  出错字段在视口内）、按用户 ID 搜到种子用户并在用户详情的「会员」里授予与收回、免费试用的设置（启用、选级别和时长后保存）、订单详情的用户链接、兑换码 CSV、
  无权限菜单，以及页签的权限组合（缺用户查看或会员查看任一个都进不去，订单页里的用户退化为文字；角色经 `psql` 授予）。两个文件各自用 compose CLI 建独立
  超级管理员，避免共享账号；billing 的种子前台用户由测试经 `psql` 直接插入，不新增生产建号入口。
  首页也列出能进入的页面，菜单链接用 `menu(page, 名称)` 限定在侧边栏里找。测试会改掉超级管理员的
  临时密码，所以每次都要一个刚建的超级管理员（同一个库上换个用户名再建一个即可）：

  ```bash
  docker compose -f deploy/docker-compose.yml up -d --build
  docker compose -f deploy/docker-compose.yml run --rm api staff create -username e2e
  cd web/admin && pnpm exec playwright install chromium   # 第一次
  E2E_ROOT_USER=e2e E2E_ROOT_PASSWORD=<上面输出的临时密码> pnpm e2e
  ```

  `E2E_BASE_URL` 默认 `http://localhost:8081`（compose 里后台的端口）。在测试里手动
  `browser.newContext()` 时要显式传 `baseURL`：手动建的上下文不继承配置里的 `use`。

## 生成的页面

生成器为后台资源生成 `src/features/<tag>/` 和 `src/routes/_authed/<tag>/`（tag 是复数里的 `_`
换成 `-`）（结构和约定见
[generator.md](generator.md) 的"后台页面"）。生成之后是普通代码，按本篇的约定直接改。新增路由文件后
`pnpm gen:routes` 重新生成 `src/routeTree.gen.ts`（只启动路由插件，不打包；`pnpm dev`、`pnpm build`
也会生成）。

## 构建与部署

- `web/admin/embed.go` 用 `//go:embed all:dist` 把构建产物打进二进制，后台 server 在 `/` 托管
  页面（`AdminDeps.Static`），和 `/admin/v1` 同源。挂载代码只在 `internal/app/admin_ui.go`。
  目前不支持单独去掉后台前端：`api/embed.go` 的 `go:generate` 会写
  `web/admin/src/api/meta.gen.ts`，`tools/gen/meta` 的测试读这个文件，
  `internal/app/admin_ui_test.go` 也要求挂载了前端，删掉任何一处 `go test ./...` 都会失败。
- `web/admin/` 本身不是业务模块，不参与删除演练；但模块的后台页面（`src/features/<tag>`、
  `src/routes/_authed/<tag>`）会随模块一起演练删除（见 [modules.md](modules.md) 的"删除一个模块"）。
- `dist/` 里只提交 `dist/.placeholder`：没有构建前端时 `go build ./...` 照常通过，页面换成提示
  先构建前端的 `web/admin/unbuilt/index.html`。Vite 的 `emptyOutDir` 关掉了（否则会删掉占位
  文件），`pnpm build` 先用 `web/admin/scripts/clean-dist.ts` 清掉其余内容。
- `deploy/Dockerfile` 的 Node 阶段构建前端，产物拷进 api 的 Go 构建阶段；构建 worker 镜像时
  不执行 Node 阶段。compose 里的后台在 `http://localhost:8081`，端口只发布到宿主机的 127.0.0.1。
- 前端的静态文件不计入后台 server 的全局限流：冷启动打开页面要并发加载几十个资源文件，计入
  按 IP 的限流会让页面只加载一半。

## 检查

- 格式化：oxfmt 读 `web/admin/.editorconfig`（`root = true`），结果不受开发机上层目录的
  `.editorconfig` 影响，本地和 CI 一致。
- 提交钩子（`lefthook.yml`）只查暂存的 `web/admin` 文件：oxlint、oxfmt（自动修复后重新暂存）、
  `pnpm ui:check`。需要先在 `web/admin` 里 `pnpm install`。
- CI（`.github/workflows/admin-web.yml`，在 `web/admin/**`、`api/admin.yaml`、staff 模块、
  `internal/platform/httpserver/`、`deploy/` 等路径变化时运行）：lint、format:check、
  typecheck、test、knip、`ui:check`、重新生成 `schema.d.ts` 无差异、build、路由树无差异，
  以及在 compose 栈上跑端到端测试。`meta.gen.ts` 与 spec 一致由 Go 测试检查（见"字段文案与
  校验"）。
- Node 主版本（以 `package.json` 的 `engines` 为准）、pnpm 版本（以 `packageManager` 为准）、
  生成器的两个版本号由 `scripts/check-versions.sh` 检查。
