#!/bin/sh
# deploy/install.sh 的测试。用桩命令（uname、id、systemctl、docker、ss、df、
# curl、openssl、journalctl、sleep、ip、hostname、netstat）与 INSTALLER_ROOT
# 假根目录，在不接触真实系统的前提下验证参数解析、安装前检查、下载与签名
# 校验、install / update / uninstall 的行为。
#
# 用法：sh deploy/test/installer/run.sh   （CI 用 dash 执行）
#
# 需要：OpenSSL 1.1.1+（生成与校验 Ed25519 测试签名）、tar、gzip、awk。
# 创建测试 socket 需要 python3；缺少时依赖 socket 的用例会被跳过。
set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO=$(CDPATH='' cd -- "$SCRIPT_DIR/../../.." && pwd)
INSTALLER="$REPO/deploy/install.sh"
SERVICE_TEMPLATE="$REPO/deploy/systemd/1nas-tools.service"

if [ ! -f "$INSTALLER" ]; then
	printf '找不到 %s\n' "$INSTALLER" >&2
	exit 1
fi

WORK=$(mktemp -d /tmp/1nas-installer.XXXXXX)
STUBS="$WORK/stubs"
STUB_STATE="$WORK/state"
STUB_LOG="$WORK/calls.log"
STUB_SERVER="$WORK/server"
STUB_BASE='https://mirror.test/1nas-tools/releases'
KEYS="$WORK/keys"
SOCKET_PIDS=
NO_SOCKET=0
FAILURES=0
PASSED=0

cleanup() {
	for _pid in $SOCKET_PIDS; do
		kill "$_pid" 2>/dev/null || true
	done
	if [ "${KEEP_WORK:-0}" = 1 ]; then
		printf '保留工作目录：%s\n' "$WORK" >&2
	else
		rm -rf "$WORK"
	fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

ok() {
	PASSED=$((PASSED + 1))
	printf 'ok   %s\n' "$1"
}

bad() {
	FAILURES=$((FAILURES + 1))
	printf 'FAIL %s\n' "$1"
}

skip() {
	printf 'skip %s\n' "$1"
}

check() { # check <描述> <期望> <实际>
	if [ "$2" = "$3" ]; then
		ok "$1"
	else
		bad "$1（期望：$2，实际：$3）"
	fi
}

out_contains() { # out_contains <描述> <子串>
	if grep -qF -- "$2" "$CASE_OUT" 2>/dev/null || grep -qF -- "$2" "$CASE_ERR" 2>/dev/null; then
		ok "$1"
	else
		bad "$1（输出中没有：$2）"
	fi
}

out_lacks() {
	if grep -qF -- "$2" "$CASE_OUT" 2>/dev/null || grep -qF -- "$2" "$CASE_ERR" 2>/dev/null; then
		bad "$1（不应出现：$2）"
	else
		ok "$1"
	fi
}

log_contains() {
	if grep -qF -- "$2" "$STUB_LOG" 2>/dev/null; then
		ok "$1"
	else
		bad "$1（桩调用日志中没有：$2）"
	fi
}

log_lacks() {
	if grep -qF -- "$2" "$STUB_LOG" 2>/dev/null; then
		bad "$1（桩调用日志中不应出现：$2）"
	else
		ok "$1"
	fi
}

log_order() { # log_order <描述> <先出现> <后出现>
	_first_line=$(grep -nF -- "$2" "$STUB_LOG" 2>/dev/null | head -n 1 | cut -d: -f1)
	_second_line=$(grep -nF -- "$3" "$STUB_LOG" 2>/dev/null | head -n 1 | cut -d: -f1)
	if [ -n "$_first_line" ] && [ -n "$_second_line" ] && [ "$_first_line" -lt "$_second_line" ]; then
		ok "$1"
	else
		bad "$1（期望「$2」出现在「$3」之前）"
	fi
}

exists() {
	if [ -e "$2" ]; then
		ok "$1"
	else
		bad "$1（缺少：$2）"
	fi
}

absent() {
	if [ -e "$2" ]; then
		bad "$1（不应存在：$2）"
	else
		ok "$1"
	fi
}

sha256_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print $1 }'
	else
		openssl dgst -sha256 "$1" | awk '{ print $NF }'
	fi
}

snapshot_tree() { # snapshot_tree <根目录>
	(
		cd "$1" || exit 1
		find . -type f | LC_ALL=C sort | while IFS= read -r _file; do
			printf '%s ' "$_file"
			sha256_file "$_file"
		done
	)
}

# ---------------------------------------------------------------------------
# 桩命令
# ---------------------------------------------------------------------------

make_stub() { # make_stub <名称>，命令内容从标准输入读取
	{ printf '#!/bin/sh\nlog=${STUB_LOG:-/dev/null}\nstate=${STUB_STATE:-/tmp}\n'; cat; } >"$STUBS/$1"
	chmod 0755 "$STUBS/$1"
}

make_stubs() {
	mkdir -p "$STUBS"
	make_stub uname <<'EOF'
printf 'uname %s\n' "$*" >>"$log"
case ${1:-} in
-m)
	_v=$(cat "$state/uname_m" 2>/dev/null || true)
	printf '%s\n' "${_v:-x86_64}"
	;;
*) printf 'Linux\n' ;;
esac
EOF
	make_stub id <<'EOF'
printf 'id %s\n' "$*" >>"$log"
_v=$(cat "$state/id_u" 2>/dev/null || true)
printf '%s\n' "${_v:-0}"
EOF
	make_stub systemctl <<'EOF'
printf 'systemctl %s\n' "$*" >>"$log"
case ${1:-} in
is-active)
	_v=$(cat "$state/systemctl_active" 2>/dev/null || true)
	[ "${_v:-no}" = yes ] && exit 0
	exit 3
	;;
*) exit 0 ;;
esac
EOF
	make_stub docker <<'EOF'
printf 'docker %s\n' "$*" >>"$log"
case ${1:-} in
version)
	_v=$(cat "$state/docker_version" 2>/dev/null || true)
	if [ "${_v:-}" = fail ]; then
		printf 'Cannot connect to the Docker daemon\n' >&2
		exit 1
	fi
	printf '%s\n' "${_v:-24.0.7}"
	;;
compose)
	if [ "${2:-}" = version ]; then
		_v=$(cat "$state/compose_version" 2>/dev/null || true)
		if [ "${_v:-}" = fail ]; then
			printf "docker: 'compose' is not a docker command\n" >&2
			exit 1
		fi
		printf '%s\n' "${_v:-2.24.5}"
		exit 0
	fi
	_v=$(cat "$state/compose_up_fail" 2>/dev/null || true)
	if [ "${_v:-0}" = 1 ]; then
		case " $* " in
		*' up '*)
			printf 'Error response from daemon: stub compose up failure\n' >&2
			exit 1
			;;
		esac
	fi
	exit 0
	;;
inspect)
	_v=$(cat "$state/docker_inspect_fail" 2>/dev/null || true)
	if [ "${_v:-0}" = 1 ]; then
		printf 'Error: No such object: 1nas-tools\n' >&2
		exit 1
	fi
	case " $* " in
	*'State.Running'*)
		cat "$state/docker_running" 2>/dev/null || printf 'true\n'
		;;
	*'RestartPolicy.Name'*)
		cat "$state/docker_restart_policy" 2>/dev/null || printf 'unless-stopped\n'
		;;
	*'Config.Image'*)
		cat "$state/docker_image" 2>/dev/null || printf 'echo2341/1nas-tools:0.4.0\n'
		;;
	*'Config.Env'*)
		printf 'PANEL_DATA_DIR=%s\n' "$(cat "$state/docker_env_data_dir" 2>/dev/null || printf '/srv/1nas-data')"
		;;
	*'Mounts'*)
		printf '%s|%s|%s\n' \
			"$(cat "$state/docker_env_data_dir" 2>/dev/null || printf '/srv/1nas-data')" \
			"$(cat "$state/docker_mount_source" 2>/dev/null || printf '/srv/1nas-data')" \
			"$(cat "$state/docker_mount_type" 2>/dev/null || printf 'bind')"
		;;
	*'PortBindings'*)
		printf '9080/tcp %s:%s\n' \
			"$(cat "$state/docker_port_ip" 2>/dev/null || printf '0.0.0.0')" \
			"$(cat "$state/docker_port" 2>/dev/null || printf '9080')"
		;;
	*) exit 0 ;;
	esac
	;;
-H)
	_v=$(cat "$state/docker_info" 2>/dev/null || true)
	if [ "${_v:-yes}" = yes ]; then
		exit 0
	fi
	printf 'Cannot connect to the Docker daemon at unix:///var/run/docker.sock\n' >&2
	exit 1
	;;
