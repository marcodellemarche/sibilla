package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"sibilla/internal/backup"
	"sibilla/internal/clientaddr"
)

// Config is everything the API takes from its environment.
type Config struct {
	DatabaseURL     string
	ListenAddr      string
	ProjectDomain   string
	PublicURLScheme string
	PublicURLPort   int
	IngressClass    string
	// TLSIssuer is the cert-manager ClusterIssuer each project's certificate
	// comes from; empty when the ingress's default certificate covers them.
	TLSIssuer  string
	SMTPHost   string
	SMTPPort   int
	SMTPSender string
	// SMTPFrom is the sender address, admin@<ProjectDomain> when empty. The
	// credentials come from the Secret sibilla-smtp, mounted read-only.
	SMTPFrom     string
	SMTPUser     string
	SMTPPassword string
	SMTPCAPEM    string
	// SMTPCredentialsDir is where that Secret is mounted. Empty means the
	// platform sends mail with no credentials, as before there were any.
	SMTPCredentialsDir string
	// SMTPGeneration is the value the install drew when it wrote the
	// credentials: it moves when they change and never carries them.
	SMTPGeneration string
	// The account the engine acts as inside the cluster; each project
	// namespace gets a RoleBinding for it.
	ServiceAccountName      string
	ServiceAccountNamespace string
	// APIImage is the image the functions-sync sidecar runs, which is this
	// process's own; APIURL is where a project pod reaches this API from
	// inside the cluster.
	APIImage string
	APIURL   string
	// InternalURL is the internal listener at the same host as APIURL, empty
	// when APIURL is.
	InternalURL string
	// BackupImage is the sidecar's image; BackupSettings the files of the
	// sibilla-backup Secret, mounted at SIBILLA_BACKUP_DIR, none when off.
	BackupImage    string
	BackupSettings map[string][]byte
	// MaxAppMemoryMiB is the most memory one app may ask for, max_app_memory
	// of the install.
	MaxAppMemoryMiB int
	// SignInLimits are the sign-in limits; only the attempts per address are a
	// setting, which the local environment loosens for the end-to-end suite.
	SignInLimits signInLimits
	// TrustedProxies are the peers a client's address is read through.
	TrustedProxies clientaddr.Trusted
}

// FromEnv reads the environment, with the same names the deployment sets. An
// empty required variable is an error naming it.
func FromEnv() (Config, error) {
	var config Config
	var missing []string

	config.DatabaseURL = strings.TrimSpace(os.Getenv("SIBILLA_DATABASE_URL"))
	config.ListenAddr = strings.TrimSpace(os.Getenv("SIBILLA_LISTEN_ADDR"))
	config.ProjectDomain = strings.TrimSpace(os.Getenv("SIBILLA_PROJECT_DOMAIN"))
	config.PublicURLScheme = strings.TrimSpace(os.Getenv("SIBILLA_PUBLIC_URL_SCHEME"))
	config.IngressClass = strings.TrimSpace(os.Getenv("SIBILLA_INGRESS_CLASS"))
	config.TLSIssuer = strings.TrimSpace(os.Getenv("SIBILLA_TLS_ISSUER"))
	config.ServiceAccountName = strings.TrimSpace(os.Getenv("SIBILLA_SERVICE_ACCOUNT_NAME"))
	config.ServiceAccountNamespace = strings.TrimSpace(os.Getenv("SIBILLA_SERVICE_ACCOUNT_NAMESPACE"))
	config.APIImage = strings.TrimSpace(os.Getenv("SIBILLA_API_IMAGE"))
	config.APIURL = strings.TrimSpace(os.Getenv("SIBILLA_API_URL"))
	internalURL, err := internalURLOf(config.APIURL)
	if err != nil {
		return Config{}, err
	}
	config.InternalURL = internalURL

	for name, value := range map[string]string{
		"SIBILLA_DATABASE_URL":      config.DatabaseURL,
		"SIBILLA_LISTEN_ADDR":       config.ListenAddr,
		"SIBILLA_PROJECT_DOMAIN":    config.ProjectDomain,
		"SIBILLA_PUBLIC_URL_SCHEME": config.PublicURLScheme,
		"SIBILLA_INGRESS_CLASS":     config.IngressClass,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("SIBILLA_DATABASE_URL, SIBILLA_LISTEN_ADDR and the engine's settings come from the environment; missing: %s",
			strings.Join(missing, ", "))
	}

	if config.PublicURLPort, err = optionalPort("SIBILLA_PUBLIC_URL_PORT"); err != nil {
		return Config{}, err
	}
	if config.SignInLimits, err = signInLimitsFromEnv(); err != nil {
		return Config{}, err
	}
	if config.TrustedProxies, err = trustedProxiesFromEnv(); err != nil {
		return Config{}, err
	}
	if config.ListenAddr == "" {
		config.ListenAddr = "0.0.0.0:8080"
	}
	if config.SMTPHost, config.SMTPPort, config.SMTPSender, config.SMTPFrom, err = mailSettingsFromEnv(); err != nil {
		return Config{}, err
	}
	credentials, err := readSMTPCredentials(strings.TrimSpace(os.Getenv("SIBILLA_SMTP_CREDENTIALS_DIR")))
	if err != nil {
		return Config{}, err
	}
	config.SMTPUser, config.SMTPPassword = credentials.User, credentials.Password
	config.SMTPCAPEM, config.SMTPGeneration = credentials.CAPEM, credentials.Generation
	config.BackupImage = strings.TrimSpace(os.Getenv("SIBILLA_BACKUP_IMAGE"))
	if config.BackupSettings, err = readBackupSettings(strings.TrimSpace(os.Getenv("SIBILLA_BACKUP_DIR"))); err != nil {
		return Config{}, err
	}
	if len(config.BackupSettings) > 0 && config.BackupImage == "" {
		return Config{}, fmt.Errorf("backups are configured and SIBILLA_BACKUP_IMAGE is empty")
	}
	if config.MaxAppMemoryMiB, err = maxAppMemoryFromEnv(); err != nil {
		return Config{}, err
	}
	return config, nil
}

