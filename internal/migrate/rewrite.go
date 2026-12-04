// Package migrate rewrites path prefixes in the panel data directory when a
// deployment moves between Docker and native installs (Requirement 16.8).
//
// It is orchestrated by deploy/install.sh `migrate` through the panel binary's
// `migrate-paths` subcommand. The panel itself must be stopped: the paths are
// present in panel.db, in the Compose project files and in the instance
// metadata, and rewriting them without a transaction would leave inconsistent
// state on failure.
//
// Only host-side paths are rewritten. Container-side paths (a volume's
// `target`, `mounts[].target`) belong to the image and are never touched:
// rewriting them corrupts the deployment, e.g. vaultwarden, gitea and
// navidrome all mount their data at the container path /data, which is
// exactly the legacy host prefix that a Docker -> native migration rewrites.
package migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Rule is one prefix rewrite from -> to. Construct it with NewRule; the zero
// value is inert.
type Rule struct {
	from string
	to   string
}

// NewRule validates and builds a rewrite rule.
//
// Both prefixes must be absolute paths and neither may be an ancestor of (or
// equal to) the other. Otherwise a rewrite could produce text that matches
// from again, breaking idempotency (design: 路径改写).
func NewRule(from, to string) (Rule, error) {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	if from == "" || to == "" {
		return Rule{}, errors.New("路径前缀不能为空")
	}
	if !filepath.IsAbs(from) || !filepath.IsAbs(to) {
		return Rule{}, fmt.Errorf("路径前缀必须是绝对路径：%q -> %q", from, to)
	}
	from = filepath.Clean(from)
	to = filepath.Clean(to)
	if from == "/" || to == "/" {
		return Rule{}, errors.New("不能以根目录 / 作为路径前缀")
	}
	if isAncestor(from, to) || isAncestor(to, from) {
		return Rule{}, fmt.Errorf("源与目标前缀不能互为祖先：%q -> %q", from, to)
	}
	return Rule{from: from, to: to}, nil
}

// From returns the cleaned source prefix.
func (r Rule) From() string { return r.from }

// To returns the cleaned target prefix.
func (r Rule) To() string { return r.to }

// isAncestor reports whether a is b or one of b's ancestors.
func isAncestor(a, b string) bool {
	return b == a || strings.HasPrefix(b, a+"/")
}

// RewritePath replaces the from prefix in a path. The path matches when it
// equals from or starts with from followed by "/", so /data2 is never treated
// as a child of /data. It returns the rewritten path and whether anything
// changed.
func (r Rule) RewritePath(p string) (string, bool) {
	if r.from == "" {
		return p, false
	}
	if p == r.from {
		return r.to, true
	}
	if strings.HasPrefix(p, r.from+"/") {
		return r.to + p[len(r.from):], true
	}
	return p, false
}

// RewriteText replaces from where it appears as a path token in a single
// .env value. A match requires the preceding byte to be the start of the
// value, whitespace, a quote, '=', ':', '-' or ',' and the following byte to
// be '/', the end of the value, whitespace, a quote, ':' or ','.
//
// RewriteText is never applied to compose.yaml: there a colon separates the
// host source from the container target, so a blind text rewrite would also
// corrupt the target. Compose files are rewritten structurally with
// rewriteCompose.
func (r Rule) RewriteText(s string) (string, int) {
	if r.from == "" || s == "" {
		return s, 0
	}
	var out strings.Builder
	out.Grow(len(s))
	count := 0
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], r.from)
		if j < 0 {
			out.WriteString(s[i:])
			break
		}
		j += i
		if textBoundaryBefore(s, j) && textBoundaryAfter(s, j+len(r.from)) {
			out.WriteString(s[i:j])
			out.WriteString(r.to)
			count++
			i = j + len(r.from)
			continue
		}
		// Advance one byte so an overlapping later match is not lost.
		out.WriteString(s[i : j+1])
		i = j + 1
	}
	if count == 0 {
		return s, 0
	}
	return out.String(), count
}