ps)
	case " $* " in
	*' -a '*) cat "$state/docker_ps_a" 2>/dev/null || true ;;
	*) cat "$state/docker_ps_dirs" 2>/dev/null || true ;;
	esac
	;;
*) exit 0 ;;
esac
EOF
	make_stub ss <<'EOF'
printf 'ss %s\n' "$*" >>"$log"
_busy=$(cat "$state/ss_occupied" 2>/dev/null || true)
[ "${_busy:-0}" = 1 ] && printf 'LISTEN 0 4096 0.0.0.0:9080 0.0.0.0:*\n'
exit 0
EOF
	make_stub netstat <<'EOF'
printf 'netstat %s\n' "$*" >>"$log"
printf 'Active Internet connections\nProto Recv-Q Send-Q Local Address Foreign Address State\n'
exit 0
EOF
	make_stub df <<'EOF'
printf 'df %s\n' "$*" >>"$log"
_avail=$(cat "$state/df_avail" 2>/dev/null || true)
printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/stub 10000000 0 %s 0%% /\n' "${_avail:-10000000}"
EOF
	make_stub curl <<'EOF'
printf 'curl %s\n' "$*" >>"$log"
_url=
_dest=
_take_dest=0
for _arg in "$@"; do
	if [ "$_take_dest" = 1 ]; then
		_dest=$_arg
		_take_dest=0
		continue
	fi
	case $_arg in
	-o) _take_dest=1 ;;
	-*) ;;
	*) _url=$_arg ;;
	esac
done
case $_url in
*/healthz)
	_mode=$(cat "$state/health" 2>/dev/null || true)
	[ "${_mode:-ok}" = ok ] && exit 0
	exit 7
	;;
esac
_fail=$(cat "$state/curl_fail" 2>/dev/null || true)
if [ -n "${_fail:-}" ]; then
	case $_url in
	*"$_fail"*)
		printf 'curl: (22) The requested URL returned error\n' >&2
		exit 22
		;;
	esac
fi
_rel=${_url#"${STUB_BASE:-https://mirror.test/1nas-tools/releases}"}
_src=${STUB_SERVER:-.}$_rel
if [ ! -f "$_src" ]; then
	printf 'curl: (22) 404 Not Found\n' >&2
	exit 22
fi
if [ -n "$_dest" ]; then
	cp "$_src" "$_dest"
else
	cat "$_src"
fi
EOF
	make_stub openssl <<'EOF'
printf 'openssl %s\n' "$*" >>"$log"
case ${1:-} in
version)
	_v=$(cat "$state/openssl_version" 2>/dev/null || true)
	printf '%s\n' "${_v:-OpenSSL 3.0.13 30 Jan 2024}"
	;;
*)
	_real=$(cat "$state/real_openssl" 2>/dev/null || true)
	if [ -z "${_real:-}" ]; then
		exit 127
	fi
	exec "$_real" "$@"
	;;
esac
EOF
	make_stub journalctl <<'EOF'
printf 'journalctl %s\n' "$*" >>"$log"
printf 'stub journal: 1nas-tools failed to start\n'
EOF
	make_stub sleep <<'EOF'
printf 'sleep %s\n' "$*" >>"$log"
exit 0
EOF
	make_stub ip <<'EOF'
printf 'ip %s\n' "$*" >>"$log"
printf '1.1.1.1 via 192.168.1.1 dev eth0 src 192.168.1.50 uid 0\n'
EOF
	make_stub hostname <<'EOF'
printf 'hostname %s\n' "$*" >>"$log"
printf '192.168.1.51\n'
EOF
	make_stub timedatectl <<'EOF'
printf 'timedatectl %s\n' "$*" >>"$log"
printf 'Asia/Shanghai\n'
EOF
}

# ---------------------------------------------------------------------------
# 测试状态与假根目录
# ---------------------------------------------------------------------------

reset_state() {
	rm -rf "$STUB_STATE"
	mkdir -p "$STUB_STATE"
	printf 'x86_64\n' >"$STUB_STATE/uname_m"
	printf '0\n' >"$STUB_STATE/id_u"
	printf '24.0.7\n' >"$STUB_STATE/docker_version"
	printf '2.24.5\n' >"$STUB_STATE/compose_version"
	printf 'yes\n' >"$STUB_STATE/docker_info"
	: >"$STUB_STATE/docker_ps_a"
	: >"$STUB_STATE/docker_ps_dirs"
	printf '0\n' >"$STUB_STATE/ss_occupied"
	printf '10000000\n' >"$STUB_STATE/df_avail"
	printf 'OpenSSL 3.0.13 30 Jan 2024\n' >"$STUB_STATE/openssl_version"
	printf 'ok\n' >"$STUB_STATE/health"
	printf 'no\n' >"$STUB_STATE/systemctl_active"
	printf '%s\n' "$REAL_OPENSSL" >"$STUB_STATE/real_openssl"
	printf 'true\n' >"$STUB_STATE/docker_running"
	printf 'echo2341/1nas-tools:0.4.0\n' >"$STUB_STATE/docker_image"
	printf '/srv/1nas-data\n' >"$STUB_STATE/docker_env_data_dir"
	printf '/srv/1nas-data\n' >"$STUB_STATE/docker_mount_source"
	printf 'bind\n' >"$STUB_STATE/docker_mount_type"
	printf '0.0.0.0\n' >"$STUB_STATE/docker_port_ip"
	printf '9080\n' >"$STUB_STATE/docker_port"
	printf 'unless-stopped\n' >"$STUB_STATE/docker_restart_policy"
	printf '0\n' >"$STUB_STATE/docker_inspect_fail"
	printf '0\n' >"$STUB_STATE/compose_up_fail"
	printf 'true\n' >"$STUB_STATE/data_info_supported"
	printf '0\n' >"$STUB_STATE/migrate_paths_fail"
	: >"$STUB_LOG"
}

start_socket() { # start_socket <根目录>
	_sock=$1/var/run/docker.sock
	mkdir -p "$1/var/run"
	if ! command -v python3 >/dev/null 2>&1; then
		NO_SOCKET=1
		return 0
	fi
	python3 - "$_sock" <<'PY_EOF' >/dev/null 2>&1 &
import socket
import sys
import time

server = socket.socket(socket.AF_UNIX)
server.bind(sys.argv[1])
server.listen(1)
while True:
    time.sleep(3600)
PY_EOF
	SOCKET_PIDS="$SOCKET_PIDS $!"
	_tries=0
	while [ ! -S "$_sock" ] && [ "$_tries" -lt 50 ]; do
		_tries=$((_tries + 1))
		sleep 0.1
	done
	if [ ! -S "$_sock" ]; then
		NO_SOCKET=1
	fi
}

setup_case() { # setup_case <名称> [nosock]
	CASE_NAME=$1
	CASE_ROOT="$WORK/cases/$1"
	mkdir -p "$CASE_ROOT/run/systemd/system"
	start_socket "$CASE_ROOT"
	reset_state
	STUB_SERVER="$WORK/server"
	CASE_OUT="$WORK/out.$CASE_NAME"
	CASE_ERR="$WORK/err.$CASE_NAME"
	: >"$WORK/tty"
	rm -f "$CASE_OUT" "$CASE_ERR"
}

skip_no_socket() {
	if [ "$NO_SOCKET" = 1 ]; then
		skip "$1（缺少 python3，无法创建测试 socket）"
		return 1
	fi
	return 0
}

run_case() {
	_base_env="INSTALLER_TEST_BASE_URL=$STUB_BASE"
	if [ "${CASE_NO_TEST_BASE:-0}" = 1 ]; then
		_base_env=
	fi
	set +e
	env \
		INSTALLER_ROOT="$CASE_ROOT" \
		PATH="$STUBS:$PATH" \
		STUB_STATE="$STUB_STATE" \
		STUB_LOG="$STUB_LOG" \
		STUB_SERVER="$STUB_SERVER" \
		STUB_BASE="$STUB_BASE" \
		$_base_env \
		INSTALLER_TEST_PUB_PEM="$KEYS/pub.pem" \
		INSTALLER_TEST_KEY_ID=test-key \
		INSTALLER_TEST_HEALTH_ATTEMPTS=2 \
		INSTALLER_TEST_SLEEP=0 \
		INSTALLER_TEST_TTY="$WORK/tty" \
		sh "$INSTALLER" "$@" >"$CASE_OUT" 2>"$CASE_ERR"
	CASE_STATUS=$?
	set -e
}

