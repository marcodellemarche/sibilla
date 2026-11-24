// Package deploy holds the pinned versions of everything we install, read from
// versions.env, the only place a version is written.
package deploy

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
)

//go:embed versions.env
var versionsFile string

// Versions is the parsed content of versions.env.
type Versions struct {
	K3DVersion              string
	K3SImage                string
	K3SVersion              string
	K3SSHA256AMD64          string
	K3SSHA256ARM64          string
	HelmVersion             string
	HelmTarballSHA256AMD64  string
	HelmSHA256AMD64         string
	HelmTarballSHA256ARM64  string
	HelmSHA256ARM64         string
	OperatorChart           string
	OperatorChartSHA256     string
	ProjectChart            string
	ChartVersion            string
	ProjectChartSHA256      string
	CertManagerChartVersion string
	CertManagerChartSHA256  string
	MailpitImage            string
	PlatformPostgresImage   string
	ProjectPostgresVersion  string
	// StudioImage is the stock Studio a project serves; the API's frame
	// stylesheet reads its markup.
	StudioImage string
	// SibillaAPIBuildImage is the Go image both binaries build on;
	// SibillaConsoleNodeImage is the Node the console's application builds on,
	// in that image's own stage.
	SibillaAPIBuildImage    string
	SibillaAPIRuntimeImage  string
	SibillaConsoleNodeImage string
	CliShadowPostgresImage  string
	EdgeRuntimeImage        string
	CliBundlerImage         string
	McpServerVersion        string
	SupabaseCliVersion      string
	SupabaseCliSHA256       map[string]string
	InotifyWanted           int
	PreloadImages           []string
	UbuntuImageURL          string
	UbuntuImageSHA256       string
	QemuNixpkgs             string
	QemuVersion             string
}

// required lists the keys Load refuses to go without, so a missing pin is an
// error at startup instead of an empty value on a server.
var required = []string{
	"K3D_VERSION",
	"K3S_IMAGE",
	"K3S_VERSION",
	"K3S_SHA256_AMD64",
	"K3S_SHA256_ARM64",
	"HELM_VERSION",
	"HELM_TARBALL_SHA256_AMD64",
	"HELM_SHA256_AMD64",
	"HELM_TARBALL_SHA256_ARM64",
	"HELM_SHA256_ARM64",
	"OPERATOR_CHART",
	"OPERATOR_CHART_SHA256",
	"PROJECT_CHART",
	"CHART_VERSION",
	"PROJECT_CHART_SHA256",
	"CERT_MANAGER_CHART_VERSION",
	"CERT_MANAGER_CHART_SHA256",
	"MAILPIT_IMAGE",
	"PLATFORM_POSTGRES_IMAGE",
	"PROJECT_POSTGRES_VERSION",
	"STUDIO",
	"SIBILLA_API_BUILD_IMAGE",
	"SIBILLA_API_RUNTIME_IMAGE",
	"SIBILLA_CONSOLE_NODE_IMAGE",
	"CLI_SHADOW_POSTGRES_IMAGE",
	"EDGE_RUNTIME_IMAGE",
	"CLI_BUNDLER_IMAGE",
	"MCP_SERVER_VERSION",
	"SUPABASE_CLI_VERSION",
	"SUPABASE_CLI_SHA256_LINUX_AMD64",
	"SUPABASE_CLI_SHA256_LINUX_ARM64",
	"SUPABASE_CLI_SHA256_DARWIN_AMD64",
	"SUPABASE_CLI_SHA256_DARWIN_ARM64",
	"INOTIFY_WANTED",
	"PRELOAD_IMAGES",
	"UBUNTU_IMAGE_URL",
	"UBUNTU_IMAGE_SHA256",
	"QEMU_NIXPKGS",
	"QEMU_VERSION",
}

