// Package signing defines the published catalog index (index.json), its
// detached Ed25519 signature (index.json.sig) and the reproducible bundle
// format. Only index.json is signed; it pins the bundle by size and sha256.
package signing

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Schema is the index.json format version understood by this panel.
const Schema = 1

// Algorithm is the only supported signature algorithm.
const Algorithm = "Ed25519"

var keyIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)

// Index is the signed description of one published catalog version.
type Index struct {
	Schema          int          `json:"schema"`
	Version         string       `json:"version"`
	PublishedAt     string       `json:"publishedAt"`
	MinPanelVersion string       `json:"minPanelVersion,omitempty"`
	Bundle          BundleRef    `json:"bundle"`
	Apps            []AppSummary `json:"apps"`
}

// BundleRef pins the bundle archive.
type BundleRef struct {
	// Path is relative to the index URL (for example catalog-2026.12.1.tar.gz).
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// AppSummary lists one app of the bundle.
type AppSummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Category string `json:"category"`
}

// Signature is the content of index.json.sig.
type Signature struct {
	KeyID     string `json:"keyId"`
	Algorithm string `json:"algorithm"`
	Value     string `json:"signature"`
}

// Keyring maps key ids to trusted public keys.
type Keyring map[string]ed25519.PublicKey

//go:embed keys
var embeddedKeys embed.FS

// TrustedKeys returns the public keys compiled into the panel
// (internal/catalog/signing/keys/<key-id>.pub, base64 encoded).
func TrustedKeys() (Keyring, error) {
	return LoadKeyring(embeddedKeys, "keys")
}

// LoadKeyring reads every <key-id>.pub file of dir in fsys.
func LoadKeyring(fsys fs.FS, dir string) (Keyring, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	ring := Keyring{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".pub") {
			continue
		}
		data, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, err
		}
		id := strings.TrimSuffix(name, ".pub")
		key, err := ParsePublicKey(string(data))
		if err != nil {
			return nil, fmt.Errorf("公钥 %s: %w", name, err)
		}
		ring[id] = key
	}
	return ring, nil
}

// IDs returns the sorted key ids of the ring.
func (k Keyring) IDs() []string {
	ids := make([]string, 0, len(k))
	for id := range k {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ParsePublicKey decodes a base64 Ed25519 public key.
func ParsePublicKey(text string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("不是 base64 编码的 Ed25519 公钥")
	}
	return ed25519.PublicKey(raw), nil
}

// PrivateKey is a signing key together with its id.
type PrivateKey struct {
	ID  string
	Key ed25519.PrivateKey
}

// GenerateKey creates a new key pair for id.
func GenerateKey(id string) (PrivateKey, error) {
	if !keyIDPattern.MatchString(id) {
		return PrivateKey{}, fmt.Errorf("key id %q 不合法（小写字母、数字、. _ -，3-64 位）", id)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return PrivateKey{}, err
	}
	return PrivateKey{ID: id, Key: priv}, nil
}

// Encode renders the private key as "<key-id>:<base64 seed>", the format
// stored in the CATALOG_SIGNING_KEY secret.
func (p PrivateKey) Encode() string {
	return p.ID + ":" + base64.StdEncoding.EncodeToString(p.Key.Seed())
}

// PublicText renders the base64 public key (the .pub file content).
func (p PrivateKey) PublicText() string {
	return base64.StdEncoding.EncodeToString(p.Key.Public().(ed25519.PublicKey)) + "\n"
}

// ParsePrivateKey decodes "<key-id>:<base64 seed>".
func ParsePrivateKey(text string) (PrivateKey, error) {
	id, encoded, ok := strings.Cut(strings.TrimSpace(text), ":")
	if !ok || !keyIDPattern.MatchString(id) {
		return PrivateKey{}, errors.New("私钥格式应为 <key-id>:<base64 种子>")
	}
	seed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(seed) != ed25519.SeedSize {
		return PrivateKey{}, errors.New("私钥种子不是 32 字节的 base64")
	}
	return PrivateKey{ID: id, Key: ed25519.NewKeyFromSeed(seed)}, nil
}

// Sign produces the index.json.sig content for indexBytes.
func Sign(indexBytes []byte, key PrivateKey) ([]byte, error) {
	sig := Signature{KeyID: key.ID, Algorithm: Algorithm, Value: base64.StdEncoding.EncodeToString(ed25519.Sign(key.Key, indexBytes))}
	out, err := json.MarshalIndent(sig, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Verification errors, so callers can explain why a catalog was rejected.
var (
	ErrNoTrustedKeys = errors.New("面板没有内置任何目录公钥，无法校验远程目录")
	ErrUnknownKey    = errors.New("签名使用了面板不认识的公钥")
	ErrBadSignature  = errors.New("签名校验失败，目录可能被篡改")
)

// Verify checks sigBytes over indexBytes with ring and decodes the index.
func Verify(indexBytes, sigBytes []byte, ring Keyring) (*Index, string, error) {
	keyID, err := VerifyDetached(indexBytes, sigBytes, ring)
	if err != nil {
		return nil, "", err
	}
	var index Index
	if err := json.Unmarshal(indexBytes, &index); err != nil {
		return nil, "", fmt.Errorf("index.json 格式错误: %w", err)
	}
	if index.Schema != Schema {
		return nil, "", fmt.Errorf("目录格式版本 %d 不受支持（面板支持 %d），请升级面板", index.Schema, Schema)
	}
	if strings.TrimSpace(index.Version) == "" || index.Bundle.Path == "" || len(index.Bundle.SHA256) != 64 {
		return nil, "", errors.New("index.json 缺少版本或压缩包信息")
	}
	if strings.Contains(index.Bundle.Path, "/") || strings.Contains(index.Bundle.Path, "..") {
		return nil, "", errors.New("index.json 中的压缩包路径不合法")
	}
	return &index, keyID, nil
}

// VerifyDetached checks a detached signature file over data and returns the
// key id that signed it.
func VerifyDetached(data, sigBytes []byte, ring Keyring) (string, error) {
	if len(ring) == 0 {
		return "", ErrNoTrustedKeys
	}
	var sig Signature
	if err := json.Unmarshal(sigBytes, &sig); err != nil {
		return "", fmt.Errorf("签名文件格式错误: %w", err)
	}
	if sig.Algorithm != Algorithm {
		return "", fmt.Errorf("不支持的签名算法 %q", sig.Algorithm)
	}
	key, ok := ring[sig.KeyID]
	if !ok {
		return "", fmt.Errorf("%w（%s）", ErrUnknownKey, sig.KeyID)
	}
	value, err := base64.StdEncoding.DecodeString(sig.Value)
	if err != nil || !ed25519.Verify(key, data, value) {
		return "", ErrBadSignature
	}
	return sig.KeyID, nil
}

// CheckBundle verifies the downloaded bundle against the signed index.
func CheckBundle(index *Index, bundle []byte) error {
	if int64(len(bundle)) != index.Bundle.Size {
		return fmt.Errorf("压缩包大小 %d 与签名记录 %d 不一致", len(bundle), index.Bundle.Size)
	}
	sum := sha256.Sum256(bundle)
	if hex.EncodeToString(sum[:]) != strings.ToLower(index.Bundle.SHA256) {
		return errors.New("压缩包 sha256 与签名记录不一致")
	}
	return nil
}
