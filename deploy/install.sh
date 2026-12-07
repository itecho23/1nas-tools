#!/bin/sh
# 1NAS-TOOLS 直接安装脚本（Installer）。
#
# 只使用 POSIX sh 语法，可用 dash、bash、BusyBox ash 执行；可通过
#   curl -fsSL <Installer_URL> | sudo sh -s -- install
# 运行。子命令：install、update（别名 upgrade）、uninstall、migrate、help。
#
# 安装时会下载 GitHub Release 中的 Release_Archive、SHA256SUMS 与
# SHA256SUMS.sig，用内置的 Signing_Public_Key 校验 Ed25519 签名与 SHA-256
# 摘要后再改动系统；失败时删除临时文件并保持系统不变。
#
# 仅测试使用：设置 INSTALLER_ROOT 后所有系统路径都以该目录为前缀，
# INSTALLER_TEST_PUB_PEM / INSTALLER_TEST_KEY_ID 只有在 INSTALLER_ROOT
# 同时设置时才用于注入测试公钥。
set -eu

LC_ALL=C
export LC_ALL

# Signing_Public_Key：与 internal/catalog/signing/keys/<key-id>.pub 一致。
# 换算方法：把 .pub 的 base64 原始公钥前面加上 302a300506032b6570032100 后
# base64，再按 PEM 包装。轮换公钥时在这里追加一组 INSTALLER_KEY_<n>_ID /
# INSTALLER_KEY_<n>_PEM，旧公钥保留一个版本；deploy/test/installer/pubkey_check.sh
# 会核对这里的公钥与 internal/catalog/signing/keys/*.pub。
#
# 发布签名公钥（与 internal/catalog/signing/keys/1nas-2026.pub 相同，
# pubkey_check.sh 会核对）。RAW 是与 PEM 对应的 32 字节原始公钥（base64），
# 供 `1nas-tools verify-release --pub` 使用。
INSTALLER_KEY_1_ID='1nas-2026'
INSTALLER_KEY_1_PEM='-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAs3Vjb2UrrUJg8DuGG7M990lCPpT+WKf63rxwCkkOxyY=
-----END PUBLIC KEY-----'
INSTALLER_KEY_1_RAW='s3Vjb2UrrUJg8DuGG7M990lCPpT+WKf63rxwCkkOxyY='

BASE_URL_DEFAULT='https://github.com/itecho23/1nas-tools/releases'
GITHUB_PROXY_FALLBACKS_DEFAULT='https://ghfast.top/ https://hk.gh-proxy.com/ https://cdn.gh-proxy.com/ https://gh-proxy.org/ https://gh-proxy.com/'
DOCKER_DOC_URL='https://github.com/itecho23/1nas-tools#docker'
SERVICE_NAME='1nas-tools'
DEFAULT_INSTALL_DIR='/opt/1nas-tools'
DEFAULT_CONFIG_DIR='/etc/1nas-tools'
DEFAULT_DATA_DIR='/var/lib/1nas-tools'
DEFAULT_BIND_ADDR='0.0.0.0'
DEFAULT_PORT='9080'
MIN_FREE_KIB=204800

TMP=
ROOT=
SUBCOMMAND=
REQUESTED_VERSION=
BASE_URL=$BASE_URL_DEFAULT
MIRROR_EXPLICIT=0
ACTIVE_PROXY=
INSTALL_DIR=$DEFAULT_INSTALL_DIR
CONFIG_DIR=$DEFAULT_CONFIG_DIR
DATA_DIR=$DEFAULT_DATA_DIR
BIND_ADDR=$DEFAULT_BIND_ADDR
PORT=$DEFAULT_PORT
FORCE=0
PURGE=0
ASSUME_YES=0
BIND_SET=0
PORT_SET=0
DATA_SET=0
MIGRATE_TO=
COMPOSE_DIR=
IMAGE=
MIGRATE_ROLLBACK=0
MIGRATE_CLEANUP=0
MIGRATE_ACTIVE=0
MIGRATE_DIRECTION=
MIGRATION_ID=
MIGRATION_STATUS=
MIGRATION_STEP=
SOURCE_DATA_DIR=
SOURCE_DATA_CONTAINER=
TARGET_DATA_DIR=
SHARED_DATA_DIR=
BACKUP_DIR=
SOURCE_RESTART_POLICY=
MIGRATE_REWRITTEN=0
MIGRATE_BACKUP_DONE=0
MIGRATE_COPY_DONE=0
MIGRATE_TARGET_INSTALLED=0
MIGRATE_SOURCE_STOPPED=0
MIGRATE_PANEL_ENV_CREATED=0
MIGRATE_INSTALL_CONF_CREATED=0
MIGRATE_COMPOSE_FILES_CREATED=0
MIGRATE_INSTALL_DIR_PREEXISTED=0
MIGRATE_BIN=
DATA_INFO_INSTANCES=
DATA_INFO_SUPPORTED=1
DATA_INFO_ERROR=
DOWNLOADER=
SHA_TOOL=
VERIFIER=
ARCH=
RELEASE_VERSION=
RELEASE_FILE=
RELEASE_DIGEST=
ARCHIVE_PATH=
DOWNLOADED_BIN=
TEST_KEY_PEM=
TEST_KEY_ID=
HEALTH_ATTEMPTS=30
HEALTH_SLEEP=2

say() {
	printf '%s\n' "$*"
}

info() {
	printf '    %s\n' "$*"
}

warn() {
	printf 'install.sh: %s\n' "$*" >&2
}

die() {
	if [ "$MIGRATE_ACTIVE" -eq 1 ]; then
		migrate_fail "$1"
	fi
	printf 'install.sh: %s\n' "$1" >&2
	exit 1
}

usage_error() {
	usage >&2
	exit 2
}

usage() {
	cat <<'USAGE_EOF'
1NAS-TOOLS 安装脚本

用法：
  sudo sh install.sh install [选项]      下载并安装面板，配置 systemd 服务
  sudo sh install.sh update [选项]       更新到新版本；失败时自动回滚
  sudo sh install.sh uninstall [选项]    停止服务并移除程序（可选择删除数据）
  sudo sh install.sh migrate [选项]      在 Docker 安装与直接安装之间迁移
  sh install.sh help                     显示本帮助

install 选项：
  --version <版本>    安装指定版本（默认最新正式版）
  --mirror <地址>     改用 https:// 开头的镜像站
  --prefix <目录>     程序目录（默认 /opt/1nas-tools）
  --data-dir <目录>   数据目录（默认 /var/lib/1nas-tools）
  --bind <地址>       监听地址（默认 0.0.0.0；127.0.0.1 仅本机访问）
  --port <端口>       监听端口（默认 9080）

update 选项：
  --version <版本>    更新到指定版本（默认最新正式版）
  --mirror <地址>     改用 https:// 开头的镜像站
  --force             允许安装相同或更低版本

uninstall 选项：
  --purge             同时删除配置目录与数据目录（需要输入 yes 确认）
  --yes               跳过确认

migrate 选项：
  --to native          Docker 安装迁移为直接安装
  --to docker         直接安装迁移为 Docker 安装（必须配合 --compose-dir）
  --compose-dir <目录>  存放 docker-compose.yml 与 .env 的目录（绝对路径）
  --data-dir <目录>   目标数据目录（默认沿用源数据目录）
  --image <镜像>      迁移到 Docker 时使用的镜像（默认 echo2341/1nas-tools:<当前版本>）
  --version <版本>    迁移到直接安装时下载的版本（默认与源镜像版本相同）
  --mirror <地址>     改用 https:// 开头的镜像站
  --rollback          回退到源部署（要求上次迁移成功）
  --cleanup           删除源部署文件（要求上次迁移成功，需要输入 yes 确认）
  --yes               跳过确认

退出码：
  0 成功    1 安装、更新或校验失败    2 参数无效
USAGE_EOF
}

# cleanup 删除本次运行创建的临时目录。EXIT trap 调用，保留原退出码。
cleanup() {
	_cleanup_status=$?
	if [ -n "$TMP" ] && [ -d "$TMP" ]; then
		rm -rf "$TMP" || true
	fi
	exit "$_cleanup_status"
}

# phys 把宿主机绝对路径映射到 INSTALLER_ROOT 下（仅测试使用）。
phys() {
	printf '%s%s' "$ROOT" "$1"
}

config_file() {
	printf '%s%s/panel.env' "$ROOT" "$CONFIG_DIR"
}

install_conf_file() {
	printf '%s%s/install.conf' "$ROOT" "$CONFIG_DIR"
}

migration_conf_file() {
	printf '%s%s/migration.conf' "$ROOT" "$CONFIG_DIR"
}

service_unit_file() {
	printf '%s/etc/systemd/system/%s.service' "$ROOT" "$SERVICE_NAME"
}

service_binary() {
	printf '%s%s/bin/1nas-tools' "$ROOT" "$INSTALL_DIR"
}

# version_sign 打印 -1、0 或 1，用于数值比较。
version_sign() {
	if [ "$1" -lt "$2" ]; then
		printf '%s' -1
	elif [ "$1" -gt "$2" ]; then
		printf '%s' 1
	else
		printf '%s' 0
	fi
}

# version_cmp A B 按语义化版本规则打印 -1、0 或 1。与 internal/version
# 的 CompareSemver 行为一致：忽略构建元数据；无预发布后缀者高于有后缀者；
# 后缀逐段比较，数字段按数值、数字段低于字母段、字母段按字节比较。
version_cmp() {
	_cmp_a=$1
	_cmp_b=$2
	_cmp_pre_a=
	_cmp_pre_b=
	case $_cmp_a in
	v*) _cmp_a=${_cmp_a#v} ;;
	esac
	case $_cmp_b in
	v*) _cmp_b=${_cmp_b#v} ;;
	esac
	case $_cmp_a in
	*+*) _cmp_a=${_cmp_a%%+*} ;;
	esac
	case $_cmp_b in
	*+*) _cmp_b=${_cmp_b%%+*} ;;
	esac
	case $_cmp_a in
	*-*)
		_cmp_pre_a=${_cmp_a#*-}
		_cmp_a=${_cmp_a%%-*}
		;;
	esac
	case $_cmp_b in
	*-*)
		_cmp_pre_b=${_cmp_b#*-}
		_cmp_b=${_cmp_b%%-*}
		;;
	esac
	_cmp_maj=${_cmp_a%%.*}
	_cmp_rest=${_cmp_a#*.}
	_cmp_min=${_cmp_rest%%.*}
	_cmp_pat=${_cmp_rest#*.}
	_cmp_rest_b=$_cmp_b
	_cmp_maj_b=${_cmp_b%%.*}
	_cmp_rest_b=${_cmp_rest_b#*.}
	_cmp_min_b=${_cmp_rest_b%%.*}
	_cmp_pat_b=${_cmp_rest_b#*.}
	if [ "$_cmp_maj" -ne "$_cmp_maj_b" ]; then
		version_sign "$_cmp_maj" "$_cmp_maj_b"
		return 0
	fi
	if [ "$_cmp_min" -ne "$_cmp_min_b" ]; then
		version_sign "$_cmp_min" "$_cmp_min_b"
		return 0
	fi
	if [ "$_cmp_pat" -ne "$_cmp_pat_b" ]; then
		version_sign "$_cmp_pat" "$_cmp_pat_b"
		return 0
	fi
	if [ -z "$_cmp_pre_a" ] && [ -z "$_cmp_pre_b" ]; then
		printf '%s' 0
		return 0
	fi
	if [ -z "$_cmp_pre_a" ]; then
		printf '%s' 1
		return 0
	fi
	if [ -z "$_cmp_pre_b" ]; then
		printf '%s' -1
		return 0
	fi
	_cmp_rest_a=$_cmp_pre_a
	_cmp_rest_b=$_cmp_pre_b
	while [ -n "$_cmp_rest_a" ] || [ -n "$_cmp_rest_b" ]; do
		case $_cmp_rest_a in
		*.*)
			_cmp_id_a=${_cmp_rest_a%%.*}
			_cmp_rest_a=${_cmp_rest_a#*.}
			;;
		*)
			_cmp_id_a=$_cmp_rest_a
			_cmp_rest_a=
			;;
		esac
		case $_cmp_rest_b in
		*.*)
			_cmp_id_b=${_cmp_rest_b%%.*}
			_cmp_rest_b=${_cmp_rest_b#*.}
			;;
		*)
			_cmp_id_b=$_cmp_rest_b
			_cmp_rest_b=
			;;
		esac
		if [ -z "$_cmp_id_a" ] && [ -z "$_cmp_id_b" ]; then
			break
		fi
		if [ -z "$_cmp_id_a" ]; then
			printf '%s' -1
			return 0
		fi
		if [ -z "$_cmp_id_b" ]; then
			printf '%s' 1
			return 0
		fi
		case $_cmp_id_a in
		*[!0-9]*) _cmp_num_a=0 ;;
		*) _cmp_num_a=1 ;;
		esac
		case $_cmp_id_b in
		*[!0-9]*) _cmp_num_b=0 ;;
		*) _cmp_num_b=1 ;;
		esac
		if [ "$_cmp_num_a" = 1 ] && [ "$_cmp_num_b" = 1 ]; then
			if [ "$_cmp_id_a" -ne "$_cmp_id_b" ]; then
				version_sign "$_cmp_id_a" "$_cmp_id_b"
				return 0
			fi
		elif [ "$_cmp_num_a" = 1 ]; then
			printf '%s' -1
			return 0
		elif [ "$_cmp_num_b" = 1 ]; then
			printf '%s' 1
			return 0
		else
			# POSIX 的 [ 不支持字典序比较（\>/< 未定义），用 LC_ALL=C 的
			# sort 按字节比较，与 Go 的 strings.Compare 一致。
			if [ "$_cmp_id_a" != "$_cmp_id_b" ]; then
				_cmp_first=$(printf '%s\n%s\n' "$_cmp_id_a" "$_cmp_id_b" | sort | head -n 1)
				if [ "$_cmp_first" = "$_cmp_id_a" ]; then
					printf '%s' -1
				else
					printf '%s' 1
				fi
				return 0
			fi
		fi
	done
	printf '%s' 0
}

