#!/usr/bin/env bash
# 按项目名、端口和域名渲染 deploy/baremetal 的模板，同一台机器可以部署多个项目：单元名、运行用户、目录、锁、日志标识、
# 网关 upstream、Alloy 组件都由项目名派生，端口和域名由参数给出，互不冲突。见 docs/agents/deploy-ci.md 的"裸机发布"。
#
#   render.sh --name myshop --api-port 8080 --worker-port 9090 --api-domain api.myshop.com \
#             [--admin-port 8081 --admin-domain admin.myshop.com] [--internal-port 8082] [--root DIR] [--conf-dir DIR]
#             [--gateway-dir DIR] [--no-tls] [--out DIR]
#
# --root 是部署目录（releases/、current、bin/），默认 /data/<项目>；--conf-dir 放 app.env，默认与 --root 相同。
# --gateway-dir 是 OpenResty 的目录，默认 /data/apigateway，下有 conf.d/（各项目的 <项目>.conf）、lua/（<项目>_auth.lua）、
# ssl/<域名>/（<域名>.pem、<域名>.key）、logs/；OpenResty 的 nginx.conf 在 http 块里 include <gateway-dir>/conf.d/*.conf。
# 不启用后台（没有后台路由，如删除了 staff 模块）时省略 --admin-port、--admin-domain，后台相关的行全部去掉。
# --internal-port 启用网关鉴权（docs/agents/auth.md 的"网关鉴权"）：api 的内部端口、网关的会话校验子请求和 <项目>_auth.lua、带 auth
# 字段的访问日志格式；省略时以 @gateway 开头的行全部去掉。
# --no-tls 只开 HTTP（80），不需要证书，给没有证书的测试环境用：没有 443、跳转和 HSTS，HTTP_PUBLIC_BASE_URL 等是 http://。
# app.env 里写好 HTTP_INSECURE_ORIGINS（登记这两个明文 origin），会话 cookie 不带 Secure、前台的不带 __Host- 前缀：
# 后台和 web 前端照常登录。
# 全机一份、不随项目渲染的文件：openresty/00-default.conf（随渲染结果一起输出，内容固定）、alloy/host.alloy、sysctl/。
set -euo pipefail

die() {
    echo "render.sh：$*" >&2
    exit 1
}

NAME='' API_PORT='' ADMIN_PORT='' WORKER_PORT='' INTERNAL_PORT='' API_DOMAIN='' ADMIN_DOMAIN='' ROOT='' CONF_DIR='' GATEWAY_DIR='' OUT='' TLS=true
while (($#)); do
    case $1 in
    --no-tls)
        TLS=false
        shift
        continue
        ;;
    --name) NAME=${2:-} ;;
    --api-port) API_PORT=${2:-} ;;
    --admin-port) ADMIN_PORT=${2:-} ;;
    --worker-port) WORKER_PORT=${2:-} ;;
    --internal-port) INTERNAL_PORT=${2:-} ;;
    --api-domain) API_DOMAIN=${2:-} ;;
    --admin-domain) ADMIN_DOMAIN=${2:-} ;;
    --root) ROOT=${2:-} ;;
    --conf-dir) CONF_DIR=${2:-} ;;
    --gateway-dir) GATEWAY_DIR=${2:-} ;;
    --out) OUT=${2:-} ;;
    *) die "未知参数 $1" ;;
    esac
    shift 2 || die "$1 缺少值"
done

valid_port() { [[ $1 =~ ^[0-9]+$ ]] && (($1 > 0 && $1 < 65536)); }
valid_domain() { [[ $1 =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]]; }
valid_dir() { [[ $1 =~ ^(/[A-Za-z0-9._-]+)+$ ]]; } # 绝对路径、不以 / 结尾、不含空白和 sed 的分隔符

# 校验过的值只含字母数字、._-/，可以安全地放进 sed 的替换串（路径用 | 作分隔符）。项目名同时是 Linux 用户名、systemd 单元名前缀和目录名。
[[ $NAME =~ ^[a-z][a-z0-9-]{0,30}[a-z0-9]$ ]] || die "--name 必须是小写字母开头、只含小写字母数字和 -，2~32 个字符：$NAME"
valid_port "$API_PORT" || die "--api-port 必须是 1~65535 的端口：$API_PORT"
valid_port "$WORKER_PORT" || die "--worker-port 必须是 1~65535 的端口：$WORKER_PORT"
valid_domain "$API_DOMAIN" || die "--api-domain 必须是域名：$API_DOMAIN"
ADMIN=false
if [[ -n $ADMIN_PORT || -n $ADMIN_DOMAIN ]]; then
    valid_port "$ADMIN_PORT" || die "--admin-port 必须是 1~65535 的端口：$ADMIN_PORT"
    valid_domain "$ADMIN_DOMAIN" || die "启用后台时 --admin-domain 必须是域名：$ADMIN_DOMAIN"
    ADMIN=true