func textBoundaryBefore(s string, i int) bool {
	if i == 0 {
		return true
	}
	switch s[i-1] {
	case ' ', '\t', '\n', '\r', '\f', '\v', '\'', '"', '=', ':', '-', ',':
		return true
	}
	return false
}

func textBoundaryAfter(s string, i int) bool {
	if i >= len(s) {
		return true
	}
	switch s[i] {
	case '/', ' ', '\t', '\n', '\r', '\f', '\v', '\'', '"', ':', ',':
		return true
	}
	return false
}

// rewriteEnvFile rewrites the value of every KEY=VALUE line and leaves the
// keys, comments, blank lines, quoting and line endings byte-identical. The
// project's .env carries host-side configuration such as DATA_DIR; a container
// target never appears there.
func rewriteEnvFile(raw string, rule Rule) (string, int) {
	if raw == "" || rule.from == "" {
		return raw, 0
	}
	original := raw
	var out strings.Builder
	out.Grow(len(raw))
	count := 0
	for len(raw) > 0 {
		line := raw
		hasNewline := false
		if i := strings.IndexByte(raw, '\n'); i >= 0 {
			line = raw[:i+1]
			raw = raw[i+1:]
			hasNewline = true
		} else {
			raw = ""
		}
		body := strings.TrimSuffix(line, "\n")
		eq := strings.IndexByte(body, '=')
		if eq < 0 || strings.HasPrefix(strings.TrimLeft(body, " \t"), "#") {
			out.WriteString(line)
			continue
		}
		newValue, changed := rule.RewriteText(body[eq+1:])
		out.WriteString(body[:eq+1])
		out.WriteString(newValue)
		if hasNewline {
			out.WriteByte('\n')
		}
		count += changed
	}
	if count == 0 {
		return original, 0
	}
	return out.String(), count
}

// jsonFieldPath is the slash-free path of an object member, e.g.
// ["mounts", "[]", "hostPath"]. Array elements use the "[]" segment.
type jsonFieldPath []string

// jsonFieldMatcher reports whether a string value at path is a host path that
// must be rewritten.
type jsonFieldMatcher func(path jsonFieldPath) bool

// Host-path fields per document. Container-side fields (target, containerPath,
// ...) are intentionally absent; see the package comment.
func isMountHostPath(path jsonFieldPath) bool {
	return len(path) == 3 && path[0] == "mounts" && path[1] == "[]" && path[2] == "hostPath"
}

// config.json (configSnapshot): dataRoot/storageRoot plus the host side of
// each mount. env/extraEnv hold container environment variables.
func isConfigHostPath(path jsonFieldPath) bool {
	if len(path) == 1 && (path[0] == "dataRoot" || path[0] == "storageRoot") {
		return true
	}
	return isMountHostPath(path)
}

// settings.files: {"roots":[{"path": "<host path>"}]}.
func isFilesRootPath(path jsonFieldPath) bool {
	return len(path) == 3 && path[0] == "roots" && path[1] == "[]" && path[2] == "path"
}

// rewriteJSONFields rewrites only the string values that matcher accepts,
// preserving original bytes, key order and whitespace. Object keys are never
// rewritten. A non-JSON document is returned unchanged.
func rewriteJSONFields(raw string, rule Rule, matcher jsonFieldMatcher) (string, int) {
	if raw == "" || rule.from == "" || !json.Valid([]byte(raw)) {
		return raw, 0
	}
	rewriter := &jsonRewriter{raw: raw, rule: rule, matcher: matcher}
	rewriter.out.Grow(len(raw))
	if err := rewriter.parseValue(nil); err != nil {
		return raw, 0
	}
	rewriter.out.WriteString(rewriter.raw[rewriter.pos:])
	if rewriter.count == 0 {
		return raw, 0
	}
	return rewriter.out.String(), rewriter.count
}

