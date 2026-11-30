#!/usr/bin/env bash
set -euo pipefail
VERSION="${VERSION:-${1:-}}"
if [ -z "$VERSION" ]; then
	echo "用法：scripts/starter-upgrade.sh <tag> [CONTINUE=1]" >&2
	exit 2
fi
if [ -z "${TARGET_ROOT:-}" ]; then
	echo "TARGET_ROOT 未设置" >&2
	exit 2
fi
project_root="${PROJECT_ROOT:-$PWD}"
cd "$TARGET_ROOT"
args=(-version "$VERSION" -project-root "$project_root" -target-root "$TARGET_ROOT")
if [ -n "${CONTINUE:-}" ]; then
	args+=(-continue)
fi
# 项目里的入口脚本可能是旧版本，不认识这个选项，所以经环境变量传：make 命令行上的变量和 shell 里导出的变量都会继承下来。
if [ -n "${SKIP_MODULE_CHECK:-}" ]; then
	args+=(-skip-module-check)
fi
exec go run ./tools/starter upgrade ${args[@]+"${args[@]}"}
