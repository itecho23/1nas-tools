#!/bin/sh
# 1NAS-TOOLS 独立应用安装脚本（零面板模式）。
#
# 无需部署 1NAS-TOOLS 面板、不建 systemd、不初始化数据库，直接从应用目录导出或启动
# 单个 Docker Compose 应用。只使用 POSIX sh 语法（兼容 dash / bash / BusyBox ash）。
#
# 用法示例：
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- list
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- info jellyfin
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- render jellyfin --dir ./jellyfin
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- up jellyfin --dir /srv/jellyfin -y
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- jellyfin --dir ./jellyfin -y
#
# 安全校验：
#   如本机未找到支持 `app` 子命令的 1nas-tools 二进制，脚本会下载对应架构的
#   Release 压缩包、SHA256SUMS 与 SHA256SUMS.sig，使用内嵌公钥完成 Ed25519 签名与
#   SHA-256 摘要校验后再执行；默认运行在临时目录并在退出时自动清理（传 --cache 可缓存复用）。
set -eu

LC_ALL=C
export LC_ALL

# 发布签名公钥（与 internal/catalog/signing/keys/1nas-2026.pub 一致，
# deploy/test/installer/pubkey_check.sh 会核对一致性）。
INSTALLER_KEY_1_ID='1nas-2026'
INSTALLER_KEY_1_PEM='-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAs3Vjb2UrrUJg8DuGG7M990lCPpT+WKf63rxwCkkOxyY=
-----END PUBLIC KEY-----'
INSTALLER_KEY_1_RAW='s3Vjb2UrrUJg8DuGG7M990lCPpT+WKf63rxwCkkOxyY='

BASE_URL_DEFAULT='https://github.com/itecho23/1nas-tools/releases'
GITHUB_PROXY_FALLBACKS_DEFAULT='https://ghfast.top/ https://hk.gh-proxy.com/ https://cdn.gh-proxy.com/ https://gh-proxy.org/ https://gh-proxy.com/'

TMP=
ARCH=
DOWNLOADER=
SHA_TOOL=
ACTIVE_PROXY=
MIRROR_EXPLICIT=0
BASE_URL=${APP_CLI_MIRROR:-$BASE_URL_DEFAULT}
REQUESTED_VERSION=${APP_CLI_VERSION:-}
CACHE_BIN=${APP_CLI_CACHE:-0}
NO_REUSE=${APP_CLI_NO_REUSE:-0}
BIN_PATH=
RELEASE_VERSION=
RELEASE_FILE=
RELEASE_DIGEST=
ARCHIVE_PATH=

if [ -n "${APP_CLI_MIRROR:-}" ]; then
	MIRROR_EXPLICIT=1
fi

info() {
	printf '==> %s\n' "$*" >&2
}

warn() {
	printf 'app.sh: %s\n' "$*" >&2
}

die() {
	printf 'app.sh: 错误：%s\n' "$*" >&2
	exit 1
}

cleanup() {
	if [ -n "$TMP" ] && [ -d "$TMP" ]; then
		rm -rf "$TMP" 2>/dev/null || true
	fi
}

trap cleanup EXIT INT TERM

usage() {
	cat <<'EOF'
1NAS-TOOLS 独立 Docker 应用安装器（无需部署 1NAS-TOOLS 面板）

用法:
  app.sh [脚本选项] list [--category <分类>] [--search <关键词>]
  app.sh [脚本选项] info <应用ID>
  app.sh [脚本选项] render <应用ID> [部署选项]
  app.sh [脚本选项] up <应用ID> [部署选项]      (别名: install / run，也可直接省略 up)
  app.sh [脚本选项] down [项目目录] [--remove-files]

脚本选项（放在子命令之前）:
  --cli-version <版本>   指定下载的 1nas-tools 版本（默认 latest）
  --cli-mirror <URL>     指定 Release 下载镜像根地址
  --cache                缓存已校验的二进制到 ~/.cache/1nas-tools/bin 以便下次秒启
  --no-reuse             忽略本机已有 1nas-tools，强制重新下载并校验

常用部署选项（透传给 1nas-tools app）:
  --dir <目录>           项目目录（up 默认 ./<应用ID>）
  --name <名称>          容器与 Compose 项目名称
  --port <名称>=<端口>   覆盖端口（可重复，如 --port web=8096）
  --mount <名称>=<路径>  覆盖挂载（可重复，如 --mount media=/mnt/media）
  --env <键>=<值>        覆盖环境变量或预设密钥（可重复）
  --bind <IP>            绑定 IP（默认 0.0.0.0）
  --no-mirror            禁用国内 Docker 镜像加速回退
  --overwrite            覆盖目标目录已有的 compose.yaml
  -y, --accept-risks     确认高权限风险

示例:
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- list --search jellyfin
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- jellyfin --dir ./jellyfin
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- render gitea --dir ./gitea
EOF
}

