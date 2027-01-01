package vlatop

import "embed"

// WebAssets embeds both the lightweight OS-like desktop UI and the /admin panel into the single Go binary.
//
//go:embed web
var WebAssets embed.FS
