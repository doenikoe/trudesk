package assets

import "embed"

// FS embeds compiled CSS and vendored client scripts (HTMX, Alpine.js)
// so the Go binary has zero runtime dependency on Node.js.
//
//go:embed app.css htmx.min.js alpine.min.js
var FS embed.FS