validate_version_arg() {
	case $1 in
	'' | *[!0-9A-Za-z.+-]* | .* | *..* )
		die "版本号不合法：$1"
		;;
	esac
}

detect_arch() {
	_os=$(uname -s 2>/dev/null || true)
	if [ "$_os" != Linux ]; then
		die "远程下载仅支持 Linux 主机（当前系统：$_os）；如需在 macOS/其他系统使用，请通过 APP_CLI_BIN 指定本机编译的 1nas-tools 二进制"
	fi
	_m=$(uname -m 2>/dev/null || true)
	case $_m in
	x86_64 | amd64) ARCH=amd64 ;;
	aarch64 | arm64) ARCH=arm64 ;;
	*) die "不支持的 CPU 架构：$_m（仅支持 amd64 与 arm64）" ;;
	esac
}

check_tools() {
	if command -v curl >/dev/null 2>&1; then
		DOWNLOADER=curl
	elif command -v wget >/dev/null 2>&1; then
		DOWNLOADER=wget
	else
		die "缺少 curl 或 wget，无法下载发布包"
	fi
	if command -v sha256sum >/dev/null 2>&1; then
		SHA_TOOL=sha256sum
	elif command -v openssl >/dev/null 2>&1; then
		SHA_TOOL=openssl
	else
		die "缺少 sha256sum 或 openssl，无法校验文件摘要"
	fi
	if ! command -v tar >/dev/null 2>&1; then
		die "缺少 tar，无法解压发布包"
	fi
}

binary_supports_app() {
	_candidate=$1
	[ -n "$_candidate" ] && [ -x "$_candidate" ] && "$_candidate" app help >/dev/null 2>&1
}

find_reusable_binary() {
	if [ -n "${APP_CLI_BIN:-}" ]; then
		if binary_supports_app "$APP_CLI_BIN"; then
			BIN_PATH=$APP_CLI_BIN
			return 0
		fi
		die "APP_CLI_BIN=$APP_CLI_BIN 不可执行或不支持 app 子命令"
	fi
	if [ "$NO_REUSE" -eq 1 ] || [ -n "$REQUESTED_VERSION" ]; then
		return 1
	fi
	_from_path=$(command -v 1nas-tools 2>/dev/null || true)
	for _cand in \
		"$_from_path" \
		"/opt/1nas-tools/bin/1nas-tools" \
		"/usr/local/bin/1nas-tools" \
		"${XDG_CACHE_HOME:-${HOME:-/tmp}/.cache}/1nas-tools/bin/latest/1nas-tools"
	do
		if [ -n "$_cand" ] && binary_supports_app "$_cand"; then
			BIN_PATH=$_cand
			return 0
		fi
	done
	return 1
}

write_embedded_keys() {
	_key_dir="$TMP/keys"
	mkdir -p "$_key_dir"
	if [ -n "${APP_TEST_PUB_PEM:-}" ] && [ -n "${APP_TEST_KEY_ID:-}" ]; then
		cp "$APP_TEST_PUB_PEM" "$_key_dir/$APP_TEST_KEY_ID.pem"
		return 0
	fi
	printf '%s\n' "$INSTALLER_KEY_1_PEM" >"$_key_dir/$INSTALLER_KEY_1_ID.pem"
}

download_once() {
	_url=$1
	_dest=$2
	case $_url in
	file://*)
		cp "${_url#file://}" "$_dest"
		return $?
		;;
	esac
	if [ "$DOWNLOADER" = curl ]; then
		curl -fsSL --retry 2 --connect-timeout 15 --speed-time 25 --speed-limit 10240 -o "$_dest" "$_url"
	else
		wget -q --tries=2 --timeout=25 -O "$_dest" "$_url"
	fi
}

looks_like_html() {
	_head=$(head -c 64 "$1" 2>/dev/null | tr 'A-Z' 'a-z' || true)
	case $_head in
	*'<!doctype html'* | *'<html'*) return 0 ;;
	*) return 1 ;;
	esac
}

