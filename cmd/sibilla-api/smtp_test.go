package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// startFakeSMTP runs a server that offers STARTTLS, asks for a user and a
// password, and keeps what it was told. It is what test-mail is run against:
// a provider that will not carry a password in the clear.
func startFakeSMTP(t *testing.T, wantUser, wantPassword string) (host string, port int, caPEM string) {
	t.Helper()
	certificate, authority := selfSignedFor(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	var mu sync.Mutex
	var lines []string
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				encrypted := false
				reader := bufio.NewReader(conn)
				write := func(line string) { _, _ = fmt.Fprintf(conn, "%s\r\n", line) }
				write("220 fake.test ESMTP ready")
				authenticated := false
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					mu.Lock()
					if strings.HasPrefix(strings.ToUpper(line), "AUTH ") {
						lines = append(lines, "AUTH")
					} else {
						lines = append(lines, line)
					}
					mu.Unlock()
					verb, rest, _ := strings.Cut(line, " ")
					switch strings.ToUpper(verb) {
					case "EHLO":
						write("250-fake.test greets you")
						if !encrypted {
							write("250-STARTTLS")
						}
						if encrypted {
							write("250-AUTH PLAIN LOGIN")
						}
						write("250 SMTPUTF8")
					case "STARTTLS":
						write("220 ready to start TLS")
						secured := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}})
						if err := secured.Handshake(); err != nil {
							return
						}
						conn = secured
						reader = bufio.NewReader(conn)
						encrypted = true
					case "AUTH":
						_, argument, _ := strings.Cut(rest, " ")
						decoded, _ := base64.StdEncoding.DecodeString(argument)
						parts := strings.Split(string(decoded), "\x00")
						if len(parts) == 3 && parts[1] == wantUser && parts[2] == wantPassword {
							authenticated = true
							write("235 2.7.0 authentication successful")
							continue
						}
						write("535 5.7.8 authentication failed")
					case "MAIL", "RCPT":
						if !authenticated {
							write("530 5.7.0 authentication required")
							continue
						}
						write("250 ok")
					case "DATA":
						write("354 go ahead")
						for {
							dataLine, err := reader.ReadString('\n')
							if err != nil {
								return
							}
							if strings.TrimRight(dataLine, "\r\n") == "." {
								break
							}
						}
						write("250 2.0.0 Ok: queued as API1")
					case "QUIT":
						write("221 bye")
						return
					default:
						write("250 ok")
					}
				}
			}()
		}
	}()
	return "127.0.0.1", listener.Addr().(*net.TCPAddr).Port, authority
}

// selfSignedFor makes a certificate for 127.0.0.1 and the PEM of the authority
// that signs it, which is what SMTPCAPEM carries.
func selfSignedFor(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "fake.test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"fake.test"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("make the certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal the key: %v", err)
	}
	certificate, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		t.Fatalf("load the key pair: %v", err)
	}
	return certificate, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// credentialsDir writes the files the Secret sibilla-smtp is mounted as, the
