# shellcheck shell=bash
# run-local.sh 和 test-integration.sh 共用的函数，由它们 source，不单独执行。
# 兼容 macOS 自带的 bash 3.2。

# warn_low_container_memory 在容器引擎可用内存不足 4 GiB 时提醒。macOS 上的引擎跑在虚拟机里（colima 默认只给 2 GiB），
# 构建镜像时编译 Go、再加上集成测试的 Postgres 容器，内存不够时编译器被内核杀掉，只报 "signal: killed"，看不出原因。
# 只提醒不退出：内存够不够还取决于同时在跑什么。
warn_low_container_memory() {
	local mem
	mem="$(docker info --format '{{.MemTotal}}' 2>/dev/null || true)"
	case "$mem" in
	'' | *[!0-9]*) return 0 ;;
	esac
	[ "$mem" -ge $((4 * 1024 * 1024 * 1024)) ] && return 0
	echo "警告：容器引擎只有 $((mem / 1024 / 1024)) MiB 内存，构建镜像、跑集成测试时编译器可能被杀掉（signal: killed）。" >&2
	echo "  调到 4 GiB 以上：colima 用 colima stop && colima start --cpu 4 --memory 8；Docker Desktop 在 Settings → Resources；" >&2
	echo "  Podman 用 podman machine set --memory 8192（先 podman machine stop）。" >&2
}
