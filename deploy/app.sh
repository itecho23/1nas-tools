#!/bin/sh
# 1NAS-TOOLS 独立应用安装脚本（零面板模式，支持 Linux 与 macOS）。
#
# 无需部署 1NAS-TOOLS 面板、不建 systemd、不初始化数据库，直接从应用目录导出或启动
# 单个 Docker Compose 应用。只使用 POSIX sh 语法（兼容 dash / bash / zsh / BusyBox ash）。
#
# 用法示例：
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache list
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache info jellyfin
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache render jellyfin --dir ./jellyfin
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache up moviepilot --dir /srv/moviepilot
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache up jellyfin --dir ./jellyfin -y
#   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache jellyfin --dir ./jellyfin
#
# 安全校验：
#   如本机未找到支持 `app` 子命令的 1nas-tools 二进制，脚本会下载对应系统与架构的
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
# shellcheck disable=SC2034
INSTALLER_KEY_1_RAW='s3Vjb2UrrUJg8DuGG7M990lCPpT+WKf63rxwCkkOxyY='

BASE_URL_DEFAULT='https://github.com/itecho23/1nas-tools/releases'
GITHUB_PROXY_FALLBACKS_DEFAULT='https://ghfast.top/ https://hk.gh-proxy.com/ https://cdn.gh-proxy.com/ https://gh-proxy.org/ https://gh-proxy.com/'
# 本脚本所需的最低 1nas-tools CLI 版本（低于该版本的本地缓存将自动刷新，避免一直复用旧版无美化/无引导的二进制）。
MIN_CLI_VERSION='0.1.18'

TMP=
OS=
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

C_RESET=
C_DIM=
C_CYAN=
C_MID=
C_BLUE=
C_YELLOW=
C_RED=

init_colors() {
	C_RESET=
	C_DIM=
	C_CYAN=
	C_MID=
	C_BLUE=
	C_YELLOW=
	C_RED=
	if [ -n "${NO_COLOR:-}" ]; then
		return 0
	fi
	_enable=0
	if [ -n "${FORCE_COLOR:-}" ] && [ "${FORCE_COLOR:-}" != "0" ]; then
		_enable=1
	elif [ -n "${CLICOLOR_FORCE:-}" ] && [ "${CLICOLOR_FORCE:-}" != "0" ]; then
		_enable=1
	elif [ "${TERM:-}" != "dumb" ] && [ -t "$1" ]; then
		_enable=1
	fi
	if [ "$_enable" -eq 1 ]; then
		_esc=$(printf '\033')
		C_RESET="${_esc}[0m"
		case "${COLORTERM:-}:${TERM:-}" in
		*truecolor* | *24bit* | *256color* | *xterm* | *tmux* | *screen* | *kitty* | *alacritty*)
			C_DIM="${_esc}[38;5;245m"
			C_CYAN="${_esc}[1;38;5;39m"
			C_MID="${_esc}[1;38;5;75m"
			C_BLUE="${_esc}[1;38;5;111m"
			C_YELLOW="${_esc}[1;38;5;214m"
			C_RED="${_esc}[1;38;5;203m"
			;;
		*)
			C_DIM="${_esc}[2m"
			C_CYAN="${_esc}[1;36m"
			C_MID="${_esc}[1;36m"
			C_BLUE="${_esc}[1;34m"
			C_YELLOW="${_esc}[1;33m"
			C_RED="${_esc}[1;31m"
			;;
		esac
	fi
}

print_logo() {
	init_colors 1
	printf '\n'
	printf '  %s%s%s%s\n' "${C_CYAN}▄█  █▄  █  ▄▀▄  ▄▀▀${C_RESET}" "${C_DIM}     ${C_RESET}" "${C_MID} ▀█▀  ▄▀▄${C_RESET}" "${C_BLUE}  ▄▀▄  █    ▄▀▀${C_RESET}"
	printf '  %s%s%s%s\n' "${C_CYAN} █  █ ▀▄█  █▀█  ▀▀▄${C_RESET}" "${C_DIM}  ━━ ${C_RESET}" "${C_MID}  █   █ █${C_RESET}" "${C_BLUE}  █ █  █    ▀▀▄${C_RESET}"
	printf '  %s%s%s%s\n' "${C_CYAN}▄█▄ █   █  █ █  ▄▄▀${C_RESET}" "${C_DIM}     ${C_RESET}" "${C_MID}  █   ▀▄▀${C_RESET}" "${C_BLUE}  ▀▄▀  █▄▄  ▄▄▀${C_RESET}"
	printf '  %s\n\n' "${C_DIM}1NAS-TOOLS  ·  独立 Docker 应用安装器（无需部署面板，支持 Linux / macOS）${C_RESET}"
}