// rewriteDesiredJSON rewrites the mounts[].hostPath fields of an instance's
// desired_json; mounts[].target is a container path and stays unchanged.
func rewriteDesiredJSON(raw string, rule Rule) (string, int) {
	return rewriteJSONFields(raw, rule, isMountHostPath)
}

// rewriteConfigJSON rewrites config.json: dataRoot, storageRoot and
// mounts[].hostPath. Container-side fields and env values are untouched.
func rewriteConfigJSON(raw string, rule Rule) (string, int) {
	return rewriteJSONFields(raw, rule, isConfigHostPath)
}

// rewriteMetadataJSON rewrites metadata.json's mounts[].hostPath.
func rewriteMetadataJSON(raw string, rule Rule) (string, int) {
	return rewriteJSONFields(raw, rule, isMountHostPath)
}

type jsonRewriter struct {
	raw     string
	pos     int
	out     strings.Builder
	rule    Rule
	matcher jsonFieldMatcher
	count   int
}

func (r *jsonRewriter) parseValue(path jsonFieldPath) error {
	r.skipSpace()
	if r.pos >= len(r.raw) {
		return errors.New("migrate: JSON 提前结束")
	}
	switch r.raw[r.pos] {
	case '{':
		return r.parseObject(path)
	case '[':
		return r.parseArray(path)
	case '"':
		value, literal, err := r.scanString()
		if err != nil {
			return err
		}
		if r.matcher(path) {
			if rewritten, ok := r.rule.RewritePath(value); ok {
				encoded, err := json.Marshal(rewritten)
				if err != nil {
					return err
				}
				r.out.Write(encoded)
				r.count++
				return nil
			}
		}
		r.out.WriteString(literal)
		return nil
	default:
		r.copyLiteral()
		return nil
	}
}

func (r *jsonRewriter) parseObject(path jsonFieldPath) error {
	r.copyByte() // {
	r.skipSpace()
	if r.pos < len(r.raw) && r.raw[r.pos] == '}' {
		r.copyByte()
		return nil
	}
	for {
		r.skipSpace()
		if r.pos >= len(r.raw) || r.raw[r.pos] != '"' {
			return errors.New("migrate: JSON 对象缺少键")
		}
		key, literal, err := r.scanString()
		if err != nil {
			return err
		}
		r.out.WriteString(literal)
		r.skipSpace()
		if r.pos >= len(r.raw) || r.raw[r.pos] != ':' {
			return errors.New("migrate: JSON 对象缺少冒号")
		}
		r.copyByte()
		if err := r.parseValue(appendJSONPath(path, key)); err != nil {
			return err
		}
		r.skipSpace()
		if r.pos >= len(r.raw) {
			return errors.New("migrate: JSON 对象提前结束")
		}
		switch r.raw[r.pos] {
		case ',':
			r.copyByte()
		case '}':
			r.copyByte()
			return nil
		default:
			return errors.New("migrate: JSON 对象缺少分隔符")
		}
	}
}

func (r *jsonRewriter) parseArray(path jsonFieldPath) error {
	r.copyByte() // [
	r.skipSpace()
	if r.pos < len(r.raw) && r.raw[r.pos] == ']' {
		r.copyByte()
		return nil
	}
	for {
		if err := r.parseValue(appendJSONPath(path, "[]")); err != nil {
			return err
		}
		r.skipSpace()
		if r.pos >= len(r.raw) {
			return errors.New("migrate: JSON 数组提前结束")
		}
		switch r.raw[r.pos] {
		case ',':
			r.copyByte()
		case ']':
			r.copyByte()
			return nil
		default:
			return errors.New("migrate: JSON 数组缺少分隔符")
		}
	}
}

