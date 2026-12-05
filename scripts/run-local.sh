#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

COMPOSE=${COMPOSE:-"docker compose -f deploy/docker-compose.yml"}
ADMIN_URL=${ADMIN_URL:-http://localhost:8081}
ADMIN_USERNAME=${ADMIN_USERNAME:-root}

. scripts/lib-container.sh
warn_low_container_memory

# socktainer（Apple Container 的 Docker API）同时构建 api、worker 两个镜像时，发送构建上下文会报
# "archive/tar: invalid tar header"，单独构建正常，所以在 socktainer 下串行构建；已设置时尊重用户的值。
if [ -z "${COMPOSE_PARALLEL_LIMIT:-}" ] &&
	[ "$(docker version --format '{{.Server.Platform.Name}}' 2>/dev/null || true)" = "socktainer" ]; then
	export COMPOSE_PARALLEL_LIMIT=1
fi

$COMPOSE up -d --build

attempt=0
until curl -sf "$ADMIN_URL/readyz" >/dev/null; do
	attempt=$((attempt + 1))
	if [ "$attempt" -ge 30 ]; then
		echo "后台在 60 秒内没有就绪，API 日志如下：" >&2
		$COMPOSE logs api
		exit 1
	fi
	sleep 2
done

password=""
if credentials="$($COMPOSE run --rm --no-deps api staff create -username "$ADMIN_USERNAME" 2>&1)"; then
	password="$(printf '%s\n' "$credentials" | sed -n 's/^临时密码.*：//p' | tr -d '\r')"
	if [ -z "$password" ]; then
		echo "无法从 staff 命令输出中读取临时密码" >&2
		exit 1
	fi
else
	case "$credentials" in
	*"api staff create: username_taken:"*) ;;
	*)
		printf '%s\n' "$credentials" >&2
		exit 1
		;;
	esac
fi

printf '\n后台地址：%s\n用户名：%s\n' "$ADMIN_URL" "$ADMIN_USERNAME"
if [ -n "$password" ]; then
	printf '临时密码：%s\n首次登录后必须修改密码。\n' "$password"
else
	printf '账号已存在，密码未修改。\n'
fi
