#!/usr/bin/env bash
# 裸机部署的安装与首次启动。render.sh 把它和渲染结果一起输出（<输出目录>/install.sh），在目标机器上以 root 执行；
# 项目的名字、目录、端口读同目录的 deploy.env。见 docs/agents/deploy-ci.md 的"裸机发布"。
#
#   install.sh [--skip-gateway]            同步渲染出的文件：用户、目录、systemd 单元、bin/、app.env 检查、网关配置、Alloy。
#                                          不启停实例
#   install.sh [--skip-gateway] <版本>     同步后首次启动：迁移 → worker → api@1 → reload OpenResty。已经部署过时拒绝，
#                                          发布用 rollout.sh
#
# --skip-gateway：不碰网关——不写 conf.d/<项目>.conf、lua/<项目>_auth.lua、00-default.conf，不检查证书，不 openresty -t，
# 不 reload。网关配置由别人维护、或者已经手工改过不想被渲染结果覆盖时用。
#
# 可以重复执行（首次启动中途失败，修好后带同一个版本重跑）。<版本> 的二进制先放到 <root>/releases/<版本>/{api,worker}
# （release.sh 会做）。调用 OpenResty 的命令：<gateway-dir>/nginx.conf 存在时是 openresty -p <gateway-dir>/ -c nginx.conf，
# 否则是 openresty；环境变量 OPENRESTY 可以覆盖。
set -euo pipefail

DIR=$(cd "$(dirname "$0")" && pwd)
log() { printf '[install %s] %s\n' "$(date +%T)" "$*"; }
die() {
    log "失败：$*"
    exit 1
}

[[ $EUID -eq 0 ]] || die "需要 root"
[[ -r $DIR/deploy.env ]] || die "读不到 $DIR/deploy.env：在 render.sh 的输出目录里执行"
NAME='' ROOT='' CONF_DIR='' GATEWAY_DIR='' API_PORT='' ADMIN_PORT='' WORKER_PORT='' INTERNAL_PORT='' ADMIN='' GATEWAY=''
# shellcheck source=/dev/null
source "$DIR/deploy.env" # render.sh 生成，值都校验过（字母数字和 ._-/:）
VERSION='' SKIP_GATEWAY=false
for arg in "$@"; do
    case $arg in
    --skip-gateway) SKIP_GATEWAY=true ;;
    -*) die "未知参数 $arg" ;;
    *)
        [[ -z $VERSION ]] || die "只能给一个版本号"
        VERSION=$arg
        ;;
    esac