run_case_path() { # run_case_path <PATH 值> <参数...>
	_case_path=$1
	shift
	set +e
	env \
		INSTALLER_ROOT="$CASE_ROOT" \
		PATH="$_case_path" \
		STUB_STATE="$STUB_STATE" \
		STUB_LOG="$STUB_LOG" \
		STUB_SERVER="$STUB_SERVER" \
		STUB_BASE="$STUB_BASE" \
		"$SHELL_BIN" "$INSTALLER" "$@" >"$CASE_OUT" 2>"$CASE_ERR"
	CASE_STATUS=$?
	set -e
}

# ---------------------------------------------------------------------------
# 测试数据：签名密钥、Release_Archive、SHA256SUMS 与签名
# ---------------------------------------------------------------------------

make_keys() {
	mkdir -p "$KEYS"
	openssl genpkey -algorithm ED25519 -out "$KEYS/priv.pem" 2>/dev/null
	openssl pkey -in "$KEYS/priv.pem" -pubout -out "$KEYS/pub.pem" 2>/dev/null
	openssl genpkey -algorithm ED25519 -out "$KEYS/other.pem" 2>/dev/null
}

sign_sums() { # sign_sums <目录> [私钥]
	_dir=$1
	_key=${2:-$KEYS/priv.pem}
	openssl pkeyutl -sign -rawin -inkey "$_key" -in "$_dir/SHA256SUMS" -out "$_dir/sig.bin" 2>/dev/null
	_b64=$(openssl base64 -A -in "$_dir/sig.bin")
	{
		printf '{\n'
		printf '  "keyId": "test-key",\n'
		printf '  "algorithm": "Ed25519",\n'
		printf '  "signature": "%s"\n' "$_b64"
		printf '}\n'
	} >"$_dir/SHA256SUMS.sig"
	rm -f "$_dir/sig.bin"
}

fake_binary() { # fake_binary <版本> <输出路径>
	cat >"$2" <<'FAKE_EOF'
#!/bin/sh
case ${1:-} in
--version) printf '%s\n' 'FAKE_VERSION_VALUE' ;;
verify-release) printf 'fake-bin verify-release %s\n' "$*" >>"${STUB_LOG:-/dev/null}" ; exit 0 ;;
data-info)
	_data_dir=
	while [ $# -gt 0 ]; do
		case $1 in
		--data-dir)
			_data_dir=$2
			shift
			;;
		esac
		shift
	done
	_data_dir="${INSTALLER_ROOT:-}$_data_dir"
	if [ ! -f "$_data_dir/panel.db" ]; then
		printf 'panel.db 不存在：%s\n' "$_data_dir" >&2
		exit 1
	fi
	_data_instances=$(cat "$_data_dir/instances.count" 2>/dev/null || printf '0')
	_data_supported=$(cat "${STUB_STATE:-/tmp}/data_info_supported" 2>/dev/null || printf 'true')
	printf '{"schema":"0004_initial.sql","schemaSupported":%s,"users":1,"instances":%s,"lastInstallMode":"docker"}\n' \
		"$_data_supported" "$_data_instances"
	exit 0
	;;
migrate-paths)
	_fail=$(cat "${STUB_STATE:-/tmp}/migrate_paths_fail" 2>/dev/null || true)
	shift
	printf 'fake-bin migrate-paths %s\n' "$*" >>"${STUB_LOG:-/dev/null}"
	if [ "${_fail:-0}" = 1 ]; then
		printf 'migrate-paths stub failure\n' >&2
		exit 1
	fi
	exit 0
	;;
esac
exit 0
FAKE_EOF
	sed "s/FAKE_VERSION_VALUE/$1/" "$2" >"$2.tmp"
	mv "$2.tmp" "$2"
	chmod 0755 "$2"
}

build_release() { # build_release <版本>
	_version=$1
	_dir="$STUB_SERVER/download/v$_version"
	_stem="1nas-tools_${_version}_linux_amd64"
	mkdir -p "$_dir" "$WORK/build/$_stem"
	fake_binary "$_version" "$WORK/build/$_stem/1nas-tools"
	tar -czf "$_dir/$_stem.tar.gz" -C "$WORK/build" "$_stem"
	_digest=$(sha256_file "$_dir/$_stem.tar.gz")
	printf '%s  %s\n' "$_digest" "$_stem.tar.gz" >"$_dir/SHA256SUMS"
	sign_sums "$_dir"
	rm -rf "$WORK/build/$_stem"
}

make_artifacts() {
	mkdir -p "$STUB_SERVER/latest/download"
	build_release 0.3.0
	build_release 0.4.0
	cp "$STUB_SERVER/download/v0.4.0/SHA256SUMS" "$STUB_SERVER/download/v0.4.0/SHA256SUMS.sig" "$STUB_SERVER/latest/download/"
}

# 构造一个可用 --mirror 指定的镜像根：latest 指向指定版本。
mirror_root() { # mirror_root <版本>
	cp -R "$STUB_SERVER" "$WORK/mirror-$1"
	printf '%s\n' "$WORK/mirror-$1"
}

# ---------------------------------------------------------------------------
# 用例
# ---------------------------------------------------------------------------

test_parameters() {
	printf '\n# 参数解析\n'
	setup_case params

	run_case
	check '无参数打印用法并退出 0' 0 "$CASE_STATUS"
	out_contains '无参数输出用法' '用法：'

	run_case help
	check 'help 退出 0' 0 "$CASE_STATUS"

	run_case bogus
	check '未知子命令退出 2' 2 "$CASE_STATUS"

	run_case install --bogus
	check '未知参数退出 2' 2 "$CASE_STATUS"

	run_case install --port
	check '缺少参数值时退出 2' 2 "$CASE_STATUS"

	run_case install --port 0
	check '端口 0 退出 2' 2 "$CASE_STATUS"
	out_contains '端口错误提示' '--port'

	run_case install --port=abc
	check '非数字端口退出 2' 2 "$CASE_STATUS"

	run_case install --prefix relative/path
	check '相对程序目录退出 2' 2 "$CASE_STATUS"
	out_contains '相对目录提示绝对路径' '--prefix 需要绝对路径'

	run_case install --data-dir /srv/../etc
	check '包含 .. 的数据目录退出 2' 2 "$CASE_STATUS"

	run_case install --mirror http://example.com/x
	check '非 https 镜像退出 2' 2 "$CASE_STATUS"
	out_contains '镜像地址提示 https' 'https://'

	run_case install --prefix=/opt/custom --data-dir=/srv/data --port=9081 --bind=127.0.0.1 extra
	check '多余的位置参数退出 2' 2 "$CASE_STATUS"

	run_case uninstall --force
	check 'uninstall 不接受 --force' 2 "$CASE_STATUS"
}