# conf_get 逐行读取 KEY=value 文件并打印第一个匹配值，不 source 文件。
conf_get() {
	[ -f "$1" ] || return 0
	_conf_line=
	while IFS= read -r _conf_line || [ -n "$_conf_line" ]; do
		case $_conf_line in
		"$2="*)
			printf '%s' "${_conf_line#*=}"
			return 0
			;;
		esac
	done <"$1"
	return 0
}

validate_version_arg() {
	case $1 in
	'' | *[!0-9A-Za-z.+-]*)
		printf 'install.sh: 版本号不合法：%s\n' "$1" >&2
		exit 2
		;;
	esac
}

validate_dir_arg() {
	_arg_name=$1
	_arg_value=$2
	case $_arg_value in
	/*) ;;
	*)
		printf 'install.sh: %s 需要绝对路径（当前值：%s）\n' "$_arg_name" "$_arg_value" >&2
		exit 2
		;;
	esac
	case $_arg_value in
	*..*)
		printf 'install.sh: %s 不能包含 ..（当前值：%s）\n' "$_arg_name" "$_arg_value" >&2
		exit 2
		;;
	esac
	while [ "$_arg_value" != / ] && [ "${_arg_value%/}" != "$_arg_value" ]; do
		_arg_value=${_arg_value%/}
	done
	if [ "$_arg_value" = / ]; then
		printf 'install.sh: %s 不能是 /（当前值：%s）\n' "$_arg_name" "$_arg_value" >&2
		exit 2
	fi
	VALIDATED_PATH=$_arg_value
}

validate_port_arg() {
	case $1 in
	'' | *[!0-9]*)
		printf 'install.sh: --port 需要 1–65535 的整数（当前值：%s）\n' "$1" >&2
		exit 2
		;;
	esac
	if [ "$1" -lt 1 ] || [ "$1" -gt 65535 ]; then
		printf 'install.sh: --port 需要 1–65535 的整数（当前值：%s）\n' "$1" >&2
		exit 2
	fi
}

validate_bind_arg() {
	case $1 in
	'' | *[!0-9A-Za-z:.%-]*)
		printf 'install.sh: --bind 不是合法的监听地址（当前值：%s）\n' "$1" >&2
		exit 2
		;;
	esac
}

apply_option() {
	_opt_name=$1
	_opt_value=$2
	case $SUBCOMMAND$_opt_name in
	install--version | update--version | migrate--version)
		case $_opt_value in v*) _opt_value=${_opt_value#v} ;; esac
		validate_version_arg "$_opt_value"
		REQUESTED_VERSION=$_opt_value
		;;
	install--mirror | update--mirror | migrate--mirror)
		case $_opt_value in
		https://*) ;;
		*)
			printf 'install.sh: 镜像地址必须使用 https://（当前值：%s）\n' "$_opt_value" >&2
			exit 2
			;;
		esac
		BASE_URL=${_opt_value%/}
		MIRROR_EXPLICIT=1
		;;
	install--prefix)
		validate_dir_arg --prefix "$_opt_value"
		INSTALL_DIR=$VALIDATED_PATH
		;;
	install--data-dir | migrate--data-dir)
		validate_dir_arg --data-dir "$_opt_value"
		DATA_DIR=$VALIDATED_PATH
		DATA_SET=1
		;;
	install--bind)
		validate_bind_arg "$_opt_value"
		BIND_ADDR=$_opt_value
		BIND_SET=1
		;;
	install--port)
		validate_port_arg "$_opt_value"
		PORT=$_opt_value
		PORT_SET=1
		;;
	migrate--to)
		case $_opt_value in
		native | docker) ;;
		*)
			printf 'install.sh: --to 只接受 native 或 docker（当前值：%s）\n' "$_opt_value" >&2
			exit 2
			;;
		esac
		MIGRATE_TO=$_opt_value
		;;
	migrate--compose-dir)
		validate_dir_arg --compose-dir "$_opt_value"
		COMPOSE_DIR=$VALIDATED_PATH
		;;
	migrate--image)
		case $_opt_value in
		'' | *[!0-9A-Za-z._/:@+-]*)
			printf 'install.sh: --image 不是合法的镜像名（当前值：%s）\n' "$_opt_value" >&2
			exit 2
			;;
		esac
		IMAGE=$_opt_value
		;;
	*)
		return 1
		;;
	esac
	return 0
}

set_flag() {
	case $SUBCOMMAND$1 in
	update--force) FORCE=1 ;;
	uninstall--purge | migrate--purge) PURGE=1 ;;
	uninstall--yes | migrate--yes) ASSUME_YES=1 ;;
	migrate--rollback) MIGRATE_ROLLBACK=1 ;;
	migrate--cleanup) MIGRATE_CLEANUP=1 ;;
	*) return 1 ;;
	esac
	return 0
}

parse_options() {
	while [ $# -gt 0 ]; do
		case $1 in
		--force | --purge | --yes | --rollback | --cleanup)
			if ! set_flag "$1"; then
				usage_error
			fi
			shift
			;;
		--*=*)
			_option_name=${1%%=*}
			_option_value=${1#*=}
			shift
			if ! apply_option "$_option_name" "$_option_value"; then
				usage_error
			fi
			;;
		--*)
			if [ $# -lt 2 ]; then
				usage_error
			fi
			_option_name=$1
			_option_value=$2
			shift 2
			if ! apply_option "$_option_name" "$_option_value"; then
				usage_error
			fi
			;;
		*)
			usage_error
			;;
		esac
	done
}

parse_subcommand() {
	if [ $# -eq 0 ]; then
		usage
		exit 0
	fi
	case $1 in
	install | update | upgrade | uninstall | migrate | help)
		SUBCOMMAND=$1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		usage_error
		;;
	esac
	case $SUBCOMMAND in
	upgrade) SUBCOMMAND=update ;;
	help)
		usage
		exit 0
		;;
	esac
	parse_options "$@"
}

check_root() {
	if [ "$(id -u)" != 0 ]; then
		die '需要 root 权限，请用 sudo 或 root 账户重新执行'
	fi
}

check_arch() {
	_machine=$(uname -m)
	case $_machine in
	x86_64 | amd64) ARCH=amd64 ;;
	aarch64 | arm64) ARCH=arm64 ;;
	*)
		die "不支持的架构 $_machine（支持 amd64、arm64）"
		;;
	esac
}

check_systemd() {
	if [ -d "$(phys /run/systemd/system)" ] && command -v systemctl >/dev/null 2>&1; then
		return 0
	fi
	_init_name=unknown
	if [ -r "$(phys /proc/1/comm)" ]; then
		_init_name=$(head -n 1 "$(phys /proc/1/comm)")
	fi
	die "检测到 Init_System 为 $_init_name；直接安装仅支持 systemd。请改用 Docker 安装：$DOCKER_DOC_URL"
}

check_downloader() {
	if command -v curl >/dev/null 2>&1; then
		DOWNLOADER=curl
	elif command -v wget >/dev/null 2>&1; then
		DOWNLOADER=wget
	else
		die '需要从网络下载安装包，请先安装 curl 或 wget'
	fi
}

check_sha_tool() {
	if command -v sha256sum >/dev/null 2>&1; then
		SHA_TOOL=sha256sum
	elif command -v openssl >/dev/null 2>&1; then
		SHA_TOOL=openssl
	else
		die '需要 sha256sum 或 openssl 用于校验 SHA-256 摘要'
	fi
}

# select_verifier 按设计顺序选择第一个可用的签名校验器：
#   a) OpenSSL 3.0 及以上    b) update 时已安装的 Panel 二进制
#   c) migrate --to native 时运行中的 Panel 容器
select_verifier() {
	_openssl_version=
	_openssl_major=
	if command -v openssl >/dev/null 2>&1; then
		_openssl_version=$(openssl version 2>/dev/null || true)
		_openssl_major=$(printf '%s\n' "$_openssl_version" | sed -n 's/^OpenSSL \([0-9][0-9]*\)\..*/\1/p')
	fi
	if [ -n "$_openssl_major" ] && [ "$_openssl_major" -ge 3 ]; then
		VERIFIER=openssl
		return 0
	fi
	if [ "$SUBCOMMAND" = update ] && [ -x "$(service_binary)" ]; then
		VERIFIER=panel
		return 0
	fi
	if [ "$SUBCOMMAND" = migrate ] && [ "$MIGRATE_TO" = native ] &&
		command -v docker >/dev/null 2>&1 &&
		[ -n "$(docker ps -a --filter 'name=^/1nas-tools$' -q 2>/dev/null || true)" ]; then
		VERIFIER=docker
		return 0
	fi
	printf 'install.sh: 无法校验发布签名：检测到的 openssl 为 "%s"\n' "$_openssl_version" >&2
	printf 'install.sh: 请安装 OpenSSL 3.0 及以上，或改用 Docker 安装：%s\n' "$DOCKER_DOC_URL" >&2
	exit 1
}

docker_version_at_least() {
	_ver=$1
	_major=${_ver%%.*}
	_rest=${_ver#*.}
	_minor=${_rest%%.*}
	case $_major in
	'' | *[!0-9]*) return 1 ;;
	esac
	case $_minor in
	'' | *[!0-9]*) _minor=0 ;;
	esac
	if [ "$_major" -gt 20 ]; then
		return 0
	fi
	if [ "$_major" -eq 20 ] && [ "$_minor" -ge 10 ]; then
		return 0
	fi
	return 1
}

