// Package design carries the design system's files, so a program serves them
// from the repository instead of keeping a copy that drifts.
package design

import _ "embed"

// TokensCSS is tokens.css: every color, size and radius of the product.
//
//go:embed tokens.css
var TokensCSS []byte

// MarkSVG is mark.svg, Monte Sibilla's ridge, the one shape of the product.
//
//go:embed mark.svg
var MarkSVG []byte
