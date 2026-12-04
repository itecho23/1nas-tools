package catalog

import "errors"

// ErrInvalidApp wraps every validation failure of a generated custom Docker
// application. Custom apps are never stored in the catalog: the builder turns
// the store form or a Compose document into a deployable package that the
// deployment pipeline renders exactly like a built-in app.
var ErrInvalidApp = errors.New("catalog: 自定义应用校验失败")

// File names used inside a generated custom package (kept for the deployment
// pre-flight render and for the instance metadata directory).
const (
	composeFileName = "compose.yaml.tmpl"
	iconFileName    = "icon.svg"
)
