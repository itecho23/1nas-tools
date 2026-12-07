#!/bin/sh
# 1NAS-TOOLS 的唯一编译入口。
#
# 用法：./build.sh [--os linux|darwin]... [--arch amd64|arm64]... [--skip-web] [--archive] [--out 目录]
#
# 环境变量：
#   VERSION       版本号（未设置时取 git describe --tags --always --dirty，去掉前缀 v；
#                 无法获取时回退到 0.0.0-dev）
#   UPDATE_REPO   官方构建的 owner/repo，注入 main.updateRepo
#   GO            go 命令（默认 go）
#   PNPM          pnpm 命令（默认 pnpm）
set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
cd "$SCRIPT_DIR" || exit 1

GO=${GO:-go}
PNPM=${PNPM:-pnpm}
UPDATE_REPO=${UPDATE_REPO:-itecho23/1nas-tools}

OUT=release
SKIP_WEB=0
ARCHIVE=0
OSES=
ARCHES=
CURRENT_STEP=
WORK_DIR=
LIST_FILE=

usage() {
	cat <<'EOF'
用法：./build.sh [选项]

选项：
  --os <linux|darwin>    目标系统，可重复；默认 linux
  --arch <amd64|arm64>   目标架构，可重复；默认 amd64 与 arm64
  --skip-web             跳过 pnpm install/build，使用已有 web/dist
  --archive              额外生成 1nas-tools_<版本>_<系统>_<架构>.tar.gz（需要 GNU tar）
  --out <目录>           输出目录，默认 release/
  -h, --help             显示本帮助
EOF
}

say() {
	printf '==> %s\n' "$1"
}

step() {
	CURRENT_STEP=$1
	say "$1"
}

die() {
	printf 'build.sh: %s\n' "$1" >&2
	exit 1
}

on_exit() {
	status=$?
	if [ "$status" -ne 0 ] && [ -n "$CURRENT_STEP" ]; then
		printf 'build.sh: 步骤 %s 失败\n' "$CURRENT_STEP" >&2
	fi
	if [ -n "$WORK_DIR" ] && [ -d "$WORK_DIR" ]; then
		rm -rf "$WORK_DIR"
	fi
	if [ -n "$LIST_FILE" ] && [ -f "$LIST_FILE" ]; then
		rm -f "$LIST_FILE"
	fi
	exit "$status"
}

trap on_exit EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

