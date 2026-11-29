// Package web holds the frontend, embedded into the binary.
package web

import "embed"

//go:embed index.html style.css js
var FS embed.FS
