// Command sibilla-api is the platform API server, with an admin subcommand.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/term"

	"sibilla/deploy"
	"sibilla/internal/engine"
	"sibilla/internal/password"
	"sibilla/internal/store"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)

	// The subcommands come before the flags flag package would want to see,
	// so they are read from os.Args and each one parses its own flags.
	if len(os.Args) > 2 && os.Args[1] == "admin" && os.Args[2] == "bootstrap" {
		adminBootstrap(os.Args[3:])
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "admin" && os.Args[2] == "test-mail" {
		adminTestMail(os.Args[3:])
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "admin" && os.Args[2] == "restore" {
		adminRestore(os.Args[3:])
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "admin" && os.Args[2] == "backup-key" {
		adminBackupKey(os.Args[3:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "functions-sync" {
		runFunctionsSync(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "serve-sites" {
		runServeSites(os.Args[2:])
		return
	}

	config, err := FromEnv()
	if err != nil {
		log.Fatalf("%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, config.DatabaseURL)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer s.Close()

	versions, err := deploy.Load()
	if err != nil {
		log.Fatalf("%v", err)
	}
	eng, err := engine.New(engineConfig(config))
	if err != nil {
		log.Fatalf("%v", err)
	}

	platformURL := publicURL{
		Scheme: config.PublicURLScheme,
		Domain: config.ProjectDomain,
		Port:   config.PublicURLPort,
	}
	if err := recordGenerations(ctx, s, config, eng); err != nil {
		log.Fatalf("%v", err)
	}
	reconciler := newReconciler(storeBackend{s}, eng, log.Default())
	markMissingStacks(ctx, storeBackend{s}, eng, log.Default(), reconciler.createDeadline, time.Now())
	go reconciler.run(ctx)

	platform, handler := newAPIWithURL(storeBackend{s}, eng, versions, platformURL, log.Default())
	platform.signInLimiter = newSignInLimiter(config.SignInLimits)
	platform.maxAppMemoryMiB = config.MaxAppMemoryMiB
	platform.trustedProxies = config.TrustedProxies
	server := &http.Server{
		Addr:              config.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	internal := &http.Server{
		Addr:              fmt.Sprintf("0.0.0.0:%d", internalPort),
		Handler:           newInternalHandler(storeBackend{s}, log.Default()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := internal.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("the internal listener: %v", err)
		}
	}()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = internal.Shutdown(shutdownCtx)
		_ = server.Shutdown(shutdownCtx)
	}()

	log.Printf("listening on %s", config.ListenAddr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("%v", err)
	}
}

// adminBootstrap creates the first user and organization if they do not exist
// and issues a token as that user, printing the plaintext token on stdout and
// nothing else. All diagnostics go to stderr, so the token can be captured.
func adminBootstrap(args []string) {
	flags := flag.NewFlagSet("sibilla-api admin bootstrap", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	email := flags.String("email", "", "the user's email address")
	orgSlug := flags.String("org-slug", "", "the organization's slug")
	orgName := flags.String("org-name", "", "the organization's name")
	maxProjects := flags.Int("max-projects", 10, "how many projects the organization may have")
	tokenName := flags.String("token-name", "bootstrap", "the access token's name")
	passwordFlag := flags.String("password", "", "the user's password; omit it to be asked on stdin")
	passwordStdin := flags.Bool("password-stdin", false, "read the password from stdin instead of the terminal")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	if *email == "" || *orgSlug == "" || *orgName == "" {
		fmt.Fprintln(os.Stderr, "admin bootstrap needs --email, --org-slug and --org-name")
		os.Exit(2)
	}
	password, err := bootstrapPassword(*passwordFlag, *passwordStdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "admin bootstrap: %v\n", err)
		os.Exit(2)
	}

	config, err := FromEnv()
	if err != nil {
		log.Fatalf("%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, config.DatabaseURL)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer s.Close()

	token, err := runBootstrap(ctx, s, bootstrapParams{
		Email:       *email,
		OrgSlug:     *orgSlug,
		OrgName:     *orgName,
		MaxProjects: *maxProjects,
		TokenName:   *tokenName,
		Password:    password,
	})
	if err != nil {
		log.Fatalf("bootstrap: %v", err)
	}
	fmt.Println(token)
}

// bootstrapPassword reads the password from the flag, from stdin when asked, or
// from the terminal with no echo. It is never logged and never echoed back.
func bootstrapPassword(flagValue string, fromStdin bool) (string, error) {
	var password string
	switch {
	case flagValue != "":
		password = flagValue
	case fromStdin:
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("cannot read the password from stdin: %w", err)
		}
		password = line
	default:
		read, err := term.ReadPassword(int(os.Stdin.Fd()))
		if err != nil {
			return "", fmt.Errorf("cannot read the password from the terminal: %w", err)
		}
		fmt.Fprintln(os.Stderr)
		password = string(read)
	}
	password = strings.TrimRight(password, "\r\n")
	if password == "" {
		return "", fmt.Errorf("the password is empty")
	}
	return password, nil
}

// bootstrapParams is what the bootstrap needs.
type bootstrapParams struct {
	Email       string
	OrgSlug     string
	OrgName     string
	MaxProjects int
	TokenName   string
	// Password is stored as a hash when it is not empty; an empty one leaves
	// an existing password alone.
	Password string
}

// runBootstrap ensures the first user and its organization exist and issues a
// fresh token as that user. Existing rows are left as they are, so bootstrap
// is safe to run twice.
func runBootstrap(ctx context.Context, s *store.Store, p bootstrapParams) (string, error) {
	user, err := ensureUser(ctx, s, p.Email)
	if err != nil {
		return "", err
	}
	if err := ensureOrganization(ctx, s, p, user.ID); err != nil {
		return "", err
	}
	if p.Password != "" {
		hash, err := password.Hash(p.Password)
		if err != nil {
			return "", err
		}
		if err := s.SetPassword(ctx, store.SystemActor, user.ID, hash); err != nil {
			return "", err
		}
	}

	// The token is issued as the user: the audit log shows the bootstrap as
	// this user acting for itself.
	_, token, err := s.IssueToken(ctx, store.Actor{UserID: user.ID}, store.IssueTokenParams{
		UserID: user.ID,
		Name:   p.TokenName,
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// ensureUser returns the user with this email, creating it as the system when
// it does not exist.
func ensureUser(ctx context.Context, s *store.Store, email string) (store.User, error) {
	user, err := s.UserByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		return s.CreateUser(ctx, store.SystemActor, email)
	}
	return user, err
}

// ensureOrganization makes sure the organization exists with this owner and
// quota and that the user belongs to it, creating what is missing as the
// system. Bootstrap can run again with the same slug and a different email.
func ensureOrganization(ctx context.Context, s *store.Store, p bootstrapParams, ownerID uuid.UUID) error {
	org, err := s.OrganizationBySlug(ctx, p.OrgSlug)
	switch {
	case errors.Is(err, store.ErrNotFound):
		_, err = s.CreateOrganization(ctx, store.SystemActor, store.CreateOrganizationParams{
			Slug:        p.OrgSlug,
			Name:        p.OrgName,
			OwnerID:     ownerID,
			MaxProjects: p.MaxProjects,
		})
		return err
	case err != nil:
		return err
	}
	memberships, err := s.OrganizationsForUser(ctx, ownerID)
	if err != nil {
		return err
	}
	for _, m := range memberships {
		if m.ID == org.ID {
			return nil
		}
	}
	return s.AddOrganizationMember(ctx, store.SystemActor, org.ID, ownerID, store.RoleOwner)
}

// engineConfig is the engine's part of the API's configuration.
func engineConfig(config Config) engine.Config {
	return engine.Config{
		ProjectDomain:           config.ProjectDomain,
		PublicURLScheme:         config.PublicURLScheme,
		PublicURLPort:           config.PublicURLPort,
		IngressClass:            config.IngressClass,
		TLSIssuer:               config.TLSIssuer,
		SMTPHost:                config.SMTPHost,
		SMTPPort:                config.SMTPPort,
		SMTPSender:              config.SMTPSender,
		SMTPFrom:                config.SMTPFrom,
		SMTPUser:                config.SMTPUser,
		SMTPPassword:            config.SMTPPassword,
		SMTPCAPEM:               config.SMTPCAPEM,
		SMTPGeneration:          config.SMTPGeneration,
		ServiceAccountName:      config.ServiceAccountName,
		ServiceAccountNamespace: config.ServiceAccountNamespace,
		APIImage:                config.APIImage,
		APIURL:                  config.APIURL,
		InternalURL:             config.InternalURL,
		BackupImage:             config.BackupImage,
		BackupSettings:          config.BackupSettings,
	}
}
