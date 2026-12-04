// Package release validates the published release artifacts: the checksum
// file SHA256SUMS, its detached Ed25519 signature SHA256SUMS.sig and the
// release archives listed in the checksum file.
//
// The same functions back the `1nas-tools verify-release` command, the native
// self-update helper and the update helper of a Docker deployment, so the
// installer's OpenSSL path and the Go path always reach the same conclusion.
package release

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
)

// digestLen is the length of a SHA-256 hex digest; sha256sum separates the
// digest and the file name with two spaces.
const digestLen = 64

// ParseSums parses the sha256sum format `<hex>  <name>` produced by build.sh.
// Duplicate file names and digests that are not 64 hexadecimal characters are
// rejected. Blank lines are ignored. The `*` binary-mode marker is accepted in
// place of the second space for compatibility with sha256sum -b output.
func ParseSums(data []byte) (map[string]string, error) {
	sums := make(map[string]string)
	for index, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lineNo := index + 1
		if len(line) < digestLen+3 {
			return nil, fmt.Errorf("SHA256SUMS 第 %d 行格式错误，应为 \"<64 位十六进制摘要>  <文件名>\"", lineNo)
		}
		digest := line[:digestLen]
		if !isHex(digest) {
			return nil, fmt.Errorf("SHA256SUMS 第 %d 行的摘要不是 64 位十六进制", lineNo)
		}
		if line[digestLen] != ' ' || (line[digestLen+1] != ' ' && line[digestLen+1] != '*') {
			return nil, fmt.Errorf("SHA256SUMS 第 %d 行格式错误，摘要与文件名之间应为两个空格", lineNo)
		}
		name := line[digestLen+2:]
		if name == "" {
			return nil, fmt.Errorf("SHA256SUMS 第 %d 行缺少文件名", lineNo)
		}
		if _, duplicate := sums[name]; duplicate {
			return nil, fmt.Errorf("SHA256SUMS 中文件名 %q 重复", name)
		}
		sums[name] = strings.ToLower(digest)
	}
	if len(sums) == 0 {
		return nil, fmt.Errorf("SHA256SUMS 为空")
	}
	return sums, nil
}

func isHex(s string) bool {
	for _, c := range s {
		if !('0' <= c && c <= '9') && !('a' <= c && c <= 'f') && !('A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

// VerifySums checks the detached signature sumsSig over the raw SHA256SUMS
// bytes with ring and returns the id of the key that signed it.
func VerifySums(sums, sumsSig []byte, ring signing.Keyring) (string, error) {
	return signing.VerifyDetached(sums, sumsSig, ring)
}

// VerifyFile hashes the file at path and compares it with the digest recorded
// for name in sums. A file missing from sums is an error: callers must not
// treat an unlisted archive as verified.
func VerifyFile(sums map[string]string, name, path string) error {
	want, ok := sums[name]
	if !ok {
		return fmt.Errorf("%s 不在 SHA256SUMS 中", name)
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	got := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("%s 的 SHA-256 摘要不符（期望 %s，实际 %s）", name, want, got)
	}
	return nil
}
