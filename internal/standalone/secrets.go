package standalone

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
)

// GenerateSecrets ensures every secret env variable declared by app has a
// value. Values already supplied in provided are preserved verbatim; missing
// ones are generated with crypto/rand and returned separately in generated so
// the CLI can present newly created credentials once to the user.
func GenerateSecrets(app *catalog.App, provided map[string]string) (all map[string]string, generated map[string]string, err error) {
	all = map[string]string{}
	generated = map[string]string{}
	if app == nil {
		return all, generated, nil
	}
	names := make([]string, 0, len(app.Env))
	for name := range app.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		spec := app.Env[name]
		if !spec.Secret {
			continue
		}
		if existing := strings.TrimSpace(provided[name]); existing != "" {
			all[name] = provided[name]
			continue
		}
		var value string
		switch spec.Generator {
		case "", "password":
			value, err = randomString("abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789", 20)
		case "hex":
			value, err = randomHex(24)
		case "uuid":
			value, err = randomUUID()
		case "username":
			value, err = randomString("abcdefghijklmnopqrstuvwxyz0123456789", 10)
		default:
			err = fmt.Errorf("不支持的密钥生成器 %q", spec.Generator)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("生成密钥 %s 失败: %w", name, err)
		}
		all[name] = value
		generated[name] = value
	}
	return all, generated, nil
}

func randomString(alphabet string, length int) (string, error) {
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for i := range buf {
		out[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(out), nil
}

func randomHex(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func randomUUID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}
