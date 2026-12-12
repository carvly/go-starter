# 当前项目模块与链路

本文件归业务项目所有；starter 通用架构见 `docs/ARCHITECTURE.md`。

## 模块清单

- `user`：前台用户、登录、会话、注销和前台鉴权中间件。
- `staff`：后台员工、角色权限、操作日志和后台鉴权。
- `billing`：会员（1 到 3 个级别）、会员卡与订阅、订单与支付、授予与免费试用、兑换码、优惠，支付渠道目前有微信支付、支付宝、
  微信小程序虚拟支付和 Apple 自动续费订阅；依赖 user
  （前台鉴权中间件、用户状态、微信 openid）。
- `file`：客户端直传对象存储的文件、上传用途和清理；依赖 user（前台鉴权中间件、用户状态）。

## 链路

通用的请求与任务链路见 `docs/ARCHITECTURE.md`"一个请求和一个事件怎么走"。项目特有的部分：
登录、绑定、解绑和注销由 user 处理，注销在同一事务里发布 `user_deleted`，由 user 自己的 worker 调用各模块
登记的清理器（billing 的会员数据、file 的文件）；后台员工、角色权限和操作日志由 staff 处理。订单入账时 billing 在同一事务里
放进会员时长，级别变化发布 `billing_membership_changed`，由 billing 的 worker 交给登记的监听方。