// scanString reads the string literal at r.pos, returns its decoded value and
// advances past it. The literal bytes (including quotes) are returned verbatim.
func (r *jsonRewriter) scanString() (string, string, error) {
	start := r.pos
	i := r.pos + 1
	for i < len(r.raw) {
		switch r.raw[i] {
		case '\\':
			i += 2
		case '"':
			i++
			literal := r.raw[start:i]
			var value string
			if err := json.Unmarshal([]byte(literal), &value); err != nil {
				return "", "", err
			}
			r.pos = i
			return value, literal, nil
		default:
			i++
		}
	}
	return "", "", errors.New("migrate: JSON 字符串未闭合")
}

func (r *jsonRewriter) copyLiteral() {
	for r.pos < len(r.raw) {
		switch r.raw[r.pos] {
		case ',', '}', ']', ' ', '\t', '\n', '\r':
			return
		}
		r.copyByte()
	}
}

func (r *jsonRewriter) copyByte() {
	r.out.WriteByte(r.raw[r.pos])
	r.pos++
}

func (r *jsonRewriter) skipSpace() {
	for r.pos < len(r.raw) {
		switch r.raw[r.pos] {
		case ' ', '\t', '\n', '\r':
			r.out.WriteByte(r.raw[r.pos])
			r.pos++
		default:
			return
		}
	}
}

func appendJSONPath(path jsonFieldPath, element string) jsonFieldPath {
	out := make(jsonFieldPath, len(path)+1)
	copy(out, path)
	out[len(path)] = element
	return out
}

// barePathSettings are settings whose value is a host path rather than a JSON
// document. Only these keys, and settings.files, may hold host paths; every
// other settings value is left alone.
var barePathSettings = map[string]bool{
	"data_root":          true,
	"data_root_mounted":  true,
	"backup_dir":         true,
	"backup_dir_mounted": true,
	"storage_root":       true,
}

// rewriteSettingValue rewrites one settings table value by key. A bare path
// key is rewritten directly; settings.files has its roots[].path fields
// rewritten. Other settings keys are not path-bearing and stay unchanged.
func rewriteSettingValue(key, raw string, rule Rule) (string, int) {
	if barePathSettings[key] {
		if rewritten, ok := rule.RewritePath(strings.TrimSpace(raw)); ok {
			return rewritten, 1
		}
		return raw, 0
	}
	if key == "settings.files" {
		return rewriteJSONFields(raw, rule, isFilesRootPath)
	}
	return raw, 0
}

// textEdit replaces raw[start:end] with text.
type textEdit struct {
	start int
	end   int
	text  string
}

// rewriteCompose rewrites only host-side paths in a Compose document:
//
//   - short volume syntax `src:dst[:mode]` — only `src` (a single-field entry
//     is an anonymous volume mounted at a container path and is left alone);
//   - long volume syntax `source:` — only `source`, never `target`;
//   - `env_file` entries (string or list) — host paths.
//
// Volume targets are container paths and are never rewritten. The document is
// parsed with yaml.v3 to find each scalar's byte position and only those value
// spans are replaced, so comments, key order, indentation and quoting stay
// byte-identical.
func rewriteCompose(raw string, rule Rule) (string, int) {
	if strings.TrimSpace(raw) == "" || rule.from == "" {
		return raw, 0
	}
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &root); err != nil {
		return raw, 0
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return raw, 0
	}
	document := root.Content[0]
	services := yamlMappingValue(document, "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return raw, 0
	}
	var edits []textEdit
	add := func(node *yaml.Node, rewrite func(string) (string, bool)) {
		value, ok := rewrite(node.Value)
		if !ok {
			return
		}
		start, end, ok := yamlScalarSpan(raw, node)
		if !ok {
			return
		}
		edits = append(edits, textEdit{start: start, end: end, text: encodeYAMLScalar(value, node.Style)})
	}
	pathRewrite := func(value string) (string, bool) {
		return rule.RewritePath(value)
	}
	for i := 0; i+1 < len(services.Content); i += 2 {
		service := services.Content[i+1]
		if service.Kind != yaml.MappingNode {
			continue
		}
		if volumes := yamlMappingValue(service, "volumes"); volumes != nil && volumes.Kind == yaml.SequenceNode {
			for _, item := range volumes.Content {
				switch item.Kind {
				case yaml.ScalarNode:
					// Short syntax: rewrite the source before the first ':'.
					// Without a ':' the value is a container path for an
					// anonymous volume, not a host path.
					colon := strings.IndexByte(item.Value, ':')
					if colon <= 0 {
						continue
					}
					add(item, func(_ string) (string, bool) {
						source, ok := rule.RewritePath(item.Value[:colon])
						if !ok {
							return "", false
						}
						return source + item.Value[colon:], true
					})
				case yaml.MappingNode:
					// Long syntax: rewrite source, never target.
					if source := yamlMappingValue(item, "source"); source != nil && source.Kind == yaml.ScalarNode {
						add(source, pathRewrite)
					}
				}
			}
		}
		rewriteEnvFileEntries(yamlMappingValue(service, "env_file"), pathRewrite, add)
	}
	if len(edits) == 0 {
		return raw, 0
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	out := raw
	for _, edit := range edits {
		out = out[:edit.start] + edit.text + out[edit.end:]
	}
	return out, len(edits)
}

