package main

import (
	"net/http"
	"os"
	"path/filepath"
)

// The CLI binaries the platform serves, by the exact name the route answers.
// They are files of the console's image (SIBILLA_CLI_DIR): the API's image is
// also the sites server and a sidecar in every project's pod, this one runs once.
var cliFiles = map[string]string{
	"SHA256SUMS":           "text/plain; charset=utf-8",
	"sibilla-linux-amd64":  "application/octet-stream",
	"sibilla-linux-arm64":  "application/octet-stream",
	"sibilla-darwin-amd64": "application/octet-stream",
	"sibilla-darwin-arm64": "application/octet-stream",
}

// handleCLI serves one of those files, without a session and without a token: a
// runner that deploys a site has neither, and a binary is not a secret.
func (s *server) handleCLI(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	contentType, known := cliFiles[name]
	if !known {
		http.NotFound(w, r)
		return
	}
	if s.cliDir == "" {
		http.Error(w, "this console carries no CLI binaries: set SIBILLA_CLI_DIR to the cli/ folder of a bundle",
			http.StatusServiceUnavailable)
		return
	}
	file, err := os.Open(filepath.Join(s.cliDir, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	// A console upgrade replaces the files behind these names, so a stored copy
	// is worth having only once it has been revalidated.
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, info.ModTime(), file)
}