test_preflight() {
	printf '\n# 安装前检查\n'
	if ! skip_no_socket '安装前检查'; then
		return 0
	fi

	setup_case pf_root
	printf '1000\n' >"$STUB_STATE/id_u"
	run_case install
	check '非 root 退出 1' 1 "$CASE_STATUS"
	out_contains '非 root 提示 sudo' 'sudo'
	absent '非 root 不创建程序目录' "$CASE_ROOT/opt"

	setup_case pf_arch
	printf 'riscv64\n' >"$STUB_STATE/uname_m"
	run_case install
	check '不支持的架构退出 1' 1 "$CASE_STATUS"
	out_contains '架构提示' '不支持'

	setup_case pf_no_systemd
	rm -rf "$CASE_ROOT/run/systemd/system"
	run_case install
	check '非 systemd 退出 1' 1 "$CASE_STATUS"
	out_contains 'systemd 提示' '仅支持 systemd'

	# 下载工具检查：只保留到该检查为止需要的命令。
	mkdir -p "$WORK/bin-nodl"
	for _tool in id uname systemctl; do
		cp "$STUBS/$_tool" "$WORK/bin-nodl/$_tool"
	done
	for _real in mktemp cat mkdir rm cp; do
		ln -s "$(command -v "$_real")" "$WORK/bin-nodl/$_real"
	done
	setup_case pf_nodl
	run_case_path "$WORK/bin-nodl" install
	check '缺少 curl/wget 退出 1' 1 "$CASE_STATUS"
	out_contains '下载工具提示' 'curl 或 wget'

	# 摘要工具检查：同时隐藏 sha256sum 与 openssl。
	mkdir -p "$WORK/bin-nosha"
	for _tool in id uname systemctl curl; do
		cp "$STUBS/$_tool" "$WORK/bin-nosha/$_tool"
	done
	for _real in mktemp cat mkdir rm cp sed; do
		ln -s "$(command -v "$_real")" "$WORK/bin-nosha/$_real"
	done
	setup_case pf_nosha
	run_case_path "$WORK/bin-nosha" install
	check '缺少摘要工具退出 1' 1 "$CASE_STATUS"
	out_contains '摘要工具提示' 'sha256sum 或 openssl'

	setup_case pf_verifier
	printf 'OpenSSL 1.1.1w 11 Sep 2023\n' >"$STUB_STATE/openssl_version"
	run_case install
	check 'OpenSSL 1.1.1 且无已安装面板时退出 1' 1 "$CASE_STATUS"
	out_contains '校验器提示 OpenSSL 3.0' 'OpenSSL 3.0'

	setup_case pf_docker_fail
	printf 'fail\n' >"$STUB_STATE/docker_version"
	run_case install
	check 'Docker 不可用退出 1' 1 "$CASE_STATUS"
	out_contains 'Docker 不可用提示' 'Docker Engine 不可用'

	setup_case pf_docker_old
	printf '19.03.15\n' >"$STUB_STATE/docker_version"
	run_case install
	check 'Docker 版本过低退出 1' 1 "$CASE_STATUS"
	out_contains 'Docker 版本提示' '20.10'

	setup_case pf_compose_fail
	printf 'fail\n' >"$STUB_STATE/compose_version"
	run_case install
	check '缺少 Compose v2 退出 1' 1 "$CASE_STATUS"
	out_contains 'Compose 提示' 'Compose'

	setup_case pf_nosock
	rm -f "$CASE_ROOT/var/run/docker.sock"
	reset_state
	run_case install
	check '缺少 docker.sock 退出 1' 1 "$CASE_STATUS"
	out_contains 'socket 提示' 'docker.sock'

	setup_case pf_port
	printf '1\n' >"$STUB_STATE/ss_occupied"
	run_case install
	check '端口被占用退出 1' 1 "$CASE_STATUS"
	out_contains '端口提示 --port' '--port'

	setup_case pf_container
	printf 'abc123\n' >"$STUB_STATE/docker_ps_a"
	run_case install
	check '已有同名容器退出 1' 1 "$CASE_STATUS"
	out_contains '已有 Docker 部署提示 migrate' 'migrate --to native'

	# 运行中的 1nas-tools 容器会占用 9080：已有 Docker 部署的提示必须优先于
	# 端口占用提示，否则用户会被引导去换端口而不是 migrate。
	setup_case pf_container_port
	printf 'abc123\n' >"$STUB_STATE/docker_ps_a"
	printf '1\n' >"$STUB_STATE/ss_occupied"
	run_case install
	check '已有容器且端口占用时退出 1' 1 "$CASE_STATUS"
	out_contains '已有容器提示 migrate 而非端口' 'migrate --to native'
	out_lacks '已有容器时不输出端口占用提示' '端口 9080 已被占用'

	setup_case pf_space
	printf '1024\n' >"$STUB_STATE/df_avail"
	run_case install
	check '可用空间不足退出 1' 1 "$CASE_STATUS"
	out_contains '空间提示 200 MiB' '200 MiB'
}

test_download_integrity() {
	printf '\n# 下载与签名校验\n'
	if ! skip_no_socket '下载与签名校验'; then
		return 0
	fi

	setup_case sig_bad
	STUB_SERVER="$WORK/server-badsig"
	rm -rf "$STUB_SERVER"
	cp -R "$WORK/server" "$STUB_SERVER"
	sign_sums "$STUB_SERVER/latest/download" "$KEYS/other.pem"
	run_case install
	check '签名不符退出 1' 1 "$CASE_STATUS"
	out_contains '签名不符提示' '签名校验失败'
	absent '签名不符不创建程序目录' "$CASE_ROOT/opt"
	absent '签名不符不创建配置目录' "$CASE_ROOT/etc/1nas-tools"

	setup_case digest_bad
	STUB_SERVER="$WORK/server-baddigest"
	rm -rf "$STUB_SERVER"
	cp -R "$WORK/server" "$STUB_SERVER"
	printf 'corrupted' >>"$STUB_SERVER/download/v0.4.0/1nas-tools_0.4.0_linux_amd64.tar.gz"
	run_case install
	check '摘要不符退出 1' 1 "$CASE_STATUS"
	out_contains '摘要不符提示' '摘要不符'
	absent '摘要不符不创建程序目录' "$CASE_ROOT/opt"

	setup_case missing_asset
	STUB_SERVER="$WORK/server-missing"
	rm -rf "$STUB_SERVER"
	cp -R "$WORK/server" "$STUB_SERVER"
	rm -f "$STUB_SERVER/download/v0.4.0/1nas-tools_0.4.0_linux_amd64.tar.gz"
	run_case install
	check '下载失败退出 1' 1 "$CASE_STATUS"
	absent '下载失败不创建程序目录' "$CASE_ROOT/opt"
}

test_install() {
	printf '\n# install\n'
	if ! skip_no_socket 'install'; then
		return 0
	fi

	setup_case install
	run_case install --data-dir /srv/1nas-data --port 9081 --bind 0.0.0.0
	check 'install 退出 0' 0 "$CASE_STATUS"
	out_contains '输出安装成功' '已安装并启动'
	out_contains '输出局域网访问地址' 'http://192.168.1.50:9081/'
	out_contains '输出程序目录' '程序目录：/opt/1nas-tools'
	exists '安装二进制' "$CASE_ROOT/opt/1nas-tools/bin/1nas-tools"
	exists '写入 panel.env' "$CASE_ROOT/etc/1nas-tools/panel.env"
	exists '写入 install.conf' "$CASE_ROOT/etc/1nas-tools/install.conf"
	exists '写入 service 单元' "$CASE_ROOT/etc/systemd/system/1nas-tools.service"
	exists '创建数据目录' "$CASE_ROOT/srv/1nas-data"
	if [ -n "$(find "$CASE_ROOT/srv/1nas-data" -maxdepth 0 -perm 0750 -print 2>/dev/null)" ]; then
		ok '数据目录权限为 0750'
	else
		bad '数据目录权限为 0750'
	fi

	check '二进制版本' '0.4.0' "$("$CASE_ROOT/opt/1nas-tools/bin/1nas-tools" --version)"

	_panel_env=$(cat "$CASE_ROOT/etc/1nas-tools/panel.env")
	case $_panel_env in
	*'PANEL_INSTALL_MODE=native'*) ok 'panel.env 含 PANEL_INSTALL_MODE' ;;
	*) bad 'panel.env 含 PANEL_INSTALL_MODE' ;;
	esac
	case $_panel_env in
	*'PANEL_HOST_ROOT=/'*) ok 'panel.env 含 PANEL_HOST_ROOT' ;;
	*) bad 'panel.env 含 PANEL_HOST_ROOT' ;;
	esac
	case $_panel_env in
	*'PANEL_DATA_DIR=/srv/1nas-data'*) ok 'panel.env 含 PANEL_DATA_DIR' ;;
	*) bad 'panel.env 含 PANEL_DATA_DIR' ;;
	esac
	case $_panel_env in
	*'PANEL_PORT=9081'*) ok 'panel.env 含 PANEL_PORT' ;;
	*) bad 'panel.env 含 PANEL_PORT' ;;
	esac
	case $_panel_env in
	*'PANEL_BIND_ADDR=0.0.0.0'*) ok 'panel.env 含 PANEL_BIND_ADDR' ;;
	*) bad 'panel.env 含 PANEL_BIND_ADDR' ;;
	esac
	case $_panel_env in
	*'PANEL_COMPOSE_BIN=docker compose'*) ok 'panel.env 含 PANEL_COMPOSE_BIN' ;;
	*) bad 'panel.env 含 PANEL_COMPOSE_BIN' ;;
	esac

	_conf=$(cat "$CASE_ROOT/etc/1nas-tools/install.conf")
	case $_conf in
	*'INSTALL_DIR=/opt/1nas-tools'*) ok 'install.conf 记录程序目录' ;;
	*) bad 'install.conf 记录程序目录' ;;
	esac
	case $_conf in
	*'DATA_DIR=/srv/1nas-data'*) ok 'install.conf 记录数据目录' ;;
	*) bad 'install.conf 记录数据目录' ;;
	esac
	case $_conf in
	*'VERSION=0.4.0'*) ok 'install.conf 记录版本' ;;
	*) bad 'install.conf 记录版本' ;;
	esac

	sed -e 's|@INSTALL_DIR@|/opt/1nas-tools|g' -e 's|@DATA_DIR@|/srv/1nas-data|g' "$SERVICE_TEMPLATE" >"$WORK/expected.service"
	if diff -u "$WORK/expected.service" "$CASE_ROOT/etc/systemd/system/1nas-tools.service" >/dev/null 2>&1; then
		ok '渲染的 service 单元与模板一致'
	else
		bad '渲染的 service 单元与模板一致'
	fi

	log_contains '执行 daemon-reload' 'systemctl daemon-reload'
	log_contains '启用服务' 'systemctl enable 1nas-tools'
	log_contains '启动服务' 'systemctl start 1nas-tools'
	log_contains '请求 /healthz' '/healthz'

	# 幂等性：再次执行 install 后目录树与内容摘要相同。
	_before=$(snapshot_tree "$CASE_ROOT")
	: >"$STUB_LOG"
	run_case install --data-dir /srv/1nas-data --port 9081 --bind 0.0.0.0
	check '重复 install 退出 0' 0 "$CASE_STATUS"
	_after=$(snapshot_tree "$CASE_ROOT")
	check '重复 install 后目录与内容不变' "$_before" "$_after"

	# 已有 panel.env：只改写显式传入且不同的行。
	printf 'CUSTOM_LINE=keep\n' >>"$CASE_ROOT/etc/1nas-tools/panel.env"
	run_case install --port 9082
	check '改写端口退出 0' 0 "$CASE_STATUS"
	_panel_env=$(cat "$CASE_ROOT/etc/1nas-tools/panel.env")
	case $_panel_env in
	*'PANEL_PORT=9082'*) ok '显式 --port 改写 panel.env' ;;
	*) bad '显式 --port 改写 panel.env' ;;
	esac
	case $_panel_env in
	*'CUSTOM_LINE=keep'*) ok 'rewrite 保留其他行' ;;
	*) bad 'rewrite 保留其他行' ;;
	esac
	case $_panel_env in
	*'PANEL_DATA_DIR=/srv/1nas-data'*) ok '未传入 --data-dir 时保留原值' ;;
	*) bad '未传入 --data-dir 时保留原值' ;;
	esac

	# --mirror 指定 https 镜像地址时从镜像下载。
	setup_case install_mirror
	CASE_NO_TEST_BASE=1
	run_case install --mirror "$STUB_BASE"
	CASE_NO_TEST_BASE=0
	check '--mirror 安装退出 0' 0 "$CASE_STATUS"
	exists '--mirror 安装写入二进制' "$CASE_ROOT/opt/1nas-tools/bin/1nas-tools"
}