fi
GATEWAY=false
if [[ -n $INTERNAL_PORT ]]; then
    valid_port "$INTERNAL_PORT" || die "--internal-port 必须是 1~65535 的端口：$INTERNAL_PORT"
    GATEWAY=true
fi
ROOT=${ROOT:-/data/$NAME}
CONF_DIR=${CONF_DIR:-$ROOT}
GATEWAY_DIR=${GATEWAY_DIR:-/data/apigateway}
valid_dir "$ROOT" || die "--root 必须是绝对路径、不以 / 结尾，只含字母数字和 ._-：$ROOT"
valid_dir "$CONF_DIR" || die "--conf-dir 必须是绝对路径、不以 / 结尾，只含字母数字和 ._-：$CONF_DIR"
valid_dir "$GATEWAY_DIR" || die "--gateway-dir 必须是绝对路径、不以 / 结尾，只含字母数字和 ._-：$GATEWAY_DIR"
ports=("$API_PORT" "$WORKER_PORT")
$ADMIN && ports+=("$ADMIN_PORT")
$GATEWAY && ports+=("$INTERNAL_PORT")
[[ $(printf '%s\n' "${ports[@]}" | sort -u | wc -l) -eq ${#ports[@]} ]] || die "端口不能重复：${ports[*]}"

SRC=$(cd "$(dirname "$0")" && pwd)
OUT=${OUT:-./rendered-$NAME}
[[ ! -e $OUT ]] || die "$OUT 已存在，换一个 --out 或先删掉"
mkdir -p "$OUT"/{systemd,openresty,alloy,bin,etc}

# 前台的访问日志格式（openresty/project.conf 里定义）：开了网关鉴权时用多一个 auth 字段的那个。
API_LOG_FORMAT=${NAME//-/_}_trace_json
$GATEWAY && API_LOG_FORMAT=${API_LOG_FORMAT}_auth

# --no-tls 时 app.env 的 HTTP_INSECURE_ORIGINS：登记两个明文 origin，应用才允许它们（见 internal/config 的 IsInsecureOrigin）。
INSECURE_ORIGINS=http://$API_DOMAIN
$ADMIN && INSECURE_ORIGINS+=,http://$ADMIN_DOMAIN

# 前台会话 cookie 的名字（<项目>_auth.lua 据此判断带没带凭据）：与 internal/platform/httpserver 的 SessionCookieFrom 一致，
# HTTP_PUBLIC_BASE_URL 是 https 时带 __Host- 前缀，明文 origin 不带。
SESSION_COOKIE=__Host-session
$TLS || SESSION_COOKIE=session

# render <模板> <目标>：替换占位符。以 "@admin "、"@gateway"、"@tls" 开头的行在启用后台、网关鉴权、TLS 时去掉前缀，否则整行
# 删除；"@notls" 开头的行相反，只在 --no-tls 时保留。
render() {
    local admin_rule='/^[[:space:]]*@admin /d' gateway_rule='/^[[:space:]]*@gateway\( .*\)\{0,1\}$/d'
    local tls_keep='s/^\([[:space:]]*\)@tls \{0,1\}/\1/' tls_drop='/^[[:space:]]*@tls\( .*\)\{0,1\}$/d'
    local notls_keep='s/^\([[:space:]]*\)@notls \{0,1\}/\1/' notls_drop='/^[[:space:]]*@notls\( .*\)\{0,1\}$/d'
    local tls_rule=$tls_keep notls_rule=$notls_drop scheme=https
    $TLS || tls_rule=$tls_drop notls_rule=$notls_keep scheme=http
    $ADMIN && admin_rule='s/^\([[:space:]]*\)@admin /\1/'
    $GATEWAY && gateway_rule='s/^\([[:space:]]*\)@gateway \{0,1\}/\1/'
    sed -e "$admin_rule" -e "$gateway_rule" -e "$tls_rule" -e "$notls_rule" -e "s/{{scheme}}/$scheme/g" \
        -e "s|{{insecure_origins}}|$INSECURE_ORIGINS|g" -e "s/{{session_cookie}}/$SESSION_COOKIE/g" \
        -e "s/{{name}}/$NAME/g" -e "s/{{name_id}}/${NAME//-/_}/g" \
        -e "s/{{api_port}}/$API_PORT/g" -e "s/{{admin_port}}/$ADMIN_PORT/g" -e "s/{{worker_port}}/$WORKER_PORT/g" \
        -e "s/{{internal_port}}/$INTERNAL_PORT/g" -e "s/{{api_log_format}}/$API_LOG_FORMAT/g" \
        -e "s/{{api_domain}}/$API_DOMAIN/g" -e "s/{{admin_domain}}/$ADMIN_DOMAIN/g" \
        -e "s|{{root}}|$ROOT|g" -e "s|{{conf_dir}}|$CONF_DIR|g" -e "s|{{gateway_dir}}|$GATEWAY_DIR|g" \
        "$SRC/$1" >"$2"
}

render systemd/api.socket "$OUT/systemd/$NAME-api.socket"
render systemd/api@.service "$OUT/systemd/$NAME-api@.service"
render systemd/worker.service "$OUT/systemd/$NAME-worker.service"
render systemd/migrate@.service "$OUT/systemd/$NAME-migrate@.service"
render openresty/project.conf "$OUT/openresty/$NAME.conf"
if $GATEWAY; then
    mkdir -p "$OUT/openresty/lua"
    render openresty/lua/gateway_auth.lua "$OUT/openresty/lua/${NAME}_auth.lua"
fi
if $ADMIN; then
    render openresty/admin.conf "$OUT/openresty/admin.tmp"
    cat "$OUT/openresty/admin.tmp" >>"$OUT/openresty/$NAME.conf"
    rm "$OUT/openresty/admin.tmp"
fi
render alloy/project.alloy "$OUT/alloy/$NAME.alloy"
render rollout.sh "$OUT/bin/rollout.sh"
render app-cmd "$OUT/bin/app-cmd"
render app.env.example "$OUT/etc/app.env.example"
chmod 755 "$OUT/bin/rollout.sh" "$OUT/bin/app-cmd"
cp "$SRC/openresty/00-default.conf" "$OUT/openresty/00-default.conf"
install -m 755 "$SRC/install.sh" "$OUT/install.sh"
# install.sh、release.sh 读的项目参数。值都经过上面的校验（字母数字和 ._-/），可以直接 source。
cat >"$OUT/deploy.env" <<ENV
NAME=$NAME
ROOT=$ROOT
CONF_DIR=$CONF_DIR
GATEWAY_DIR=$GATEWAY_DIR
API_PORT=$API_PORT
ADMIN_PORT=$ADMIN_PORT
WORKER_PORT=$WORKER_PORT
INTERNAL_PORT=$INTERNAL_PORT
ADMIN=$ADMIN
GATEWAY=$GATEWAY
TLS=$TLS
ENV

if left=$(grep -rn -e '{{' -e '@admin ' -e '@gateway' -e '@tls' -e '@notls' "$OUT"); then
    die "渲染结果里还有未替换的占位符：$left"
fi

if $TLS; then
    echo "证书放到 $GATEWAY_DIR/ssl/<域名>/<域名>.pem、.key（没有证书的测试环境用 --no-tls 重新渲染）。"
else
    echo "--no-tls：只有 HTTP。app.env 的 HTTP_INSECURE_ORIGINS 登记了明文 origin，会话 cookie 不带 Secure；生产环境不要用。"
fi
cat <<MSG
已生成到 ${OUT}。在本机构建并发布（ssh 到目标机器，root 或免密 sudo）：
  deploy/baremetal/release.sh --host <ssh 目标> --rendered $OUT --install   # 首次部署；第一次会停下来让你在服务器上填 app.env
  deploy/baremetal/release.sh --host <ssh 目标> --rendered $OUT             # 之后每次发布
不用 release.sh 时：把 $OUT 传到服务器，以 root 执行 install.sh（同步文件）、install.sh <版本>（首次启动），
之后用 $ROOT/bin/rollout.sh <版本> 发布。见 docs/agents/deploy-ci.md 的"裸机发布"。
MSG