init_colors 2

info() {
	printf '  %s %s\n' "${C_CYAN}1NAS-TOOLS ▸${C_RESET}" "$*" >&2
}

warn() {
	printf '  %s %s\n' "${C_YELLOW}⚠ 1NAS-TOOLS:${C_RESET}" "$*" >&2
}

die() {
	printf '  %s %s\n' "${C_RED}✗ 1NAS-TOOLS 错误：${C_RESET}" "$*" >&2
	exit 1
}

cleanup() {
	if [ -n "$TMP" ] && [ -d "$TMP" ]; then
		rm -rf "$TMP" 2>/dev/null || true
	fi
}

trap cleanup EXIT INT TERM

usage() {
	print_logo
	cat <<'EOF'
用法:
  app.sh [脚本选项] list [--categories] [--category <分类>] [--arch auto|amd64|arm64] [--search <关键词>]
  app.sh [脚本选项] info <应用ID>
  app.sh [脚本选项] render <应用ID> [部署选项]
  app.sh [脚本选项] up [<应用ID>] [部署选项]    (别名: install / run，终端下默认进入配置总览引导菜单)
  app.sh [脚本选项] down [项目目录] [--remove-files]

脚本选项（放在子命令之前）:
  --cli-version <版本>   指定下载的 1nas-tools 版本（默认 latest）
  --cli-mirror <URL>     指定 Release 下载镜像根地址
  --cache                缓存已校验的二进制到 ~/.cache/1nas-tools/bin 以便下次秒启
  --no-reuse             忽略本机已有 1nas-tools，强制重新下载并校验

常用部署选项（透传给 1nas-tools app，已传参数将自动预填到引导菜单中）:
  --dir <目录>           项目目录（up 默认 ./<应用ID>）
  --name <名称>          容器与 Compose 项目名称
  --storage-root <目录>  媒体/下载共享存储根目录
  --port <名称>=<端口>   覆盖端口（可重复，如 --port web=8096）
  --mount <名称>=<路径>  覆盖挂载（可重复，如 --mount media=/mnt/media）
  --env <键>=<值>        覆盖环境变量或预设密钥（可重复）
  --bind <IP>            绑定 IP（默认 0.0.0.0）
  --no-mirror            禁用国内 Docker 镜像加速回退
  --overwrite            覆盖目标目录已有的 compose.yaml
  -i, --interactive      强制进入交互式配置总览菜单（亦可用于 render）
  --non-interactive      关闭交互引导，直接按参数与默认值部署
  -y, --yes              跳过交互引导并确认高权限风险，直接部署（适合脚本自动化）
  --accept-risks         确认高权限风险声明

示例:
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache up moviepilot --dir /srv/moviepilot
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache list --categories
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache up jellyfin --dir /srv/jellyfin -y
  # 国内直连 raw.githubusercontent.com 较慢时，可改用代理地址拉取脚本：
  curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache up moviepilot
EOF
}

validate_version_arg() {
	case $1 in
	'' | *[!0-9A-Za-z.+-]* | .* | *..* )
		die "版本号不合法：$1"
		;;
	esac
}

detect_platform() {
	_os=$(uname -s 2>/dev/null || true)
	case $_os in
	Linux) OS=linux ;;
	Darwin) OS=darwin ;;
	*)
		die "远程下载仅支持 Linux 与 macOS（当前系统：$_os）；如需在其他系统使用，请通过 APP_CLI_BIN 指定本机编译的 1nas-tools 二进制"
		;;
	esac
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
	elif command -v shasum >/dev/null 2>&1; then
		SHA_TOOL=shasum
	elif command -v openssl >/dev/null 2>&1; then
		SHA_TOOL=openssl
	else
		die "缺少 sha256sum、shasum 或 openssl，无法校验文件摘要"
	fi
	if ! command -v tar >/dev/null 2>&1; then
		die "缺少 tar，无法解压发布包"
	fi
}

binary_supports_app() {
	_candidate=$1
	[ -n "$_candidate" ] && [ -x "$_candidate" ] && "$_candidate" app help >/dev/null 2>&1
}