test_update() {
	printf '\n# update\n'
	if ! skip_no_socket 'update'; then
		return 0
	fi

	setup_case update_latest
	run_case install
	check '安装 0.4.0 退出 0' 0 "$CASE_STATUS"
	: >"$STUB_LOG"
	run_case update
	check '已是最新时 update 退出 0' 0 "$CASE_STATUS"
	out_contains '已是最新提示' '已是最新'
	log_lacks '已是最新时不重启服务' 'systemctl restart'

	setup_case update_success
	run_case install --version 0.3.0
	check '安装 0.3.0 退出 0' 0 "$CASE_STATUS"
	printf 'OpenSSL 1.1.1w 11 Sep 2023\n' >"$STUB_STATE/openssl_version"
	: >"$STUB_LOG"
	run_case update
	check 'update 退出 0' 0 "$CASE_STATUS"
	out_contains '输出新旧版本' '更新完成：0.3.0 → 0.4.0'
	check '更新后二进制版本' '0.4.0' "$("$CASE_ROOT/opt/1nas-tools/bin/1nas-tools" --version)"
	exists '保留旧二进制 .prev' "$CASE_ROOT/opt/1nas-tools/bin/1nas-tools.prev"
	check '.prev 版本' '0.3.0' "$("$CASE_ROOT/opt/1nas-tools/bin/1nas-tools.prev" --version)"
	_conf=$(cat "$CASE_ROOT/etc/1nas-tools/install.conf")
	case $_conf in
	*'VERSION=0.4.0'*) ok 'install.conf 更新版本' ;;
	*) bad 'install.conf 更新版本' ;;
	esac
	log_contains '更新时重启服务' 'systemctl restart 1nas-tools'
	log_contains '使用已安装二进制校验签名' 'verify-release'
	log_contains '以原始公钥调用 verify-release' 'test-key.pub'

	setup_case update_rollback
	run_case install --version 0.3.0
	check '回滚用例安装 0.3.0 退出 0' 0 "$CASE_STATUS"
	printf 'OpenSSL 1.1.1w 11 Sep 2023\n' >"$STUB_STATE/openssl_version"
	printf 'fail\n' >"$STUB_STATE/health"
	: >"$STUB_LOG"
	run_case update
	check '健康检查失败时 update 退出 1' 1 "$CASE_STATUS"
	out_contains '输出回滚结果' '回滚'
	check '回滚后二进制版本' '0.3.0' "$("$CASE_ROOT/opt/1nas-tools/bin/1nas-tools" --version)"
	_conf=$(cat "$CASE_ROOT/etc/1nas-tools/install.conf")
	case $_conf in
	*'VERSION=0.3.0'*) ok '回滚后 install.conf 保持旧版本' ;;
	*) bad '回滚后 install.conf 保持旧版本' ;;
	esac
	log_contains '回滚后输出日志' 'journalctl -u 1nas-tools -n 50'

	setup_case update_downgrade
	run_case install
	check '降级用例安装 0.4.0 退出 0' 0 "$CASE_STATUS"
	: >"$STUB_LOG"
	run_case update --version 0.3.0
	check '无 --force 时拒绝降级' 0 "$CASE_STATUS"
	out_contains '拒绝降级提示已是最新' '已是最新'
	log_lacks '拒绝降级时不重启' 'systemctl restart'
	run_case update --version 0.3.0 --force
	check '--force 允许降级' 0 "$CASE_STATUS"
	check '降级后版本' '0.3.0' "$("$CASE_ROOT/opt/1nas-tools/bin/1nas-tools" --version)"

	setup_case update_missing
	run_case update
	check '未安装时 update 退出 1' 1 "$CASE_STATUS"
	out_contains '未安装提示' '未检测到直接安装'
}

test_uninstall() {
	printf '\n# uninstall\n'
	if ! skip_no_socket 'uninstall'; then
		return 0
	fi

	setup_case uninstall_none
	run_case uninstall
	check '未安装时 uninstall 退出 0' 0 "$CASE_STATUS"
	out_contains '未安装提示' '未检测到直接安装'

	setup_case uninstall_keep
	run_case install
	check '卸载用例安装退出 0' 0 "$CASE_STATUS"
	mkdir -p "$CASE_ROOT/var/lib/1nas-tools/compose/abc"
	: >"$CASE_ROOT/var/lib/1nas-tools/keep.txt"
	printf '/var/lib/1nas-tools/compose/abc\n/other/dir\n' >"$STUB_STATE/docker_ps_dirs"
	run_case uninstall
	check 'uninstall 退出 0' 0 "$CASE_STATUS"
	absent '删除程序目录' "$CASE_ROOT/opt/1nas-tools"
	absent '删除 service 单元' "$CASE_ROOT/etc/systemd/system/1nas-tools.service"
	exists '保留配置目录' "$CASE_ROOT/etc/1nas-tools"
	exists '保留数据目录中的文件' "$CASE_ROOT/var/lib/1nas-tools/keep.txt"
	out_contains '输出保留配置目录' '配置目录与数据目录已保留'
	out_contains '输出仍在运行的应用容器数量' '应用容器：1 个'
	log_contains '卸载时停止并禁用服务' 'systemctl disable --now 1nas-tools'
	log_lacks '不删除应用容器' 'docker rm'

	# 管道运行且没有终端时，--purge 需要 --yes。
	setup_case uninstall_purge_notty
	run_case install
	: >"$WORK/tty-missing-path"
	rm -f "$WORK/tty-missing-path"
	set +e
	env \
		INSTALLER_ROOT="$CASE_ROOT" \
		PATH="$STUBS:$PATH" \
		STUB_STATE="$STUB_STATE" STUB_LOG="$STUB_LOG" \
		STUB_SERVER="$STUB_SERVER" STUB_BASE="$STUB_BASE" \
		INSTALLER_TEST_TTY="$WORK/tty-missing-path" \
		sh "$INSTALLER" uninstall --purge >"$CASE_OUT" 2>"$CASE_ERR"
	CASE_STATUS=$?
	set -e
	check '--purge 无终端且无 --yes 退出 1' 1 "$CASE_STATUS"
	out_contains '提示加 --yes' '--yes'
	exists '拒绝时保留配置目录' "$CASE_ROOT/etc/1nas-tools"

	setup_case uninstall_purge_no
	run_case install
	printf 'no\n' >"$WORK/tty"
	run_case uninstall --purge
	check '回答 no 时退出 0' 0 "$CASE_STATUS"
	out_contains '回答 no 时取消删除' '已取消'
	exists '回答 no 时保留配置目录' "$CASE_ROOT/etc/1nas-tools"
	exists '回答 no 时保留数据目录' "$CASE_ROOT/var/lib/1nas-tools"

	setup_case uninstall_purge_yes
	run_case install
	printf 'yes\n' >"$WORK/tty"
	run_case uninstall --purge
	check '回答 yes 时退出 0' 0 "$CASE_STATUS"
	absent '删除配置目录' "$CASE_ROOT/etc/1nas-tools"
	absent '删除数据目录' "$CASE_ROOT/var/lib/1nas-tools"

	setup_case uninstall_purge_flag
	run_case install
	run_case uninstall --purge --yes
	check '--purge --yes 退出 0' 0 "$CASE_STATUS"
	absent '--purge --yes 删除配置目录' "$CASE_ROOT/etc/1nas-tools"
	absent '--purge --yes 删除数据目录' "$CASE_ROOT/var/lib/1nas-tools"

	setup_case uninstall_unsafe
	run_case install
	printf 'INSTALL_DIR=/opt/1nas-tools\nDATA_DIR=/\nVERSION=0.4.0\n' >"$CASE_ROOT/etc/1nas-tools/install.conf"
	run_case uninstall --purge --yes
	check '拒绝删除数据目录 /' 1 "$CASE_STATUS"
	exists '拒绝后保留程序目录' "$CASE_ROOT/opt/1nas-tools"
}