// Load parses the embedded versions.env. A key in required that the file does
// not set is an error naming it.
func Load() (Versions, error) {
	values, err := parse(versionsFile)
	if err != nil {
		return Versions{}, fmt.Errorf("deploy: parse versions.env: %w", err)
	}

	var missing []string
	for _, key := range required {
		if strings.TrimSpace(values[key]) == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return Versions{}, fmt.Errorf("deploy: versions.env does not set %s", strings.Join(missing, ", "))
	}

	wanted, err := strconv.Atoi(strings.TrimSpace(values["INOTIFY_WANTED"]))
	if err != nil {
		return Versions{}, fmt.Errorf("deploy: versions.env: INOTIFY_WANTED is not a number: %w", err)
	}

	return Versions{
		K3DVersion:              values["K3D_VERSION"],
		K3SImage:                values["K3S_IMAGE"],
		K3SVersion:              values["K3S_VERSION"],
		K3SSHA256AMD64:          strings.ToLower(values["K3S_SHA256_AMD64"]),
		K3SSHA256ARM64:          strings.ToLower(values["K3S_SHA256_ARM64"]),
		HelmVersion:             values["HELM_VERSION"],
		HelmTarballSHA256AMD64:  strings.ToLower(values["HELM_TARBALL_SHA256_AMD64"]),
		HelmSHA256AMD64:         strings.ToLower(values["HELM_SHA256_AMD64"]),
		HelmTarballSHA256ARM64:  strings.ToLower(values["HELM_TARBALL_SHA256_ARM64"]),
		HelmSHA256ARM64:         strings.ToLower(values["HELM_SHA256_ARM64"]),
		OperatorChart:           values["OPERATOR_CHART"],
		OperatorChartSHA256:     strings.ToLower(values["OPERATOR_CHART_SHA256"]),
		ProjectChart:            values["PROJECT_CHART"],
		ChartVersion:            values["CHART_VERSION"],
		ProjectChartSHA256:      strings.ToLower(values["PROJECT_CHART_SHA256"]),
		CertManagerChartVersion: values["CERT_MANAGER_CHART_VERSION"],
		CertManagerChartSHA256:  strings.ToLower(values["CERT_MANAGER_CHART_SHA256"]),
		MailpitImage:            values["MAILPIT_IMAGE"],
		PlatformPostgresImage:   values["PLATFORM_POSTGRES_IMAGE"],
		ProjectPostgresVersion:  values["PROJECT_POSTGRES_VERSION"],
		SibillaAPIBuildImage:    values["SIBILLA_API_BUILD_IMAGE"],
		SibillaAPIRuntimeImage:  values["SIBILLA_API_RUNTIME_IMAGE"],
		SibillaConsoleNodeImage: values["SIBILLA_CONSOLE_NODE_IMAGE"],
		CliShadowPostgresImage:  values["CLI_SHADOW_POSTGRES_IMAGE"],
		StudioImage:             values["STUDIO"],
		EdgeRuntimeImage:        values["EDGE_RUNTIME_IMAGE"],
		CliBundlerImage:         values["CLI_BUNDLER_IMAGE"],
		McpServerVersion:        values["MCP_SERVER_VERSION"],
		SupabaseCliVersion:      values["SUPABASE_CLI_VERSION"],
		SupabaseCliSHA256: map[string]string{
			"linux/amd64":  strings.ToLower(values["SUPABASE_CLI_SHA256_LINUX_AMD64"]),
			"linux/arm64":  strings.ToLower(values["SUPABASE_CLI_SHA256_LINUX_ARM64"]),
			"darwin/amd64": strings.ToLower(values["SUPABASE_CLI_SHA256_DARWIN_AMD64"]),
			"darwin/arm64": strings.ToLower(values["SUPABASE_CLI_SHA256_DARWIN_ARM64"]),
		},
		InotifyWanted:     wanted,
		PreloadImages:     strings.Fields(values["PRELOAD_IMAGES"]),
		UbuntuImageURL:    values["UBUNTU_IMAGE_URL"],
		UbuntuImageSHA256: strings.ToLower(values["UBUNTU_IMAGE_SHA256"]),
		QemuNixpkgs:       values["QEMU_NIXPKGS"],
		QemuVersion:       values["QEMU_VERSION"],
	}, nil
}

// parse reads the shell assignments in the file: KEY=value lines, a value that
// opens a quote and does not close it on the same line continues until it does,
// and the surrounding quotes are dropped.
func parse(contents string) (map[string]string, error) {
	values := make(map[string]string)
	lines := strings.Split(contents, "\n")

	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			return nil, fmt.Errorf("line %d is not KEY=value: %q", i+1, line)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)

		if strings.HasPrefix(value, `"`) && !strings.HasSuffix(value, `"`) || value == `"` {
			for {
				i++
				if i >= len(lines) {
					return nil, fmt.Errorf("%s opens a quote it never closes", key)
				}
				value += "\n" + lines[i]
				if strings.HasSuffix(strings.TrimSpace(lines[i]), `"`) {
					break
				}
			}
		}
		values[key] = strings.Trim(value, `"`)
	}
	return values, nil
}