check_docker() {
	if ! _docker_out=$(docker version --format '{{.Server.Version}}' 2>&1); then
		die "Docker Engine 不可用：$_docker_out"
	fi
	_docker_version=$(printf '%s' "$_docker_out" | head -n 1 | tr -d '[:space:]')
	if ! docker_version_at_least "$_docker_version"; then
		die "Docker Engine 版本过低：检测到 ${_docker_version:-未知}，需要 20.10 及以上"
	fi
	if ! _compose_out=$(docker compose version --short 2>&1); then
		die "缺少 Docker Compose v2：$_compose_out"
	fi
	_compose_version=$(printf '%s' "$_compose_out" | head -n 1 | tr -d '[:space:]')
	_compose_version=${_compose_version#v}
	if [ "${_compose_version%%.*}" != 2 ]; then
		die "Docker Compose 版本不受支持：检测到 ${_compose_version:-未知}，需要 v2"
	fi
}

check_docker_socket() {
	_socket=$(phys /var/run/docker.sock)
	if [ ! -S "$_socket" ]; then
		die "无法访问 Docker 守护进程：$_socket 不存在或不是 socket"
	fi
	if ! _socket_out=$(docker -H unix:///var/run/docker.sock info 2>&1); then
		die "Docker 守护进程无法通过 /var/run/docker.sock 访问：$_socket_out"
	fi
}

port_in_use() {
	_port=$1
	if command -v ss >/dev/null 2>&1; then
		if ss -ltnH "sport = :$_port" 2>/dev/null | grep -q .; then
			return 0
		fi
	fi
	if command -v netstat >/dev/null 2>&1; then
		if netstat -ltn 2>/dev/null | awk -v port=":$_port" 'NR > 1 && $4 ~ port "$" { found = 1 } END { exit(found ? 0 : 1) }'; then
			return 0
		fi
	fi
	_hex_port=$(printf '%04x' "$_port")
	for _tcp_file in "$(phys /proc/net/tcp)" "$(phys /proc/net/tcp6)"; do
		if [ -f "$_tcp_file" ] && awk -v port="$_hex_port" '$4 == "0A" { n = split($2, a, ":"); if (tolower(a[n]) == port) found = 1 } END { exit(found ? 0 : 1) }' "$_tcp_file"; then
			return 0
		fi
	done
	return 1
}

check_port() {
	if ! port_in_use "$PORT"; then
		return 0
	fi
	if systemctl is-active --quiet "$SERVICE_NAME" 2>/dev/null; then
		info "端口 $PORT 由正在运行的 $SERVICE_NAME 占用，继续（安装会重启服务）"
		return 0
	fi
	die "端口 $PORT 已被占用，请用 --port <端口> 指定其他端口"
}

check_existing_container() {
	_existing=$(docker ps -a --filter 'name=^/1nas-tools$' -q 2>/dev/null || true)
	if [ -n "$_existing" ]; then
		die '本机已存在名为 1nas-tools 的容器（Docker 安装）；如需改用直接安装，请执行 sudo sh install.sh migrate --to native'
	fi
}

check_space() {
	_space_dir=$1
	_space_label=$2
	_ancestor=$_space_dir
	while [ ! -d "$(phys "$_ancestor")" ]; do
		_parent=$(dirname "$_ancestor")
		if [ "$_parent" = "$_ancestor" ] || [ -z "$_parent" ]; then
			break
		fi
		_ancestor=$_parent
	done
	_avail=$(df -Pk "$(phys "$_ancestor")" 2>/dev/null | awk 'NR == 2 { print $4 }')
	case $_avail in
	'' | *[!0-9]*) return 0 ;;
	esac
	if [ "$_avail" -lt "$MIN_FREE_KIB" ]; then
		die "${_space_label} $_space_dir 所在文件系统可用空间仅 $((_avail / 1024)) MiB，需要至少 $((MIN_FREE_KIB / 1024)) MiB；可用 --prefix、--data-dir 更换目录"
	fi
}

preflight_install() {
	check_root
	check_arch
	check_systemd
	check_downloader
	check_sha_tool
	select_verifier
	check_docker
	check_docker_socket
	# An existing Docker deployment owns the port, so detect it first and
	# point to migrate --to native instead of a misleading port conflict.
	check_existing_container
	check_port
	check_space "$INSTALL_DIR" '程序目录'
	check_space "$DATA_DIR" '数据目录'
}

preflight_update() {
	check_root
	check_arch
	check_systemd
	check_downloader
	check_sha_tool
	select_verifier
}

preflight_uninstall() {
	check_root
	check_systemd
}

load_existing_config() {
	_env=$(config_file)
	if [ -f "$_env" ]; then
		_value=$(conf_get "$_env" PANEL_DATA_DIR)
		if [ -n "$_value" ] && [ "$DATA_SET" -eq 0 ]; then
			validate_dir_arg PANEL_DATA_DIR "$_value"
			DATA_DIR=$VALIDATED_PATH
		fi
		_value=$(conf_get "$_env" PANEL_PORT)
		if [ -n "$_value" ] && [ "$PORT_SET" -eq 0 ]; then
			validate_port_arg "$_value"
			PORT=$_value
		fi
		_value=$(conf_get "$_env" PANEL_BIND_ADDR)
		if [ -n "$_value" ] && [ "$BIND_SET" -eq 0 ]; then
			validate_bind_arg "$_value"
			BIND_ADDR=$_value
		fi
	fi
}

resolve_state_paths() {
	_state_install=
	_state_data=
	_conf=$(install_conf_file)
	if [ -f "$_conf" ]; then
		_state_install=$(conf_get "$_conf" INSTALL_DIR)
		_state_data=$(conf_get "$_conf" DATA_DIR)
	fi
	if [ -z "$_state_install" ]; then
		_unit=$(service_unit_file)
		if [ -f "$_unit" ]; then
			_state_install=$(sed -n 's|^ExecStart=\(.*\)/bin/1nas-tools$|\1|p' "$_unit" | head -n 1)
		fi
	fi
	if [ -z "$_state_data" ]; then
		_state_data=$(conf_get "$(config_file)" PANEL_DATA_DIR)
	fi
	if [ -n "$_state_install" ]; then
		INSTALL_DIR=$_state_install
	fi
	if [ -n "$_state_data" ]; then
		DATA_DIR=$_state_data
	fi
}

load_panel_env_network() {
	_env=$(config_file)
	if [ -f "$_env" ]; then
		_value=$(conf_get "$_env" PANEL_PORT)
		if [ -n "$_value" ]; then
			PORT=$_value
		fi
		_value=$(conf_get "$_env" PANEL_BIND_ADDR)
		if [ -n "$_value" ]; then
			BIND_ADDR=$_value
		fi
	fi
}

write_embedded_keys() {
	_key_dir="$TMP/keys"
	mkdir -p "$_key_dir"
	# `<id>.pem` 给 openssl 用；`<id>.pub`（原始公钥 base64）给
	# `1nas-tools verify-release --pub` 用——该命令用文件名推断 keyId，
	# 因此必须命名为 <keyId>.pub。
	if [ -n "$TEST_KEY_PEM" ]; then
		cp "$TEST_KEY_PEM" "$_key_dir/$TEST_KEY_ID.pem"
		openssl pkey -pubin -in "$TEST_KEY_PEM" -outform DER 2>/dev/null |
			tail -c 32 | openssl base64 -A >"$_key_dir/$TEST_KEY_ID.pub"
		return 0
	fi
	printf '%s\n' "$INSTALLER_KEY_1_PEM" >"$_key_dir/$INSTALLER_KEY_1_ID.pem"
	printf '%s\n' "$INSTALLER_KEY_1_RAW" >"$_key_dir/$INSTALLER_KEY_1_ID.pub"
}

download_once() {
	_url=$1
	_dest=$2
	if [ "$DOWNLOADER" = curl ]; then
		curl -fL --retry 2 --connect-timeout 15 --speed-time 25 --speed-limit 10240 -o "$_dest" "$_url"
	else
		wget -q --tries=2 --timeout=25 -O "$_dest" "$_url"
	fi
}

# looks_like_html 拦截公共代理返回 HTTP 200 的 HTML 错误页或限流页。
looks_like_html() {
	_head=$(head -c 64 "$1" 2>/dev/null | tr '[:upper:]' '[:lower:]' || true)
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
		die "下载失败：$1（已尝试备用镜像，请检查网络或使用 --mirror 指定可用镜像）"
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
	_sig_keyid=$(sed -n 's/.*"keyId"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$_sig_file" | head -n 1)
	_sig_value=$(sed -n 's/.*"signature"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$_sig_file" | head -n 1)
	case $_sig_keyid in
	'' | *[!a-z0-9._-]*)
		die 'SHA256SUMS.sig 中的 keyId 不合法'
		;;
	esac
	case $_sig_value in
	'' | *[!A-Za-z0-9+/=]*)
		die 'SHA256SUMS.sig 中的签名值不合法'
		;;
	esac
	_key_file="$TMP/keys/$_sig_keyid.pem"
	_raw_key_file="$TMP/keys/$_sig_keyid.pub"
	if [ ! -f "$_key_file" ] || [ ! -f "$_raw_key_file" ]; then
		die "SHA256SUMS.sig 使用了未内置的公钥（$_sig_keyid），请升级安装脚本"
	fi
	case $VERIFIER in
	openssl)
		if ! printf '%s' "$_sig_value" | openssl base64 -d -A >"$TMP/sig.bin" 2>/dev/null; then
			die 'SHA256SUMS.sig 中的签名值无法解码'
		fi
		if ! openssl pkeyutl -verify -pubin -inkey "$_key_file" -rawin -in "$_sig_sums" -sigfile "$TMP/sig.bin" >/dev/null 2>&1; then
			die 'SHA256SUMS 签名校验失败，安装包可能被篡改'
		fi
		;;
	panel)
		if ! "$(service_binary)" verify-release --sums "$_sig_sums" --sig "$_sig_file" --pub "$_raw_key_file" >/dev/null 2>&1; then
			die 'SHA256SUMS 签名校验失败（已安装的面板二进制判定不合格）'
		fi
		;;
	docker)
		_verify_dir=/tmp/1nas-installer-verify.$$
		if ! docker exec "$SERVICE_NAME" mkdir -p "$_verify_dir" >/dev/null 2>&1; then
			die '无法在运行中的面板容器内校验签名'
		fi
		docker cp "$_sig_sums" "$SERVICE_NAME:$_verify_dir/SHA256SUMS" >/dev/null
		docker cp "$_sig_file" "$SERVICE_NAME:$_verify_dir/SHA256SUMS.sig" >/dev/null
		docker cp "$_raw_key_file" "$SERVICE_NAME:$_verify_dir/$_sig_keyid.pub" >/dev/null
		if ! docker exec "$SERVICE_NAME" /usr/local/bin/1nas-tools verify-release \
			--sums "$_verify_dir/SHA256SUMS" --sig "$_verify_dir/SHA256SUMS.sig" \
			--pub "$_verify_dir/$_sig_keyid.pub" >/dev/null 2>&1; then
			die 'SHA256SUMS 签名校验失败（面板容器内的二进制判定不合格）'
		fi
		docker exec "$SERVICE_NAME" rm -rf "$_verify_dir" >/dev/null 2>&1 || true
		;;
	*)
		die '内部错误：未选择签名校验器'
		;;
	esac
}

resolve_release() {
	if [ -n "$REQUESTED_VERSION" ]; then
		RELEASE_BASE="$BASE_URL/download/v$REQUESTED_VERSION"
	else
		RELEASE_BASE="$BASE_URL/latest/download"
	fi
	info "下载 SHA256SUMS 与 SHA256SUMS.sig（$RELEASE_BASE）"
	download_or_die "$RELEASE_BASE/SHA256SUMS" "$TMP/SHA256SUMS"
	download_or_die "$RELEASE_BASE/SHA256SUMS.sig" "$TMP/SHA256SUMS.sig"
	verify_signature "$TMP/SHA256SUMS" "$TMP/SHA256SUMS.sig"
	_pattern="^[0-9a-f]{64}  1nas-tools_[0-9A-Za-z.+-]+_linux_${ARCH}\.tar\.gz$"
	_line=$(grep -E "$_pattern" "$TMP/SHA256SUMS" | head -n 1 || true)
	if [ -z "$_line" ]; then
		die "SHA256SUMS 中没有 linux/$ARCH 的安装包"
	fi
	RELEASE_DIGEST=${_line%% *}
	RELEASE_FILE=${_line##*  }
	case $RELEASE_FILE in
	1nas-tools_*_linux_"$ARCH".tar.gz) ;;
	*)
		die "SHA256SUMS 中的文件名不合法：$RELEASE_FILE"
		;;
	esac
	RELEASE_VERSION=${RELEASE_FILE#1nas-tools_}
	RELEASE_VERSION=${RELEASE_VERSION%_linux_"$ARCH".tar.gz}
	validate_version_arg "$RELEASE_VERSION"
	if [ -n "$REQUESTED_VERSION" ] && [ "$RELEASE_VERSION" != "$REQUESTED_VERSION" ]; then
		die "SHA256SUMS 中的版本 $RELEASE_VERSION 与 --version $REQUESTED_VERSION 不一致"
	fi
	info "安装包：$RELEASE_FILE（版本 $RELEASE_VERSION）"
	ARCHIVE_PATH="$TMP/$RELEASE_FILE"
	download_or_die "$BASE_URL/download/v$RELEASE_VERSION/$RELEASE_FILE" "$ARCHIVE_PATH"
	_actual=$(sha256_of "$ARCHIVE_PATH")
	if [ "$_actual" != "$RELEASE_DIGEST" ]; then
		rm -f "$ARCHIVE_PATH" || true
		die "$RELEASE_FILE 的 SHA-256 摘要不符（期望 $RELEASE_DIGEST，实际 $_actual），已删除下载的文件"
	fi
}

