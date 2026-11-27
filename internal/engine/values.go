package engine

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"text/template"

	"sigs.k8s.io/yaml"
)

//go:embed values-project.yaml.tmpl
var valuesTemplate string

// AuthSettings are the auth URL settings a project's owner sets: where a
// sign-in lands by default, and which other origins may finish it.
type AuthSettings struct {
	SiteURL      string
	URIAllowList string
}

// valuesData is what the values template substitutes.
type valuesData struct {
	PublicURL      string
	TLSSecretName  string
	Host           string
	StudioHost     string
	SiteHost       string
	IngressClass   string
	TLSIssuer      string
	IngressTLS     string
	SMTPAdminEmail string
	SMTPHost       string
	SMTPPort       int
	SMTPSender     string
	// SMTPUser is empty when the platform sends mail with no credentials, and
	// the values are then what they were before there were any.
	SMTPUser       string
	SMTPSecretName string
	// SMTPCA says the mail server's certificate is signed by the authority in
	// SMTPCASecretName rather than by a public one.
	SMTPCA           bool
	SMTPCASecretName string
	// The two auth URL settings, rendered as YAML strings.
	SiteURL      string
	URIAllowList string
	// The Edge Runtime's parts: the image of the runtime itself, the main
	// service's ConfigMap, the image the sync sidecar runs (the API's own) and
	// where the sidecar reaches the platform API from inside the cluster.
	EdgeRuntimeImage       string
	FunctionsMainConfigMap string
	APIImage               string
	APIURL                 string
	// Backups turns on the archive settings and the backup sidecar, which
	// reads the Secrets named here.
	Backups             bool
	BackupImage         string
	BackupSecretName    string
	ArchiveCommand      string
	JWTSecretName       string
	KeysSecretName      string
	AuthSecretName      string
	FunctionSecretsName string
}

// values renders the chart values for a project and parses them into what the
// Helm SDK takes.
func (e *Engine) values(ref string, auth AuthSettings) (map[string]any, error) {
	if err := ValidateRef(ref); err != nil {
		return nil, err
	}

	tmpl, err := template.New("values-project").Option("missingkey=error").
		Funcs(template.FuncMap{"yamlString": yamlString}).Parse(valuesTemplate)
	if err != nil {
		return nil, fmt.Errorf("engine: parse the values template: %w", err)
	}

	data := valuesData{
		PublicURL:              e.PublicURL(ref),
		SiteURL:                auth.SiteURL,
		URIAllowList:           auth.URIAllowList,
		EdgeRuntimeImage:       e.versions.EdgeRuntimeImage,
		FunctionsMainConfigMap: FunctionsMainConfigMapName,
		APIImage:               e.config.APIImage,
		APIURL:                 e.config.APIURL,
		TLSSecretName:          e.TLSSecretName(ref),
		Host:                   e.Host(ref),
		StudioHost:             e.StudioHost(ref),
		SiteHost:               e.SiteHost(ref),
		IngressClass:           e.config.IngressClass,
		TLSIssuer:              e.config.TLSIssuer,
		IngressTLS:             e.IngressTLSSecretName(ref),
		SMTPAdminEmail:         e.SMTPFrom(),
		SMTPHost:               e.config.SMTPHost,
		SMTPPort:               e.config.SMTPPort,
		SMTPSender:             e.config.SMTPSender,
		SMTPUser:               e.config.SMTPUser,
		SMTPSecretName:         SMTPSecretName,
		SMTPCA:                 e.config.SMTPCAPEM != "",
		Backups:                e.BackupsOn(),
		BackupImage:            e.config.BackupImage,
		BackupSecretName:       BackupSecretName,
		JWTSecretName:          e.keySecretName(ref),
		KeysSecretName:         e.fullname(ref) + "-keys",
		AuthSecretName:         e.authSecretName(ref),
		FunctionSecretsName:    SecretsName,
	}
	if data.Backups {
		command, err := yamlString(ArchiveCommand)
		if err != nil {
			return nil, err
		}
		data.ArchiveCommand = command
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

// yamlString renders a value as one YAML double-quoted scalar, so a quote, a
// newline or a template's own braces in it cannot change the document around
// it. A JSON string is one: the escapes it uses are YAML's.
func yamlString(value string) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
