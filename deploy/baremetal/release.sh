#!/usr/bin/env bash
# 在本机构建并发布到裸机（systemd + OpenResty），见 docs/agents/deploy-ci.md 的"裸机发布"。
#
#   release.sh --host <ssh 目标> --rendered <render.sh 的输出目录> [--install [--skip-gateway]] [--version <版本>]
#              [--arch amd64|arm64] [--keep 5]
#
# 1. 构建：后台前端（pnpm build，嵌进 api）→ api、worker（linux/<arch>、CGO_ENABLED=0，版本号经 -ldflags 进日志）；
# 2. 上传到 <root>/releases/<版本>/。这个版本正在使用（current 或 rollout.sh 的退回目标）时拒绝覆盖，换个版本号；
# 3. --install：再上传渲染目录、执行其中的 install.sh。没部署过时安装并首次启动；部署过时同步配置文件，再用 rollout.sh 发布。
#    首次部署第一次执行时 install.sh 会生成 app.env 并停下：到服务器上填好后，原样重跑这条命令；
#    --skip-gateway 透传给 install.sh：不改网关配置、不 reload（网关由别人维护，或在服务器上手工改过不想被覆盖）；
#    不带 --install：只发布二进制（rollout.sh <版本>），本来就不碰网关。改了渲染结果（端口以外）时带上 --install；
#    版本就是当前版本时，--install 只同步渲染出的文件，不构建、不上传、不 rollout；
# 4. 成功后 releases/ 只保留最近 --keep 个版本，current 和退回目标不删。
#
# <版本> 默认 git describe --tags --always；工作区有未提交的改动时拒绝，除非用 --version 显式指定。
# 远端用户不是 root 时经 sudo -n 执行。发布中途 ssh 断开会中断 rollout.sh（已提交给 systemd 的操作会继续），网络不稳时
# 登录服务器在 tmux 里执行 <root>/bin/rollout.sh <版本>：重跑会先收敛实例状态。
set -euo pipefail

log() { printf '[release %s] %s\n' "$(date +%T)" "$*"; }
die() {
    log "失败：$*"
    exit 1
}

HOST='' RENDERED='' VERSION='' ARCH=amd64 KEEP=5 INSTALL=false SKIP_GATEWAY=
while (($#)); do
    case $1 in
    --host) HOST=${2:-} ;;
    --rendered) RENDERED=${2:-} ;;
    --version) VERSION=${2:-} ;;
    --arch) ARCH=${2:-} ;;
    --keep) KEEP=${2:-} ;;
    --install)
        INSTALL=true
        shift
        continue
        ;;
    --skip-gateway)
        SKIP_GATEWAY=--skip-gateway # 不用数组：macOS 自带的 bash 3.2 在 set -u 下展开空数组会报 unbound variable
        shift
        continue
        ;;
    *) die "未知参数 $1" ;;
    esac
    shift 2 || die "$1 缺少值"
done
[[ -n $HOST ]] || die "缺少 --host"
[[ -r $RENDERED/deploy.env && -x $RENDERED/install.sh ]] || die "--rendered 必须是 render.sh 的输出目录（有 deploy.env、install.sh）：$RENDERED"
[[ $ARCH == amd64 || $ARCH == arm64 ]] || die "--arch 只能是 amd64 或 arm64"
[[ $KEEP =~ ^[1-9][0-9]*$ ]] || die "--keep 必须是正整数"
[[ -z $SKIP_GATEWAY ]] || $INSTALL || die "--skip-gateway 只和 --install 一起用：不带 --install 的发布本来就不碰网关"

REPO=$(cd "$(dirname "$0")/../.." && pwd)
NAME='' ROOT='' ADMIN=''
# shellcheck source=/dev/null
source "$RENDERED/deploy.env"
if [[ -z $VERSION ]]; then
    [[ -z $(git -C "$REPO" status --porcelain --untracked-files=no) ]] || die "工作区有未提交的改动：提交后再发，或用 --version 显式指定版本"
    VERSION=$(git -C "$REPO" describe --tags --always)