extract_release() {
	if tar -tzf "$ARCHIVE_PATH" 2>/dev/null | grep -E '(^/|(^|/)\.\.(/|$))' >/dev/null 2>&1; then
		die '安装包中包含不安全的路径，拒绝解压'
	fi
	_unpack_dir="$TMP/unpack"
	mkdir -p "$_unpack_dir"
	if ! tar -xzf "$ARCHIVE_PATH" -C "$_unpack_dir"; then
		die '解压安装包失败'
	fi
	_stem=${RELEASE_FILE%.tar.gz}
	_target="$_unpack_dir/$_stem/1nas-tools"
	if [ -L "$_target" ]; then
		die '安装包中的 1nas-tools 是符号链接，拒绝使用'
	fi
	if [ ! -f "$_target" ]; then
		die '安装包中缺少 1nas-tools'
	fi
	chmod 0755 "$_target"
	_reported=$("$_target" --version 2>/dev/null || true)
	_reported=$(printf '%s' "$_reported" | tr -d '[:space:]')
	if [ "$_reported" != "$RELEASE_VERSION" ]; then
		die "安装包中的二进制版本 ${_reported:-未知} 与文件名 $RELEASE_VERSION 不一致"
	fi
	DOWNLOADED_BIN=$_target
}

install_binary() {
	_bin_dir=$(phys "$INSTALL_DIR/bin")
	mkdir -p "$_bin_dir"
	chmod 0755 "$_bin_dir"
	cp "$DOWNLOADED_BIN" "$_bin_dir/.1nas-tools.new"
	chmod 0755 "$_bin_dir/.1nas-tools.new"
	mv -f "$_bin_dir/.1nas-tools.new" "$_bin_dir/1nas-tools"
}

create_directories() {
	mkdir -p "$(phys "$CONFIG_DIR")"
	chmod 0750 "$(phys "$CONFIG_DIR")"
	mkdir -p "$(phys "$DATA_DIR")"
	chmod 0750 "$(phys "$DATA_DIR")"
}

update_env_line() {
	_env_file=$1
	_env_key=$2
	_env_value=$3
	_env_current=$(conf_get "$_env_file" "$_env_key")
	if [ "$_env_current" = "$_env_value" ]; then
		return 0
	fi
	if grep -q "^$_env_key=" "$_env_file" 2>/dev/null; then
		_env_escaped=$(printf '%s' "$_env_value" | sed 's/[\\&|]/\\&/g')
		_env_tmp="$(dirname "$_env_file")/.$_env_key.$$"
		sed "s|^$_env_key=.*|$_env_key=$_env_escaped|" "$_env_file" >"$_env_tmp"
		chmod 0640 "$_env_tmp"
		mv -f "$_env_tmp" "$_env_file"
	else
		printf '%s=%s\n' "$_env_key" "$_env_value" >>"$_env_file"
	fi
	info "已更新 panel.env 中的 $_env_key=$_env_value（原值 ${_env_current:-未设置}）"
}

write_panel_env() {
	_env_file=$(config_file)
	if [ -f "$_env_file" ]; then
		if [ "$BIND_SET" -eq 1 ]; then
			update_env_line "$_env_file" PANEL_BIND_ADDR "$BIND_ADDR"
		fi
		if [ "$PORT_SET" -eq 1 ]; then
			update_env_line "$_env_file" PANEL_PORT "$PORT"
		fi
		if [ "$DATA_SET" -eq 1 ]; then
			update_env_line "$_env_file" PANEL_DATA_DIR "$DATA_DIR"
		fi
		return 0
	fi
	_env_tmp="$(phys "$CONFIG_DIR")/.panel.env.$$"
	{
		printf '%s\n' '# 1NAS-TOOLS 直接安装配置，修改后执行 systemctl restart 1nas-tools'
		printf '%s\n' 'PANEL_INSTALL_MODE=native'
		printf '%s\n' 'PANEL_HOST_ROOT=/'
		printf 'PANEL_DATA_DIR=%s\n' "$DATA_DIR"
		printf 'PANEL_PORT=%s\n' "$PORT"
		printf '%s\n' '# 0.0.0.0 允许局域网访问；127.0.0.1 仅本机访问'
		printf 'PANEL_BIND_ADDR=%s\n' "$BIND_ADDR"
		printf '%s\n' 'PANEL_COMPOSE_BIN=docker compose'
	} >"$_env_tmp"
	chmod 0640 "$_env_tmp"
	mv -f "$_env_tmp" "$_env_file"
}

# service_unit_template 与 deploy/systemd/1nas-tools.service 逐字节一致
# （deploy/test/installer/run.sh 会比对两者）。
service_unit_template() {
	cat <<'SERVICE_UNIT_EOF'
[Unit]
Description=1NAS-TOOLS panel
Documentation=https://github.com/itecho23/1nas-tools
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=simple
Environment=PANEL_INSTALL_MODE=native
Environment=PANEL_HOST_ROOT=/
Environment=PANEL_DATA_DIR=@DATA_DIR@
EnvironmentFile=-/etc/1nas-tools/panel.env
ExecStart=@INSTALL_DIR@/bin/1nas-tools
User=root
KillSignal=SIGTERM
TimeoutStopSec=20
Restart=on-failure
RestartSec=5
LimitNOFILE=65536

NoNewPrivileges=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
RestrictRealtime=yes
LockPersonality=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK

[Install]
WantedBy=multi-user.target
SERVICE_UNIT_EOF
}

# compose_file_template 与 deploy/docker-compose.yml 逐字节一致
# （deploy/test/installer/run.sh 会比对两者），写入 migrate --to docker 的 --compose-dir。
compose_file_template() {
	cat <<'COMPOSE_FILE_EOF'
# 1NAS-TOOLS 的 Docker 部署文件（Compose_File）。
#
# 1. 复制同目录的 .env.example 为 .env，设置 DATA_DIR 等变量
# 2. docker compose up -d
# 3. 浏览器打开 http://<主机IP>:9080/，按设置助理创建管理员账户
#
# 升级：docker compose pull && docker compose up -d
#
# DATA_DIR 必须是绝对路径，并会以相同路径挂载进容器（Same_Path_Mount），
# 因此在面板里看到的应用路径与宿主机一致。
services:
  panel:
    image: "${PANEL_IMAGE:-echo2341/1nas-tools:latest}"
    container_name: 1nas-tools
    restart: unless-stopped
    ports:
      # 默认 0.0.0.0 允许局域网访问；改为 127.0.0.1 则仅本机访问。
      - "${PANEL_BIND_IP:-0.0.0.0}:${PANEL_PORT:-9080}:9080"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - /:/host:ro
      - "${DATA_DIR:?在 .env 中设置绝对路径 DATA_DIR}:${DATA_DIR}"
    environment:
      PANEL_DATA_DIR: "${DATA_DIR}"
      TZ: "${TZ:-Asia/Shanghai}"
    security_opt:
      - no-new-privileges:true
COMPOSE_FILE_EOF
}

render_service_unit() {
	_unit_file=$(service_unit_file)
	_unit_dir=$(dirname "$_unit_file")
	mkdir -p "$_unit_dir"
	_escaped_install=$(printf '%s' "$INSTALL_DIR" | sed 's/[\\&|]/\\&/g')
	_escaped_data=$(printf '%s' "$DATA_DIR" | sed 's/[\\&|]/\\&/g')
	_unit_tmp="$_unit_dir/.$SERVICE_NAME.service.$$"
	service_unit_template | sed -e "s|@INSTALL_DIR@|$_escaped_install|g" -e "s|@DATA_DIR@|$_escaped_data|g" >"$_unit_tmp"
	chmod 0644 "$_unit_tmp"
	mv -f "$_unit_tmp" "$_unit_file"
}

restart_service() {
	systemctl daemon-reload
	systemctl enable "$SERVICE_NAME"
	if systemctl is-active --quiet "$SERVICE_NAME" 2>/dev/null; then
		systemctl restart "$SERVICE_NAME"
	else
		systemctl start "$SERVICE_NAME"
	fi
}

health_url() {
	_health_bind=$1
	_health_port=$2
	case $_health_bind in
	'' | 0.0.0.0 | :: | '[::]') _health_host=127.0.0.1 ;;
	*) _health_host=$_health_bind ;;
	esac
	case $_health_host in
	*:*) printf 'http://[%s]:%s/healthz' "$_health_host" "$_health_port" ;;
	*) printf 'http://%s:%s/healthz' "$_health_host" "$_health_port" ;;
	esac
}

http_get() {
	_http_url=$1
	case $DOWNLOADER in
	curl) curl -fsS -m 5 -o /dev/null "$_http_url" >/dev/null 2>&1 ;;
	wget) wget -q -T 5 -O /dev/null "$_http_url" >/dev/null 2>&1 ;;
	*) return 1 ;;
	esac
}

wait_health() {
	_health_url=$(health_url "$BIND_ADDR" "$PORT")
	_health_try=0
	info "等待服务就绪：$_health_url（最多 $((HEALTH_ATTEMPTS * HEALTH_SLEEP)) 秒）"
	while [ "$_health_try" -lt "$HEALTH_ATTEMPTS" ]; do
		if http_get "$_health_url"; then
			return 0
		fi
		_health_try=$((_health_try + 1))
		if [ "$_health_try" -lt "$HEALTH_ATTEMPTS" ]; then
			sleep "$HEALTH_SLEEP"
		fi
	done
	return 1
}

journal_tail() {
	printf '最近 50 行日志（journalctl -u %s）：\n' "$SERVICE_NAME" >&2
	journalctl -u "$SERVICE_NAME" -n 50 --no-pager >&2 || true
}

write_install_conf() {
	_conf_file=$(install_conf_file)
	_conf_tmp="$(phys "$CONFIG_DIR")/.install.conf.$$"
	{
		printf 'INSTALL_DIR=%s\n' "$INSTALL_DIR"
		printf 'DATA_DIR=%s\n' "$DATA_DIR"
		printf 'VERSION=%s\n' "$1"
	} >"$_conf_tmp"
	chmod 0640 "$_conf_tmp"
	mv -f "$_conf_tmp" "$_conf_file"
}

lan_ip() {
	case $BIND_ADDR in
	'' | 0.0.0.0 | :: | '[::]') ;;
	*)
		printf '%s' "$BIND_ADDR"
		return 0
		;;
	esac
	_lan=
	if command -v ip >/dev/null 2>&1; then
		_lan=$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9][0-9.]*\).*/\1/p' | head -n 1 || true)
	fi
	if [ -z "$_lan" ] && command -v hostname >/dev/null 2>&1; then
		_lan=$(hostname -I 2>/dev/null | awk '{ print $1 }' || true)
	fi
	case $_lan in
	'' | *[!0-9.]*) _lan=127.0.0.1 ;;
	esac
	printf '%s' "$_lan"
}

print_summary() {
	_lan=$(lan_ip)
	say ''
	say "1NAS-TOOLS $RELEASE_VERSION 已安装并启动"
	say "  访问地址：http://$_lan:$PORT/"
	say "  程序目录：$INSTALL_DIR"
	say "  配置目录：$CONFIG_DIR"
	say "  数据目录：$DATA_DIR"
	say "  查看日志：journalctl -u $SERVICE_NAME -f"
}

read_installed_version() {
	_bin=$(service_binary)
	if [ ! -x "$_bin" ]; then
		return 0
	fi
	_reported=$("$_bin" --version 2>/dev/null || true)
	_reported=$(printf '%s' "$_reported" | tr -d '[:space:]')
	case $_reported in
	'' | *[!0-9A-Za-z.+-]*) return 0 ;;
	esac
	printf '%s' "$_reported"
}

