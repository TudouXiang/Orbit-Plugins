// Package examples supplies the manifests offered by the plugin installer.
package examples

import _ "embed"

//go:embed ollama.json
var Ollama []byte
