// Package catalogfs embeds the built-in application catalog shipped inside the
// panel binary. The directory also holds non-Go files (index.yaml, apps/) and
// the catalog bundler only packs index.yaml and apps/**, so this file never
// ends up in a published bundle.
package catalogfs

import "embed"

//go:embed index.yaml all:apps
var FS embed.FS