// trustedProxiesFromEnv is the pod network and the proxies the install names in
// SIBILLA_TRUSTED_PROXIES. The sites server reads the same variable.
func trustedProxiesFromEnv() (clientaddr.Trusted, error) {
	trusted, err := clientaddr.WithProxies(os.Getenv("SIBILLA_TRUSTED_PROXIES"))
	if err != nil {
		return nil, fmt.Errorf("SIBILLA_TRUSTED_PROXIES: %w", err)
	}
	return trusted, nil
}

// defaultMaxAppMemoryMiB is max_app_memory when the install sets none.
const defaultMaxAppMemoryMiB = 2048

func maxAppMemoryFromEnv() (int, error) {
	raw := strings.TrimSpace(os.Getenv("SIBILLA_MAX_APP_MEMORY"))
	if raw == "" {
		return defaultMaxAppMemoryMiB, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minAppMemoryMiB {
		return 0, fmt.Errorf("SIBILLA_MAX_APP_MEMORY must be a number of MiB, at least %d, not %q", minAppMemoryMiB, raw)
	}
	return value, nil
}

// readBackupSettings reads the mounted backup Secret, the same files the engine
// copies into each project. An empty or missing directory means backups are off.
func readBackupSettings(dir string) (map[string][]byte, error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the backup settings in %s: %w", dir, err)
	}
	settings := map[string][]byte{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "..") || entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read the backup settings in %s: %w", dir, err)
		}
		settings[entry.Name()] = data
	}
	if len(settings) == 0 {
		return nil, nil
	}
	if _, err := backup.ReadSettings(dir, backup.FilePublicKey); err != nil {
		return nil, err
	}
	return settings, nil
}

// mailSettingsFromEnv is the part of the configuration mail needs alone, which
// is what admin test-mail reads: it sends a message and touches nothing else.
func mailSettingsFromEnv() (host string, port int, sender, from string, err error) {
	var missing []string
	host = strings.TrimSpace(os.Getenv("SIBILLA_SMTP_HOST"))
	sender = strings.TrimSpace(os.Getenv("SIBILLA_SMTP_SENDER"))
	from = strings.TrimSpace(os.Getenv("SIBILLA_SMTP_FROM"))
	for name, value := range map[string]string{
		"SIBILLA_SMTP_HOST":   host,
		"SIBILLA_SMTP_SENDER": sender,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return "", 0, "", "", fmt.Errorf("the mail settings come from the environment; missing: %s",
			strings.Join(missing, ", "))
	}
	port, err = requiredPort("SIBILLA_SMTP_PORT")
	return host, port, sender, from, err
}

func optionalPort(name string) (int, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return 0, nil
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("%s must be a port number, not %q", name, value)
	}
	return port, nil
}

// signInLimitsFromEnv reads SIBILLA_SIGN_IN_ATTEMPTS_PER_MINUTE over the
// defaults.
func signInLimitsFromEnv() (signInLimits, error) {
	limits := defaultSignInLimits
	value := strings.TrimSpace(os.Getenv("SIBILLA_SIGN_IN_ATTEMPTS_PER_MINUTE"))
	if value == "" {
		return limits, nil
	}
	attempts, err := strconv.Atoi(value)
	if err != nil || attempts < 1 {
		return signInLimits{}, fmt.Errorf("SIBILLA_SIGN_IN_ATTEMPTS_PER_MINUTE must be a positive number, not %q", value)
	}
	limits.attemptsPerMinute = attempts
	return limits, nil
}

func requiredPort(name string) (int, error) {
	port, err := optionalPort(name)
	if err != nil {
		return 0, err
	}
	if port == 0 {
		return 0, fmt.Errorf("%s must be a port number", name)
	}
	return port, nil
}

// internalURLOf is the internal listener at the host of the API's in-cluster
// URL, empty when there is none.
func internalURLOf(apiURL string) (string, error) {
	if apiURL == "" {
		return "", nil
	}
	internal, err := url.Parse(apiURL)
	if err != nil || internal.Hostname() == "" {
		return "", fmt.Errorf("SIBILLA_API_URL must be a URL with a host, not %q", apiURL)
	}
	internal.Host = net.JoinHostPort(internal.Hostname(), strconv.Itoa(internalPort))
	internal.Path = ""
	return internal.String(), nil
}