download_file() {
	_orig_url=$1
	_dest=$2
	if [ -n "$ACTIVE_PROXY" ] && [ "$MIRROR_EXPLICIT" -eq 0 ]; then
		case $_orig_url in
		https://github.com/*)
			if download_once "${ACTIVE_PROXY}${_orig_url}" "$_dest" && [ -s "$_dest" ] && ! looks_like_html "$_dest"; then
				return 0
			fi
			rm -f "$_dest" || true
			ACTIVE_PROXY=
			;;
		esac
	fi

	if download_once "$_orig_url" "$_dest" && [ -s "$_dest" ]; then
		if [ "$MIRROR_EXPLICIT" -ne 0 ] || ! looks_like_html "$_dest"; then
			return 0
		fi
		rm -f "$_dest" || true
	fi

	if [ "$MIRROR_EXPLICIT" -ne 0 ]; then
		return 1
	fi
	case $_orig_url in
	https://github.com/*) ;;
	*) return 1 ;;
	esac

	_proxies=${PANEL_RELEASE_MIRRORS:-$GITHUB_PROXY_FALLBACKS_DEFAULT}
	case $_proxies in
	off | none | false | 0 | disabled) return 1 ;;
	esac
	_proxies=$(printf '%s' "$_proxies" | tr ',' ' ')
	for _proxy in $_proxies; do
		case $_proxy in
		https://*) ;;
		*) continue ;;
		esac
		_proxy="${_proxy%/}/"
		warn "直连下载失败，尝试备用镜像 ${_proxy}"
		if download_once "${_proxy}${_orig_url}" "$_dest" && [ -s "$_dest" ] && ! looks_like_html "$_dest"; then
			ACTIVE_PROXY=$_proxy
			return 0
		fi
		rm -f "$_dest" || true
	done
	return 1
}

download_or_die() {
	if ! download_file "$1" "$2"; then
		die "下载失败：$1（请检查网络或通过 --cli-mirror 指定镜像）"
	fi
}

