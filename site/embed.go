// Package site embeds the static frontend.
package site

import "embed"

//go:embed *.html *.js *.css *.png *.svg sample
var Files embed.FS