cmd_install() {
	load_existing_config
	preflight_install
	resolve_release
	extract_release
	say "安装 $RELEASE_FILE 到 $INSTALL_DIR"
	install_binary
	create_directories
	write_panel_env
	render_service_unit
	restart_service
	if ! wait_health; then
		journal_tail
		die "服务在 $((HEALTH_ATTEMPTS * HEALTH_SLEEP)) 秒内未通过健康检查"
	fi
	write_install_conf "$RELEASE_VERSION"
	print_summary
}

cmd_update() {
	resolve_state_paths
	if [ ! -x "$(service_binary)" ] && [ ! -f "$(install_conf_file)" ] && [ ! -f "$(service_unit_file)" ]; then
		die '未检测到直接安装，请先执行 install'
	fi
	load_panel_env_network
	preflight_update
	_current=$(read_installed_version)
	if [ -z "$_current" ]; then
		die "无法读取当前版本：$(service_binary) --version"
	fi
	resolve_release
	_compare=$(version_cmp "$_current" "$RELEASE_VERSION")
	if [ "$_compare" -ge 0 ] && [ "$FORCE" -eq 0 ]; then
		say "当前版本 $_current 已是最新，无需更新"
		return 0
	fi
	extract_release
	_bin_dir=$(phys "$INSTALL_DIR/bin")
	if [ ! -d "$_bin_dir" ]; then
		die "程序目录不存在：$INSTALL_DIR/bin"
	fi
	cp -p "$_bin_dir/1nas-tools" "$_bin_dir/.1nas-tools.prev.new"
	mv -f "$_bin_dir/.1nas-tools.prev.new" "$_bin_dir/1nas-tools.prev"
	cp "$DOWNLOADED_BIN" "$_bin_dir/.1nas-tools.new"
	chmod 0755 "$_bin_dir/.1nas-tools.new"
	mv -f "$_bin_dir/.1nas-tools.new" "$_bin_dir/1nas-tools"
	systemctl restart "$SERVICE_NAME"
	if ! wait_health; then
		say '更新后健康检查失败，正在回滚…'
		mv -f "$_bin_dir/1nas-tools.prev" "$_bin_dir/1nas-tools"
		systemctl restart "$SERVICE_NAME"
		if wait_health; then
			say "已回滚到 $_current，服务已恢复"
		else
			say '回滚后服务仍未就绪，请人工检查'
		fi
		journal_tail
		exit 1
	fi
	write_install_conf "$RELEASE_VERSION"
	say "更新完成：$_current → $RELEASE_VERSION"
	say "  程序目录：$INSTALL_DIR"
	say "  查看日志：journalctl -u $SERVICE_NAME -f"
}

confirm_purge() {
	if [ "$ASSUME_YES" -eq 1 ]; then
		return 0
	fi
	_tty=/dev/tty
	if [ -n "$ROOT" ] && [ -n "${INSTALLER_TEST_TTY:-}" ]; then
		_tty=$INSTALLER_TEST_TTY
	fi
	if [ ! -r "$_tty" ]; then
		die '删除数据目录需要输入 yes 确认，但当前没有可用的终端；请加 --yes 跳过确认'
	fi
	printf '将删除 %s 与 %s，不可恢复。输入 yes 确认：' "$CONFIG_DIR" "$DATA_DIR" >&2
	_answer=
	read -r _answer <"$_tty" || _answer=
	if [ "$_answer" != yes ]; then
		say '已取消删除，配置目录与数据目录保持不变'
		return 1
	fi
	return 0
}

count_app_containers() {
	_prefix="$DATA_DIR/compose/"
	_dirs=$(docker ps --format '{{.Label "com.docker.compose.project.working_dir"}}' 2>/dev/null || true)
	printf '%s\n' "$_dirs" | awk -v prefix="$_prefix" 'index($0, prefix) == 1 { count++ } END { print count + 0 }'
}