func rewriteEnvFileEntries(node *yaml.Node, rewrite func(string) (string, bool), add func(*yaml.Node, func(string) (string, bool))) {
	if node == nil {
		return
	}
	switch node.Kind {
	case yaml.ScalarNode:
		add(node, rewrite)
	case yaml.MappingNode:
		if path := yamlMappingValue(node, "path"); path != nil && path.Kind == yaml.ScalarNode {
			add(path, rewrite)
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			rewriteEnvFileEntries(item, rewrite, add)
		}
	}
}

func yamlMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

// yamlScalarSpan returns the byte range of a scalar's raw token in raw. It
// uses the node's 1-based line/column (byte-based in yaml.v3). Block scalars
// are not rewritten.
func yamlScalarSpan(raw string, node *yaml.Node) (int, int, bool) {
	start := yamlOffset(raw, node.Line, node.Column)
	if start < 0 || start >= len(raw) {
		return 0, 0, false
	}
	switch node.Style {
	case yaml.DoubleQuotedStyle:
		for i := start + 1; i < len(raw); i++ {
			switch raw[i] {
			case '\\':
				i++
			case '"':
				return start, i + 1, true
			}
		}
		return 0, 0, false
	case yaml.SingleQuotedStyle:
		for i := start + 1; i < len(raw); i++ {
			if raw[i] != '\'' {
				continue
			}
			if i+1 < len(raw) && raw[i+1] == '\'' {
				i++
				continue
			}
			return start, i + 1, true
		}
		return 0, 0, false
	case yaml.LiteralStyle, yaml.FoldedStyle:
		return 0, 0, false
	default:
		end := start
		for end < len(raw) && raw[end] != '\n' {
			if raw[end] == '#' && end > start && (raw[end-1] == ' ' || raw[end-1] == '\t') {
				break
			}
			end++
		}
		for end > start && (raw[end-1] == ' ' || raw[end-1] == '\t' || raw[end-1] == '\r') {
			end--
		}
		return start, end, end > start
	}
}

// yamlOffset converts a 1-based line/column pair (yaml.v3 counts bytes) into a
// byte offset in raw. It returns -1 when the position is out of range.
func yamlOffset(raw string, line, column int) int {
	if line < 1 || column < 1 {
		return -1
	}
	offset := 0
	for l := 1; l < line; l++ {
		next := strings.IndexByte(raw[offset:], '\n')
		if next < 0 {
			return -1
		}
		offset += next + 1
	}
	offset += column - 1
	if offset > len(raw) {
		return -1
	}
	return offset
}

func encodeYAMLScalar(value string, style yaml.Style) string {
	switch style {
	case yaml.DoubleQuotedStyle:
		return strconv.Quote(value)
	case yaml.SingleQuotedStyle:
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	default:
		return value
	}
}
