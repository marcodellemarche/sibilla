package main

import (
	"path"
	"regexp"
	"strings"
)

const (
	revalidateCacheControl = "public, max-age=0, must-revalidate"
	immutableCacheControl  = "public, max-age=31536000, immutable"
)

var (
	// hexHashSuffix is webpack's `[name].[contenthash]` and the like: eight or
	// more hex digits after a dot or a dash.
	hexHashSuffix = regexp.MustCompile(`^.+[.-]([0-9a-f]{8,})$`)
	// bundlerHashSuffix is Vite's and esbuild's `[name]-[hash]`: eight
	// characters of base64url or base32 after a dash. The hash can hold a dash
	// itself.
	bundlerHashSuffix = regexp.MustCompile(`^.+-([A-Za-z0-9_-]{8})$`)
	digit             = regexp.MustCompile(`[0-9]`)
	hexLetter         = regexp.MustCompile(`[a-f]`)
	letter            = regexp.MustCompile(`[A-Za-z]`)
	twoCapitals       = regexp.MustCompile(`[A-Z]{2}`)
)

// siteCacheControl keeps a fingerprinted file for a year: its name never answers
// other content. The HTML that names it is revalidated, so a rollback still shows.
func siteCacheControl(name string) string {
	if isFingerprinted(name) {
		return immutableCacheControl
	}
	return revalidateCacheControl
}

// isFingerprinted says whether a path is under `_next/static/` or ends with a
// hash right before its extension. HTML never is: a rollback has to change it.
func isFingerprinted(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	if ext == "" || ext == ".html" || ext == ".htm" {
		return false
	}
	if strings.HasPrefix(name, "_next/static/") {
		return true
	}
	stem := strings.TrimSuffix(path.Base(name), path.Ext(name))
	if match := hexHashSuffix.FindStringSubmatch(stem); match != nil {
		hash := match[1]
		if digit.MatchString(hash) && hexLetter.MatchString(hash) {
			return true
		}
	}
	// A hash almost always mixes letters and digits or has two capitals in a row;
	// `Inter-SemiBold`, `icon-settings` and `photo-20241201` have neither.
	if match := bundlerHashSuffix.FindStringSubmatch(stem); match != nil {
		hash := match[1]
		return (digit.MatchString(hash) && letter.MatchString(hash)) || twoCapitals.MatchString(hash)
	}
	return false
}
