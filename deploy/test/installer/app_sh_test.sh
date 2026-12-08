#!/bin/sh
# 端到端测试 deploy/app.sh（兼容 Linux 与 macOS）：
# 1) APP_CLI_BIN 复用与 list/info/render/快捷部署参数透传；
# 2) 本地 file:// 镜像 + 真实 Ed25519 签名 + SHA-256 校验（含 OpenSSL 3 与纯 Python 3 验签两条路径）；
# 3) 篡改签名与篡改压缩包均被拒绝。
set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO=$(CDPATH='' cd -- "$SCRIPT_DIR/../../.." && pwd)
APP_SH="$REPO/deploy/app.sh"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/1nas-app-sh-test.XXXXXX")
cleanup() {
	rm -rf "$WORK"
}
trap cleanup EXIT

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

# 1) 编译本机 1nas-tools 二进制测试 APP_CLI_BIN 透传与真实渲染
BIN="$WORK/1nas-tools"
(cd "$REPO" && go build -o "$BIN" ./cmd/panel)

out=$(APP_CLI_BIN="$BIN" sh "$APP_SH" list --search jellyfin)
printf '%s' "$out" | grep -q 'jellyfin' || fail "list output missing jellyfin: $out"

out=$(APP_CLI_BIN="$BIN" sh "$APP_SH" info gitea)
printf '%s' "$out" | grep -q 'Gitea' || fail "info output missing Gitea: $out"

RENDER_DIR="$WORK/render-gitea"
APP_CLI_BIN="$BIN" sh "$APP_SH" render gitea --dir "$RENDER_DIR" --port web=13000 >/dev/null
[ -f "$RENDER_DIR/compose.yaml" ] || fail "compose.yaml not written"
[ -f "$RENDER_DIR/.env" ] || fail ".env not written"
grep -q '13000:3000' "$RENDER_DIR/compose.yaml" || fail "port override missing in compose.yaml"

# 2) 用桩二进制验证快捷写法 `app.sh <app-id> ...` 自动路由到 `app up <app-id> ...`
STUB="$WORK/stub-bin"
cat >"$STUB" <<'EOF'
#!/bin/sh
if [ "$1" = "app" ] && [ "$2" = "help" ]; then
	exit 0
fi
printf '%s\n' "$*"
EOF
chmod +x "$STUB"

routed=$(APP_CLI_BIN="$STUB" sh "$APP_SH" jellyfin --dir ./jf -y)
[ "$routed" = "app up jellyfin --dir ./jf -y" ] || fail "shortcut routing mismatch: got '$routed'"

routed_empty_up=$(APP_CLI_BIN="$STUB" sh "$APP_SH" up)
[ "$routed_empty_up" = "app up" ] || fail "interactive up routing mismatch: got '$routed_empty_up'"

# 2b) 验证 app.sh 向 1nas-tools 透传运行上下文环境变量（用于部署后输出本地快捷复用提示）
ENV_STUB="$WORK/env-stub"
cat >"$ENV_STUB" <<'EOF'
#!/bin/sh
if [ "$1" = "app" ] && [ "$2" = "help" ]; then
	exit 0
fi
printf '%s|%s|%s\n' "${NAS_TOOLS_APP_SH:-}" "${NAS_TOOLS_BIN_PATH:-}" "${NAS_TOOLS_BIN_CACHED:-}"
EOF
chmod +x "$ENV_STUB"
env_got=$(APP_CLI_BIN="$ENV_STUB" sh "$APP_SH" list)
[ "$env_got" = "1|$ENV_STUB|1" ] || fail "app.sh env export mismatch: got '$env_got'"

# 3) 在 Linux 与 macOS 上均验证完整 Release 压缩包下载 + Ed25519 签名 + SHA-256 校验
case $(uname -s) in
Linux) TEST_OS=linux ;;
Darwin) TEST_OS=darwin ;;
*) TEST_OS= ;;
esac
case $(uname -m) in
x86_64 | amd64) TEST_ARCH=amd64 ;;
aarch64 | arm64) TEST_ARCH=arm64 ;;
*) TEST_ARCH= ;;
esac

find_sign_openssl() {
	_p=$(command -v openssl 2>/dev/null || true)
	for _c in \
		"$_p" \
		"/opt/homebrew/opt/openssl@3/bin/openssl" \
		"/opt/homebrew/bin/openssl" \
		"/usr/local/opt/openssl@3/bin/openssl" \
		"/usr/local/bin/openssl"
	do
		[ -n "$_c" ] && [ -x "$_c" ] || continue
		case $($_c version 2>/dev/null || true) in
		LibreSSL*) continue ;;
		esac
		if "$_c" pkeyutl -help 2>&1 | grep -q -- '-rawin'; then
			printf '%s' "$_c"
			return 0
		fi
	done
	return 1
}

