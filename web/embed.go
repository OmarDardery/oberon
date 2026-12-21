// Package web holds the phone remote and the home screen page, embedded in
// the binary. Plain HTML, CSS and JS, no build step.
package web

import "embed"

// FS holds remote/ and tv/.
//
//go:embed remote tv
var FS embed.FS
