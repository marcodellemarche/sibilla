package engine

import (
	"bytes"
	_ "embed"
	"fmt"
	"text/template"

	"sigs.k8s.io/yaml"
)

//go:embed values-project.yaml.tmpl
var valuesTemplate string

// valuesData is what the values template substitutes.
type valuesData struct {
	PublicURL      string
	TLSSecretName  string
	Host           string
	StudioHost     string
	IngressClass   string
	TLSIssuer      string
	IngressTLS     string
	SMTPAdminEmail string
	SMTPHost       string
	SMTPPort       int
	SMTPSender     string
	// The Edge Runtime's parts: the image of the runtime itself, the main
	// service's ConfigMap, the image the sync sidecar runs (the API's own) and
	// where the sidecar reaches the platform API from inside the cluster.
	EdgeRuntimeImage       string
	FunctionsMainConfigMap string
	APIImage               string
	APIURL                 string
}

// values renders the chart values for a project and parses them into what the
// Helm SDK takes.
func (e *Engine) values(ref string) (map[string]any, error) {
	if err := ValidateRef(ref); err != nil {
		return nil, err
	}

	tmpl, err := template.New("values-project").Option("missingkey=error").Parse(valuesTemplate)
	if err != nil {
		return nil, fmt.Errorf("engine: parse the values template: %w", err)
	}

	data := valuesData{
		PublicURL:              e.PublicURL(ref),
		EdgeRuntimeImage:       e.versions.EdgeRuntimeImage,
		FunctionsMainConfigMap: FunctionsMainConfigMapName,
		APIImage:               e.config.APIImage,
		APIURL:                 e.config.APIURL,
		TLSSecretName:          e.TLSSecretName(ref),
		Host:                   e.Host(ref),
		StudioHost:             e.StudioHost(ref),
		IngressClass:           e.config.IngressClass,
		TLSIssuer:              e.config.TLSIssuer,
		IngressTLS:             e.IngressTLSSecretName(ref),
		SMTPAdminEmail:         "admin@" + e.config.ProjectDomain,
		SMTPHost:               e.config.SMTPHost,
		SMTPPort:               e.config.SMTPPort,
		SMTPSender:             e.config.SMTPSender,
	}
	var rendered bytes.Buffer
	if err := tmpl.Execute(&rendered, data); err != nil {
		return nil, fmt.Errorf("engine: render the values for %s: %w", ref, err)
	}

	var values map[string]any
	if err := yaml.Unmarshal(rendered.Bytes(), &values); err != nil {
		return nil, fmt.Errorf("engine: parse the values for %s: %w", ref, err)
	}
	return values, nil
}