semver_ge() {
	_v1=${1#v}
	_v2=${2#v}
	_v1=${_v1%%[-+]*}
	_v2=${_v2%%[-+]*}
	_old_ifs=$IFS
	IFS=.
	# shellcheck disable=SC2086
	set -- $_v1
	_a1=${1:-0}
	_a2=${2:-0}
	_a3=${3:-0}
	# shellcheck disable=SC2086
	set -- $_v2
	_b1=${1:-0}
	_b2=${2:-0}
	_b3=${3:-0}
	IFS=$_old_ifs
	case "$_a1$_a2$_a3$_b1$_b2$_b3" in
	*[!0-9]*) return 1 ;;
	esac
	if [ "$_a1" -ne "$_b1" ]; then
		[ "$_a1" -gt "$_b1" ]
		return $?
	fi
	if [ "$_a2" -ne "$_b2" ]; then
		[ "$_a2" -gt "$_b2" ]
		return $?
	fi
	[ "$_a3" -ge "$_b3" ]
}

binary_meets_cli_version() {
	_candidate=$1
	_ver=$("$_candidate" version 2>/dev/null | head -n 1 || true)
	case $_ver in
	*-dev)
		"$_candidate" app help 2>/dev/null | grep -q -- '--non-interactive'
		return $?
		;;
	esac
	[ -n "$_ver" ] && semver_ge "$_ver" "$MIN_CLI_VERSION"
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
	_stale_ver=
	for _cand in \
		"${XDG_CACHE_HOME:-${HOME:-/tmp}/.cache}/1nas-tools/bin/latest/1nas-tools" \
		"$_from_path" \
		"/opt/1nas-tools/bin/1nas-tools" \
		"/opt/homebrew/bin/1nas-tools" \
		"/usr/local/bin/1nas-tools"
	do
		if [ -n "$_cand" ] && binary_supports_app "$_cand"; then
			if binary_meets_cli_version "$_cand"; then
				BIN_PATH=$_cand
				return 0
			fi
			if [ -z "$_stale_ver" ]; then
				_stale_ver=$("$_cand" version 2>/dev/null | head -n 1 || true)
			fi
		fi
	done
	if [ -n "$_stale_ver" ]; then
		info "检测到本机旧版组件（v${_stale_ver#v} < v${MIN_CLI_VERSION}），自动拉取新版 CLI..."
	fi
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
	_mode=${3:-bin}
	case $_url in
	file://*)
		cp "${_url#file://}" "$_dest"
		return $?
		;;
	esac
	if [ "$DOWNLOADER" = curl ]; then
		case $_mode in
		fast-meta)
			curl -fsL --retry 0 --connect-timeout 5 --max-time 10 -o "$_dest" "$_url" 2>/dev/null
			;;
		fast-bin)
			curl -fsL --retry 0 --connect-timeout 5 --speed-time 8 --speed-limit 20480 -o "$_dest" "$_url" 2>/dev/null
			;;
		meta)
			curl -fsSL --retry 1 --connect-timeout 8 --max-time 20 -o "$_dest" "$_url"
			;;
		*)
			if [ -t 2 ]; then
				curl -fL --progress-bar --retry 1 --connect-timeout 8 --speed-time 15 --speed-limit 10240 -o "$_dest" "$_url"
			else
				curl -fsSL --retry 1 --connect-timeout 8 --speed-time 15 --speed-limit 10240 -o "$_dest" "$_url"
			fi
			;;
		esac
	else
		case $_mode in
		fast-meta)
			wget -q --tries=1 --timeout=8 -O "$_dest" "$_url"
			;;
		fast-bin)
			wget -q --tries=1 --timeout=10 -O "$_dest" "$_url"
			;;
		meta)
			wget -q --tries=2 --timeout=15 -O "$_dest" "$_url"
			;;
		*)
			wget -q --tries=2 --timeout=20 -O "$_dest" "$_url"
			;;
		esac
	fi
}

looks_like_html() {
	_head=$(head -c 64 "$1" 2>/dev/null | tr '[:upper:]' '[:lower:]' || true)
	case $_head in
	*'<!doctype html'* | *'<html'*) return 0 ;;
	*) return 1 ;;
	esac
}

fallback_mirrors_enabled() {
	if [ "$MIRROR_EXPLICIT" -ne 0 ]; then
		return 1
	fi
	_proxies=${PANEL_RELEASE_MIRRORS:-$GITHUB_PROXY_FALLBACKS_DEFAULT}
	case $_proxies in
	off | none | false | 0 | disabled) return 1 ;;
	esac
	return 0
}

