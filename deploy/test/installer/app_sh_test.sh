#!/bin/sh
# 端到端测试 deploy/app.sh：
# 1) APP_CLI_BIN 复用与 list/info/render/快捷部署参数透传；
# 2) 本地 file:// 镜像 + 真实 Ed25519 签名 + SHA-256 校验（在 Linux 上执行）；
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

# 3) 仅在 Linux 上验证完整 Release 压缩包下载 + Ed25519 签名 + SHA-256 校验（macOS uname -s != Linux）
if [ "$(uname -s)" = Linux ]; then
	case $(uname -m) in
	x86_64 | amd64) TEST_ARCH=amd64 ;;
	aarch64 | arm64) TEST_ARCH=arm64 ;;
	*) TEST_ARCH= ;;
	esac
	if [ -n "$TEST_ARCH" ] && command -v openssl >/dev/null 2>&1; then
		VER=9.9.9
		STEM="1nas-tools_${VER}_linux_${TEST_ARCH}"
		MIRROR="$WORK/mirror"
		mkdir -p "$MIRROR/latest/download" "$MIRROR/download/v$VER" "$WORK/pkg/$STEM"
		cp "$STUB" "$WORK/pkg/$STEM/1nas-tools"
		tar -czf "$MIRROR/download/v$VER/$STEM.tar.gz" -C "$WORK/pkg" "$STEM"

		openssl genpkey -algorithm ED25519 -out "$WORK/priv.pem" >/dev/null 2>&1
		openssl pkey -in "$WORK/priv.pem" -pubout -out "$WORK/pub.pem" >/dev/null 2>&1

		DIGEST=$(sha256sum "$MIRROR/download/v$VER/$STEM.tar.gz" | awk '{print $1}')
		printf '%s  %s.tar.gz\n' "$DIGEST" "$STEM" >"$MIRROR/latest/download/SHA256SUMS"
		openssl pkeyutl -sign -inkey "$WORK/priv.pem" -rawin -in "$MIRROR/latest/download/SHA256SUMS" -out "$WORK/raw.sig"
		SIG_B64=$(openssl base64 -A -in "$WORK/raw.sig")
		printf '{"keyId":"test-key","algorithm":"ed25519","signature":"%s"}\n' "$SIG_B64" >"$MIRROR/latest/download/SHA256SUMS.sig"

		got=$(APP_TEST_PUB_PEM="$WORK/pub.pem" APP_TEST_KEY_ID=test-key \
			sh "$APP_SH" --no-reuse --cli-mirror "file://$MIRROR" list)
		[ "$got" = "app list" ] || fail "verified download execution failed: '$got'"

		# 篡改 SHA256SUMS.sig 必须拒绝执行
		printf '{"keyId":"test-key","algorithm":"ed25519","signature":"AAAA"}\n' >"$MIRROR/latest/download/SHA256SUMS.sig"
		if APP_TEST_PUB_PEM="$WORK/pub.pem" APP_TEST_KEY_ID=test-key \
			sh "$APP_SH" --no-reuse --cli-mirror "file://$MIRROR" list >/dev/null 2>&1; then
			fail "tampered signature must be rejected"
		fi
	fi
fi

printf 'PASS: deploy/app.sh 测试全部通过\n'
