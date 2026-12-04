#!/bin/sh
# build.sh 的测试。用桩 go / pnpm / git / tar 验证工具检查、版本注入、
# Release_Archive 命名与 make release / ./build.sh 的 SHA256SUMS 一致性；
# 在 Linux 主机上还会用真实 go 编译本机架构的二进制并检查 --version。
#
# 用法：sh deploy/test/build/run.sh
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO=$(CDPATH= cd -- "$SCRIPT_DIR/../../.." && pwd)

WORK=$(mktemp -d)
cleanup() {
	rm -rf "$WORK"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

FAILURES=0
PASSED=0

ok() {
	PASSED=$((PASSED + 1))
	printf 'ok   %s\n' "$1"
}

bad() {
	FAILURES=$((FAILURES + 1))
	printf 'FAIL %s\n' "$1"
}

check() { # check <描述> <期望> <实际>
	if [ "$2" = "$3" ]; then
		ok "$1"
	else
		bad "$1（期望：$2，实际：$3）"
	fi
}

contains() { # contains <描述> <文本> <子串>
	case $2 in
	*"$3"*) ok "$1" ;;
	*) bad "$1（未找到：$3）" ;;
	esac
}

# 沙盒：只需 build.sh 用到的目录，桩 go 不真正编译。
SBOX="$WORK/sandbox"
mkdir -p "$SBOX/web/dist" "$SBOX/internal/webassets/dist" "$SBOX/deploy/systemd"
cp "$REPO/build.sh" "$SBOX/build.sh"
cp "$REPO/Makefile" "$SBOX/Makefile"
cp "$REPO/deploy/systemd/1nas-tools.service" "$SBOX/deploy/systemd/"
cp "$REPO/LICENSE" "$REPO/NOTICE" "$REPO/README.md" "$SBOX/"
printf '<!doctype html><meta charset="utf-8"><title>stub</title>\n' >"$SBOX/web/dist/index.html"
: >"$SBOX/internal/webassets/dist/.gitkeep"
chmod +x "$SBOX/build.sh"

make_stub() { # make_stub <目录> <名称> <<内容
	dir=$1
	name=$2
	mkdir -p "$dir"
	cat >"$dir/$name"
	chmod +x "$dir/$name"
}

# 桩 go：把参数记录到 $STUB_LOG，并按 -o 生成固定内容的“二进制”。
BIN="$WORK/bin"
make_stub "$BIN" go <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"${STUB_LOG:-/dev/null}"
out=
while [ $# -gt 0 ]; do
	case $1 in
	-o)
		out=$2
		shift 2
		;;
	*)
		shift
		;;
	esac
done
[ -n "$out" ] || exit 1
printf '#!/bin/sh\necho stub-panel\n' >"$out"
chmod +x "$out"
EOF

make_stub "$BIN" pnpm <<'EOF'
#!/bin/sh
printf 'pnpm %s\n' "$*" >>"${STUB_LOG:-/dev/null}"
exit 0
EOF

# 桩 git：STUB_GIT_VERSION 非空时模拟 git describe，否则失败（非 git 仓库）。
make_stub "$BIN" git <<'EOF'
#!/bin/sh
case " $* " in
*" describe "*)
	if [ -n "${STUB_GIT_VERSION:-}" ]; then
		printf '%s\n' "$STUB_GIT_VERSION"
		exit 0
	fi
	;;
esac
exit 1
EOF

# 桩 tar（GNU）：--version 返回 GNU 标识，打包时只创建空文件。
BIN_GNU="$WORK/bin-gnu"
make_stub "$BIN_GNU" go <"$BIN/go"
make_stub "$BIN_GNU" git <"$BIN/git"
make_stub "$BIN_GNU" tar <<'EOF'
#!/bin/sh
if [ "$1" = "--version" ]; then
	printf 'tar (GNU tar) 1.35\n'
	exit 0
fi
out=
while [ $# -gt 0 ]; do
	case $1 in
	-czf)
		out=$2
		shift 2
		;;
	-cf)
		# build.sh 通过管道交给 gzip -n，第二个参数是 -（标准输出）。
		shift 2
		exit 0
		;;
	*)
		shift
		;;
	esac
done
[ -n "$out" ] || exit 1
: >"$out"
EOF

# 桩 tar（BSD）：--version 不含 GNU，且 PATH 中没有 gtar。
BIN_BSD="$WORK/bin-bsd"
make_stub "$BIN_BSD" go <"$BIN/go"
make_stub "$BIN_BSD" git <"$BIN/git"
make_stub "$BIN_BSD" tar <<'EOF'
#!/bin/sh
if [ "$1" = "--version" ]; then
	printf 'bsdtar 3.5.3 - libarchive 3.7.4\n'
	exit 0
fi
exit 1
EOF

mkdir -p "$WORK/bin-nogo"
BASE_PATH='/usr/bin:/bin'

# ---------------------------------------------------------------------------
# 1. 缺少工具 go
status=0
out=$(cd "$SBOX" && PATH="$WORK/bin-nogo:$BASE_PATH" sh ./build.sh --skip-web 2>&1) || status=$?
if [ "$status" -ne 0 ]; then
	ok '缺少 go 时以非零退出'
else
	bad '缺少 go 时应以非零退出'
fi
contains '缺少 go 时输出工具名' "$out" 'build.sh: 缺少工具 go'