while [ $# -gt 0 ]; do
	case $1 in
	--os)
		[ $# -ge 2 ] || die '--os 需要一个参数（linux 或 darwin）'
		case $2 in
		linux | darwin) ;;
		*) die "不支持的系统 $2（允许 linux、darwin）" ;;
		esac
		OSES="$OSES $2"
		shift 2
		;;
	--arch)
		[ $# -ge 2 ] || die '--arch 需要一个参数（amd64 或 arm64）'
		case $2 in
		amd64 | arm64) ;;
		*) die "不支持的架构 $2（允许 amd64、arm64）" ;;
		esac
		ARCHES="$ARCHES $2"
		shift 2
		;;
	--skip-web)
		SKIP_WEB=1
		shift
		;;
	--archive)
		ARCHIVE=1
		shift
		;;
	--out)
		[ $# -ge 2 ] || die '--out 需要一个目录参数'
		OUT=$2
		shift 2
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		printf 'build.sh: 未知参数 %s\n' "$1" >&2
		usage >&2
		exit 2
		;;
	esac
done

if [ -z "$OSES" ]; then
	OSES=' linux'
fi
if [ -z "$ARCHES" ]; then
	ARCHES=' amd64 arm64'
fi

if [ -z "${VERSION:-}" ]; then
	if VERSION=$(git describe --tags --always --dirty 2>/dev/null) && [ -n "$VERSION" ]; then
		VERSION=${VERSION#v}
	else
		VERSION=0.0.0-dev
	fi
fi

step '检查工具'
command -v "$GO" >/dev/null 2>&1 || die "缺少工具 $GO"
if [ "$SKIP_WEB" -eq 0 ]; then
	command -v "$PNPM" >/dev/null 2>&1 || die "缺少工具 $PNPM"
fi

TAR_CMD=
if [ "$ARCHIVE" -eq 1 ]; then
	if command -v gtar >/dev/null 2>&1; then
		TAR_CMD=gtar
	elif tar --version 2>/dev/null | grep -q 'GNU tar'; then
		TAR_CMD=tar
	else
		die '缺少工具 gtar（打包 Release_Archive 需要 GNU tar；macOS 可通过 brew install gnu-tar 安装）'
	fi
	# gzip -n 不写入时间戳，保证两次构建的压缩包逐字节相同（Requirement 19.1）。
	command -v gzip >/dev/null 2>&1 || die '缺少工具 gzip'
fi

step '构建前端'
if [ "$SKIP_WEB" -eq 1 ]; then
	printf '    跳过 pnpm（--skip-web），使用已有 web/dist\n'
else
	(cd web && "$PNPM" install --frozen-lockfile && "$PNPM" build) || exit 1
fi

step '同步内嵌前端'
[ -f web/dist/index.html ] || die 'web/dist/index.html 不存在，请先构建前端（去掉 --skip-web）'
mkdir -p internal/webassets/dist
for entry in internal/webassets/dist/* internal/webassets/dist/.[!.]* internal/webassets/dist/..?*; do
	[ -e "$entry" ] || [ -L "$entry" ] || continue
	case $entry in
	*/'.gitkeep') continue ;;
	esac
	rm -rf "$entry"
done
cp -R web/dist/. internal/webassets/dist/

step '编译面板'
mkdir -p "$OUT"
for os in $OSES; do
	for arch in $ARCHES; do
		printf '    %s/%s -> %s/1nas-tools_%s_%s\n' "$os" "$arch" "$OUT" "$os" "$arch"
		CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$GO" build -trimpath \
			-ldflags "-s -w -X main.version=$VERSION -X main.updateRepo=$UPDATE_REPO" \
			-o "$OUT/1nas-tools_${os}_${arch}" ./cmd/panel
	done
done

if [ "$ARCHIVE" -eq 1 ]; then
	step '打包 Release_Archive'
	WORK_DIR=$(mktemp -d)
	OUT_ABS=$(CDPATH='' cd -- "$OUT" && pwd)
	for os in $OSES; do
		for arch in $ARCHES; do
			name="1nas-tools_${VERSION}_${os}_${arch}"
			dir="$WORK_DIR/$name"
			mkdir -p "$dir"
			cp "$OUT/1nas-tools_${os}_${arch}" "$dir/1nas-tools"
			chmod 0755 "$dir/1nas-tools"
			if [ "$os" = linux ]; then
				sed -e 's|@INSTALL_DIR@|/opt/1nas-tools|g' \
					-e 's|@DATA_DIR@|/var/lib/1nas-tools|g' \
					deploy/systemd/1nas-tools.service >"$dir/1nas-tools.service"
				if [ -f deploy/install.sh ]; then
					cp deploy/install.sh "$dir/install.sh"
					chmod 0755 "$dir/install.sh"
				fi
			fi
			cp LICENSE NOTICE README.md "$dir/"
			printf '    %s.tar.gz\n' "$name"
			(cd "$WORK_DIR" && "$TAR_CMD" -cf - \
				--sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner "$name" \
				| gzip -n >"$OUT_ABS/$name.tar.gz")
			rm -rf "$dir"
		done
	done
	rm -rf "$WORK_DIR"
	WORK_DIR=
fi

step '生成 SHA256SUMS'
LIST_FILE=$(mktemp)
{
	for os in $OSES; do
		for arch in $ARCHES; do
			printf '1nas-tools_%s_%s\n' "$os" "$arch"
		done
	done
	if [ "$ARCHIVE" -eq 1 ]; then
		for os in $OSES; do
			for arch in $ARCHES; do
				printf '1nas-tools_%s_%s_%s.tar.gz\n' "$VERSION" "$os" "$arch"
			done
		done
	fi
} | LC_ALL=C sort >"$LIST_FILE"
if command -v sha256sum >/dev/null 2>&1; then
	(cd "$OUT" && while IFS= read -r file; do sha256sum "$file"; done <"$LIST_FILE" >SHA256SUMS)
else
	(cd "$OUT" && while IFS= read -r file; do shasum -a 256 "$file"; done <"$LIST_FILE" >SHA256SUMS)
fi
rm -f "$LIST_FILE"
LIST_FILE=

printf '\n版本 %s，输出目录 %s\n' "$VERSION" "$OUT"