done
[[ -z $VERSION || $VERSION =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || die "版本号只能含字母数字和 ._-：$VERSION"
for cmd in systemctl curl flock ss sudo useradd; do
    command -v "$cmd" >/dev/null || die "缺少命令 $cmd"
done

API=$NAME-api
UNIT_DIR=/etc/systemd/system
ENV_FILE=$CONF_DIR/app.env
# 单元里用 Environment= 设定的键，与 rollout.sh 的 UNIT_KEYS 相同。
UNIT_KEYS='APP_ENV|HTTP_TRUSTED_PROXY|HTTP_SOCKET_ACTIVATION|HTTP_SHUTDOWN_DRAIN|INSTANCE_ID|HTTP_INTERNAL_ADDR'
DEPLOYED=false
systemctl is-active --quiet "$API.socket" && DEPLOYED=true

# ---- 端口：渲染时看不到同机其它项目。已经是本项目在监听的端口跳过（重跑、已部署）。
ports=()
$DEPLOYED || ports+=("$API_PORT")
[[ $ADMIN == true ]] && ! $DEPLOYED && ports+=("$ADMIN_PORT")
[[ $GATEWAY == true ]] && ! $DEPLOYED && ports+=("$INTERNAL_PORT")
systemctl is-active --quiet "$NAME-worker" || ports+=("$WORKER_PORT")
if ((${#ports[@]})); then
    filter=$(printf ' or sport = :%s' "${ports[@]}")
    if busy=$(ss -ltn "( ${filter# or } )" | tail -n +2 | grep .); then
        die "端口已被占用，换一组端口重新渲染：
$busy"
    fi
fi

# ---- 用户、目录、bin/
if ! id -u "$NAME" >/dev/null 2>&1; then
    useradd -r -s /sbin/nologin -M "$NAME"
    log "已创建用户 $NAME"
fi
install -d -m 755 "$ROOT" "$ROOT/releases" "$ROOT/bin" "$CONF_DIR"
install -m 755 "$DIR/bin/rollout.sh" "$DIR/bin/app-cmd" "$ROOT/bin/"

# ---- app.env：第一次只放骨架，填好后重跑；之后只检查，不覆盖。
if [[ ! -e $ENV_FILE ]]; then
    install -m 640 -o root -g "$NAME" "$DIR/etc/app.env.example" "$ENV_FILE"
    die "已生成 ${ENV_FILE}：按注释填好数据库、密钥等配置（其余配置项见 configs/.env.example）后重新执行"
fi
chown "root:$NAME" "$ENV_FILE"
chmod 640 "$ENV_FILE"
env_value() { grep -E "^$1=" "$ENV_FILE" | tail -n 1 | cut -d= -f2-; }
if bad=$(grep -nE '^[A-Za-z_][A-Za-z0-9_]*=.*<[^>]+>' "$ENV_FILE"); then
    die "$ENV_FILE 里还有没替换的占位符：
$bad"
fi
if bad=$(grep -oE "^($UNIT_KEYS)=" "$ENV_FILE" | tr -d '=' | paste -sd ' ') && [[ -n $bad ]]; then
    die "$ENV_FILE 里不能设置 ${bad}：这些键由 systemd 单元的 Environment= 设定，写在 app.env 里会覆盖单元的值"
fi
expect_addr() {
    local got
    got=$(env_value "$1")
    [[ $got == "$2" ]] || die "$ENV_FILE 的 $1=${got}，与 $API.socket 的 ListenStream=$2 不一致"
}
expect_addr HTTP_ADDR "127.0.0.1:$API_PORT"
[[ $ADMIN == true ]] && expect_addr HTTP_ADMIN_ADDR "127.0.0.1:$ADMIN_PORT"
[[ $GATEWAY == true ]] && expect_addr HTTP_API_INTERNAL_ADDR "127.0.0.1:$INTERNAL_PORT"
[[ -n $(env_value DB_DSN) ]] || die "$ENV_FILE 的 DB_DSN 为空"
if empty=$(grep -oE '^[A-Za-z_][A-Za-z0-9_]*=$' "$ENV_FILE" | tr -d '=' | paste -sd ' ') && [[ -n $empty ]]; then
    log "提示：$ENV_FILE 里这些项为空：${empty}（必需项缺失时进程启动失败，日志写明缺哪一项）"
fi

# ---- systemd 单元。运行中的 socket 单元不替换：它持有监听 fd，改端口是维护操作（deploy-ci.md 的"首次部署"）。
units_changed=false
for src in "$DIR"/systemd/*; do
    dst=$UNIT_DIR/$(basename "$src")
    cmp -s "$src" "$dst" && continue
    if [[ $dst == "$UNIT_DIR/$API.socket" ]] && $DEPLOYED; then
        log "警告：$API.socket 与渲染结果不同，运行中不替换。改端口按维护操作处理：停实例 → 替换 socket 和 app.env → daemon-reload → 启动"
        continue
    fi
    install -m 644 "$src" "$dst"
    units_changed=true
    log "已更新 $dst"
done
$units_changed && systemctl daemon-reload

# ---- 网关。改动先过 openresty -t，失败时恢复原文件，不影响同一个 OpenResty 上的其它项目。
# 网关文件的改动；--skip-gateway 时一直为空。原文件备份为 <文件>.install-bak（不匹配 conf.d/*.conf）。
gw_changed=()
if $SKIP_GATEWAY; then
    log "--skip-gateway：不改网关配置（$GATEWAY_DIR），也不 reload"
else
    if [[ -z ${OPENRESTY:-} ]]; then
        OPENRESTY=openresty
        [[ -f $GATEWAY_DIR/nginx.conf ]] && OPENRESTY="openresty -p $GATEWAY_DIR/ -c nginx.conf"
    fi
    read -ra openresty <<<"$OPENRESTY"
    command -v "${openresty[0]}" >/dev/null || die "找不到 ${openresty[0]}：设置 OPENRESTY 为调用 OpenResty 的命令"
    if [[ -f $GATEWAY_DIR/nginx.conf ]] && ! grep -qE '^[^#]*include[[:space:]].*conf\.d/\*\.conf' "$GATEWAY_DIR/nginx.conf"; then
        die "$GATEWAY_DIR/nginx.conf 的 http 块里没有 include conf.d/*.conf"
    fi
    install -d -m 755 "$GATEWAY_DIR/conf.d" "$GATEWAY_DIR/logs"

    put() {
        cmp -s "$1" "$2" && return 0
        [[ -e $2 ]] && cp -p "$2" "$2.install-bak"
        install -D -m 644 "$1" "$2"
        gw_changed+=("$2")
    }
    restore() {
        local f
        for f in "${gw_changed[@]}"; do
            if [[ -e $f.install-bak ]]; then mv -f "$f.install-bak" "$f"; else rm -f "$f"; fi
        done
    }

    conf=$GATEWAY_DIR/conf.d/$NAME.conf
    missing=()
    while read -r cert; do
        [[ -r $cert ]] || missing+=("$cert")
    done < <(grep -oE '^[^#]*ssl_certificate(_key)?[[:space:]]+[^;]+' "$DIR/openresty/$NAME.conf" | awk '{print $NF}')
    ((${#missing[@]} == 0)) || die "缺少证书文件（放好后重跑）：${missing[*]}"
    put "$DIR/openresty/$NAME.conf" "$conf"
    [[ $GATEWAY == true ]] && put "$DIR/openresty/lua/${NAME}_auth.lua" "$GATEWAY_DIR/lua/${NAME}_auth.lua"
    # 每个 listen 地址只能有一个 default_server：已经有别的声明（比如 nginx.conf 里自带的）时不装，避免 openresty -t 失败。
    others=$(grep -lsE '^[^#]*default_server' "$GATEWAY_DIR/nginx.conf" "$GATEWAY_DIR"/conf.d/*.conf | grep -v '/00-default\.conf$' || true)
    if [[ -z $others ]]; then
        put "$DIR/openresty/00-default.conf" "$GATEWAY_DIR/conf.d/00-default.conf"
    elif [[ ! -e $GATEWAY_DIR/conf.d/00-default.conf ]]; then
        log "提示：$(echo "$others" | paste -sd ' ') 已经声明了 default_server，不装 00-default.conf（不认识的 Host 由它处理）"
    fi
    if ((${#gw_changed[@]})); then
        if ! out=$("${openresty[@]}" -t 2>&1); then
            restore
            die "openresty -t 失败，已恢复原文件：
    $out"
        fi
        for f in "${gw_changed[@]}"; do rm -f "$f.install-bak"; done
        log "已更新网关配置：${gw_changed[*]}"
    fi
fi
# reload_gateway [force]：默认只在本次改了网关文件时 reload；首次启动时无条件 reload（文件可能是之前的同步放好的）。
reload_gateway() {
    $SKIP_GATEWAY && return 0
    [[ ${1:-} == force ]] || ((${#gw_changed[@]})) || return 0
    if "${openresty[@]}" -s reload; then
        log "已 reload OpenResty"
    else
        log "警告：reload OpenResty 失败（master 没在运行？），配置已就位，启动或 reload 后生效"
    fi
}

# ---- Alloy、内核参数：全机共用，只装本项目的片段或提示，不改全机配置。
if [[ -d /etc/alloy ]]; then
    if ! cmp -s "$DIR/alloy/$NAME.alloy" "/etc/alloy/$NAME.alloy"; then
        install -m 644 "$DIR/alloy/$NAME.alloy" "/etc/alloy/$NAME.alloy"
        log "已更新 /etc/alloy/$NAME.alloy：reload 或重启 Alloy 后生效"
    fi
else
    log "提示：没有 /etc/alloy，跳过 Alloy（指标和日志采集见 docs/agents/observability.md）"
fi
somaxconn=$(sysctl -n net.core.somaxconn 2>/dev/null || echo 0)
((somaxconn >= 4096)) || log "提示：net.core.somaxconn=${somaxconn}，api socket 的 Backlog=4096 会被截断；全机参数，按需装 sysctl/90-somaxconn.conf"

if [[ -z $VERSION ]]; then
    if $DEPLOYED; then
        reload_gateway
        log "同步完成。发布新版本：$ROOT/bin/rollout.sh <版本>"
    else
        log "同步完成（网关配置启动后才 reload）。首次启动：$0 <版本>"
    fi
    exit 0
fi

# ---- 首次启动
# fail <单元> <日志标识> <说明>：停掉失败的单元（Restart= 会一直重试），带上最后几行日志退出。
fail() {
    systemctl stop "$1" 2>/dev/null || true
    die "$3；最后的日志（journalctl -t $2）：
$(journalctl -t "$2" -n 5 -o cat --no-pager 2>/dev/null)"
}
$DEPLOYED && die "已经部署过（$API.socket 在运行）：发布新版本用 $ROOT/bin/rollout.sh $VERSION"
[[ -x $ROOT/releases/$VERSION/api && -x $ROOT/releases/$VERSION/worker ]] ||
    die "$ROOT/releases/$VERSION 下缺少 api/worker：先上传（release.sh 会做）"

ln -sfn "releases/$VERSION" "$ROOT/current.tmp"
mv -T "$ROOT/current.tmp" "$ROOT/current"
log "current → releases/$VERSION"

log "执行迁移"
systemctl start "$NAME-migrate@$VERSION" || fail "$NAME-migrate@$VERSION" "$NAME-migrate" "迁移失败"

log "启动 worker"
systemctl enable --quiet "$NAME-worker"
systemctl restart "$NAME-worker"
deadline=$((SECONDS + 60))
until curl -fs -o /dev/null --max-time 2 "http://127.0.0.1:$WORKER_PORT/healthz"; do
    ((SECONDS < deadline)) || fail "$NAME-worker" "$NAME-worker" "worker 60s 内没有就绪"
    sleep 1
done

log "启动 $API.socket、$API@1（等待 READY：依赖检查通过）"
systemctl enable --quiet --now "$API.socket"
systemctl enable --quiet "$API@1"
systemctl start "$API@1" || fail "$API@1" "$API-1" "$API@1 启动失败"
curl -fs -o /dev/null --max-time 5 "http://127.0.0.1:$API_PORT/readyz" || fail "$API@1" "$API-1" "/readyz 不是 200"

reload_gateway force
log "首次部署完成：版本 ${VERSION}。之后发布用 $ROOT/bin/rollout.sh <版本>（或本机的 release.sh）"
[[ $ADMIN == true ]] && log "创建后台超级管理员：$ROOT/bin/app-cmd staff create -username root（临时密码只输出这一次）"
exit 0
