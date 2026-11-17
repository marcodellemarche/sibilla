// Command fnprep turns a stub upload into a project the Edge Runtime serves as
// one container: a main service that routes by path, plus one function per slug.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/andybalholm/brotli"
)

const (
	magic        = "EZBR"
	modeBundled  = "bundled"
	modeAPI      = "api"
	metaFileName = "meta.json"
	bodyFileName = "body.eszip"
	filesDirName = "files"
	runFileName  = "run.json"
	mainFileName = "index.ts"
	serviceMount = "/service"
	// apiRoot is where the uploaded workdir-relative sources put the function
	// directories, so relative imports inside them keep resolving.
	apiRoot = "/service/supabase/functions"
	// bundledRoot holds one decompressed eszip per slug.
	bundledRoot = "/service/functions"
)

type uploadMeta struct {
	Slug           string   `json:"slug"`
	Mode           string   `json:"mode"`
	EntrypointPath string   `json:"entrypoint_path"`
	Files          []string `json:"files"`
}

// runSpec is what the verify script needs to start one runtime per project.
type runSpec struct {
	Mode         string   `json:"mode"`
	MountHost    string   `json:"mount_host"`
	Service      string   `json:"service"`
	FunctionsDir string   `json:"functions_dir"`
	RuntimeMode  string   `json:"runtime_mode"`
	Slugs        []string `json:"slugs"`
}

func main() {
	uploads := flag.String("uploads", "", "directory the stub wrote its uploads to")
	out := flag.String("out", "", "directory to write the prepared projects to")
	mainService := flag.String("main", "", "main service entrypoint to copy into each project")
	flag.Parse()
	if *uploads == "" || *out == "" || *mainService == "" {
		fmt.Fprintln(os.Stderr, "fnprep: -uploads, -out and -main are required")
		os.Exit(2)
	}
	if err := run(*uploads, *out, *mainService); err != nil {
		fmt.Fprintf(os.Stderr, "fnprep: %v\n", err)
		os.Exit(1)
	}
}

func run(uploadsDir, outDir, mainService string) error {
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

	byMode := map[string][]string{}
	for key := range latest {
		mode, _, _ := strings.Cut(key, "/")
		byMode[mode] = append(byMode[mode], key)
	}
	modes := make([]string, 0, len(byMode))
	for mode := range byMode {
		modes = append(modes, mode)
	}
	sort.Strings(modes)

	for _, mode := range modes {
		keys := byMode[mode]
		sort.Strings(keys)
		project := filepath.Join(outDir, mode)
		if err := os.MkdirAll(project, 0o755); err != nil {
			return err
		}
		mainBytes, err := os.ReadFile(mainService)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(project, mainFileName), mainBytes, 0o644); err != nil {
			return err
		}
		spec := runSpec{
			Mode:         mode,
			MountHost:    project,
			Service:      serviceMount,
			FunctionsDir: bundledRoot,
			RuntimeMode:  "eszip",
		}
		if mode == modeAPI {
			spec.FunctionsDir = apiRoot
			spec.RuntimeMode = "dir"
		}
		for _, key := range keys {
			dir := latest[key]
			meta, err := readMeta(dir)
			if err != nil {
				return err
			}
			switch mode {
			case modeBundled:
				err = prepareBundled(dir, project, meta)
			case modeAPI:
				err = prepareAPI(dir, project)
			default:
				err = fmt.Errorf("upload %s has unknown mode %q", dir, meta.Mode)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", dir, err)
			}
			spec.Slugs = append(spec.Slugs, meta.Slug)
			fmt.Printf("prepared %s/%s -> %s\n", mode, meta.Slug, project)
		}
		encoded, err := json.MarshalIndent(spec, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(project, runFileName), append(encoded, '\n'), 0o644); err != nil {
			return err
		}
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
	if !filepath.IsLocal(meta.Slug) {
		return meta, fmt.Errorf("slug %q is not a local name", meta.Slug)
	}
	return meta, nil
}

// prepareBundled decompresses one upload into <project>/functions/<slug>.eszip.
// The EZBR wrapper is the CLI's own: the runtime reads the eszip inside it.
func prepareBundled(uploadDir, project string, meta uploadMeta) error {
	body, err := os.ReadFile(filepath.Join(uploadDir, bodyFileName))
	if err != nil {
		return err
	}
	if len(body) < len(magic) || string(body[:len(magic)]) != magic {
		return fmt.Errorf("body does not start with %s", magic)
	}
	eszip, err := io.ReadAll(brotli.NewReader(bytes.NewReader(body[len(magic):])))
	if err != nil {
		return fmt.Errorf("brotli: %w", err)
	}
	if len(eszip) < 4 || string(eszip[:4]) != "ESZI" {
		return fmt.Errorf("decompressed body does not start with ESZI")
	}
	dir := filepath.Join(project, "functions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, meta.Slug+".eszip"), eszip, 0o644)
}

// prepareAPI copies the uploaded source tree into the project unchanged, so the
// workdir-relative names the CLI used keep their meaning and relative imports
// inside each function resolve.
func prepareAPI(uploadDir, project string) error {
	filesDir := filepath.Join(uploadDir, filesDirName)
	return filepath.WalkDir(filesDir, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(filesDir, name)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		if !filepath.IsLocal(relative) {
			return fmt.Errorf("upload file %q is not a local name", relative)
		}
		target := filepath.Join(project, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		contents, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, contents, 0o644)
	})
}
