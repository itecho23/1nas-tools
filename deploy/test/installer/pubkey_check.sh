#!/bin/sh
# 核对 deploy/install.sh 内嵌的 Signing_Public_Key 与
# internal/catalog/signing/keys/*.pub 一致（Requirement 5.8）。
#
# 换算方法：<key-id>.pub 的 32 字节原始公钥加前缀 302a300506032b6570032100，
# 得到 Ed25519 SubjectPublicKeyInfo DER，再做 base64 即为 PEM 的主体。
#
# 还没有任何 .pub 文件时输出提示并成功退出（install.sh 里是占位公钥）；
# 一旦加入真实公钥，install.sh 必须同步替换，否则本脚本失败。
#
# 用法：sh deploy/test/installer/pubkey_check.sh
set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO=$(CDPATH='' cd -- "$SCRIPT_DIR/../../.." && pwd)
KEY_DIR="$REPO/internal/catalog/signing/keys"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/1nas-pubkey.XXXXXX")
cleanup() {
	rm -rf "$WORK"
}
trap cleanup EXIT

find "$KEY_DIR" -maxdepth 1 -name '*.pub' -type f 2>/dev/null | LC_ALL=C sort >"$WORK/pubs"
if [ ! -s "$WORK/pubs" ]; then
	printf '提示：%s 下没有 .pub 文件，跳过公钥一致性检查（脚本使用占位公钥）\n' "$KEY_DIR"
	exit 0
fi

# 计算 <id>.pub 对应的 PEM 主体（base64 DER）。
expected_body() { # expected_body <pub 文件>
	_id_file=$1
	# Ed25519 SPKI 前缀（十二个字节，八进制转义以保持 POSIX）。
	printf '\060\052\060\005\006\003\053\145\160\003\041\000' >"$WORK/der.bin"
	tr -d '[:space:]' <"$_id_file" | openssl base64 -d -A >>"$WORK/der.bin"
	openssl base64 -A -in "$WORK/der.bin"
}

failures=0

check_script() {
	INSTALLER=$1
	if [ ! -f "$INSTALLER" ]; then
		printf '找不到 %s\n' "$INSTALLER" >&2
		failures=$((failures + 1))
		return
	fi

	sed -n "s/^INSTALLER_KEY_\([0-9][0-9]*\)_ID='\([^']*\)'\$/\\1 \\2/p" "$INSTALLER" >"$WORK/ids"
	if [ ! -s "$WORK/ids" ]; then
		printf '%s 中没有 INSTALLER_KEY_<n>_ID 定义\n' "$INSTALLER" >&2
		failures=$((failures + 1))
		return
	fi

	embedded_body() {
		sed -n "/^INSTALLER_KEY_${1}_PEM='/,/^-----END PUBLIC KEY-----'\$/p" "$INSTALLER" |
			sed -e '1d' -e '$d' -e '/^-----BEGIN PUBLIC KEY-----$/d' |
			tr -d '[:space:]'
	}

	embedded_raw() {
		sed -n "s/^INSTALLER_KEY_${1}_RAW='\([^']*\)'\$/\\1/p" "$INSTALLER"
	}

	has_embedded_id() {
		while IFS=' ' read -r _n _id; do
			if [ "$_id" = "$1" ]; then
				return 0
			fi
		done <"$WORK/ids"
		return 1
	}

	while IFS= read -r _file; do
		_id=$(basename "$_file" .pub)
		if ! has_embedded_id "$_id"; then
			printf '%s 缺少公钥 %s（来自 %s）\n' "$INSTALLER" "$_id" "$_file" >&2
			failures=$((failures + 1))
		fi
	done <"$WORK/pubs"

	while IFS=' ' read -r _n _id; do
		_file="$KEY_DIR/$_id.pub"
		if [ ! -f "$_file" ]; then
			printf '%s 内置的公钥 %s 在 %s 中不存在\n' "$INSTALLER" "$_id" "$KEY_DIR" >&2
			failures=$((failures + 1))
			continue
		fi
		_want=$(expected_body "$_file")
		_got=$(embedded_body "$_n")
		if [ "$_want" != "$_got" ]; then
			printf '%s 中公钥 %s 的 PEM 与 %s 不一致\n' "$INSTALLER" "$_id" "$_file" >&2
			failures=$((failures + 1))
		fi
		_want_raw=$(tr -d '[:space:]' <"$_file")
		_got_raw=$(embedded_raw "$_n")
		if [ "$_want_raw" != "$_got_raw" ]; then
			printf '%s 中公钥 %s 的 RAW 与 %s 不一致\n' "$INSTALLER" "$_id" "$_file" >&2
			failures=$((failures + 1))
		fi
	done <"$WORK/ids"
}

check_script "$REPO/deploy/install.sh"
if [ -f "$REPO/deploy/app.sh" ]; then
	check_script "$REPO/deploy/app.sh"
fi

if [ "$failures" -ne 0 ]; then
	printf '公钥一致性检查失败（%d 处不一致）\n' "$failures" >&2
	exit 1
fi

printf '公钥一致性检查通过：deploy/install.sh、deploy/app.sh 与 %s/*.pub 一致\n' "$KEY_DIR"
