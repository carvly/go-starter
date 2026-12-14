-- {{name}} 的网关鉴权，由 deploy/baremetal/render.sh 生成为 {{name}}_auth.lua（给了 --internal-port 时），放到 {{gateway_dir}}/lua/。
-- {{name}}.conf 在 location /v1/ 里用 access_by_lua_file 按绝对路径引用它（不加 lua_package_path：
-- 同机别的配置已经写过时会重复定义）。约定见 docs/agents/auth.md 的"网关鉴权"。
--
-- 清掉客户端带来的身份头 → 取凭据（Authorization，没有时取会话 cookie {{session_cookie}}；都没有直接放行，匿名）→
-- 读完请求体 → 子请求 /_auth（user 服务的校验端点，只认 Authorization）换身份断言 → 把断言或失效原因转给后端。
-- 校验端点限流（429）时原样回给客户端；其余失败返回 503 auth_unavailable（不返回 401：客户端收到 401 会清令牌）。
--
-- 凭据的判断与后端 internal/platform/httpserver 的 RequestCredential 一致（两边判断不同，后端会把请求当成漏挂 Lua 返回 503，
-- 或用别的凭据的校验结果）：Authorization 有非空值才算带了，有多个时按无效令牌处理；cookie 按 net/http 的规则解析，空值
-- 等同没有，同名非空 cookie 不止一个时按无效令牌处理，不猜取哪个。
-- cookie 的令牌经子请求变量 $auth_authorization 转成 "Bearer <令牌>" 发给校验端点，不改主请求的请求头：后端要靠
-- 凭据来源是 cookie 做 CSRF 检查、在失效时清除 cookie，这两件事都在后端做，这里不做。

local SESSION_COOKIE = "{{session_cookie}}"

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

-- 同一个头出现多次时 ngx.req.get_headers 返回 table，否则是字符串。
local function values_of(v)
    if v == nil then
        return {}
    end
    if type(v) == "table" then
        return v
    end
    return { v }
end

-- 与 net/http 的 textproto.TrimString 相同：只去掉两边的空格、制表符和换行。
local function trim(s)
    return (s:gsub("^[ \t\r\n]+", ""):gsub("[ \t\r\n]+$", ""))
end

-- cookie_values 按 net/http 的 readCookies 解析每一个 Cookie 头，返回名为 name 的 cookie 中非空的值：按 ";" 切分，
-- 名字两边去空白，值两边成对的双引号去掉，值里有不合法的字节（控制字符、非 ASCII、"、;、\）的 cookie 整个忽略。
local function cookie_values(headers, name)
    local found = {}
    for _, line in ipairs(values_of(headers)) do
        for part in line:gmatch("[^;]+") do
            part = trim(part)
            local k, v = part, ""
            local eq = part:find("=", 1, true)
            if eq then
                k, v = part:sub(1, eq - 1), part:sub(eq + 1)
            end
            if trim(k) == name then
                if #v > 1 and v:sub(1, 1) == '"' and v:sub(-1) == '"' then
                    v = v:sub(2, -2)
                end
                if v ~= "" and not v:find('[^\32-\126]') and not v:find('["\\;]') then
                    found[#found + 1] = v
                end
            end
        end
    end
    return found
end

ngx.req.clear_header("X-Auth-Assertion")
ngx.req.clear_header("X-Auth-Status")

-- 0：不限个数，否则超过 100 个请求头时后面的 Cookie 会被漏掉。请求头的总大小由 nginx 的缓冲区限制。
local headers = ngx.req.get_headers(0)
local authz, authz_count, authz_present = nil, 0, false
for _, v in ipairs(values_of(headers["authorization"])) do
    authz_count = authz_count + 1
    authz = v
    if trim(v) ~= "" then
        authz_present = true
    end
end

local credential, invalid = nil, false
if authz_present then
    if authz_count == 1 then
        credential = authz
    else
        invalid = true
    end
else
    local tokens = cookie_values(headers["cookie"], SESSION_COOKIE)
    if #tokens == 1 then
        credential = "Bearer " .. tokens[1]
    elseif #tokens > 1 then
        invalid = true
    end
end

if invalid then
    ngx.var.auth_result = "invalid_token"
    ngx.req.set_header("X-Auth-Status", "invalid_token")
    return
end
if credential == nil then
    ngx.var.auth_result = "anonymous"
    return
end
-- 断言 30 秒有效：先读完请求体再换，慢上传的时间不能算进去（nginx 默认收完请求体才连上游）。
ngx.req.read_body()
-- 子请求默认不共享父请求的变量，trace_id 和凭据显式传过去：校验和业务在同一个 trace 下；凭据不经主请求的请求头传递，
-- 主请求原样转给后端（ngx.req.set_header 会连主请求一起改）。
local res = ngx.location.capture("/_auth", {
    vars = { auth_trace_id = ngx.var.trace_id, auth_authorization = credential },
})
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
local status = res.header["X-Auth-Status"] or "invalid_token"
ngx.var.auth_result = status
ngx.req.set_header("X-Auth-Status", status)