# 2. 缺少工具 pnpm（未 --skip-web）。BIN_GNU 有 go、没有 pnpm。
status=0
out=$(cd "$SBOX" && PATH="$BIN_GNU:$BASE_PATH" sh ./build.sh --out "$WORK/out-nopnpm" 2>&1) || status=$?
if [ "$status" -ne 0 ]; then
	ok '缺少 pnpm 时以非零退出'
else
	bad '缺少 pnpm 时应以非零退出'
fi
contains '缺少 pnpm 时输出工具名' "$out" 'build.sh: 缺少工具 pnpm'

# 3. --archive 需要 GNU tar（gtar）
status=0
out=$(cd "$SBOX" && PATH="$BIN_BSD:$BASE_PATH" sh ./build.sh --skip-web --archive --out "$WORK/out-badtar" 2>&1) || status=$?
if [ "$status" -ne 0 ]; then
	ok '缺少 GNU tar 时以非零退出'
else
	bad '缺少 GNU tar 时应以非零退出'
fi
contains '缺少 GNU tar 时输出 gtar' "$out" '缺少工具 gtar'

# 4. VERSION 未设置时取 git describe 并去掉前缀 v
LOG="$WORK/git.log"
: >"$LOG"
STUB_LOG=$LOG STUB_GIT_VERSION=v9.9.9 PATH="$BIN:$BASE_PATH" \
	sh "$SBOX/build.sh" --skip-web --arch amd64 --out "$WORK/out-git" >/dev/null
ldflags=$(cat "$LOG")
contains '版本号取自 git describe（去掉 v）' "$ldflags" 'main.version=9.9.9'
contains '默认更新仓库注入 main.updateRepo' "$ldflags" 'main.updateRepo=itecho23/1nas-tools'

# 5. git 不可用时回退到 0.0.0-dev
LOG="$WORK/nogit.log"
: >"$LOG"
STUB_LOG=$LOG PATH="$BIN:$BASE_PATH" \
	sh "$SBOX/build.sh" --skip-web --arch amd64 --out "$WORK/out-nogit" >/dev/null
contains 'git 不可用时回退 0.0.0-dev' "$(cat "$LOG")" 'main.version=0.0.0-dev'

# 6. make release 与 ./build.sh 产出的 SHA256SUMS 相同
if command -v make >/dev/null 2>&1; then
	PATH="$BIN:$BASE_PATH" VERSION=1.2.3 \
		make -C "$SBOX" release BUILD_FLAGS="--skip-web --out $WORK/out-make" >/dev/null
	PATH="$BIN:$BASE_PATH" VERSION=1.2.3 \
		sh "$SBOX/build.sh" --skip-web --out "$WORK/out-cli" >/dev/null
	if cmp -s "$WORK/out-make/SHA256SUMS" "$WORK/out-cli/SHA256SUMS"; then
		ok 'make release 与 ./build.sh 的 SHA256SUMS 相同'
	else
		bad 'make release 与 ./build.sh 的 SHA256SUMS 不同'
	fi
	check 'SHA256SUMS 覆盖两个架构' '2' "$(wc -l <"$WORK/out-cli/SHA256SUMS" | tr -d ' ')"
	if sort "$WORK/out-cli/SHA256SUMS" | cmp -s - "$WORK/out-cli/SHA256SUMS"; then
		ok 'SHA256SUMS 按文件名排序'
	else
		bad 'SHA256SUMS 未按文件名排序'
	fi
else
	printf 'skip make release 对比（未找到 make）\n'
fi

# 7. --archive 产物的文件名与 SHA256SUMS 覆盖
STUB_GIT_VERSION= PATH="$BIN_GNU:$BASE_PATH" VERSION=2.0.0 \
	sh "$SBOX/build.sh" --skip-web --archive --arch amd64 --out "$WORK/out-archive" >/dev/null
if [ -f "$WORK/out-archive/1nas-tools_2.0.0_linux_amd64.tar.gz" ]; then
	ok 'Release_Archive 文件名'
else
	bad '缺少 1nas-tools_2.0.0_linux_amd64.tar.gz'
fi
if [ -f "$WORK/out-archive/SHA256SUMS" ] &&
	grep -q '1nas-tools_2.0.0_linux_amd64.tar.gz$' "$WORK/out-archive/SHA256SUMS"; then
	ok 'SHA256SUMS 覆盖 Release_Archive'
else
	bad 'SHA256SUMS 未覆盖 Release_Archive'
fi

# 8. 真实 go：产出的二进制 --version 等于 VERSION（需要 Linux 主机与已构建的前端）
REAL_ARCH=
if [ "$(uname -s)" = Linux ] && [ -f "$REPO/web/dist/index.html" ]; then
	case $(uname -m) in
	x86_64) REAL_ARCH=amd64 ;;
	aarch64 | arm64) REAL_ARCH=arm64 ;;
	esac
fi
if [ -n "$REAL_ARCH" ]; then
	(cd "$REPO" && VERSION=0.0.0-test sh ./build.sh --skip-web --arch "$REAL_ARCH" --out "$WORK/out-real" >/dev/null)
	got=$("$WORK/out-real/1nas-tools_linux_$REAL_ARCH" --version)
	check '二进制 --version 等于 VERSION' '0.0.0-test' "$got"
else
	printf 'skip --version 检查（需要 Linux 主机与已构建的 web/dist）\n'
fi

printf '\n%d 通过，%d 失败\n' "$PASSED" "$FAILURES"
[ "$FAILURES" -eq 0 ]
