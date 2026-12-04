package api

import "github.com/itecho23/1nas-tools/internal/catalog"

// Instance source values reused from the catalog constants so the JSON
// contract stays single-sourced.
const (
	catalogSourceBuiltin  = catalog.SourceBuiltin
	catalogSourceCustom   = catalog.SourceCustom
	catalogSourceExternal = "external"
)