cmd_uninstall() {
	if [ ! -f "$(install_conf_file)" ] && [ ! -f "$(service_unit_file)" ]; then
		say '未检测到直接安装'
		return 0
	fi
	resolve_state_paths
	if [ "$PURGE" -eq 1 ]; then
		if [ -z "$DATA_DIR" ] || [ "$DATA_DIR" = / ] || [ "$DATA_DIR" = // ]; then
			die "拒绝删除不安全的数据目录：${DATA_DIR:-空}"
		fi
		_recorded=$(conf_get "$(install_conf_file)" DATA_DIR)
		if [ -n "$_recorded" ] && [ "$_recorded" != "$DATA_DIR" ]; then
			die "数据目录 $DATA_DIR 与 install.conf 记录的 $_recorded 不一致，拒绝删除"
		fi
	fi
	preflight_uninstall
	systemctl disable --now "$SERVICE_NAME" >/dev/null 2>&1 || true
	rm -f "$(service_unit_file)"
	if [ -n "$INSTALL_DIR" ] && [ "$INSTALL_DIR" != / ]; then
		rm -rf "$(phys "$INSTALL_DIR")"
	fi
	systemctl daemon-reload
	_running=$(count_app_containers)
	say "1NAS-TOOLS 已卸载"
	say "  仍在运行的应用容器：$_running 个（未删除，可继续在 Docker 中管理）"
	if [ "$PURGE" -eq 0 ]; then
		say '  配置目录与数据目录已保留：'
		say "    配置目录：$CONFIG_DIR"
		say "    数据目录：$DATA_DIR"
		say "  如需一并删除，请执行：sudo sh install.sh uninstall --purge"
		return 0
	fi
	if ! confirm_purge; then
		return 0
	fi
	rm -rf "$(phys "$CONFIG_DIR")"
	rm -rf "$(phys "$DATA_DIR")"
	say "已删除 $CONFIG_DIR 与 $DATA_DIR"
}

utc_timestamp() {
	date -u +%Y%m%dT%H%M%SZ
}

is_safe_abs_path() {
	case $1 in
	/*) ;;
	*) return 1 ;;
	esac
	if [ "$1" = / ]; then
		return 1
	fi
	case $1 in
	*..*) return 1 ;;
	esac
	case $1 in
	*[!0-9A-Za-z._+/-]*) return 1 ;;
	esac
	return 0
}

# is_prefix_path A B：A 等于 B 或 B 位于 A 之下时为真。
is_prefix_path() {
	_prefix_a=$1
	_prefix_b=$2
	if [ "$_prefix_a" = / ]; then
		return 0
	fi
	if [ "$_prefix_b" = "$_prefix_a" ]; then
		return 0
	fi
	case $_prefix_b in
	"$_prefix_a"/*) return 0 ;;
	esac
	return 1
}

dir_has_entries() {
	if [ ! -d "$1" ]; then
		return 1
	fi
	_first_entry=$(find "$1" -mindepth 1 -maxdepth 1 -print 2>/dev/null | head -n 1)
	[ -n "$_first_entry" ]
}

# image_version_of 从镜像引用中取出形如 0.4.0 的标签；latest 等非版本标签
# 打印空字符串，由调用方改用容器内二进制的 --version。
image_version_of() {
	_image_ref=$1
	_image_tag=${_image_ref##*:}
	case $_image_tag in
	[0-9]*[0-9A-Za-z.+-]*) ;;
	*) return 0 ;;
	esac
	case $_image_tag in
	*[!0-9A-Za-z.+-]*) return 0 ;;
	esac
	printf '%s' "$_image_tag"
}

detect_timezone() {
	_timezone=
	if command -v timedatectl >/dev/null 2>&1; then
		_timezone=$(timedatectl show -p Timezone --value 2>/dev/null || true)
	fi
	case $_timezone in
	'' | *[!0-9A-Za-z_+/-]*) _timezone=Asia/Shanghai ;;
	esac
	printf '%s' "$_timezone"
}

ensure_source_container_running() {
	_running_state=$(docker inspect --format '{{.State.Running}}' "$SERVICE_NAME" 2>/dev/null) || _running_state=
	_running_state=$(printf '%s' "$_running_state" | tr -d '[:space:]')
	case $_running_state in
	true) return 0 ;;
	'') die '未找到名为 1nas-tools 的容器；如需从 Docker 迁移，请先启动该容器' ;;
	*) die '容器 1nas-tools 未运行，无法迁移' ;;
	esac
}

check_target_container_free() {
	_existing_target=$(docker ps -a --filter 'name=^/1nas-tools$' -q 2>/dev/null || true)
	if [ -n "$_existing_target" ]; then
		die '本机已存在名为 1nas-tools 的容器，无法迁移到 Docker 部署'
	fi
}

# read_docker_source 从运行中的 1nas-tools 容器读取迁移所需信息：
# D_C（PANEL_DATA_DIR 容器内路径）、D_H（其 bind mount 的宿主路径）、
# D_PORT/D_BIND（9080/tcp 的宿主端口与监听地址）、D_IMAGE、D_POLICY。
read_docker_source() {
	D_C=
	D_H=
	D_PORT=
	D_BIND=
	D_IMAGE=
	D_POLICY=
	_env_out=$(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$SERVICE_NAME") ||
		die '无法读取容器 1nas-tools 的环境变量'
	D_C=$(printf '%s\n' "$_env_out" | sed -n 's/^PANEL_DATA_DIR=//p' | head -n 1)
	if [ -z "$D_C" ]; then
		die '无法从容器 1nas-tools 读取 PANEL_DATA_DIR，拒绝迁移'
	fi
	if ! is_safe_abs_path "$D_C"; then
		die "容器内 PANEL_DATA_DIR 不是安全的绝对路径：$D_C"
	fi
	_mount_out=$(docker inspect --format '{{range .Mounts}}{{.Destination}}|{{.Source}}|{{.Type}}{{println}}{{end}}' "$SERVICE_NAME") ||
		die '无法读取容器 1nas-tools 的挂载信息'
	D_H=$(printf '%s\n' "$_mount_out" | awk -F'|' -v dest="$D_C" '$1 == dest && $3 == "bind" { print $2; exit }')
	if [ -z "$D_H" ]; then
		die "容器内数据目录 $D_C 没有对应的 bind mount（数据可能在容器层）；请先把 Docker 部署改为 Same_Path_Mount 后再迁移"
	fi
	if ! is_safe_abs_path "$D_H"; then
		die "数据目录挂载的宿主路径不安全：$D_H"
	fi
	_port_out=$(docker inspect --format '{{range $p, $conf := .HostConfig.PortBindings}}{{$p}} {{range $conf}}{{.HostIp}}:{{.HostPort}} {{end}}{{println}}{{end}}' "$SERVICE_NAME") ||
		die '无法读取容器 1nas-tools 的端口映射'
	_port_pair=$(printf '%s\n' "$_port_out" | awk '$1 == "9080/tcp" { print $2; exit }')
	if [ -z "$_port_pair" ]; then
		die '无法从容器 1nas-tools 读取 9080/tcp 的端口映射'
	fi
	D_BIND=${_port_pair%:*}
	D_PORT=${_port_pair##*:}
	if [ -z "$D_BIND" ]; then
		D_BIND=0.0.0.0
	fi
	case $D_PORT in
	'' | *[!0-9]*) die "容器 1nas-tools 的宿主端口不合法：$D_PORT" ;;
	esac
	if [ "$D_PORT" -lt 1 ] || [ "$D_PORT" -gt 65535 ]; then
		die "容器 1nas-tools 的宿主端口不合法：$D_PORT"
	fi
	case $D_BIND in
	*[!0-9A-Za-z:.%-]*) die "容器 1nas-tools 的监听地址不合法：$D_BIND" ;;
	esac
	D_IMAGE=$(docker inspect --format '{{.Config.Image}}' "$SERVICE_NAME" 2>/dev/null | head -n 1) ||
		die '无法读取容器 1nas-tools 的镜像'
	D_POLICY=$(docker inspect --format '{{.HostConfig.RestartPolicy.Name}}' "$SERVICE_NAME" 2>/dev/null || true)
	D_POLICY=$(printf '%s' "$D_POLICY" | tr -d '[:space:]')
	if [ -z "$D_POLICY" ]; then
		D_POLICY=no
	fi
}

check_migration_record_free() {
	_record_file=$(migration_conf_file)
	if [ ! -f "$_record_file" ]; then
		return 0
	fi
	_record_status=$(conf_get "$_record_file" STATUS)
	case $_record_status in
	running) die '上次迁移未完成（migration.conf STATUS=running），请先执行 sudo sh install.sh migrate --rollback' ;;
	done) die '已存在已完成的迁移记录，请先执行 migrate --rollback 或 migrate --cleanup' ;;
	esac
	return 0
}

write_migration_conf() {
	_mc_status=$1
	_mc_failed=${2:-}
	_mc_file=$(migration_conf_file)
	_mc_dir=$(dirname "$_mc_file")
	mkdir -p "$_mc_dir"
	_mc_tmp="$_mc_dir/.migration.conf.$$"
	{
		printf 'MIGRATION_ID=%s\n' "$MIGRATION_ID"
		printf 'DIRECTION=%s\n' "$MIGRATE_DIRECTION"
		printf 'STATUS=%s\n' "$_mc_status"
		printf 'SOURCE_DATA_DIR=%s\n' "$SOURCE_DATA_DIR"
		printf 'TARGET_DATA_DIR=%s\n' "$TARGET_DATA_DIR"
		printf 'SHARED_DATA_DIR=%s\n' "$SHARED_DATA_DIR"
		printf 'BACKUP_DIR=%s\n' "$BACKUP_DIR"
		printf 'SOURCE_CONTAINER=%s\n' "$SERVICE_NAME"
		printf 'SOURCE_RESTART_POLICY=%s\n' "$SOURCE_RESTART_POLICY"
		printf 'COMPOSE_DIR=%s\n' "$COMPOSE_DIR"
		printf 'REWRITTEN=%s\n' "$MIGRATE_REWRITTEN"
		printf 'FAILED_STEP=%s\n' "$_mc_failed"
	} >"$_mc_tmp"
	chmod 0640 "$_mc_tmp"
	mv -f "$_mc_tmp" "$_mc_file"
}

load_migration_record() {
	_record_file=$(migration_conf_file)
	if [ ! -f "$_record_file" ]; then
		die '未找到迁移记录 /etc/1nas-tools/migration.conf；没有可回退或清理的迁移'
	fi
	MIGRATION_ID=$(conf_get "$_record_file" MIGRATION_ID)
	MIGRATE_DIRECTION=$(conf_get "$_record_file" DIRECTION)
	MIGRATION_STATUS=$(conf_get "$_record_file" STATUS)
	SOURCE_DATA_DIR=$(conf_get "$_record_file" SOURCE_DATA_DIR)
	TARGET_DATA_DIR=$(conf_get "$_record_file" TARGET_DATA_DIR)
	SHARED_DATA_DIR=$(conf_get "$_record_file" SHARED_DATA_DIR)
	BACKUP_DIR=$(conf_get "$_record_file" BACKUP_DIR)
	SOURCE_RESTART_POLICY=$(conf_get "$_record_file" SOURCE_RESTART_POLICY)
	COMPOSE_DIR=$(conf_get "$_record_file" COMPOSE_DIR)
	MIGRATE_REWRITTEN=$(conf_get "$_record_file" REWRITTEN)
	if [ -z "$MIGRATE_REWRITTEN" ]; then
		MIGRATE_REWRITTEN=0
	fi
}

restore_panel_db() {
	_restore_dir=$(phys "$BACKUP_DIR")
	if [ ! -d "$_restore_dir" ]; then
		return 0
	fi
	for _restore_db in "$_restore_dir/panel.db"*; do
		[ -f "$_restore_db" ] || continue
		cp -p "$_restore_db" "$(phys "$SOURCE_DATA_DIR")/" || return 1
	done
	return 0
}

restore_backup_files() {
	_restore_files=$(phys "$BACKUP_DIR")/files
	if [ ! -d "$_restore_files" ]; then
		return 0
	fi
	cp -a "$_restore_files/." "$(phys "$SOURCE_DATA_DIR")/" || return 1
	return 0
}

backup_panel_db() {
	_backup_dir=$(phys "$BACKUP_DIR")
	mkdir -p "$_backup_dir" || return 1
	chmod 0750 "$_backup_dir" || return 1
	_backup_found=0
	for _backup_file in "$(phys "$SOURCE_DATA_DIR")/panel.db"*; do
		[ -f "$_backup_file" ] || continue
		cp -p "$_backup_file" "$_backup_dir/" || return 1
		_backup_found=1
	done
	if [ "$_backup_found" -ne 1 ]; then
		return 1
	fi
	MIGRATE_BACKUP_DONE=1
	return 0
}

copy_data_dir() {
	_copy_target=$(phys "$TARGET_DATA_DIR")
	mkdir -p "$_copy_target" || return 1
	chmod 0750 "$_copy_target" || return 1
	MIGRATE_COPY_DONE=1
	cp -a "$(phys "$SOURCE_DATA_DIR")/." "$_copy_target/" || return 1
	for _copy_backup in "$_copy_target/backups/migration-"*; do
		[ -e "$_copy_backup" ] || continue
		rm -rf "$_copy_backup" || return 1
	done
	return 0
}

migrate_validate_pair() {
	if is_prefix_path "$1" "$2" || is_prefix_path "$2" "$1"; then
		die "路径 $1 与 $2 互为祖先，无法安全改写；请用 --data-dir 指定其他目录"
	fi
}

migrate_precheck_rewrites() {
	if [ "$SOURCE_DATA_CONTAINER" != "$SOURCE_DATA_DIR" ]; then
		if [ "$TARGET_DATA_DIR" = "$SOURCE_DATA_DIR" ]; then
			migrate_validate_pair "$SOURCE_DATA_CONTAINER" "$SOURCE_DATA_DIR"
		else
			migrate_validate_pair "$SOURCE_DATA_CONTAINER" "$TARGET_DATA_DIR"
		fi
	fi
	if [ "$TARGET_DATA_DIR" != "$SOURCE_DATA_DIR" ]; then
		migrate_validate_pair "$SOURCE_DATA_DIR" "$TARGET_DATA_DIR"
	fi
}

migrate_rewrite_pair() {
	_rewrite_from=$1
	_rewrite_to=$2
	if [ "$_rewrite_from" = "$_rewrite_to" ]; then
		return 0
	fi
	MIGRATION_STEP="改写路径 $_rewrite_from → $_rewrite_to"
	"$MIGRATE_BIN" migrate-paths --data-dir "$TARGET_DATA_DIR" --from "$_rewrite_from" \
		--to "$_rewrite_to" --backup "$BACKUP_DIR/files" || return 1
	MIGRATE_REWRITTEN=1
	return 0
}

migrate_rewrite_paths() {
	if [ "$SOURCE_DATA_CONTAINER" = "$SOURCE_DATA_DIR" ]; then
		migrate_rewrite_pair "$SOURCE_DATA_DIR" "$TARGET_DATA_DIR" || return 1
	elif [ "$TARGET_DATA_DIR" = "$SOURCE_DATA_DIR" ]; then
		migrate_rewrite_pair "$SOURCE_DATA_CONTAINER" "$SOURCE_DATA_DIR" || return 1
	else
		migrate_rewrite_pair "$SOURCE_DATA_CONTAINER" "$TARGET_DATA_DIR" || return 1
		migrate_rewrite_pair "$SOURCE_DATA_DIR" "$TARGET_DATA_DIR" || return 1
	fi
	return 0
}

data_info() {
	DATA_INFO_INSTANCES=
	DATA_INFO_ERROR=
	_data_out=$("$MIGRATE_BIN" data-info --data-dir "$1" 2>&1) || {
		DATA_INFO_ERROR=$_data_out
		return 1
	}
	_data_count=$(printf '%s\n' "$_data_out" |
		sed -n 's/.*"instances"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' | head -n 1)
	case $_data_count in
	'' | *[!0-9]*)
		DATA_INFO_ERROR=$_data_out
		return 1
		;;
	esac
	DATA_INFO_INSTANCES=$_data_count
	case $_data_out in
	*'"schemaSupported":false'* | *'"schemaSupported": false'*) DATA_INFO_SUPPORTED=0 ;;
	*) DATA_INFO_SUPPORTED=1 ;;
	esac
	return 0
}

migrate_undo() {
	if [ "$MIGRATE_DIRECTION" = to-native ]; then
		if [ "$MIGRATE_TARGET_INSTALLED" -eq 1 ]; then
			systemctl disable --now "$SERVICE_NAME" >/dev/null 2>&1 || true
			rm -f "$(service_unit_file)" || true
			systemctl daemon-reload >/dev/null 2>&1 || true
			if [ "$MIGRATE_INSTALL_DIR_PREEXISTED" -eq 0 ]; then
				case $INSTALL_DIR in
				'' | /) ;;
				*) rm -rf "$(phys "$INSTALL_DIR")" || true ;;
				esac
			fi
			if [ "$MIGRATE_PANEL_ENV_CREATED" -eq 1 ]; then
				rm -f "$(config_file)" || true
			fi
			if [ "$MIGRATE_INSTALL_CONF_CREATED" -eq 1 ]; then
				rm -f "$(install_conf_file)" || true
			fi
		fi
	else
		docker compose --project-directory "$COMPOSE_DIR" -p "$SERVICE_NAME" down >/dev/null 2>&1 || true
		if [ "$MIGRATE_COMPOSE_FILES_CREATED" -eq 1 ]; then
			rm -f "$(phys "$COMPOSE_DIR/docker-compose.yml")" "$(phys "$COMPOSE_DIR/.env")" || true
		fi
	fi
	if [ "$MIGRATE_BACKUP_DONE" -eq 1 ] && [ "$SHARED_DATA_DIR" = 1 ]; then
		restore_panel_db || true
		if [ "$MIGRATE_REWRITTEN" -eq 1 ]; then
			restore_backup_files || true
		fi
	fi
	if [ "$SHARED_DATA_DIR" = 0 ] && [ "$MIGRATE_COPY_DONE" -eq 1 ]; then
		case $TARGET_DATA_DIR in
		'' | /) ;;
		*) rm -rf "$(phys "$TARGET_DATA_DIR")" || true ;;
		esac
	fi
	if [ "$MIGRATE_SOURCE_STOPPED" -eq 1 ]; then
		if [ "$MIGRATE_DIRECTION" = to-docker ]; then
			systemctl enable --now "$SERVICE_NAME" >/dev/null 2>&1 || true
		else
			if [ -n "$SOURCE_RESTART_POLICY" ] && [ "$SOURCE_RESTART_POLICY" != no ]; then
				docker update --restart="$SOURCE_RESTART_POLICY" "$SERVICE_NAME" >/dev/null 2>&1 || true
			fi
			docker start "$SERVICE_NAME" >/dev/null 2>&1 || true
		fi
	fi
}

migrate_fail() {
	_fail_reason=$1
	MIGRATE_ACTIVE=0
	if [ -n "$MIGRATION_STEP" ]; then
		printf 'install.sh: 迁移失败于步骤「%s」：%s\n' "$MIGRATION_STEP" "$_fail_reason" >&2
	else
		printf 'install.sh: 迁移失败：%s\n' "$_fail_reason" >&2
	fi
	migrate_undo
	MIGRATION_STATUS=rolled-back
	if [ -n "$MIGRATION_ID" ]; then
		write_migration_conf rolled-back "$MIGRATION_STEP: $_fail_reason" || true
	fi
	printf 'install.sh: 已撤销本次迁移，源部署已恢复；应用容器未被停止\n' >&2
	exit 1
}

preflight_migrate_native() {
	check_root
	check_arch
	check_systemd
	check_downloader
	check_sha_tool
	check_docker
	check_docker_socket
	ensure_source_container_running
	select_verifier
	if [ -f "$(install_conf_file)" ] || [ -f "$(service_unit_file)" ] || [ -f "$(config_file)" ]; then
		die '本机已存在直接安装，拒绝重复迁移；如需先回到 Docker，请执行 migrate --to docker'
	fi
	check_space "$INSTALL_DIR" '程序目录'
}

preflight_migrate_to_docker() {
	check_root
	check_systemd
	check_downloader
	check_docker
	check_docker_socket
	check_target_container_free
	if [ ! -f "$(install_conf_file)" ] && [ ! -f "$(service_unit_file)" ]; then
		die '未检测到直接安装，无法迁移到 Docker 部署'
	fi
}

prepare_compose_target() {
	_compose_phys=$(phys "$COMPOSE_DIR")
	if [ -e "$_compose_phys/docker-compose.yml" ] || [ -e "$_compose_phys/.env" ]; then
		die "$COMPOSE_DIR 中已存在 docker-compose.yml 或 .env，拒绝覆盖"
	fi
}

write_compose_files() {
	_compose_phys=$(phys "$COMPOSE_DIR")
	mkdir -p "$_compose_phys" || die "无法创建目录 $COMPOSE_DIR"
	MIGRATE_COMPOSE_FILES_CREATED=1
	compose_file_template >"$_compose_phys/.docker-compose.yml.$$" || die '写入 docker-compose.yml 失败'
	chmod 0644 "$_compose_phys/.docker-compose.yml.$$"
	mv -f "$_compose_phys/.docker-compose.yml.$$" "$_compose_phys/docker-compose.yml"
	_compose_tz=$(detect_timezone)
	{
		printf '%s\n' '# 由 install.sh migrate --to docker 生成'
		printf 'PANEL_IMAGE=%s\n' "$IMAGE"
		printf 'DATA_DIR=%s\n' "$TARGET_DATA_DIR"
		printf 'PANEL_BIND_IP=%s\n' "$D_BIND"
		printf 'PANEL_PORT=%s\n' "$D_PORT"
		printf 'TZ=%s\n' "$_compose_tz"
	} >"$_compose_phys/.env.$$" || die '写入 .env 失败'
	chmod 0640 "$_compose_phys/.env.$$"
	mv -f "$_compose_phys/.env.$$" "$_compose_phys/.env"
}

print_redeploy_instances() {
	if [ "$MIGRATE_REWRITTEN" -ne 1 ]; then
		return 0
	fi
	_instances_dir=$(phys "$TARGET_DATA_DIR")/compose
	if [ ! -d "$_instances_dir" ]; then
		return 0
	fi
	_instances_found=0
	for _instance_path in "$_instances_dir"/*; do
		[ -d "$_instance_path" ] || continue
		_instance_name=${_instance_path##*/}
		case $_instance_name in
		.*) continue ;;
		esac
		if [ "$_instances_found" -eq 0 ]; then
			say '  以下实例的记录路径已改写，请在面板中对它们执行「重新部署」：'
			_instances_found=1
		fi
		say "    - $_instance_name"
	done
}

