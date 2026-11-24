package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"text/template"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// smtpConfig is devConfig with credentials, the way the install sets them.
func smtpConfig() Config {
	config := devConfig()
	config.SMTPUser = "resend"
	config.SMTPPassword = "re_pässword with a \" and a $ and a \\"
	config.SMTPFrom = "Sibilla <noreply@example.test>"
	return config
}

// authEnv turns auth.config into a map of name to the whole entry, so a test
// can say whether a value or a secretKeyRef carries it.
func authEnv(t *testing.T, values map[string]any) map[string]map[string]any {
	t.Helper()
	list, ok := lookup(t, values, "auth.config").([]any)
	if !ok {
		t.Fatal("auth.config is not a list")
	}
	entries := make(map[string]map[string]any, len(list))
	for _, entry := range list {
		item, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("auth.config entry is %T, not an object", entry)
		}
		name, _ := item["name"].(string)
		entries[name] = item
	}
	return entries
}

func TestValuesWithoutCredentialsAreWhatTheyWere(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	values, err := testEngine(t, devConfig()).values(ref, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	entries := authEnv(t, values)
	for _, name := range []string{"GOTRUE_SMTP_USER", "GOTRUE_SMTP_PASS"} {
		if _, ok := entries[name]; ok {
			t.Errorf("%s is in the values with no credentials: %v", name, entries[name])
		}
	}
	// And nothing else: no auth pod overlay, no authority mounted.
	if _, ok := values["auth"].(map[string]any)["pod"]; ok {
		t.Error("the auth pod is overlaid with no credentials")
	}
}

func TestValuesCarryTheCredentialsAsASecretReference(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	values, err := testEngine(t, smtpConfig()).values(ref, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	entries := authEnv(t, values)

	for name, key := range map[string]string{"GOTRUE_SMTP_USER": "user", "GOTRUE_SMTP_PASS": "password"} {
		entry, ok := entries[name]
		if !ok {
			t.Fatalf("%s is not in the values", name)
		}
		if _, ok := entry["value"]; ok {
			t.Errorf("%s is a plain value: %v", name, entry["value"])
		}
		source, ok := entry["valueFrom"].(map[string]any)
		if !ok {
			t.Fatalf("%s has no valueFrom: %v", name, entry)
		}
		ref, ok := source["secretKeyRef"].(map[string]any)
		if !ok {
			t.Fatalf("%s does not read a Secret: %v", name, source)
		}
		if ref["name"] != SMTPSecretName || ref["key"] != key {
			t.Errorf("%s reads %v, want %s/%s", name, ref, SMTPSecretName, key)
		}
	}

	// The password is nowhere in the rendered values: not in a value, not in
	// the sender, not in the authority.
	rendered := renderForTest(t, smtpConfig(), ref)
	if strings.Contains(rendered, "re_pässword") || strings.Contains(rendered, "with a") {
		t.Errorf("the password is in the rendered values:\n%s", rendered)
	}
}

// An odd character in the user or the password is the reason the values quote
// what they carry: a quote, a newline, a brace or a YAML tag must not change
// the document, and the sender address is a value like any other.
func TestValuesSurviveOddCredentialsAndSender(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	hostile := []struct{ user, password, from string }{
		{`resend"quoted`, `pass"word`, `"quoted"@example.test`},
		{"resend\ninjected: true", "pass\nword", "a\nb@example.test"},
		{"{{ .PublicURL }}", "{{- if .TLSIssuer}}x{{- end}}", "{{ .SMTPHost }}@example.test"},
		{"!!python/object:os.system", "!!python/object:os.system", "!!python/object:os.system@example.test"},
		{"user\twith\ttabs", "pass\tword", "tab\t@example.test"},
		{`back\slash`, `back\slash`, `back\slash@example.test`},
	}
	for _, test := range hostile {
		t.Run(test.user, func(t *testing.T) {
			config := devConfig()
			config.SMTPUser = test.user
			config.SMTPPassword = test.password
			config.SMTPFrom = test.from
			engine := testEngine(t, config)

			values, err := engine.values(ref, testAuthSettings(ref))
			if err != nil {
				t.Fatalf("values: %v", err)
			}
			entries := authEnv(t, values)
			if _, ok := entries["GOTRUE_SMTP_USER"]; !ok {
				t.Fatalf("the user is not in the values at all: %v", entries)
			}
			if got := authConfig(t, values)["GOTRUE_SMTP_ADMIN_EMAIL"]; got != test.from {
				t.Errorf("GOTRUE_SMTP_ADMIN_EMAIL = %q, want %q", got, test.from)
			}
			if _, ok := values["injected"]; ok {
				t.Errorf("a credential added a top-level key: %#v", values["injected"])
			}
			if got := lookup(t, values, "project.publicUrl"); got != engine.PublicURL(ref) {
				t.Errorf("project.publicUrl = %v: a credential changed another value", got)
			}
		})
	}
}

// renderForTest renders the values template itself, so a test can look for a
// string the parsed values would have hidden.
func renderForTest(t *testing.T, config Config, ref string) string {
	t.Helper()
	data := valuesData{
		PublicURL:      "https://" + ref + ".sibilla.localhost",
		Host:           ref + ".sibilla.localhost",
		StudioHost:     ref + ".studio.sibilla.localhost",
		SiteHost:       ref + ".site.sibilla.localhost",
		IngressClass:   "traefik",
		SMTPAdminEmail: config.SMTPFrom,
		SMTPHost:       config.SMTPHost,
		SMTPPort:       config.SMTPPort,
		SMTPSender:     config.SMTPSender,
		SMTPUser:       config.SMTPUser,
		SMTPSecretName: SMTPSecretName,
		APIURL:         config.APIURL,
		APIImage:       config.APIImage,
	}
	tmpl, err := template.New("values-project").Option("missingkey=error").
		Funcs(template.FuncMap{"yamlString": yamlString}).Parse(valuesTemplate)
	if err != nil {
		t.Fatalf("parse the template: %v", err)
	}
	var rendered bytes.Buffer
	if err := tmpl.Execute(&rendered, data); err != nil {
		t.Fatalf("render the template: %v", err)
	}
	return rendered.String()
}

// describe prints a parsed value the way a search for a secret would see it.
func describe(value any) string {
	switch typed := value.(type) {
	case map[string]any:
		var builder strings.Builder
		for key, item := range typed {
			builder.WriteString(key + "=" + describe(item) + " ")
		}
		return builder.String()
	case []any:
		var parts []string
		for _, item := range typed {
			parts = append(parts, describe(item))
		}
		return strings.Join(parts, " ")
	case string:
		return typed
	default:
		return fmt.Sprint(value)
	}
}

// The authority of a mail server no public one signs is mounted into the auth
// container alone, and the values say where it is.
func TestValuesMountTheMailAuthorityOnlyInTheAuthContainer(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	config := smtpConfig()
	config.SMTPCAPEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	values, err := testEngine(t, config).values(ref, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}

	pod, ok := lookup(t, values, "auth.pod").(map[string]any)
	if !ok {
		t.Fatal("auth.pod is not there with an authority")
	}
	spec, _ := pod["spec"].(map[string]any)
	volumes, _ := spec["volumes"].([]any)
	if len(volumes) != 1 {
		t.Fatalf("auth.pod has %d volumes, want the authority alone: %v", len(volumes), volumes)
	}
	volume, _ := volumes[0].(map[string]any)
	secret, _ := volume["secret"].(map[string]any)
	if secret["secretName"] != SMTPSecretName {
		t.Errorf("the authority comes from %v, want %s", secret["secretName"], SMTPSecretName)
	}

	containers, _ := spec["containers"].([]any)
	if len(containers) != 1 {
		t.Fatalf("auth.pod has %d containers, want one", len(containers))
	}
	container, _ := containers[0].(map[string]any)
	if container["name"] != "auth" {
		t.Errorf("the authority is mounted into %v, want auth", container["name"])
	}
	env, _ := container["env"].([]any)
	found := false
	for _, item := range env {
		entry, _ := item.(map[string]any)
		if entry["name"] != "SSL_CERT_DIR" {
			continue
		}
		found = true
		// The system's roots stay: only the authority is added.
		if value, _ := entry["value"].(string); !strings.Contains(value, "/etc/ssl/certs") {
			t.Errorf("SSL_CERT_DIR = %q, want the system's directories too", value)
		}
	}
	if !found {
		t.Errorf("SSL_CERT_DIR is not set: %v", env)
	}

	// Nothing of it reaches the functions: they are the tenant's own code.
	rendered := describe(values["edgeRuntime"])
	if strings.Contains(rendered, SMTPSecretName) || strings.Contains(rendered, "sibilla-smtp") {
		t.Errorf("the functions see the mail Secret:\n%s", rendered)
	}
}

func TestEnsureSMTPWritesTheCredentialsAndSaysWhetherItChanged(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	engine := testEngine(t, smtpConfig())
	engine.clientset = fake.NewClientset()

	changed, err := engine.EnsureSMTP(context.Background(), ref)
	if err != nil {
		t.Fatalf("EnsureSMTP: %v", err)
	}
	if !changed {
		t.Error("the first write said nothing changed")
	}

	secret, err := engine.clientset.CoreV1().Secrets(ref).Get(context.Background(), SMTPSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Secret: %v", err)
	}
	if got := string(secret.Data["user"]); got != engine.config.SMTPUser {
		t.Errorf("user = %q, want %q", got, engine.config.SMTPUser)
	}
	if got := string(secret.Data["password"]); got != engine.config.SMTPPassword {
		t.Errorf("password = %q, want the one configured", got)
	}
	if secret.Labels[ProjectNamespaceLabel] != "true" {
		t.Errorf("the Secret is not labeled as a project's: %v", secret.Labels)
	}

	// A second pass with the same settings writes nothing.
	changed, err = engine.EnsureSMTP(context.Background(), ref)
	if err != nil {
		t.Fatalf("EnsureSMTP again: %v", err)
	}
	if changed {
		t.Error("the second write said something changed")
	}
}

// A rotated password replaces the one in the Secret: a project's auth reads it
// once, at start, so it has to be there before that restart.
func TestEnsureSMTPReplacesARotatedPassword(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	engine := testEngine(t, smtpConfig())
	engine.clientset = fake.NewClientset()

	if _, err := engine.EnsureSMTP(context.Background(), ref); err != nil {
		t.Fatalf("EnsureSMTP: %v", err)
	}

	engine.config.SMTPPassword = "rotated"
	changed, err := engine.EnsureSMTP(context.Background(), ref)
	if err != nil {
		t.Fatalf("EnsureSMTP after the rotation: %v", err)
	}
	if !changed {
		t.Error("a rotated password said nothing changed")
	}
	secret, err := engine.clientset.CoreV1().Secrets(ref).Get(context.Background(), SMTPSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Secret: %v", err)
	}
	if got := string(secret.Data["password"]); got != "rotated" {
		t.Errorf("password = %q, want the rotated one", got)
	}
}

// A platform with no credentials writes no Secret, so a project's values stay
// what they were and nothing of the mail settings is in its namespace.
func TestEnsureSMTPWritesNothingWithoutCredentials(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	engine := testEngine(t, devConfig())
	engine.clientset = fake.NewClientset()

	changed, err := engine.EnsureSMTP(context.Background(), ref)
	if err != nil {
		t.Fatalf("EnsureSMTP: %v", err)
	}
	if changed {
		t.Error("EnsureSMTP said it wrote something with no credentials")
	}
	list, err := engine.clientset.CoreV1().Secrets(ref).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list the Secrets: %v", err)
	}
	if len(list.Items) != 0 {
		t.Errorf("the namespace holds %d Secrets, want none", len(list.Items))
	}
}

// The authority is a key of the same Secret, and dropping it drops it there: a
// certificate outside the platform's data would stay trusted.
func TestEnsureSMTPDropsAnAuthorityItNoLongerSets(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	config := smtpConfig()
	config.SMTPCAPEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	engine := testEngine(t, config)
	engine.clientset = fake.NewClientset()

	if _, err := engine.EnsureSMTP(context.Background(), ref); err != nil {
		t.Fatalf("EnsureSMTP: %v", err)
	}
	secret, err := engine.clientset.CoreV1().Secrets(ref).Get(context.Background(), SMTPSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Secret: %v", err)
	}
	if _, ok := secret.Data[SMTPCAKey]; !ok {
		t.Fatal("the authority is not in the Secret")
	}

	engine.config.SMTPCAPEM = ""
	if _, err := engine.EnsureSMTP(context.Background(), ref); err != nil {
		t.Fatalf("EnsureSMTP without the authority: %v", err)
	}
	secret, err = engine.clientset.CoreV1().Secrets(ref).Get(context.Background(), SMTPSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Secret again: %v", err)
	}
	if _, ok := secret.Data[SMTPCAKey]; ok {
		t.Errorf("the authority is still in the Secret: %v", secret.Data)
	}
}

func TestNewRefusesHalfACredential(t *testing.T) {
	for _, config := range []Config{
		{SMTPUser: "resend"},
		{SMTPPassword: "secret"},
	} {
		config.ProjectDomain = "example.test"
		config.PublicURLScheme = "https"
		config.IngressClass = "traefik"
		if _, err := New(config); err == nil {
			t.Errorf("New accepted %+v", config)
		}
	}
}

func TestSMTPFromFallsBackToTheAdminAddress(t *testing.T) {
	config := devConfig()
	if got := testEngine(t, config).SMTPFrom(); got != "admin@sibilla.localhost" {
		t.Errorf("SMTPFrom = %q, want admin@sibilla.localhost", got)
	}
	config.SMTPFrom = "noreply@example.test"
	if got := testEngine(t, config).SMTPFrom(); got != "noreply@example.test" {
		t.Errorf("SMTPFrom = %q, want the one configured", got)
	}
}

// The Secret is the platform's, so a key somebody else added goes with the next
// write instead of keeping an old certificate trusted.
func TestWriteSMTPSecretReplacesTheWholeData(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	engine := testEngine(t, smtpConfig())
	engine.clientset = fake.NewClientset()

	if _, err := engine.EnsureSMTP(context.Background(), ref); err != nil {
		t.Fatalf("EnsureSMTP: %v", err)
	}
	secret, err := engine.clientset.CoreV1().Secrets(ref).Get(context.Background(), SMTPSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Secret: %v", err)
	}
	secret.Data["foreign"] = []byte("value")
	if _, err := engine.clientset.CoreV1().Secrets(ref).Update(context.Background(), secret, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("write the foreign key: %v", err)
	}

	changed, err := engine.EnsureSMTP(context.Background(), ref)
	if err != nil {
		t.Fatalf("EnsureSMTP: %v", err)
	}
	if !changed {
		t.Error("a Secret with a foreign key said nothing changed")
	}
	secret, err = engine.clientset.CoreV1().Secrets(ref).Get(context.Background(), SMTPSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Secret again: %v", err)
	}
	if _, ok := secret.Data["foreign"]; ok {
		t.Errorf("the foreign key is still there: %v", secret.Data)
	}
}

// The engine's own Secret is what the values point at, so the two cannot drift.
func TestTheValuesPointAtTheSecretsTheEngineWrites(t *testing.T) {
	if SMTPSecretName != "sibilla-smtp" {
		t.Errorf("SMTPSecretName = %q: the API mounts sibilla-smtp", SMTPSecretName)
	}
	// A Secret with no data at all is not what the engine writes.
	if sameSecretData(map[string][]byte{}, map[string][]byte{"user": []byte("u")}) {
		t.Error("an empty Secret looked like the one the engine writes")
	}
	if !sameSecretData(
		map[string][]byte{"user": []byte("u"), "password": []byte("p")},
		map[string][]byte{"user": []byte("u"), "password": []byte("p")}) {
		t.Error("the same data did not look the same")
	}
}

// The Secret is a project's own, and no other pod reads it: the functions and
// their sync sidecar are the pods that run tenant code.
func TestNoPodThatRunsTenantCodeReadsTheMailSecret(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	config := smtpConfig()
	config.SMTPCAPEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	values, err := testEngine(t, config).values(ref, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	runtime, ok := values["edgeRuntime"].(map[string]any)
	if !ok {
		t.Fatal("edgeRuntime is not in the values")
	}
	if strings.Contains(describe(runtime), SMTPSecretName) {
		t.Errorf("the Edge Runtime's pod reads %s:\n%s", SMTPSecretName, describe(runtime))
	}

	// And the auth container is the only one that names it.
	authPod := describe(lookup(t, values, "auth.pod"))
	if strings.Count(authPod, SMTPSecretName) == 0 {
		t.Errorf("the auth pod does not read %s:\n%s", SMTPSecretName, authPod)
	}
}

// The Secret the engine writes is a plain Secret, not one of a kind Kubernetes
// keeps out of an env dump: what protects it is that no other pod reads it.
func TestTheMailSecretHoldsOnlyWhatItSays(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	engine := testEngine(t, smtpConfig())
	engine.clientset = fake.NewClientset()
	if _, err := engine.EnsureSMTP(context.Background(), ref); err != nil {
		t.Fatalf("EnsureSMTP: %v", err)
	}
	secret, err := engine.clientset.CoreV1().Secrets(ref).Get(context.Background(), SMTPSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Secret: %v", err)
	}
	var keys []string
	for key := range secret.Data {
		keys = append(keys, key)
	}
	if len(keys) != 2 {
		t.Errorf("the Secret holds %v, want a user and a password", keys)
	}
	if secret.Type != corev1.SecretTypeOpaque && secret.Type != "" {
		t.Errorf("the Secret is of type %q", secret.Type)
	}
}

// A project's auth reads the Secret at start, so it has to be there before the
// release that rolls the auth pod: Create stops on the Secret, before Helm.
func TestCreateStopsWhenTheMailSecretCannotBeWritten(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	engine := testEngine(t, smtpConfig())
	client := fake.NewClientset()
	// Only the mail Secret is refused: the TLS one Create writes first goes in.
	client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.CreateAction).GetObject().(*corev1.Secret).Name != SMTPSecretName {
			return false, nil, nil
		}
		return true, nil, errors.New("the API server refused it")
	})
	engine.clientset = client

	err := engine.Create(context.Background(), ref, CreateParams{SyncToken: "sbsync_test_token_000000000000000000000"})
	if err == nil {
		t.Fatal("Create went on with no mail credentials")
	}
	if !strings.Contains(err.Error(), "mail credentials") {
		t.Errorf("Create failed with %v, want the mail credentials", err)
	}
}