download_file() {
	_orig_url=$1
	_dest=$2
	_kind=${3:-bin}
	if [ -n "$ACTIVE_PROXY" ] && [ "$MIRROR_EXPLICIT" -eq 0 ]; then
		case $_orig_url in
		https://github.com/*)
			if download_once "${ACTIVE_PROXY}${_orig_url}" "$_dest" "$_kind" && [ -s "$_dest" ] && ! looks_like_html "$_dest"; then
				return 0
			fi
			rm -f "$_dest" || true
			ACTIVE_PROXY=
			;;
		esac
	fi

	_direct_mode=$_kind
	case $_orig_url in
	https://github.com/*)
		if fallback_mirrors_enabled; then
			_direct_mode="fast-$_kind"
		fi
		;;
	esac

	if download_once "$_orig_url" "$_dest" "$_direct_mode" && [ -s "$_dest" ]; then
		if [ "$MIRROR_EXPLICIT" -ne 0 ] || ! looks_like_html "$_dest"; then
			return 0
		fi
		rm -f "$_dest" || true
	fi

	if ! fallback_mirrors_enabled; then
		return 1
	fi
	case $_orig_url in
	https://github.com/*) ;;
	*) return 1 ;;
	esac

	_proxies=${PANEL_RELEASE_MIRRORS:-$GITHUB_PROXY_FALLBACKS_DEFAULT}
	_proxies=$(printf '%s' "$_proxies" | tr ',' ' ')
	for _proxy in $_proxies; do
		case $_proxy in
		https://*) ;;
		*) continue ;;
		esac
		_proxy="${_proxy%/}/"
		warn "直连下载超时或失败，自动切换备用镜像 ${_proxy}"
		if download_once "${_proxy}${_orig_url}" "$_dest" "$_kind" && [ -s "$_dest" ] && ! looks_like_html "$_dest"; then
			ACTIVE_PROXY=$_proxy
			return 0
		fi
		rm -f "$_dest" || true
	done
	return 1
}

download_or_die() {
	if ! download_file "$1" "$2" "${3:-bin}"; then
		die "下载失败：$1（请检查网络或通过 --cli-mirror 指定镜像）"
	fi
}

sha256_of() {
	if [ "$SHA_TOOL" = sha256sum ]; then
		_digest=$(sha256sum "$1")
		_digest=${_digest%% *}
	elif [ "$SHA_TOOL" = shasum ]; then
		_digest=$(shasum -a 256 "$1")
		_digest=${_digest%% *}
	else
		_digest=$(openssl dgst -sha256 "$1")
		_digest=${_digest##* }
	fi
	printf '%s' "$_digest" | tr 'A-F' 'a-f'
}

# 查找支持 Ed25519 -rawin 验签的 OpenSSL 3+（macOS 自带 LibreSSL 不支持 -rawin）。
find_openssl_ed25519() {
	if [ "${APP_TEST_FORCE_PY_VERIFY:-0}" = "1" ]; then
		return 1
	fi
	_path_ssl=$(command -v openssl 2>/dev/null || true)
	for _cand in \
		"$_path_ssl" \
		"/opt/homebrew/opt/openssl@3/bin/openssl" \
		"/opt/homebrew/bin/openssl" \
		"/usr/local/opt/openssl@3/bin/openssl" \
		"/usr/local/bin/openssl"
	do
		[ -n "$_cand" ] && [ -x "$_cand" ] || continue
		_ver=$("$_cand" version 2>/dev/null || true)
		case $_ver in
		LibreSSL*) continue ;;
		esac
		if "$_cand" pkeyutl -help 2>&1 | grep -q -- '-rawin'; then
			printf '%s' "$_cand"
			return 0
		fi
	done
	return 1
}