print_migrate_summary() {
	_summary_label=$1
	_summary_lan=$(lan_ip)
	say ''
	say "迁移完成：$_summary_label"
	say "  访问地址：http://$_summary_lan:$PORT/"
	say "  数据目录：$TARGET_DATA_DIR"
	say "  数据备份：$BACKUP_DIR"
	if [ "$MIGRATE_DIRECTION" = to-native ]; then
		say "  程序目录：$INSTALL_DIR"
		say "  配置目录：$CONFIG_DIR"
	fi
	say '  源部署文件已保留，应用容器未被停止。'
	print_redeploy_instances
	say '  回退到源部署：sudo sh install.sh migrate --rollback'
	say '  删除源部署：sudo sh install.sh migrate --cleanup'
}

cmd_migrate_to_native() {
	preflight_migrate_native
	read_docker_source
	SOURCE_DATA_DIR=$D_H
	SOURCE_DATA_CONTAINER=$D_C
	if [ "$DATA_SET" -eq 1 ]; then
		TARGET_DATA_DIR=$DATA_DIR
	else
		TARGET_DATA_DIR=$D_H
	fi
	SHARED_DATA_DIR=0
	if [ "$TARGET_DATA_DIR" = "$D_H" ]; then
		SHARED_DATA_DIR=1
	fi
	if [ "$SHARED_DATA_DIR" -eq 0 ]; then
		if is_prefix_path "$TARGET_DATA_DIR" "$D_H" || is_prefix_path "$D_H" "$TARGET_DATA_DIR"; then
			die "目标数据目录 $TARGET_DATA_DIR 与源数据目录 $D_H 互为祖先，请换一个目录"
		fi
		if dir_has_entries "$(phys "$TARGET_DATA_DIR")"; then
			die "目标数据目录 $TARGET_DATA_DIR 已存在且非空，拒绝覆盖"
		fi
	fi
	migrate_precheck_rewrites
	check_space "$TARGET_DATA_DIR" '数据目录'
	check_migration_record_free
	if [ -z "$REQUESTED_VERSION" ]; then
		REQUESTED_VERSION=$(image_version_of "$D_IMAGE")
	fi
	if [ -z "$REQUESTED_VERSION" ]; then
		REQUESTED_VERSION=$(docker exec "$SERVICE_NAME" /usr/local/bin/1nas-tools --version 2>/dev/null | tr -d '[:space:]' || true)
	fi
	if [ -z "$REQUESTED_VERSION" ]; then
		die "无法确定源容器的面板版本（镜像 ${D_IMAGE:-未知}）；请用 --version 指定"
	fi
	validate_version_arg "$REQUESTED_VERSION"
	MIGRATION_STEP='下载并校验安装包'
	resolve_release
	extract_release
	MIGRATE_BIN=$DOWNLOADED_BIN
	MIGRATION_STEP='读取源数据'
	if ! data_info "$SOURCE_DATA_DIR"; then
		die "无法读取源数据目录 $SOURCE_DATA_DIR 中的 panel.db：$DATA_INFO_ERROR"
	fi
	if [ "$DATA_INFO_SUPPORTED" -ne 1 ]; then
		die '源 panel.db 的数据版本高于当前面板支持的版本，拒绝迁移'
	fi
	_source_instances=$DATA_INFO_INSTANCES
	MIGRATION_ID=$(utc_timestamp)
	BACKUP_DIR="$SOURCE_DATA_DIR/backups/migration-$MIGRATION_ID"
	MIGRATE_DIRECTION=to-native
	SOURCE_RESTART_POLICY=$D_POLICY
	MIGRATION_STATUS=running
	write_migration_conf running ''
	MIGRATE_ACTIVE=1
	MIGRATION_STEP='停止源 Panel'
	docker update --restart=no "$SERVICE_NAME" || migrate_fail "docker update --restart=no $SERVICE_NAME 失败"
	MIGRATE_SOURCE_STOPPED=1
	docker stop -t 20 "$SERVICE_NAME" || migrate_fail "docker stop -t 20 $SERVICE_NAME 失败"
	MIGRATION_STEP='读取源统计'
	if ! data_info "$SOURCE_DATA_DIR"; then
		migrate_fail "无法读取源数据目录：$DATA_INFO_ERROR"
	fi
	if [ "$DATA_INFO_SUPPORTED" -ne 1 ]; then
		migrate_fail '源 panel.db 的数据版本高于当前面板支持的版本'
	fi
	_source_instances=$DATA_INFO_INSTANCES
	MIGRATION_STEP='备份 panel.db'
	backup_panel_db || migrate_fail "无法备份 $SOURCE_DATA_DIR/panel.db 到 $BACKUP_DIR"
	if [ "$SHARED_DATA_DIR" -eq 0 ]; then
		MIGRATION_STEP='复制数据目录'
		copy_data_dir || migrate_fail "无法复制 $SOURCE_DATA_DIR 到 $TARGET_DATA_DIR"
	fi
	MIGRATION_STEP='改写路径'
	migrate_rewrite_paths || migrate_fail 'migrate-paths 改写失败'
	DATA_DIR=$TARGET_DATA_DIR
	PORT=$D_PORT
	BIND_ADDR=$D_BIND
	if [ -e "$(phys "$INSTALL_DIR")" ]; then
		MIGRATE_INSTALL_DIR_PREEXISTED=1
	fi
	MIGRATE_TARGET_INSTALLED=1
	MIGRATION_STEP='安装直接部署'
	install_binary
	create_directories
	MIGRATE_PANEL_ENV_CREATED=1
	write_panel_env
	render_service_unit
	restart_service
	MIGRATION_STEP='健康检查'
	if ! wait_health; then
		journal_tail
		migrate_fail "服务在 $((HEALTH_ATTEMPTS * HEALTH_SLEEP)) 秒内未通过健康检查"
	fi
	MIGRATION_STEP='校验实例数'
	MIGRATE_BIN=$(service_binary)
	if ! data_info "$TARGET_DATA_DIR"; then
		migrate_fail "无法读取目标数据目录：$DATA_INFO_ERROR"
	fi
	if [ "$DATA_INFO_INSTANCES" != "$_source_instances" ]; then
		migrate_fail "实例数不一致（源 $_source_instances，目标 $DATA_INFO_INSTANCES）"
	fi
	MIGRATE_INSTALL_CONF_CREATED=1
	write_install_conf "$RELEASE_VERSION"
	MIGRATION_STATUS='done'
	write_migration_conf 'done' ''
	print_migrate_summary 'Docker 安装 → 直接安装'
}

cmd_migrate_to_docker() {
	preflight_migrate_to_docker
	prepare_compose_target
	_requested_data=
	if [ "$DATA_SET" -eq 1 ]; then
		_requested_data=$DATA_DIR
	fi
	resolve_state_paths
	load_panel_env_network
	SOURCE_DATA_DIR=$DATA_DIR
	SOURCE_DATA_CONTAINER=$DATA_DIR
	if ! is_safe_abs_path "$SOURCE_DATA_DIR"; then
		die "源数据目录不安全：$SOURCE_DATA_DIR"
	fi
	if [ -n "$_requested_data" ]; then
		TARGET_DATA_DIR=$_requested_data
	else
		TARGET_DATA_DIR=$SOURCE_DATA_DIR
	fi
	SHARED_DATA_DIR=0
	if [ "$TARGET_DATA_DIR" = "$SOURCE_DATA_DIR" ]; then
		SHARED_DATA_DIR=1
	fi
	if [ "$SHARED_DATA_DIR" -eq 0 ]; then
		if is_prefix_path "$TARGET_DATA_DIR" "$SOURCE_DATA_DIR" || is_prefix_path "$SOURCE_DATA_DIR" "$TARGET_DATA_DIR"; then
			die "目标数据目录 $TARGET_DATA_DIR 与源数据目录 $SOURCE_DATA_DIR 互为祖先，请换一个目录"
		fi
		if dir_has_entries "$(phys "$TARGET_DATA_DIR")"; then
			die "目标数据目录 $TARGET_DATA_DIR 已存在且非空，拒绝覆盖"
		fi
	fi
	migrate_precheck_rewrites
	check_space "$TARGET_DATA_DIR" '数据目录'
	check_migration_record_free
	MIGRATE_BIN=$(service_binary)
	if [ ! -x "$MIGRATE_BIN" ]; then
		die "程序目录中缺少面板二进制：$MIGRATE_BIN"
	fi
	_current_version=$(read_installed_version)
	if [ -z "$_current_version" ]; then
		die "无法读取当前面板版本：$MIGRATE_BIN --version"
	fi
	RELEASE_VERSION=$_current_version
	D_PORT=$PORT
	D_BIND=$BIND_ADDR
	if [ -z "$IMAGE" ]; then
		IMAGE="echo2341/1nas-tools:$_current_version"
	fi
	MIGRATION_STEP='读取源数据'
	if ! data_info "$SOURCE_DATA_DIR"; then
		die "无法读取源数据目录 $SOURCE_DATA_DIR 中的 panel.db：$DATA_INFO_ERROR"
	fi
	if [ "$DATA_INFO_SUPPORTED" -ne 1 ]; then
		die '源 panel.db 的数据版本高于当前面板支持的版本，拒绝迁移'
	fi
	_source_instances=$DATA_INFO_INSTANCES
	MIGRATION_STEP='拉取镜像'
	docker pull "$IMAGE" || die "docker pull $IMAGE 失败，源部署未改动"
	MIGRATION_ID=$(utc_timestamp)
	BACKUP_DIR="$SOURCE_DATA_DIR/backups/migration-$MIGRATION_ID"
	MIGRATE_DIRECTION=to-docker
	SOURCE_RESTART_POLICY=
	MIGRATION_STATUS=running
	write_migration_conf running ''
	MIGRATE_ACTIVE=1
	MIGRATION_STEP='停止源 Panel'
	systemctl stop "$SERVICE_NAME" || migrate_fail "systemctl stop $SERVICE_NAME 失败"
	MIGRATE_SOURCE_STOPPED=1
	systemctl disable "$SERVICE_NAME" || migrate_fail "systemctl disable $SERVICE_NAME 失败"
	MIGRATION_STEP='读取源统计'
	if ! data_info "$SOURCE_DATA_DIR"; then
		migrate_fail "无法读取源数据目录：$DATA_INFO_ERROR"
	fi
	if [ "$DATA_INFO_SUPPORTED" -ne 1 ]; then
		migrate_fail '源 panel.db 的数据版本高于当前面板支持的版本'
	fi
	_source_instances=$DATA_INFO_INSTANCES
	MIGRATION_STEP='备份 panel.db'
	backup_panel_db || migrate_fail "无法备份 $SOURCE_DATA_DIR/panel.db 到 $BACKUP_DIR"
	if [ "$SHARED_DATA_DIR" -eq 0 ]; then
		MIGRATION_STEP='复制数据目录'
		copy_data_dir || migrate_fail "无法复制 $SOURCE_DATA_DIR 到 $TARGET_DATA_DIR"
	fi
	MIGRATION_STEP='改写路径'
	migrate_rewrite_paths || migrate_fail 'migrate-paths 改写失败'
	MIGRATION_STEP='生成 Compose 文件'
	write_compose_files
	MIGRATION_STEP='启动 Docker 部署'
	docker compose --project-directory "$COMPOSE_DIR" -p "$SERVICE_NAME" up -d ||
		migrate_fail 'docker compose up -d 失败'
	MIGRATION_STEP='健康检查'
	if ! wait_health; then
		migrate_fail "服务在 $((HEALTH_ATTEMPTS * HEALTH_SLEEP)) 秒内未通过健康检查"
	fi
	MIGRATION_STEP='校验实例数'
	MIGRATE_BIN=$(service_binary)
	if ! data_info "$TARGET_DATA_DIR"; then
		migrate_fail "无法读取目标数据目录：$DATA_INFO_ERROR"
	fi
	if [ "$DATA_INFO_INSTANCES" != "$_source_instances" ]; then
		migrate_fail "实例数不一致（源 $_source_instances，目标 $DATA_INFO_INSTANCES）"
	fi
	MIGRATION_STATUS='done'
	write_migration_conf 'done' ''
	print_migrate_summary '直接安装 → Docker 安装'
}

