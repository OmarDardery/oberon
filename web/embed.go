// Package web holds the phone remote, the home screen and the installer, embedded in
// the binary. Plain HTML, CSS and JS, no build step.
package web

import "embed"

// FS holds remote/, tv/, installer/ and the fonts/ they share.
//
//go:embed remote tv installer fonts
var FS embed.FS