# make_docker_data <CASE_ROOT 下的目录> <实例数> [实例名...]：构造源 Docker 数据目录。
make_docker_data() {
	_data_root="$CASE_ROOT$1"
	_data_count=$2
	shift 2
	mkdir -p "$_data_root/compose"
	printf 'original-panel-db\n' >"$_data_root/panel.db"
	printf '%s\n' "$_data_count" >"$_data_root/instances.count"
	for _data_instance in "$@"; do
		mkdir -p "$_data_root/compose/$_data_instance"
		printf 'services: {}\n' >"$_data_root/compose/$_data_instance/compose.yaml"
	done
}

migration_status() {
	_conf_file="$CASE_ROOT/etc/1nas-tools/migration.conf"
	sed -n 's/^STATUS=//p' "$_conf_file" 2>/dev/null | head -n 1
}

test_migrate() {
	printf '\n# migrate\n'
	setup_case migrate_params
	run_case migrate
	check 'migrate 缺少动作退出 2' 2 "$CASE_STATUS"
	out_contains 'migrate 缺少动作输出用法' '用法：'
	run_case migrate --to docker
	check '--to docker 缺少 --compose-dir 退出 2' 2 "$CASE_STATUS"
	out_contains '提示 --compose-dir' '--compose-dir'
	run_case migrate --to bogus
	check '--to 非法值退出 2' 2 "$CASE_STATUS"
	run_case migrate --rollback
	check '无迁移记录时 --rollback 退出 1' 1 "$CASE_STATUS"
	out_contains '回退缺少记录提示' '未找到迁移记录'
	run_case migrate --cleanup
	check '无迁移记录时 --cleanup 退出 1' 1 "$CASE_STATUS"
	out_contains '清理缺少记录提示' '未找到迁移记录'
	run_case migrate --to native --rollback
	check '--to 与 --rollback 互斥退出 2' 2 "$CASE_STATUS"
	run_case migrate --rollback --cleanup
	check '--rollback 与 --cleanup 互斥退出 2' 2 "$CASE_STATUS"

	setup_case migrate_status
	mkdir -p "$CASE_ROOT/etc/1nas-tools"
	printf 'MIGRATION_ID=x\nDIRECTION=to-native\nSTATUS=running\n' >"$CASE_ROOT/etc/1nas-tools/migration.conf"
	run_case migrate --rollback
	check 'STATUS=running 时 --rollback 退出 1' 1 "$CASE_STATUS"
	out_contains 'STATUS 检查提示' '只有 STATUS=done'
	run_case migrate --cleanup
	check 'STATUS=running 时 --cleanup 退出 1' 1 "$CASE_STATUS"

	if ! skip_no_socket 'migrate'; then
		return 0
	fi

	setup_case migrate_native_shared
	make_docker_data /srv/1nas-data 2 app1
	run_case migrate --to native
	check 'migrate --to native（共用数据目录）退出 0' 0 "$CASE_STATUS"
	exists '安装二进制' "$CASE_ROOT/opt/1nas-tools/bin/1nas-tools"
	exists '写入 service 单元' "$CASE_ROOT/etc/systemd/system/1nas-tools.service"
	_panel_env=$(cat "$CASE_ROOT/etc/1nas-tools/panel.env" 2>/dev/null || true)
	case $_panel_env in
	*'PANEL_DATA_DIR=/srv/1nas-data'*) ok 'panel.env 使用源数据目录' ;;
	*) bad 'panel.env 使用源数据目录' ;;
	esac
	check '迁移状态为 done' 'done' "$(migration_status)"
	_conf=$(cat "$CASE_ROOT/etc/1nas-tools/migration.conf")
	case $_conf in
	*'DIRECTION=to-native'*) ok 'migration.conf 记录方向' ;;
	*) bad 'migration.conf 记录方向' ;;
	esac
	case $_conf in
	*'SHARED_DATA_DIR=1'*) ok 'migration.conf 记录共用数据目录' ;;
	*) bad 'migration.conf 记录共用数据目录' ;;
	esac
	case $_conf in
	*'SOURCE_RESTART_POLICY=unless-stopped'*) ok 'migration.conf 记录源重启策略' ;;
	*) bad 'migration.conf 记录源重启策略' ;;
	esac
	if [ -n "$(find "$CASE_ROOT/srv/1nas-data/backups" -name 'panel.db' -print 2>/dev/null | head -n 1)" ]; then
		ok '备份 panel.db 到 backups/migration-*'
	else
		bad '备份 panel.db 到 backups/migration-*'
	fi
	out_contains '输出 --rollback 命令' 'migrate --rollback'
	out_contains '输出 --cleanup 命令' 'migrate --cleanup'
	log_contains '更新源容器重启策略' 'docker update --restart=no 1nas-tools'
	log_contains '停止源容器' 'docker stop -t 20 1nas-tools'
	log_contains '启动目标服务' 'systemctl start 1nas-tools'
	log_order '先改重启策略再停止容器' 'docker update --restart=no' 'docker stop -t 20'
	log_order '先停止源容器再启动目标服务' 'docker stop -t 20 1nas-tools' 'systemctl start 1nas-tools'
	log_lacks '共用数据目录不改写路径' 'fake-bin migrate-paths'
	out_lacks '无需重新部署时不列出实例' '重新部署'
	check '源 panel.db 保持不变' 'original-panel-db' "$(cat "$CASE_ROOT/srv/1nas-data/panel.db")"

	setup_case migrate_native_copy
	make_docker_data /srv/1nas-data 3 app1 app2
	run_case migrate --to native --data-dir /srv/target
	check 'migrate --to native（复制数据目录）退出 0' 0 "$CASE_STATUS"
	exists '复制 panel.db 到目标目录' "$CASE_ROOT/srv/target/panel.db"
	check '复制的实例数' '3' "$(cat "$CASE_ROOT/srv/target/instances.count" 2>/dev/null || true)"
	check '复制时 migration.conf SHARED_DATA_DIR=0' 'SHARED_DATA_DIR=0' \
		"$(sed -n 's/^\(SHARED_DATA_DIR=[01]\)$/\1/p' "$CASE_ROOT/etc/1nas-tools/migration.conf")"
	log_contains '改写源前缀到目标目录' 'fake-bin migrate-paths --data-dir /srv/target --from /srv/1nas-data --to /srv/target'
	out_contains '列出需重新部署的实例 app1' 'app1'
	out_contains '列出需重新部署的实例 app2' 'app2'
	check '源数据目录未被修改' 'original-panel-db' "$(cat "$CASE_ROOT/srv/1nas-data/panel.db")"
	_panel_env=$(cat "$CASE_ROOT/etc/1nas-tools/panel.env" 2>/dev/null || true)
	case $_panel_env in
	*'PANEL_DATA_DIR=/srv/target'*) ok 'panel.env 使用目标数据目录' ;;
	*) bad 'panel.env 使用目标数据目录' ;;
	esac

	setup_case migrate_native_old
	printf '/data\n' >"$STUB_STATE/docker_env_data_dir"
	make_docker_data /srv/1nas-data 1
	run_case migrate --to native
	check '旧格式 Docker 部署迁移退出 0' 0 "$CASE_STATUS"
	log_contains '改写容器内路径' 'fake-bin migrate-paths --data-dir /srv/1nas-data --from /data --to /srv/1nas-data'

	setup_case migrate_native_nobind
	printf 'volume\n' >"$STUB_STATE/docker_mount_type"
	make_docker_data /srv/1nas-data 1
	run_case migrate --to native
	check '没有 bind mount 时退出 1' 1 "$CASE_STATUS"
	out_contains '提示 Same_Path_Mount' 'Same_Path_Mount'
	log_lacks '没有 bind mount 时不停止容器' 'docker stop'
	absent '没有 bind mount 时不安装二进制' "$CASE_ROOT/opt/1nas-tools/bin/1nas-tools"

	setup_case migrate_native_nodb
	mkdir -p "$CASE_ROOT/srv/1nas-data"
	run_case migrate --to native
	check 'panel.db 不存在时退出 1' 1 "$CASE_STATUS"
	out_contains 'panel.db 无效提示' 'panel.db'
	log_lacks 'panel.db 不存在时不停止容器' 'docker stop'

	setup_case migrate_native_newschema
	make_docker_data /srv/1nas-data 1
	printf 'false\n' >"$STUB_STATE/data_info_supported"
	run_case migrate --to native
	check '数据版本过高时退出 1' 1 "$CASE_STATUS"
	out_contains '数据版本提示' '数据版本'
	log_lacks '数据版本过高时不停止容器' 'docker stop'

	setup_case migrate_native_fail
	make_docker_data /srv/1nas-data 2 app1
	printf 'fail\n' >"$STUB_STATE/health"
	run_case migrate --to native
	check '健康检查失败时退出 1' 1 "$CASE_STATUS"
	out_contains '输出失败步骤' '健康检查'
	check '失败后状态为 rolled-back' 'rolled-back' "$(migration_status)"
	absent '撤销后删除 service 单元' "$CASE_ROOT/etc/systemd/system/1nas-tools.service"
	absent '撤销后删除程序目录' "$CASE_ROOT/opt/1nas-tools"
	exists '源数据目录仍存在' "$CASE_ROOT/srv/1nas-data/panel.db"
	log_contains '撤销时停止目标服务' 'systemctl disable --now 1nas-tools'
	log_contains '撤销时恢复重启策略' 'docker update --restart=unless-stopped 1nas-tools'
	log_contains '撤销时启动源容器' 'docker start 1nas-tools'
	log_order '先停止目标再启动源容器' 'systemctl disable --now 1nas-tools' 'docker start 1nas-tools'
	log_lacks '撤销时不删除源容器' 'docker rm'

	setup_case migrate_native_rewrite_fail
	printf '/data\n' >"$STUB_STATE/docker_env_data_dir"
	make_docker_data /srv/1nas-data 1
	printf '1\n' >"$STUB_STATE/migrate_paths_fail"
	run_case migrate --to native
	check 'migrate-paths 失败时退出 1' 1 "$CASE_STATUS"
	out_contains '输出改写失败步骤' 'migrate-paths'
	check '改写失败后状态为 rolled-back' 'rolled-back' "$(migration_status)"
	absent '改写失败时不安装二进制' "$CASE_ROOT/opt/1nas-tools/bin/1nas-tools"
	log_contains '改写失败后启动源容器' 'docker start 1nas-tools'

	setup_case migrate_rollback
	printf '/data\n' >"$STUB_STATE/docker_env_data_dir"
	make_docker_data /srv/1nas-data 2 app1
	run_case migrate --to native
	check '回退用例迁移退出 0' 0 "$CASE_STATUS"
	printf 'post-migration\n' >"$CASE_ROOT/srv/1nas-data/panel.db"
	: >"$STUB_LOG"
	run_case migrate --rollback
	check 'migrate --rollback 退出 0' 0 "$CASE_STATUS"
	check '回退后状态为 rolled-back' 'rolled-back' "$(migration_status)"
	check '回退时恢复 panel.db 备份' 'original-panel-db' "$(cat "$CASE_ROOT/srv/1nas-data/panel.db")"
	exists '回退时保留目标程序目录' "$CASE_ROOT/opt/1nas-tools/bin/1nas-tools"
	exists '回退时保留目标数据目录' "$CASE_ROOT/srv/1nas-data/panel.db"
	log_contains '回退时停止目标服务' 'systemctl disable --now 1nas-tools'
	log_contains '回退时恢复源重启策略' 'docker update --restart=unless-stopped 1nas-tools'
	log_contains '回退时启动源容器' 'docker start 1nas-tools'
	log_lacks '回退时不删除源容器' 'docker rm'
	run_case migrate --rollback
	check 'STATUS=rolled-back 时拒绝再次回退' 1 "$CASE_STATUS"

	setup_case migrate_cleanup_no
	make_docker_data /srv/1nas-data 1
	run_case migrate --to native
	check '清理用例迁移退出 0' 0 "$CASE_STATUS"
	: >"$STUB_LOG"
	printf 'no\n' >"$WORK/tty"
	run_case migrate --cleanup
	check '回答 no 时 --cleanup 退出 0' 0 "$CASE_STATUS"
	out_contains '回答 no 时取消清理' '已取消清理'
	log_lacks '回答 no 时不删除源容器' 'docker rm'
	check '取消后迁移状态仍为 done' 'done' "$(migration_status)"

	setup_case migrate_cleanup_yes
	make_docker_data /srv/1nas-data 1
	run_case migrate --to native
	: >"$STUB_LOG"
	printf 'abc123\n' >"$STUB_STATE/docker_ps_a"
	printf 'yes\n' >"$WORK/tty"
	run_case migrate --cleanup
	check '回答 yes 时 --cleanup 退出 0' 0 "$CASE_STATUS"
	check '清理后状态为 cleaned' 'cleaned' "$(migration_status)"
	log_contains '清理时删除源容器' 'docker rm -f 1nas-tools'
	exists '共用数据目录时保留源数据' "$CASE_ROOT/srv/1nas-data/panel.db"

	setup_case migrate_cleanup_flag
	make_docker_data /srv/1nas-data 1
	run_case migrate --to native
	printf 'abc123\n' >"$STUB_STATE/docker_ps_a"
	: >"$STUB_LOG"
	run_case migrate --cleanup --yes
	check '--cleanup --yes 退出 0' 0 "$CASE_STATUS"
	check '--yes 清理后状态为 cleaned' 'cleaned' "$(migration_status)"
	log_contains '--yes 跳过确认删除源容器' 'docker rm -f 1nas-tools'

	setup_case migrate_cleanup_unsafe
	mkdir -p "$CASE_ROOT/etc/1nas-tools" "$CASE_ROOT/srv/target"
	printf 'keep\n' >"$CASE_ROOT/srv/keep.txt"
	printf 'abc123\n' >"$STUB_STATE/docker_ps_a"
	{
		printf 'MIGRATION_ID=x\n'
		printf 'DIRECTION=to-native\n'
		printf 'STATUS=done\n'
		printf 'SOURCE_DATA_DIR=/srv\n'
		printf 'TARGET_DATA_DIR=/srv/target\n'
		printf 'SHARED_DATA_DIR=0\n'
		printf 'BACKUP_DIR=/srv/backups/migration-x\n'
		printf 'SOURCE_CONTAINER=1nas-tools\n'
		printf 'SOURCE_RESTART_POLICY=unless-stopped\n'
		printf 'COMPOSE_DIR=\n'
		printf 'REWRITTEN=0\n'
	} >"$CASE_ROOT/etc/1nas-tools/migration.conf"
	run_case migrate --cleanup --yes
	check '不安全源数据目录时 --cleanup 退出 0' 0 "$CASE_STATUS"
	exists '路径不安全时保留源数据目录' "$CASE_ROOT/srv/keep.txt"
	out_contains '提示源数据目录已保留' '已保留'
	check '路径不安全时仍标记 cleaned' 'cleaned' "$(migration_status)"

	setup_case migrate_docker
	run_case install
	check '迁移到 Docker 用例安装退出 0' 0 "$CASE_STATUS"
	make_docker_data /var/lib/1nas-tools 2 app1
	mkdir -p "$CASE_ROOT/srv/compose"
	: >"$STUB_LOG"
	run_case migrate --to docker --compose-dir /srv/compose
	check 'migrate --to docker 退出 0' 0 "$CASE_STATUS"
	exists '生成 docker-compose.yml' "$CASE_ROOT/srv/compose/docker-compose.yml"
	exists '生成 .env' "$CASE_ROOT/srv/compose/.env"
	_compose_env=$(cat "$CASE_ROOT/srv/compose/.env" 2>/dev/null || true)
	case $_compose_env in
	*'PANEL_IMAGE=echo2341/1nas-tools:0.4.0'*) ok '.env 使用默认镜像' ;;
	*) bad '.env 使用默认镜像' ;;
	esac
	case $_compose_env in
	*'DATA_DIR=/var/lib/1nas-tools'*) ok '.env 使用源数据目录' ;;
	*) bad '.env 使用源数据目录' ;;
	esac
	case $_compose_env in
	*'PANEL_BIND_IP=0.0.0.0'*) ok '.env 使用源监听地址' ;;
	*) bad '.env 使用源监听地址' ;;
	esac
	case $_compose_env in
	*'PANEL_PORT=9080'*) ok '.env 使用源端口' ;;
	*) bad '.env 使用源端口' ;;
	esac
	case $_compose_env in
	*'TZ=Asia/Shanghai'*) ok '.env 记录时区' ;;
	*) bad '.env 记录时区' ;;
	esac
	check '迁移到 Docker 后状态为 done' 'done' "$(migration_status)"
	_conf=$(cat "$CASE_ROOT/etc/1nas-tools/migration.conf")
	case $_conf in
	*'DIRECTION=to-docker'*) ok 'migration.conf 记录 to-docker' ;;
	*) bad 'migration.conf 记录 to-docker' ;;
	esac
	case $_conf in
	*'COMPOSE_DIR=/srv/compose'*) ok 'migration.conf 记录 Compose 目录' ;;
	*) bad 'migration.conf 记录 Compose 目录' ;;
	esac
	log_contains '拉取默认镜像' 'docker pull echo2341/1nas-tools:0.4.0'
	log_contains '停止源服务' 'systemctl stop 1nas-tools'
	log_contains '禁用源服务' 'systemctl disable 1nas-tools'
	log_contains '启动 Docker 部署' 'docker compose --project-directory /srv/compose -p 1nas-tools up -d'
	log_order '先拉取镜像再停止源服务' 'docker pull echo2341/1nas-tools:0.4.0' 'systemctl stop 1nas-tools'
	log_order '先停止源服务再启动 Docker' 'systemctl stop 1nas-tools' 'docker compose --project-directory'
	out_contains '输出回退命令' 'migrate --rollback'
	out_contains '输出清理命令' 'migrate --cleanup'
	exists '保留源 install.conf' "$CASE_ROOT/etc/1nas-tools/install.conf"

	setup_case migrate_docker_exists
	run_case install
	mkdir -p "$CASE_ROOT/srv/compose"
	printf 'existing\n' >"$CASE_ROOT/srv/compose/docker-compose.yml"
	: >"$STUB_LOG"
	run_case migrate --to docker --compose-dir /srv/compose
	check '已有 docker-compose.yml 时退出 1' 1 "$CASE_STATUS"
	out_contains '提示拒绝覆盖' '拒绝覆盖'
	log_lacks '拒绝覆盖时不拉取镜像' 'docker pull'
	log_lacks '拒绝覆盖时不停止源服务' 'systemctl stop'

	setup_case migrate_docker_fail
	run_case install
	make_docker_data /var/lib/1nas-tools 1
	mkdir -p "$CASE_ROOT/srv/compose"
	printf '1\n' >"$STUB_STATE/compose_up_fail"
	: >"$STUB_LOG"
	run_case migrate --to docker --compose-dir /srv/compose
	check 'compose up 失败时退出 1' 1 "$CASE_STATUS"
	out_contains '输出启动 Docker 失败步骤' 'docker compose up -d'
	check 'Docker 启动失败后状态为 rolled-back' 'rolled-back' "$(migration_status)"
	absent '撤销后删除生成的 docker-compose.yml' "$CASE_ROOT/srv/compose/docker-compose.yml"
	absent '撤销后删除生成的 .env' "$CASE_ROOT/srv/compose/.env"
	log_contains '撤销时停止目标 Docker 部署' 'docker compose --project-directory /srv/compose -p 1nas-tools down'
	log_contains '撤销时重新启用源服务' 'systemctl enable --now 1nas-tools'
	log_order '先停止目标再启用源服务' 'docker compose --project-directory /srv/compose -p 1nas-tools down' 'systemctl enable --now 1nas-tools'
	exists '撤销后保留源 install.conf' "$CASE_ROOT/etc/1nas-tools/install.conf"

	setup_case migrate_docker_rollback
	run_case install
	make_docker_data /var/lib/1nas-tools 1
	mkdir -p "$CASE_ROOT/srv/compose"
	run_case migrate --to docker --compose-dir /srv/compose
	check 'Docker 回退用例迁移退出 0' 0 "$CASE_STATUS"
	: >"$STUB_LOG"
	run_case migrate --rollback
	check 'Docker 目标 --rollback 退出 0' 0 "$CASE_STATUS"
	check 'Docker 目标回退后状态为 rolled-back' 'rolled-back' "$(migration_status)"
	log_contains '回退时停止目标 Docker 部署' 'docker compose --project-directory /srv/compose -p 1nas-tools down'
	log_contains '回退时启动源服务' 'systemctl enable --now 1nas-tools'
	exists '回退时保留生成的 docker-compose.yml' "$CASE_ROOT/srv/compose/docker-compose.yml"

	setup_case migrate_docker_cleanup
	run_case install
	make_docker_data /var/lib/1nas-tools 1
	mkdir -p "$CASE_ROOT/srv/compose"
	run_case migrate --to docker --compose-dir /srv/compose
	run_case migrate --cleanup --yes
	check 'Docker 目标 --cleanup --yes 退出 0' 0 "$CASE_STATUS"
	check 'Docker 目标清理后状态为 cleaned' 'cleaned' "$(migration_status)"
	absent '清理后删除 service 单元' "$CASE_ROOT/etc/systemd/system/1nas-tools.service"
	absent '清理后删除源程序目录' "$CASE_ROOT/opt/1nas-tools"
	absent '清理后删除源 panel.env' "$CASE_ROOT/etc/1nas-tools/panel.env"
	absent '清理后删除源 install.conf' "$CASE_ROOT/etc/1nas-tools/install.conf"
	exists '清理后保留目标 compose 文件' "$CASE_ROOT/srv/compose/docker-compose.yml"
	exists '清理后保留共用数据目录' "$CASE_ROOT/var/lib/1nas-tools/panel.db"
}