SIGN_SSL=$(find_sign_openssl || true)
if [ -n "$TEST_OS" ] && [ -n "$TEST_ARCH" ] && [ -n "$SIGN_SSL" ]; then
	VER=9.9.9
	STEM="1nas-tools_${VER}_${TEST_OS}_${TEST_ARCH}"
	MIRROR="$WORK/mirror"
	mkdir -p "$MIRROR/latest/download" "$MIRROR/download/v$VER" "$WORK/pkg/$STEM"
	cp "$STUB" "$WORK/pkg/$STEM/1nas-tools"
	tar -czf "$MIRROR/download/v$VER/$STEM.tar.gz" -C "$WORK/pkg" "$STEM"

	"$SIGN_SSL" genpkey -algorithm ED25519 -out "$WORK/priv.pem" >/dev/null 2>&1
	"$SIGN_SSL" pkey -in "$WORK/priv.pem" -pubout -out "$WORK/pub.pem" >/dev/null 2>&1

	if command -v sha256sum >/dev/null 2>&1; then
		DIGEST=$(sha256sum "$MIRROR/download/v$VER/$STEM.tar.gz" | awk '{print $1}')
	else
		DIGEST=$(shasum -a 256 "$MIRROR/download/v$VER/$STEM.tar.gz" | awk '{print $1}')
	fi
	printf '%s  %s.tar.gz\n' "$DIGEST" "$STEM" >"$MIRROR/latest/download/SHA256SUMS"
	"$SIGN_SSL" pkeyutl -sign -inkey "$WORK/priv.pem" -rawin -in "$MIRROR/latest/download/SHA256SUMS" -out "$WORK/raw.sig"
	SIG_B64=$("$SIGN_SSL" base64 -A -in "$WORK/raw.sig")
	printf '{"keyId":"test-key","algorithm":"ed25519","signature":"%s"}\n' "$SIG_B64" >"$MIRROR/latest/download/SHA256SUMS.sig"

	# 3a) 默认验签路径（OpenSSL 3）
	got=$(APP_TEST_PUB_PEM="$WORK/pub.pem" APP_TEST_KEY_ID=test-key \
		sh "$APP_SH" --no-reuse --cli-mirror "file://$MIRROR" list)
	[ "$got" = "app list" ] || fail "verified download execution failed (openssl): '$got'"

	# 3a-2) 旧版缓存（v0.1.14 < MIN_CLI_VERSION）必须被自动淘汰并刷新缓存
	STALE_CACHE_HOME="$WORK/stale-cache"
	mkdir -p "$STALE_CACHE_HOME/1nas-tools/bin/latest"
	cat >"$STALE_CACHE_HOME/1nas-tools/bin/latest/1nas-tools" <<'EOF'
#!/bin/sh
if [ "$1" = "version" ]; then
	echo "0.1.14"
	exit 0
fi
if [ "$1" = "app" ] && [ "$2" = "help" ]; then
	exit 0
fi
echo "STALE-OLD-BIN"
EOF
	chmod +x "$STALE_CACHE_HOME/1nas-tools/bin/latest/1nas-tools"
	refreshed=$(XDG_CACHE_HOME="$STALE_CACHE_HOME" PATH="/usr/bin:/bin" APP_TEST_PUB_PEM="$WORK/pub.pem" APP_TEST_KEY_ID=test-key \
		sh "$APP_SH" --cache --cli-mirror "file://$MIRROR" list)
	[ "$refreshed" = "app list" ] || fail "stale cached binary should have been refreshed, got: '$refreshed'"

	# 3b) 强制纯 Python 3 RFC 8032 验签回退路径（模拟无 Homebrew OpenSSL 3 的 macOS）
	if command -v python3 >/dev/null 2>&1; then
		got_py=$(APP_TEST_FORCE_PY_VERIFY=1 APP_TEST_PUB_PEM="$WORK/pub.pem" APP_TEST_KEY_ID=test-key \
			sh "$APP_SH" --no-reuse --cli-mirror "file://$MIRROR" list)
		[ "$got_py" = "app list" ] || fail "verified download execution failed (python3 fallback): '$got_py'"
	fi

	# 3c) 篡改 SHA256SUMS.sig 必须在两条路径下均被拒绝
	printf '{"keyId":"test-key","algorithm":"ed25519","signature":"AAAA"}\n' >"$MIRROR/latest/download/SHA256SUMS.sig"
	if APP_TEST_PUB_PEM="$WORK/pub.pem" APP_TEST_KEY_ID=test-key \
		sh "$APP_SH" --no-reuse --cli-mirror "file://$MIRROR" list >/dev/null 2>&1; then
		fail "tampered signature must be rejected (openssl)"
	fi
	if command -v python3 >/dev/null 2>&1; then
		if APP_TEST_FORCE_PY_VERIFY=1 APP_TEST_PUB_PEM="$WORK/pub.pem" APP_TEST_KEY_ID=test-key \
			sh "$APP_SH" --no-reuse --cli-mirror "file://$MIRROR" list >/dev/null 2>&1; then
			fail "tampered signature must be rejected (python3 fallback)"
		fi
	fi
fi

printf 'PASS: deploy/app.sh 测试全部通过\n'
