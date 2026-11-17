// Command fnprep turns a stub upload into a service the Edge Runtime serves.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/andybalholm/brotli"
)

const (
	magic         = "EZBR"
	modeBundled   = "bundled"
	modeAPI       = "api"
	metaFileName  = "meta.json"
	bodyFileName  = "body.eszip"
	filesDirName  = "files"
	runFileName   = "run.json"
	serviceMount  = "/service"
	entrypointURL = "file://"
)

type uploadMeta struct {
	Slug           string   `json:"slug"`
	Mode           string   `json:"mode"`
	EntrypointPath string   `json:"entrypoint_path"`
	Files          []string `json:"files"`
}

// runSpec is what the verify script needs to start the runtime for one
// function: the host directory to mount, where it lands in the container, and
// the entrypoint module.
type runSpec struct {
	Slug       string `json:"slug"`
	Mode       string `json:"mode"`
	MountHost  string `json:"mount_host"`
	Service    string `json:"service"`
	Entrypoint string `json:"entrypoint"`
}

func main() {
	uploads := flag.String("uploads", "", "directory the stub wrote its uploads to")
	out := flag.String("out", "", "directory to write the prepared services to")
	flag.Parse()
	if *uploads == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "fnprep: -uploads and -out are required")
		os.Exit(2)
	}
	if err := run(*uploads, *out); err != nil {
		fmt.Fprintf(os.Stderr, "fnprep: %v\n", err)
		os.Exit(1)
	}
}

func run(uploadsDir, outDir string) error {
	entries, err := os.ReadDir(uploadsDir)
	if err != nil {
		return err
	}
	// The last upload wins: a redeploy of the same slug replaces the earlier
	// one, and the directory names carry a zero-padded sequence number.
	latest := map[string]string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(uploadsDir, entry.Name())
		meta, err := readMeta(dir)
		if err != nil {
			return err
		}
		latest[meta.Mode+"/"+meta.Slug] = dir
	}
	keys := make([]string, 0, len(latest))
	for key := range latest {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		dir := latest[key]
		meta, err := readMeta(dir)
		if err != nil {
			return err
		}
		target := filepath.Join(outDir, meta.Mode, meta.Slug)
		if err := os.MkdirAll(target, 0o755); err != nil {
			return err
		}
		var spec runSpec
		switch meta.Mode {
		case modeBundled:
			spec, err = prepareBundled(dir, target, meta)
		case modeAPI:
			spec, err = prepareAPI(dir, target, meta)
		default:
			err = fmt.Errorf("upload %s has unknown mode %q", dir, meta.Mode)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
		encoded, err := json.MarshalIndent(spec, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(target, runFileName), append(encoded, '\n'), 0o644); err != nil {
			return err
		}
		fmt.Printf("prepared %s/%s -> %s\n", meta.Mode, meta.Slug, target)
	}
	return nil
}

func readMeta(dir string) (uploadMeta, error) {
	var meta uploadMeta
	contents, err := os.ReadFile(filepath.Join(dir, metaFileName))
	if err != nil {
		return meta, err
	}
	if err := json.Unmarshal(contents, &meta); err != nil {
		return meta, err
	}
	if meta.Slug == "" || meta.Mode == "" {
		return meta, errors.New("meta.json is missing slug or mode")
	}
	return meta, nil
}

// prepareBundled writes the decompressed eszip plus a spec naming the module
// inside it, which is the recorded entrypoint after `supabase/functions/`.
func prepareBundled(uploadDir, target string, meta uploadMeta) (runSpec, error) {
	body, err := os.ReadFile(filepath.Join(uploadDir, bodyFileName))
	if err != nil {
		return runSpec{}, err
	}
	if len(body) < len(magic) || string(body[:len(magic)]) != magic {
		return runSpec{}, fmt.Errorf("body does not start with %s", magic)
	}
	eszip, err := io.ReadAll(brotli.NewReader(bytes.NewReader(body[len(magic):])))
	if err != nil {
		return runSpec{}, fmt.Errorf("brotli: %w", err)
	}
	if len(eszip) < 4 || string(eszip[:4]) != "ESZI" {
		return runSpec{}, fmt.Errorf("decompressed body does not start with ESZI")
	}
	servicePath := filepath.Join(target, "output.eszip")
	if err := os.WriteFile(servicePath, eszip, 0o644); err != nil {
		return runSpec{}, err
	}
	module := moduleName(meta.EntrypointPath)
	return runSpec{
		Slug:       meta.Slug,
		Mode:       meta.Mode,
		MountHost:  target,
		Service:    path.Join(serviceMount, "output.eszip"),
		Entrypoint: entrypointURL + path.Join(serviceMount, module),
	}, nil
}

// moduleName reduces a recorded entrypoint to the eszip module name, e.g.
// `file:///w/supabase/functions/hello/index.ts` to `hello/index.ts`.
func moduleName(entrypointPath string) string {
	trimmed := strings.TrimPrefix(entrypointPath, "file://")
	if i := strings.Index(trimmed, "/supabase/functions/"); i >= 0 {
		return trimmed[i+len("/supabase/functions/"):]
	}
	return path.Base(trimmed)
}

// prepareAPI keeps the uploaded source tree and points the runtime at the
// entrypoint the CLI recorded, anchored the same way the upload was.
func prepareAPI(uploadDir, target string, meta uploadMeta) (runSpec, error) {
	filesDir := filepath.Join(uploadDir, filesDirName)
	if _, err := os.Stat(filesDir); err != nil {
		return runSpec{}, err
	}
	entrypoint := meta.EntrypointPath
	if entrypoint == "" {
		return runSpec{}, errors.New("meta.json has no entrypoint_path")
	}
	anchor := strings.Index(entrypoint, "/supabase/functions/")
	relative := entrypoint
	if anchor >= 0 {
		relative = entrypoint[anchor+1:]
	}
	if _, err := os.Stat(filepath.Join(filesDir, filepath.FromSlash(relative))); err != nil {
		return runSpec{}, fmt.Errorf("entrypoint %s is not in the upload: %w", relative, err)
	}
	return runSpec{
		Slug:       meta.Slug,
		Mode:       meta.Mode,
		MountHost:  filesDir,
		Service:    serviceMount,
		Entrypoint: entrypointURL + path.Join(serviceMount, relative),
	}, nil
}