// way the install writes them.
func credentialsDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func TestReadSMTPCredentials(t *testing.T) {
	t.Run("a full Secret is read whole", func(t *testing.T) {
		dir := credentialsDir(t, map[string]string{
			"user":       "resend\n",
			"password":   " re_test_password \n",
			"ca.crt":     "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
			"generation": "abc123\n",
		})
		credentials, err := readSMTPCredentials(dir)
		if err != nil {
			t.Fatalf("readSMTPCredentials: %v", err)
		}
		if credentials.User != "resend" {
			t.Errorf("user = %q, want resend", credentials.User)
		}
		// A password keeps its spaces: they may be part of it.
		if credentials.Password != " re_test_password \n" {
			t.Errorf("password = %q, want it whole", credentials.Password)
		}
		if credentials.Generation != "abc123" {
			t.Errorf("generation = %q, want abc123", credentials.Generation)
		}
		if !strings.Contains(credentials.CAPEM, "BEGIN CERTIFICATE") {
			t.Errorf("the authority is %q", credentials.CAPEM)
		}
	})

	t.Run("no directory is a platform with no credentials", func(t *testing.T) {
		credentials, err := readSMTPCredentials("")
		if err != nil || credentials.User != "" {
			t.Fatalf("readSMTPCredentials(\"\") = %+v, %v", credentials, err)
		}
	})

	t.Run("a directory that is not there is a Secret that is not there", func(t *testing.T) {
		credentials, err := readSMTPCredentials(filepath.Join(t.TempDir(), "absent"))
		if err != nil || credentials.User != "" {
			t.Fatalf("readSMTPCredentials(absent) = %+v, %v", credentials, err)
		}
	})

	t.Run("an empty directory is a Secret with no data", func(t *testing.T) {
		credentials, err := readSMTPCredentials(t.TempDir())
		if err != nil || credentials.User != "" {
			t.Fatalf("readSMTPCredentials(empty) = %+v, %v", credentials, err)
		}
	})

	t.Run("a user with no password stops the API", func(t *testing.T) {
		dir := credentialsDir(t, map[string]string{"user": "resend", "generation": "g"})
		if _, err := readSMTPCredentials(dir); err == nil || !strings.Contains(err.Error(), "password") {
			t.Fatalf("readSMTPCredentials = %v, want a refusal naming the password", err)
		}
	})

	t.Run("a password with no user stops the API", func(t *testing.T) {
		dir := credentialsDir(t, map[string]string{"password": "p", "generation": "g"})
		if _, err := readSMTPCredentials(dir); err == nil || !strings.Contains(err.Error(), "user") {
			t.Fatalf("readSMTPCredentials = %v, want a refusal naming the user", err)
		}
	})

	t.Run("a Secret with no generation is from an install too old for this API", func(t *testing.T) {
		dir := credentialsDir(t, map[string]string{"user": "resend", "password": "p"})
		if _, err := readSMTPCredentials(dir); err == nil || !strings.Contains(err.Error(), "generation") {
			t.Fatalf("readSMTPCredentials = %v, want a refusal naming the generation", err)
		}
	})
}

// The mail settings are what a project's auth gets, so test-mail has to send
// with the same ones: the sender address is admin@<domain> unless one was
// chosen.
func TestMailSettingsFromTheConfig(t *testing.T) {
	config := Config{
		ProjectDomain: "example.test",
		SMTPHost:      "smtp.resend.com",
		SMTPPort:      587,
		SMTPSender:    "Sibilla",
		SMTPUser:      "resend",
		SMTPPassword:  "re_test_password",
	}
	settings := config.mailSettings()
	if settings.From != "admin@example.test" {
		t.Errorf("from = %q, want admin@example.test", settings.From)
	}
	if settings.FromName != "Sibilla" {
		t.Errorf("from name = %q, want Sibilla", settings.FromName)
	}
	if settings.User != "resend" || settings.Password != "re_test_password" {
		t.Errorf("credentials = %q/%q", settings.User, settings.Password)
	}

	config.SMTPFrom = "noreply@example.test"
	if got := config.mailSettings().From; got != "noreply@example.test" {
		t.Errorf("from = %q, want the one chosen", got)
	}
}

// The whole point of the command: one message through a server that requires
// STARTTLS and authentication, with the platform's settings and no password in
// anything it prints.
func TestTestMailSendsThroughCredentials(t *testing.T) {
	const password = "re_test_password"
	host, port, caPEM := startFakeSMTP(t, "resend", password)

	dir := credentialsDir(t, map[string]string{
		"user":       "resend",
		"password":   password,
		"ca.crt":     caPEM,
		"generation": "generation-1",
	})
	t.Setenv("SIBILLA_SMTP_CREDENTIALS_DIR", dir)
	t.Setenv("SIBILLA_SMTP_HOST", host)
	t.Setenv("SIBILLA_SMTP_PORT", fmt.Sprint(port))
	t.Setenv("SIBILLA_SMTP_SENDER", "Sibilla")
	t.Setenv("SIBILLA_SMTP_FROM", "noreply@example.test")
	t.Setenv("SIBILLA_PROJECT_DOMAIN", "example.test")

	config, err := mailConfigFromEnv()
	if err != nil {
		t.Fatalf("mailConfigFromEnv: %v", err)
	}
	if config.SMTPUser != "resend" || config.SMTPPassword != password {
		t.Fatalf("the credentials were not read from the Secret: %+v", config)
	}
	if config.SMTPGeneration != "generation-1" {
		t.Errorf("generation = %q, want generation-1", config.SMTPGeneration)
	}

	result, err := sendOne(context.Background(), config, "someone@example.test")
	if err != nil {
		t.Fatalf("the message was not sent: %v", err)
	}
	if result.Queued != "API1" {
		t.Errorf("queue id = %q, want API1", result.Queued)
	}
	if strings.Contains(strings.Join(result.Replies, "\n"), password) {
		t.Error("the password is in the server's replies")
	}
}