fi
[[ $VERSION =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || die "版本号只能含字母数字和 ._-：$VERSION"

# remote <脚本>：在目标机器上以 root 执行一段 bash（经 stdin 传入，不经远端 shell 的引号解析）。
SUDO=''
[[ $(ssh "$HOST" id -u) == 0 ]] || SUDO='sudo -n'
# shellcheck disable=SC2029 # $SUDO 要在本机展开
remote() { ssh "$HOST" "$SUDO bash -s" <<<"set -euo pipefail; $1"; }

DEPLOYED=false
remote "systemctl is-active --quiet $NAME-api.socket" && DEPLOYED=true
$DEPLOYED || $INSTALL || die "$NAME 还没部署过：首次部署加 --install"
# 已部署且这个版本就是当前版本：没有二进制要换，--install 时只同步渲染出的文件（改了网关配置、单元等），不 rollout。
SYNC_ONLY=false
if $DEPLOYED && [[ $(remote "readlink $ROOT/current || true") == "releases/$VERSION" ]]; then
    $INSTALL || die "$VERSION 已经是当前版本：要同步改过的渲染结果加 --install，要发新版本先提交或换 --version"
    SYNC_ONLY=true
fi
if $SYNC_ONLY; then
    log "目标 ${HOST}，项目 ${NAME}，版本 ${VERSION} 已是当前版本：只同步渲染出的文件"
else
    log "目标 ${HOST}，项目 ${NAME}，版本 ${VERSION}（$($DEPLOYED && echo 已部署，发布新版本 || echo 首次部署)）"
fi

if ! $SYNC_ONLY; then
    # ---- 构建
    BUILD=$(mktemp -d)
    trap 'rm -rf "$BUILD"' EXIT
    if [[ $ADMIN == true ]]; then
        log "构建后台前端"
        (cd "$REPO/web/admin" && pnpm install --frozen-lockfile --silent && pnpm build) >"$BUILD/web.log" 2>&1 ||
            die "后台前端构建失败：$(tail -n 20 "$BUILD/web.log")"
    fi
    log "构建 api、worker（linux/${ARCH}）"
    ldflags="-X app.local/internal/platform/buildinfo.version=$VERSION"
    for bin in api worker; do
        (cd "$REPO" && CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -trimpath -ldflags "$ldflags" -o "$BUILD/$bin" "./cmd/$bin")
    done

    # ---- 上传二进制：先解到临时目录，完整之后再换名，中断不会留下半个版本。
    DEST=$ROOT/releases/$VERSION
    # 已部署时不覆盖在用的版本：current 被兜底拉起、崩溃重启时会用到它，退回目标是失败时要切回去的。首次部署还没完成时
    # （中途失败后重跑）没有实例在服务，可以覆盖。
    if $DEPLOYED; then
        remote "
    cur=\$(readlink $ROOT/current 2>/dev/null || true)
    prev=\$(cat $ROOT/.rollout-prev 2>/dev/null || true)
    for used in \"\$cur\" \"\$prev\"; do
        if [[ \$used == releases/$VERSION ]]; then
            echo '版本 $VERSION 正在使用（current 或退回目标），不能覆盖：换个版本号' >&2
            exit 1
        fi
    done" || die "不能上传 $VERSION"
    fi
    log "上传到 $HOST:$DEST"
    # shellcheck disable=SC2029 # 路径在本机展开：deploy.env 和版本号都校验过，只含字母数字和 ._-/
    COPYFILE_DISABLE=1 tar -C "$BUILD" -czf - api worker |
        ssh "$HOST" "$SUDO bash -c 'set -e; install -d -m 755 $ROOT/releases; rm -rf $DEST.upload; mkdir $DEST.upload;
            tar -xzf - -C $DEST.upload --no-same-owner; chmod 755 $DEST.upload/api $DEST.upload/worker; rm -rf $DEST; mv $DEST.upload $DEST'"
fi

# ---- 安装 / 发布
if $INSTALL; then
    STAGE=/tmp/$NAME-install
    log "上传渲染目录到 $HOST:$STAGE"
    # shellcheck disable=SC2029 # 同上
    COPYFILE_DISABLE=1 tar -C "$RENDERED" -czf - . |
        ssh "$HOST" "$SUDO bash -c 'set -e; rm -rf $STAGE; mkdir -m 700 $STAGE; tar -xzf - -C $STAGE --no-same-owner'"
    if $DEPLOYED; then
        ssh -t "$HOST" "$SUDO bash $STAGE/install.sh $SKIP_GATEWAY"
        $SYNC_ONLY || ssh -t "$HOST" "$SUDO $ROOT/bin/rollout.sh $VERSION"
    else
        ssh -t "$HOST" "$SUDO bash $STAGE/install.sh $SKIP_GATEWAY $VERSION"
    fi
    remote "rm -rf $STAGE"
else
    ssh -t "$HOST" "$SUDO $ROOT/bin/rollout.sh $VERSION"
fi

# ---- 清理旧版本
remote "
cd $ROOT/releases
cur=\$(basename \"\$(readlink $ROOT/current)\")
prev=\$(basename \"\$(cat $ROOT/.rollout-prev 2>/dev/null || true)\" 2>/dev/null || true)
ls -1t | grep -v '\.upload\$' | tail -n +$((KEEP + 1)) | while read -r v; do
    [[ \$v == \"\$cur\" || \$v == \"\$prev\" ]] && continue
    rm -rf -- \"\$v\" && echo \"已删除旧版本 \$v\"
done"
log "完成：$NAME $VERSION"