confirm_cleanup() {
	if [ "$ASSUME_YES" -eq 1 ]; then
		return 0
	fi
	_tty=/dev/tty
	if [ -n "$ROOT" ] && [ -n "${INSTALLER_TEST_TTY:-}" ]; then
		_tty=$INSTALLER_TEST_TTY
	fi
	if [ ! -r "$_tty" ]; then
		die '删除源部署需要输入 yes 确认，但当前没有可用的终端；请加 --yes 跳过确认'
	fi
	case $MIGRATE_DIRECTION in
	to-native) _cleanup_scope='容器 1nas-tools' ;;
	to-docker) _cleanup_scope='Service_Unit、程序目录、panel.env 与 install.conf' ;;
	*) _cleanup_scope='源部署文件' ;;
	esac
	printf '将删除源部署（%s），不可恢复。输入 yes 确认：' "$_cleanup_scope" >&2
	_answer=
	read -r _answer <"$_tty" || _answer=
	if [ "$_answer" != yes ]; then
		say '已取消清理，源部署保持不变'
		return 1
	fi
	return 0
}

cmd_migrate_rollback() {
	check_root
	load_migration_record
	if [ "$MIGRATION_STATUS" != 'done' ]; then
		die "迁移状态为 ${MIGRATION_STATUS:-未知}；只有 STATUS=done 的迁移可以回退"
	fi
	MIGRATE_ACTIVE=0
	MIGRATION_STEP='回退到源部署'
	if [ "$MIGRATE_DIRECTION" = to-native ]; then
		systemctl disable --now "$SERVICE_NAME" >/dev/null 2>&1 || true
		if [ "$SHARED_DATA_DIR" = 1 ] && [ "$MIGRATE_REWRITTEN" = 1 ]; then
			restore_panel_db || true
			restore_backup_files || true
		fi
		if [ -n "$SOURCE_RESTART_POLICY" ] && [ "$SOURCE_RESTART_POLICY" != no ]; then
			docker update --restart="$SOURCE_RESTART_POLICY" "$SERVICE_NAME" ||
				die '恢复源容器重启策略失败'
		fi
		docker start "$SERVICE_NAME" || die '启动源容器失败'
	else
		docker compose --project-directory "$COMPOSE_DIR" -p "$SERVICE_NAME" down ||
			die '停止目标 Docker 部署失败'
		if [ "$SHARED_DATA_DIR" = 1 ] && [ "$MIGRATE_REWRITTEN" = 1 ]; then
			restore_panel_db || true
			restore_backup_files || true
		fi
		systemctl enable --now "$SERVICE_NAME" || die '启动源 Panel 失败'
	fi
	MIGRATION_STATUS=rolled-back
	write_migration_conf rolled-back ''
	say '已回退到源部署；目标部署文件与目标数据目录已保留'
}

cmd_migrate_cleanup() {
	check_root
	load_migration_record
	if [ "$MIGRATION_STATUS" != 'done' ]; then
		die "迁移状态为 ${MIGRATION_STATUS:-未知}；只有 STATUS=done 的迁移可以清理"
	fi
	if ! confirm_cleanup; then
		return 0
	fi
	MIGRATION_STEP='清理源部署'
	if [ "$MIGRATE_DIRECTION" = to-native ]; then
		_existing_source=$(docker ps -a --filter 'name=^/1nas-tools$' -q 2>/dev/null || true)
		if [ -n "$_existing_source" ]; then
			docker rm -f "$SERVICE_NAME" || die '删除源容器失败'
		fi
	else
		resolve_state_paths
		systemctl disable --now "$SERVICE_NAME" >/dev/null 2>&1 || true
		rm -f "$(service_unit_file)" || true
		if [ -n "$INSTALL_DIR" ] && [ "$INSTALL_DIR" != / ]; then
			rm -rf "$(phys "$INSTALL_DIR")" || true
		fi
		rm -f "$(config_file)" "$(install_conf_file)" || true
		systemctl daemon-reload >/dev/null 2>&1 || true
	fi
	if [ "$SHARED_DATA_DIR" = 0 ]; then
		if is_safe_abs_path "$SOURCE_DATA_DIR" &&
			! is_prefix_path "$SOURCE_DATA_DIR" "$TARGET_DATA_DIR" &&
			! is_prefix_path "$TARGET_DATA_DIR" "$SOURCE_DATA_DIR"; then
			rm -rf "$(phys "$SOURCE_DATA_DIR")" || die "无法删除源数据目录 $SOURCE_DATA_DIR"
			say "已删除源数据目录 $SOURCE_DATA_DIR"
		else
			warn "源数据目录 $SOURCE_DATA_DIR 不安全（不能是 / 或目标数据目录的祖先/子目录），已保留"
		fi
	else
		say "源与目标共用数据目录 $SOURCE_DATA_DIR，未删除"
	fi
	MIGRATION_STATUS=cleaned
	write_migration_conf cleaned ''
	say '源部署文件已清理'
}

cmd_migrate() {
	if [ "$MIGRATE_ROLLBACK" -eq 1 ] && [ "$MIGRATE_CLEANUP" -eq 1 ]; then
		usage_error
	fi
	if [ -n "$MIGRATE_TO" ]; then
		if [ "$MIGRATE_ROLLBACK" -eq 1 ] || [ "$MIGRATE_CLEANUP" -eq 1 ]; then
			usage_error
		fi
	fi
	if [ "$MIGRATE_ROLLBACK" -eq 1 ]; then
		cmd_migrate_rollback
		return 0
	fi
	if [ "$MIGRATE_CLEANUP" -eq 1 ]; then
		cmd_migrate_cleanup
		return 0
	fi
	case $MIGRATE_TO in
	native) cmd_migrate_to_native ;;
	docker)
		if [ -z "$COMPOSE_DIR" ]; then
			usage_error
		fi
		cmd_migrate_to_docker
		;;
	*) usage_error ;;
	esac
}

init_defaults() {
	ROOT=${INSTALLER_ROOT:-}
	SUBCOMMAND=
	REQUESTED_VERSION=
	BASE_URL=$BASE_URL_DEFAULT
	MIRROR_EXPLICIT=0
	ACTIVE_PROXY=
	INSTALL_DIR=$DEFAULT_INSTALL_DIR
	CONFIG_DIR=$DEFAULT_CONFIG_DIR
	DATA_DIR=$DEFAULT_DATA_DIR
	BIND_ADDR=$DEFAULT_BIND_ADDR
	PORT=$DEFAULT_PORT
	FORCE=0
	PURGE=0
	ASSUME_YES=0
	BIND_SET=0
	PORT_SET=0
	DATA_SET=0
	MIGRATE_TO=
	COMPOSE_DIR=
	IMAGE=
	MIGRATE_ROLLBACK=0
	MIGRATE_CLEANUP=0
	MIGRATE_ACTIVE=0
	MIGRATE_DIRECTION=
	MIGRATION_ID=
	MIGRATION_STATUS=
	MIGRATION_STEP=
	SOURCE_DATA_DIR=
	SOURCE_DATA_CONTAINER=
	TARGET_DATA_DIR=
	SHARED_DATA_DIR=
	BACKUP_DIR=
	SOURCE_RESTART_POLICY=
	MIGRATE_REWRITTEN=0
	MIGRATE_BACKUP_DONE=0
	MIGRATE_COPY_DONE=0
	MIGRATE_TARGET_INSTALLED=0
	MIGRATE_SOURCE_STOPPED=0
	MIGRATE_PANEL_ENV_CREATED=0
	MIGRATE_INSTALL_CONF_CREATED=0
	MIGRATE_COMPOSE_FILES_CREATED=0
	MIGRATE_INSTALL_DIR_PREEXISTED=0
	MIGRATE_BIN=
	DATA_INFO_INSTANCES=
	DATA_INFO_SUPPORTED=1
	DATA_INFO_ERROR=
	DOWNLOADER=
	SHA_TOOL=
	VERIFIER=
	ARCH=
	RELEASE_VERSION=
	RELEASE_FILE=
	RELEASE_DIGEST=
	ARCHIVE_PATH=
	DOWNLOADED_BIN=
	TEST_KEY_PEM=
	TEST_KEY_ID=
	HEALTH_ATTEMPTS=30
	HEALTH_SLEEP=2
	if [ -n "$ROOT" ]; then
		# 仅测试使用：INSTALLER_ROOT 下可缩短健康检查等待、注入测试公钥，
		# 并把默认下载地址指向本地镜像。
		HEALTH_ATTEMPTS=${INSTALLER_TEST_HEALTH_ATTEMPTS:-30}
		HEALTH_SLEEP=${INSTALLER_TEST_SLEEP:-2}
		if [ -n "${INSTALLER_TEST_BASE_URL:-}" ]; then
			BASE_URL=$INSTALLER_TEST_BASE_URL
		fi
		if [ -n "${INSTALLER_TEST_PUB_PEM:-}" ] && [ -n "${INSTALLER_TEST_KEY_ID:-}" ]; then
			TEST_KEY_PEM=$INSTALLER_TEST_PUB_PEM
			TEST_KEY_ID=$INSTALLER_TEST_KEY_ID
		fi
	fi
	case $HEALTH_ATTEMPTS in
	'' | *[!0-9]*) HEALTH_ATTEMPTS=30 ;;
	esac
	case $HEALTH_SLEEP in
	'' | *[!0-9]*) HEALTH_SLEEP=2 ;;
	esac
}

main() {
	init_defaults
	parse_subcommand "$@"
	TMP=$(mktemp -d) || die '无法创建临时目录'
	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	write_embedded_keys
	case $SUBCOMMAND in
	install) cmd_install ;;
	update) cmd_update ;;
	uninstall) cmd_uninstall ;;
	migrate) cmd_migrate ;;
	esac
}

# INSTALLER_SOURCED=1 时只定义函数（Property 8 测试用 dash 加载 version_cmp），
# 正常执行时运行 main。
if [ "${INSTALLER_SOURCED:-0}" != 1 ]; then
	main "$@"
fi