// A refused authentication is what a person reads after the install, with the
// server's own answer and never the password.
func TestTestMailReportsARefusedPassword(t *testing.T) {
	const password = "re_wrong_password"
	host, port, caPEM := startFakeSMTP(t, "resend", "re_the_right_one")
	dir := credentialsDir(t, map[string]string{
		"user":       "resend",
		"password":   password,
		"ca.crt":     caPEM,
		"generation": "generation-1",
	})
	t.Setenv("SIBILLA_SMTP_CREDENTIALS_DIR", dir)
	t.Setenv("SIBILLA_SMTP_HOST", host)
	t.Setenv("SIBILLA_SMTP_PORT", fmt.Sprint(port))
	t.Setenv("SIBILLA_SMTP_SENDER", "Sibilla")
	t.Setenv("SIBILLA_PROJECT_DOMAIN", "example.test")

	config, err := mailConfigFromEnv()
	if err != nil {
		t.Fatalf("mailConfigFromEnv: %v", err)
	}
	_, err = sendOne(context.Background(), config, "someone@example.test")
	if err == nil {
		t.Fatal("the message went through with a wrong password")
	}
	if !strings.Contains(err.Error(), "535") {
		t.Errorf("the error does not carry the server's answer: %v", err)
	}
	if strings.Contains(err.Error(), password) {
		t.Errorf("the error carries the password: %v", err)
	}
}

// The command itself, from its arguments to what it prints, so the refusal and
// the answer are covered as a person runs them.
func TestAdminTestMailPrintsTheServersAnswer(t *testing.T) {
	const password = "re_test_password"
	host, port, caPEM := startFakeSMTP(t, "resend", password)
	dir := credentialsDir(t, map[string]string{
		"user":       "resend",
		"password":   password,
		"ca.crt":     caPEM,
		"generation": "generation-1",
	})
	t.Setenv("SIBILLA_SMTP_CREDENTIALS_DIR", dir)
	t.Setenv("SIBILLA_SMTP_HOST", host)
	t.Setenv("SIBILLA_SMTP_PORT", fmt.Sprint(port))
	t.Setenv("SIBILLA_SMTP_SENDER", "Sibilla")
	t.Setenv("SIBILLA_PROJECT_DOMAIN", "example.test")

	var stdoutBuf, stderrBuf bytes.Buffer
	code := runTestMail([]string{"--to", "someone@example.test"}, &stdoutBuf, &stderrBuf)
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()
	if code != 0 {
		t.Fatalf("admin test-mail exited %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "accepted the message for someone@example.test") {
		t.Errorf("stdout = %q, want the acceptance", stdout)
	}
	if !strings.Contains(stderr, "235 2.7.0 authentication successful") {
		t.Errorf("stderr = %q, want the server's answer", stderr)
	}
	if strings.Contains(stdout+stderr, password) {
		t.Error("the password is in what the command printed")
	}
}

func TestAdminTestMailSendsFromAProjectsSender(t *testing.T) {
	host, port, caPEM := startFakeSMTP(t, "resend", "re_test_password")
	dir := credentialsDir(t, map[string]string{
		"user": "resend", "password": "re_test_password", "ca.crt": caPEM, "generation": "generation-1",
	})
	t.Setenv("SIBILLA_SMTP_CREDENTIALS_DIR", dir)
	t.Setenv("SIBILLA_SMTP_HOST", host)
	t.Setenv("SIBILLA_SMTP_PORT", fmt.Sprint(port))
	t.Setenv("SIBILLA_SMTP_SENDER", "Sibilla")
	t.Setenv("SIBILLA_PROJECT_DOMAIN", "example.test")

	var stdout, stderr bytes.Buffer
	if code := runTestMail([]string{"--to", "someone@example.test", "--from", "notes@app.example.test"}, &stdout, &stderr); code != 0 {
		t.Fatalf("admin test-mail --from exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "for someone@example.test, from notes@app.example.test") {
		t.Errorf("stdout = %q, want the sender it used", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runTestMail([]string{"--to", "someone@example.test", "--from", "Notes <notes@app.example.test>"}, &stdout, &stderr); code != 2 {
		t.Errorf("a --from that is not a plain address exited %d", code)
	}
}

func TestAdminTestMailRefusesNoRecipient(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runTestMail(nil, &stdout, &stderr); code == 0 {
		t.Fatal("admin test-mail with no --to exited 0")
	}
	if !strings.Contains(stderr.String(), "--to") {
		t.Errorf("stderr = %q, want it to name --to", stderr.String())
	}
}
