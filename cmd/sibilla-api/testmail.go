package main

import (
	"context"
	"crypto/x509"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"sibilla/internal/mail"
	"sibilla/internal/store"
)

// adminTestMail sends one message with the platform's mail settings and prints
// the server's answer. It uses the same settings and dialer a project's auth
// uses, so a message it sends is one a project can send.
func adminTestMail(args []string) {
	os.Exit(runTestMail(args, os.Stdout, os.Stderr))
}

// runTestMail is the command, with its output and its exit code handed back, so
// a test can run it the way a person does.
func runTestMail(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("sibilla-api admin test-mail", flag.ContinueOnError)
	flags.SetOutput(stderr)
	to := flags.String("to", "", "the address to send the message to")
	subject := flags.String("subject", "Sibilla test mail", "the message's subject")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *to == "" {
		fmt.Fprintln(stderr, "admin test-mail needs --to <address>")
		return 2
	}

	config, err := mailConfigFromEnv()
	if err != nil {
		fmt.Fprintf(stderr, "admin test-mail: %v\n", err)
		return 2
	}

	result, err := sendOne(context.Background(), config, *to, *subject)
	printReplies(stderr, result)
	if err != nil {
		fmt.Fprintf(stderr, "admin test-mail: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "sent: %s accepted the message for %s\n", config.SMTPHost, *to)
	return 0
}

// mailConfigFromEnv is what test-mail needs and nothing else: it sends a
// message, so the platform database and the cluster are none of its business.
func mailConfigFromEnv() (Config, error) {
	host, port, sender, from, err := mailSettingsFromEnv()
	if err != nil {
		return Config{}, err
	}
	config := Config{
		ProjectDomain: strings.TrimSpace(os.Getenv("SIBILLA_PROJECT_DOMAIN")),
		SMTPHost:      host,
		SMTPPort:      port,
		SMTPSender:    sender,
		SMTPFrom:      from,
	}
	credentials, err := readSMTPCredentials(strings.TrimSpace(os.Getenv("SIBILLA_SMTP_CREDENTIALS_DIR")))
	if err != nil {
		return Config{}, err
	}
	config.SMTPUser, config.SMTPPassword = credentials.User, credentials.Password
	config.SMTPCAPEM, config.SMTPGeneration = credentials.CAPEM, credentials.Generation
	return config, nil
}

// sendOne sends the test message and gives back what the server said.
func sendOne(ctx context.Context, config Config, to string, subject ...string) (mail.Result, error) {
	if len(subject) == 0 {
		subject = []string{"Sibilla test mail"}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return mail.Send(ctx, config.mailSettings(), to, subject[0],
		"Hello,\n\nThis is a test message from your Sibilla platform. If you are reading it, a project's sign-up and magic link mail can go out too.\n")
}

// printReplies prints what the server said, so a person sees the refusal itself
// and not only whether it worked. The password is in none of these lines.
func printReplies(w io.Writer, result mail.Result) {
	for _, line := range result.Replies {
		fmt.Fprintf(w, "  %s\n", line)
	}
	if result.Queued != "" {
		fmt.Fprintf(w, "  queue id: %s\n", result.Queued)
	}
}

// mailSettings is the platform's mail settings as the sender takes them.
func (c Config) mailSettings() mail.Settings {
	from := c.SMTPFrom
	if from == "" {
		from = "admin@" + c.ProjectDomain
	}
	return mail.Settings{
		Host:     c.SMTPHost,
		Port:     c.SMTPPort,
		User:     c.SMTPUser,
		Password: c.SMTPPassword,
		From:     from,
		FromName: c.SMTPSender,
		RootCAs:  c.smtpRootCAs(),
		Timeout:  30 * time.Second,
	}
}

// smtpRootCAs is the authority of a mail server no public one signs, plus the
// system's, so a server with a public certificate still verifies.
func (c Config) smtpRootCAs() *x509.CertPool {
	if c.SMTPCAPEM == "" {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM([]byte(c.SMTPCAPEM)) {
		fmt.Fprintln(os.Stderr, "the mail server's certificate authority is not a PEM certificate: only the system's are trusted")
	}
	return pool
}

// recordSMTPGeneration tells the store which mail settings the API is running
// with, so every project behind them is brought up to date by the reconciler.
// A generation already recorded changes nothing, which makes a restart a no-op.
func recordSMTPGeneration(ctx context.Context, s *store.Store, config Config) error {
	if config.SMTPGeneration == "" {
		return nil
	}
	if _, err := s.SetSMTPGeneration(ctx, config.SMTPGeneration); err != nil {
		return fmt.Errorf("record the mail settings generation: %w", err)
	}
	return nil
}