sha256_of() {
	if [ "$SHA_TOOL" = sha256sum ]; then
		_digest=$(sha256sum "$1")
		_digest=${_digest%% *}
	else
		_digest=$(openssl dgst -sha256 "$1")
		_digest=${_digest##* }
	fi
	printf '%s' "$_digest" | tr 'A-F' 'a-f'
}

verify_signature() {
	_sig_sums=$1
	_sig_file=$2
	if ! command -v openssl >/dev/null 2>&1; then
		die "缺少 openssl，无法校验发布包 Ed25519 签名"
	fi
	_sig_keyid=$(sed -n 's/.*"keyId"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$_sig_file" | head -n 1)
	_sig_value=$(sed -n 's/.*"signature"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$_sig_file" | head -n 1)
	case $_sig_keyid in
	'' | *[!a-z0-9._-]*) die "SHA256SUMS.sig 中的 keyId 不合法" ;;
	esac
	case $_sig_value in
	'' | *[!A-Za-z0-9+/=]*) die "SHA256SUMS.sig 中的签名值不合法" ;;
	esac
	_key_file="$TMP/keys/$_sig_keyid.pem"
	if [ ! -f "$_key_file" ]; then
		die "SHA256SUMS.sig 使用了未内置的公钥（$_sig_keyid），请更新脚本"
	fi
	if ! printf '%s' "$_sig_value" | openssl base64 -d -A >"$TMP/sig.bin" 2>/dev/null; then
		die "无法解码 SHA256SUMS.sig 签名"
	fi
	if ! openssl pkeyutl -verify -pubin -inkey "$_key_file" -rawin -in "$_sig_sums" -sigfile "$TMP/sig.bin" >/dev/null 2>&1; then
		die "SHA256SUMS 签名校验失败，发布包可能被篡改"
	fi
}

download_verified_binary() {
	detect_arch
	check_tools
	TMP=$(mktemp -d "${TMPDIR:-/tmp}/1nas-app-cli.XXXXXX")
	write_embedded_keys

	if [ -n "$REQUESTED_VERSION" ]; then
		validate_version_arg "$REQUESTED_VERSION"
		_base="$BASE_URL/download/v$REQUESTED_VERSION"
	else
		_base="$BASE_URL/latest/download"
	fi

	info "获取独立运行组件（不安装 1NAS-TOOLS 面板）"
	download_or_die "$_base/SHA256SUMS" "$TMP/SHA256SUMS"
	download_or_die "$_base/SHA256SUMS.sig" "$TMP/SHA256SUMS.sig"
	verify_signature "$TMP/SHA256SUMS" "$TMP/SHA256SUMS.sig"

	_pattern="^[0-9a-f]{64}  1nas-tools_[0-9A-Za-z.+-]+_linux_${ARCH}\.tar\.gz$"
	_line=$(grep -E "$_pattern" "$TMP/SHA256SUMS" | head -n 1 || true)
	if [ -z "$_line" ]; then
		die "SHA256SUMS 中未找到 linux/$ARCH 的发布包"
	fi
	RELEASE_DIGEST=${_line%% *}
	RELEASE_FILE=${_line##*  }
	RELEASE_VERSION=${RELEASE_FILE#1nas-tools_}
	RELEASE_VERSION=${RELEASE_VERSION%_linux_"$ARCH".tar.gz}
	validate_version_arg "$RELEASE_VERSION"

	ARCHIVE_PATH="$TMP/$RELEASE_FILE"
	download_or_die "$BASE_URL/download/v$RELEASE_VERSION/$RELEASE_FILE" "$ARCHIVE_PATH"
	_actual=$(sha256_of "$ARCHIVE_PATH")
	if [ "$_actual" != "$RELEASE_DIGEST" ]; then
		rm -f "$ARCHIVE_PATH" || true
		die "$RELEASE_FILE 摘要校验失败（期望 $RELEASE_DIGEST，实际 $_actual）"
	fi

	if tar -tzf "$ARCHIVE_PATH" 2>/dev/null | grep -E '(^/|(^|/)\.\.(/|$))' >/dev/null 2>&1; then
		die "压缩包包含不安全路径，拒绝解压"
	fi
	mkdir -p "$TMP/unpack"
	tar -xzf "$ARCHIVE_PATH" -C "$TMP/unpack" || die "解压发布包失败"
	_stem=${RELEASE_FILE%.tar.gz}
	_bin="$TMP/unpack/$_stem/1nas-tools"
	if [ -L "$_bin" ] || [ ! -f "$_bin" ]; then
		die "发布包中缺少合法的 1nas-tools 可执行文件"
	fi
	chmod 0755 "$_bin"

	if [ "$CACHE_BIN" -eq 1 ]; then
		_cache_dir="${XDG_CACHE_HOME:-${HOME:-/tmp}/.cache}/1nas-tools/bin/latest"
		if mkdir -p "$_cache_dir" 2>/dev/null; then
			cp "$_bin" "$_cache_dir/1nas-tools.new" && chmod 0755 "$_cache_dir/1nas-tools.new" && mv -f "$_cache_dir/1nas-tools.new" "$_cache_dir/1nas-tools"
			BIN_PATH="$_cache_dir/1nas-tools"
			info "已缓存组件到 $BIN_PATH"
			return 0
		fi
	fi
	BIN_PATH=$_bin
}

main() {
	while [ "$#" -gt 0 ]; do
		case $1 in
		--cli-version)
			[ "$#" -ge 2 ] || die "--cli-version 缺少参数"
			REQUESTED_VERSION=$2
			shift 2
			;;
		--cli-version=*)
			REQUESTED_VERSION=${1#--cli-version=}
			shift
			;;
		--cli-mirror)
			[ "$#" -ge 2 ] || die "--cli-mirror 缺少参数"
			BASE_URL=${2%/}
			MIRROR_EXPLICIT=1
			shift 2
			;;
		--cli-mirror=*)
			BASE_URL=${1#--cli-mirror=}
			BASE_URL=${BASE_URL%/}
			MIRROR_EXPLICIT=1
			shift
			;;
		--cache)
			CACHE_BIN=1
			shift
			;;
		--no-reuse)
			NO_REUSE=1
			shift
			;;
		-h | --help | help)
			usage
			exit 0
			;;
		--)
			shift
			break
			;;
		*)
			break
			;;
		esac
	done

	if [ "$#" -eq 0 ]; then
		usage
		exit 0
	fi

	if ! find_reusable_binary; then
		download_verified_binary
	fi
	if ! binary_supports_app "$BIN_PATH"; then
		die "当前 1nas-tools 二进制版本过旧，不支持独立应用安装（请更新 Release 或升级版本）"
	fi

	case $1 in
	list | ls | info | show | render | export | up | install | run | down | stop | rm | help)
		"$BIN_PATH" app "$@"
		;;
	-*)
		die "未知脚本参数：$1（运行 app.sh --help 查看用法）"
		;;
	*)
		# 快捷写法：app.sh jellyfin --dir ./jellyfin -> 1nas-tools app up jellyfin --dir ./jellyfin
		"$BIN_PATH" app up "$@"
		;;
	esac
}

main "$@"
