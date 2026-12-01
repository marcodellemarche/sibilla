package main

import (
	"net/http"
	"testing"
)

// The names are real outputs of each bundler, and names people give by hand.
func TestSiteFingerprintedNames(t *testing.T) {
	fingerprinted := []string{
		// Vite: `-` and eight characters of base64url, a dash or an underscore
		// included, with or without a digit.
		"assets/index-Uesefh68.js",
		"assets/index-BDavyLSr.js",
		"assets/index-CnsyalTH.css",
		"assets/index-p7pzrY-3.js",
		"assets/appwriteClient-BIoX9_RY.js",
		"assets/HistoryScreen-D4oo4-jv.js",
		"assets/chunk-2Q5K7J3B-ijzxHo4g.js",
		"assets/Inter-SemiBold-Dk2fG8aZ.woff2",
		// Next.js static export.
		"_next/static/chunks/0-3z6yu0pe843.js",
		"_next/static/chunks/0.7ngjlqmncbr.js",
		"_next/static/css/app.css",
		// webpack: `.` and twenty hex digits, or eight.
		"static/568.1e2faa2ba0bbe59c4780.js",
		"remoteEntry.5cbb9d2323598fbda535.js",
		"static/js/main.0e0b4c5f.js",
		"static/css/main.073c9b0a.css",
		// esbuild: `-` and eight characters of base32.
		"chunk-5H4R2CZR.js",
		"chunk-H5FQS3OF.js",
		"chunk-U7P2NEEE.js",
	}
	for _, name := range fingerprinted {
		if !isFingerprinted(name) {
			t.Errorf("%s is not fingerprinted, want it to be", name)
		}
	}

	plain := []string{
		"index.html",
		"about/index.html",
		"_next/static/page.html",
		"assets/page-Uesefh68.html",
		"logo.png",
		"manifest.webmanifest",
		"sw.js",
		"robots.txt",
		"analytics.js",
		"google-analytics.js",
		"icon-settings.svg",
		"Inter-SemiBold.woff2",
		"Roboto-Regular.woff2",
		"photo-20241201.jpg",
		"logo-deadbeef.svg",
		"favicon-32x32.png",
		"android-chrome-512x512.png",
		"jquery-3.7.1.min.js",
		"assets/index-Uesefh68.js.map",
		"assets/index-Uesefh68",
		"LICENSE",
	}
	for _, name := range plain {
		if isFingerprinted(name) {
			t.Errorf("%s is fingerprinted, want it revalidated", name)
		}
	}
}

func TestSiteCachesFingerprintedFilesForAYear(t *testing.T) {
	files := map[string]string{
		"index.html":               `<script src="/assets/index-Uesefh68.js"></script>`,
		"assets/index-Uesefh68.js": "console.log(1)",
		"logo.png":                 "png",
	}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	for _, tc := range []struct {
		path, accept, want string
	}{
		{"/assets/index-Uesefh68.js", "*/*", immutableCacheControl},
		{"/", "text/html", revalidateCacheControl},
		{"/logo.png", "*/*", revalidateCacheControl},
		// The app's shell answers a navigation to a fingerprinted name it does
		// not hold, and the shell is HTML.
		{"/assets/index-Zz9Yy8Xx.js", "text/html", revalidateCacheControl},
	} {
		rec := siteAnswers(t, handler, siteRequest(testSiteRef, tc.path, tc.accept))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.path, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != tc.want {
			t.Errorf("%s: Cache-Control = %q, want %q", tc.path, got, tc.want)
		}
	}

	// A fingerprinted file keeps its ETag and its 304.
	first := siteAnswers(t, handler, siteRequest(testSiteRef, "/assets/index-Uesefh68.js", "*/*"))
	req := siteRequest(testSiteRef, "/assets/index-Uesefh68.js", "*/*")
	req.Header.Set("If-None-Match", first.Header().Get("ETag"))
	if rec := siteAnswers(t, handler, req); rec.Code != http.StatusNotModified {
		t.Errorf("status = %d, want 304", rec.Code)
	}
}
