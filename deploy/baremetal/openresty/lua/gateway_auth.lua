-- {{name}} 的网关鉴权，由 deploy/baremetal/render.sh 生成为 {{name}}_auth.lua（给了 --internal-port 时），放到 {{gateway_dir}}/lua/。
-- {{name}}.conf 在 location /v1/ 里用 access_by_lua_file 按绝对路径引用它（不加 lua_package_path：
-- 同机别的配置已经写过时会重复定义）。约定见 docs/agents/auth.md 的"网关鉴权"。
--
-- 清掉客户端带来的身份头 → 没有 Authorization、Cookie 里也不像有会话 cookie 时直接放行（匿名）→ 读完请求体 → 子请求 /_auth（user 服务的
-- 校验端点）换身份断言 → 把断言或校验结果转给后端。校验端点限流（429）时原样回给客户端；其余失败返回 503 auth_unavailable
-- （不返回 401：客户端收到 401 会清令牌）。
--
-- 这里不判断凭据：Authorization 和 Cookie 原样转给校验端点，取哪个、会话 cookie 叫什么、怎么解析只由 Go 的
-- httpserver.ParseCredential 判断（后端识别器用的是同一个函数）。主请求的请求头不改，CSRF 检查和失效时清 cookie 在后端做。
--
-- 放行前对 Cookie 只做弱检测：会话 cookie 的两个名字（httpserver.SessionCookieName、PlainSessionCookieName）都含
-- "session"，Cookie 里没有这个子串就一定没有会话 cookie，带别的 cookie 的匿名请求不依赖 user 服务。误判（别的 cookie 的
-- 名字或值里有 "session"）只多一次校验；漏判会让后端把带会话 cookie 的请求当成网关没处理（503），所以只能放宽、不能收紧。

local function finish(status, content_type, body, retry_after)
    ngx.status = status
    ngx.header["Content-Type"] = content_type
    ngx.header["X-Trace-Id"] = ngx.var.trace_id
    if retry_after then
        ngx.header["Retry-After"] = retry_after
    end
    ngx.print(body)
    return ngx.exit(status)
end

ngx.req.clear_header("X-Auth-Assertion")
ngx.req.clear_header("X-Auth-Status")

if (ngx.var.http_authorization or "") == "" and not (ngx.var.http_cookie or ""):find("session", 1, true) then
    ngx.var.auth_result = "anonymous"
    return
end
-- 断言 30 秒有效：先读完请求体再换，慢上传的时间不能算进去（nginx 默认收完请求体才连上游）。
ngx.req.read_body()
-- 子请求默认不共享父请求的变量，trace_id 显式传过去：校验和业务在同一个 trace 下。
local res = ngx.location.capture("/_auth", { vars = { auth_trace_id = ngx.var.trace_id } })
if res.status == ngx.HTTP_TOO_MANY_REQUESTS then
    ngx.var.auth_result = "rate_limited"
    return finish(res.status, res.header["Content-Type"] or "application/json", res.body or "", res.header["Retry-After"])
end
if res.status ~= ngx.HTTP_OK then
    ngx.var.auth_result = "unavailable"
    ngx.log(ngx.ERR, "gateway auth: verify returned ", res.status)
    return finish(ngx.HTTP_SERVICE_UNAVAILABLE, "application/json",
        '{"code":"auth_unavailable","message":"登录状态校验暂时不可用，请稍后重试"}\n')
end
local assertion = res.header["X-Auth-Assertion"]
if assertion then
    ngx.var.auth_result = "ok"
    ngx.req.set_header("X-Auth-Assertion", assertion)
    return
end
-- anonymous（弱检测误判）也转给后端：后端没取到凭据时不看它。
local status = res.header["X-Auth-Status"] or "invalid_token"
ngx.var.auth_result = status
ngx.req.set_header("X-Auth-Status", status)