test_compose_template() {
	printf '\n# 内嵌 Compose 模板\n'
	awk '/^[[:space:]]*cat <<.COMPOSE_FILE_EOF.$/ { inside = 1; next } /^COMPOSE_FILE_EOF$/ { inside = 0 } inside' \
		"$INSTALLER" >"$WORK/embedded.compose"
	if diff -u "$REPO/deploy/docker-compose.yml" "$WORK/embedded.compose" >/dev/null 2>&1; then
		ok 'install.sh 内嵌的 Compose 模板与 deploy/docker-compose.yml 一致'
	else
		bad 'install.sh 内嵌的 Compose 模板与 deploy/docker-compose.yml 一致'
		diff -u "$REPO/deploy/docker-compose.yml" "$WORK/embedded.compose" || true
	fi
}

test_service_template() {
	printf '\n# 内嵌 service 单元\n'
	awk '/^[[:space:]]*cat <<.SERVICE_UNIT_EOF.$/ { inside = 1; next } /^SERVICE_UNIT_EOF$/ { inside = 0 } inside' \
		"$INSTALLER" >"$WORK/embedded.service"
	if diff -u "$SERVICE_TEMPLATE" "$WORK/embedded.service" >/dev/null 2>&1; then
		ok 'install.sh 内嵌的 service 单元与 deploy/systemd/1nas-tools.service 一致'
	else
		bad 'install.sh 内嵌的 service 单元与 deploy/systemd/1nas-tools.service 一致'
		diff -u "$SERVICE_TEMPLATE" "$WORK/embedded.service" || true
	fi
}

main() {
	REAL_OPENSSL=$(command -v openssl)
	SHELL_BIN=$(command -v sh)
	make_stubs
	make_keys
	make_artifacts

	test_service_template
	test_compose_template
	test_parameters
	test_preflight
	test_download_integrity
	test_install
	test_update
	test_uninstall
	test_migrate

	printf '\n%d 通过，%d 失败\n' "$PASSED" "$FAILURES"
	if [ "$FAILURES" -ne 0 ]; then
		exit 1
	fi
}

main "$@"
