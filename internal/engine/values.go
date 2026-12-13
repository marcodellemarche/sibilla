package engine

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"text/template"
	"time"

	"sigs.k8s.io/yaml"
)

//go:embed values-project.yaml.tmpl
var valuesTemplate string

// AuthSettings are the auth settings a project's owner sets: where a sign-in
// lands by default, which other origins may finish it, and the project's mail.
type AuthSettings struct {
	SiteURL      string
	URIAllowList string
	// ProjectName is what the platform's default mail is in the name of; with
	// none, GoTrue's own built-in mail is sent.
	ProjectName string
	Mail        MailSettings
}

// MailSettings is a project's own auth mail. An empty sender, or a mail missing
// from the maps, is the platform's default.
type MailSettings struct {
	SenderEmail string
	SenderName  string
	// Subjects maps a mail (magic_link, confirmation, ...) to its subject, and
	// TemplateDigests to the SHA-256 of its HTML, which names the URL GoTrue
	// fetches it from.
	Subjects        map[string]string
	TemplateDigests map[string]string
}

// MailTemplatePath is where the platform's internal listener serves one of a
// project's mail templates. The digest is part of it so a new template is a
// new URL, and a URL nobody was handed cannot be guessed.
func MailTemplatePath(ref, kind, digest string) string {
	return "/mail-templates/" + ref + "/" + kind + "/" + digest
}

// envVar is one variable of a container's environment.
type envVar struct {
	Name  string
	Value string
}

// mailEnv is the GoTrue environment of a project's subjects and templates:
// its own where it set one, the platform's default for the project otherwise,
// sorted by name so the same settings render the same values.
func (e *Engine) mailEnv(ref, projectName string, mail MailSettings) ([]envVar, error) {
	subjects := map[string]string{}
	digests := map[string]string{}
	if projectName != "" {
		for _, kind := range MailKinds {
			subject, html, err := DefaultMail(kind, projectName)
			if err != nil {
				return nil, err
			}
			subjects[kind] = subject
			// Without an internal URL there is nowhere to serve the default
			// from, and GoTrue sends its own body under the default subject.
			if e.config.InternalURL != "" {
				digests[kind] = MailTemplateDigest(html)
			}
		}
	}
	for kind, subject := range mail.Subjects {
		if subject != "" {
			subjects[kind] = subject
		}
	}
	for kind, digest := range mail.TemplateDigests {
		if digest == "" {
			continue
		}
		if e.config.InternalURL == "" {
			return nil, fmt.Errorf("engine: %s has a %s template and the platform has no internal URL to serve it from", ref, kind)
		}
		digests[kind] = digest
	}

	var env []envVar
	for kind, subject := range subjects {
		env = append(env, envVar{"GOTRUE_MAILER_SUBJECTS_" + strings.ToUpper(kind), subject})
	}
	for kind, digest := range digests {
		env = append(env, envVar{"GOTRUE_MAILER_TEMPLATES_" + strings.ToUpper(kind),
			e.config.InternalURL + MailTemplatePath(ref, kind, digest)})
	}
	sort.Slice(env, func(i, j int) bool { return env[i].Name < env[j].Name })
	return env, nil
}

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
	// MailEnv is the project's subjects and template URLs.
	MailEnv []envVar
	// MailLinkSeconds is MailLinkLifetime in GoTrue's unit.
	MailLinkSeconds int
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
	// BackendGeneration says which of the project's backends this is, and so
	// which archive its sidecar writes to.
	BackendGeneration int
	// StorageTenant is the name Storage files a project's objects under: the
	// operator names its bucket and its tenant after the Project resource.
	StorageTenant string
}

// values renders the chart values for a project's backend of that generation
// and parses them into what the Helm SDK takes.
func (e *Engine) values(ref string, generation int, auth AuthSettings) (map[string]any, error) {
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
		BackendGeneration:      generation,
		StorageTenant:          e.fullname(ref),
	}
	if auth.Mail.SenderEmail != "" {
		data.SMTPAdminEmail = auth.Mail.SenderEmail
	}
	if auth.ProjectName != "" {
		data.SMTPSender = DefaultSenderName(auth.ProjectName)
	}
	if auth.Mail.SenderName != "" {
		data.SMTPSender = auth.Mail.SenderName
	}
	data.MailLinkSeconds = int(MailLinkLifetime / time.Second)
	mailEnv, err := e.mailEnv(ref, auth.ProjectName, auth.Mail)
	if err != nil {
		return nil, err
	}
	data.MailEnv = mailEnv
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