# 纯 Python 3 标准库实现 RFC 8032 Ed25519 验签，用于在未安装 Homebrew OpenSSL 3 的
# macOS 主机上零第三方依赖完成签名校验。
verify_ed25519_python3() {
	_py_key_pem=$1
	_py_msg_file=$2
	_py_sig_b64=$3
	python3 - "$_py_key_pem" "$_py_msg_file" "$_py_sig_b64" <<'PYEOF'
import base64
import hashlib
import sys

pem_path, msg_path, sig_b64 = sys.argv[1], sys.argv[2], sys.argv[3]

with open(pem_path, "r", encoding="utf-8") as f:
    pem_lines = [l.strip() for l in f if l.strip() and not l.startswith("-----")]
der = base64.b64decode("".join(pem_lines))
# SubjectPublicKeyInfo for Ed25519 is 12-byte ASN.1 header + 32-byte raw key.
if len(der) < 32:
    sys.exit(1)
pub = der[-32:]

sig = base64.b64decode(sig_b64, validate=True)
if len(sig) != 64:
    sys.exit(1)

with open(msg_path, "rb") as f:
    msg = f.read()

p = (1 << 255) - 19
L = (1 << 252) + 27742317777372353535851937790883648493
d = (-121665 * pow(121666, p - 2, p)) % p
I = pow(2, (p - 1) // 4, p)

def xrecover(y):
    xx = (y * y - 1) * pow(d * y * y + 1, p - 2, p) % p
    x = pow(xx, (p + 3) // 8, p)
    if (x * x - xx) % p != 0:
        x = (x * I) % p
    if (x * x - xx) % p != 0:
        return None
    if x % 2 != 0:
        x = p - x
    return x

By = 4 * pow(5, p - 2, p) % p
Bx = xrecover(By)
B = (Bx % p, By % p, 1, (Bx * By) % p)

def ed_add(P, Q):
    X1, Y1, Z1, T1 = P
    X2, Y2, Z2, T2 = Q
    A = ((Y1 - X1) * (Y2 - X2)) % p
    B_ = ((Y1 + X1) * (Y2 + X2)) % p
    C = (2 * d * T1 * T2) % p
    D = (2 * Z1 * Z2) % p
    E = (B_ - A) % p
    F = (D - C) % p
    G = (D + C) % p
    H = (B_ + A) % p
    return ((E * F) % p, (G * H) % p, (F * G) % p, (E * H) % p)

def ed_mul(P, e):
    Q = (0, 1, 1, 0)
    while e > 0:
        if e & 1:
            Q = ed_add(Q, P)
        P = ed_add(P, P)
        e >>= 1
    return Q

def decode_point(s):
    y = int.from_bytes(s, "little")
    sign = (y >> 255) & 1
    y &= (1 << 255) - 1
    if y >= p:
        return None
    x = xrecover(y)
    if x is None:
        return None
    if x == 0 and sign:
        return None
    if (x & 1) != sign:
        x = p - x
    return (x, y, 1, (x * y) % p)

def point_eq(P, Q):
    X1, Y1, Z1, _ = P
    X2, Y2, Z2, _ = Q
    return (X1 * Z2 - X2 * Z1) % p == 0 and (Y1 * Z2 - Y2 * Z1) % p == 0

A_pt = decode_point(pub)
R_pt = decode_point(sig[:32])
S = int.from_bytes(sig[32:], "little")
if A_pt is None or R_pt is None or S >= L:
    sys.exit(1)

h = int.from_bytes(hashlib.sha512(sig[:32] + pub + msg).digest(), "little") % L
if not point_eq(ed_mul(B, S), ed_add(R_pt, ed_mul(A_pt, h))):
    sys.exit(1)
PYEOF
}

verify_signature() {
	_sig_sums=$1
	_sig_file=$2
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

	_ssl=$(find_openssl_ed25519 || true)
	if [ -n "$_ssl" ]; then
		if ! printf '%s' "$_sig_value" | "$_ssl" base64 -d -A >"$TMP/sig.bin" 2>/dev/null; then
			die "无法解码 SHA256SUMS.sig 签名"
		fi
		if ! "$_ssl" pkeyutl -verify -pubin -inkey "$_key_file" -rawin -in "$_sig_sums" -sigfile "$TMP/sig.bin" >/dev/null 2>&1; then
			die "SHA256SUMS 签名校验失败，发布包可能被篡改"
		fi
		return 0
	fi

	if command -v python3 >/dev/null 2>&1; then
		if ! verify_ed25519_python3 "$_key_file" "$_sig_sums" "$_sig_value" >/dev/null 2>&1; then
			die "SHA256SUMS 签名校验失败，发布包可能被篡改"
		fi
		return 0
	fi

	if [ "$OS" = darwin ]; then
		die "缺少支持 Ed25519 的验签工具（macOS 请安装 openssl@3：brew install openssl@3，或安装 python3）"
	fi
	die "缺少支持 Ed25519 的 openssl（3.0+）或 python3，无法校验发布包签名"
}

download_verified_binary() {
	detect_platform
	check_tools
	TMP=$(mktemp -d "${TMPDIR:-/tmp}/1nas-app-cli.XXXXXX")
	write_embedded_keys

	if [ -n "$REQUESTED_VERSION" ]; then
		validate_version_arg "$REQUESTED_VERSION"
		_base="$BASE_URL/download/v$REQUESTED_VERSION"
	else
		_base="$BASE_URL/latest/download"
	fi

	info "获取独立运行组件（${OS}/${ARCH}，不安装 1NAS-TOOLS 面板）"
	info "正在获取发布校验清单与签名..."
	download_or_die "$_base/SHA256SUMS" "$TMP/SHA256SUMS" meta
	download_or_die "$_base/SHA256SUMS.sig" "$TMP/SHA256SUMS.sig" meta
	info "正在校验 Ed25519 发布签名..."
	verify_signature "$TMP/SHA256SUMS" "$TMP/SHA256SUMS.sig"

	_pattern="^[0-9a-f]{64}  1nas-tools_[0-9A-Za-z.+-]+_${OS}_${ARCH}\.tar\.gz$"
	_line=$(grep -E "$_pattern" "$TMP/SHA256SUMS" | head -n 1 || true)
	if [ -z "$_line" ]; then
		die "SHA256SUMS 中未找到 ${OS}/${ARCH} 的发布包（如该版本尚未发布 macOS 包，请升级到最新 Release 或通过 APP_CLI_BIN 指定本地构建的二进制）"
	fi
	RELEASE_DIGEST=${_line%% *}
	RELEASE_FILE=${_line##*  }
	RELEASE_VERSION=${RELEASE_FILE#1nas-tools_}
	RELEASE_VERSION=${RELEASE_VERSION%_"$OS"_"$ARCH".tar.gz}
	validate_version_arg "$RELEASE_VERSION"

	ARCHIVE_PATH="$TMP/$RELEASE_FILE"
	info "正在下载 ${RELEASE_FILE}..."
	download_or_die "$BASE_URL/download/v$RELEASE_VERSION/$RELEASE_FILE" "$ARCHIVE_PATH" bin
	info "正在校验 SHA-256 摘要并解压..."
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
	if [ "$OS" = darwin ] && command -v xattr >/dev/null 2>&1; then
		xattr -d com.apple.quarantine "$_bin" 2>/dev/null || true
	fi

	if [ "$CACHE_BIN" -eq 1 ]; then
		_cache_dir="${XDG_CACHE_HOME:-${HOME:-/tmp}/.cache}/1nas-tools/bin/latest"
		if mkdir -p "$_cache_dir" 2>/dev/null; then
			cp "$_bin" "$_cache_dir/1nas-tools.new" && chmod 0755 "$_cache_dir/1nas-tools.new" && mv -f "$_cache_dir/1nas-tools.new" "$_cache_dir/1nas-tools"
			if [ "$OS" = darwin ] && command -v xattr >/dev/null 2>&1; then
				xattr -d com.apple.quarantine "$_cache_dir/1nas-tools" 2>/dev/null || true
			fi
			BIN_PATH="$_cache_dir/1nas-tools"
			info "已缓存组件到 $BIN_PATH"
			return 0
		fi
	fi
	BIN_PATH=$_bin
}

run_app_cli() {
	NAS_TOOLS_APP_SH=1
	NAS_TOOLS_BIN_PATH=$BIN_PATH
	if [ -n "$TMP" ]; then
		case $BIN_PATH in
		"$TMP"/*) NAS_TOOLS_BIN_CACHED=0 ;;
		*) NAS_TOOLS_BIN_CACHED=1 ;;
		esac
	else
		NAS_TOOLS_BIN_CACHED=1
	fi
	export NAS_TOOLS_APP_SH NAS_TOOLS_BIN_PATH NAS_TOOLS_BIN_CACHED

	# 当脚本通过 `curl ... | sh -s -- ...` 管道运行时，stdin 被管道占用；
	# 若当前挂载在真实终端（stdout/stderr 均为 TTY 且 /dev/tty 可读），
	# 自动将子命令 stdin 绑定到 /dev/tty，使交互式引导部署在管道模式下同样流畅可用。
	if [ ! -t 0 ] && [ -t 1 ] && [ -t 2 ] && [ "${APP_CLI_NO_TTY:-0}" != "1" ] && (exec </dev/tty) 2>/dev/null; then
		"$BIN_PATH" app "$@" </dev/tty
	else
		"$BIN_PATH" app "$@"
	fi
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
		run_app_cli "$@"
		;;
	-*)
		die "未知脚本参数：$1（运行 app.sh --help 查看用法）"
		;;
	*)
		# 快捷写法：app.sh jellyfin --dir ./jellyfin -> 1nas-tools app up jellyfin --dir ./jellyfin
		run_app_cli up "$@"
		;;
	esac
}

main "$@"
