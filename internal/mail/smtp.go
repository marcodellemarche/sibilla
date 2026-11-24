// Package mail sends one message through an SMTP server with the platform's
// credentials, following the dialer the pinned GoTrue uses (gomail v2.0.0):
// implicit TLS on 465, STARTTLS when offered, credentials only over TLS.
package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Settings is where and how to send.
type Settings struct {
	Host string
	Port int
	// User and Password are the credentials. With no user the message goes out
	// unauthenticated, which is what an open relay and the test catcher take.
	User     string
	Password string
	// From is the envelope sender and the address in the From header, and
	// FromName the display name next to it.
	From     string
	FromName string
	// RootCAs verifies the server when no public authority signs its
	// certificate. Nil means the system's own.
	RootCAs *x509.CertPool
	// Timeout bounds the whole exchange.
	Timeout time.Duration
}

// ErrNoTLS is credentials the platform refuses to send over a connection
// anybody on the way could read.
var ErrNoTLS = errors.New("the server offered no STARTTLS, so the password would cross the network in the clear")

// Result is what the server said, in order, and the queue id it gave the
// message.
type Result struct {
	Replies []string
	Queued  string
}

// Send delivers one message and returns the server's replies. An error names
// the step that failed and never the password.
func Send(ctx context.Context, settings Settings, to, subject, body string) (Result, error) {
	if settings.Host == "" {
		return Result{}, errors.New("no mail server is configured")
	}
	if settings.From == "" {
		return Result{}, errors.New("no sender address is configured")
	}
	if to == "" {
		return Result{}, errors.New("no recipient address")
	}
	timeout := settings.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < timeout {
		timeout = time.Until(deadline)
	}

	return sendTo(ctx, settings, net.JoinHostPort(settings.Host, strconv.Itoa(settings.Port)), timeout, to, subject, body)
}

// sendTo dials address and speaks SMTP to it. The address is separate from the
// settings so a test can put an implicit-TLS server on a port a test may bind,
// while the TLS decision stays the port's own.
func sendTo(ctx context.Context, settings Settings, address string, timeout time.Duration, to, subject, body string) (Result, error) {
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return Result{}, fmt.Errorf("connect to %s: %w", address, err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	session := &session{transcript: &transcript{}}
	if implicitTLS(settings.Port) {
		secured := tls.Client(conn, settings.tlsConfig())
		if err := secured.HandshakeContext(ctx); err != nil {
			return session.result(), fmt.Errorf("TLS handshake with %s: %w", address, err)
		}
		session.start(secured)
		if code, text, err := session.reply(); err != nil || code != 220 {
			return session.result(), session.failed("greeting", code, text, err)
		}
	} else {
		session.start(conn)
		if code, text, err := session.reply(); err != nil || code != 220 {
			return session.result(), session.failed("greeting", code, text, err)
		}
	}

	if _, _, err := session.command("EHLO %s", localName()); err != nil {
		return session.result(), err
	}
	encrypted := implicitTLS(settings.Port)
	if !encrypted {
		if session.supports("STARTTLS") {
			if code, text, err := session.command("STARTTLS"); err != nil || code != 220 {
				return session.result(), session.failed("STARTTLS", code, text, err)
			}
			secured := tls.Client(session.conn, settings.tlsConfig())
			if err := secured.HandshakeContext(ctx); err != nil {
				return session.result(), fmt.Errorf("TLS handshake with %s: %w", address, err)
			}
			session.start(secured)
			if _, _, err := session.command("EHLO %s", localName()); err != nil {
				return session.result(), err
			}
			encrypted = true
		}
	}

	if settings.User != "" {
		// The password never crosses a connection somebody could be reading:
		// this is where gomail's PlainAuth and loginAuth refuse, so test-mail
		// fails exactly where a project's mail would.
		if refuseCleartext(settings.Host, encrypted) {
			return session.result(), ErrNoTLS
		}
		if session.supports("AUTH") {
			if code, text, err := session.authenticate(settings); err != nil || code != 235 {
				return session.result(), session.failed("authentication as "+strconv.Quote(settings.User), code, text, err)
			}
		}
	}

	if code, text, err := session.command("MAIL FROM:<%s>", settings.From); err != nil || code != 250 {
		return session.result(), session.failed("MAIL FROM", code, text, err)
	}
	if code, text, err := session.command("RCPT TO:<%s>", to); err != nil || (code != 250 && code != 251) {
		return session.result(), session.failed("RCPT TO", code, text, err)
	}
	if code, text, err := session.command("DATA"); err != nil || code != 354 {
		return session.result(), session.failed("DATA", code, text, err)
	}
	if err := session.writeData(message(settings, to, subject, body)); err != nil {
		return session.result(), fmt.Errorf("sending the message: %w", err)
	}
	code, text, err := session.reply()
	if err != nil || code != 250 {
		return session.result(), session.failed("the server did not take the message", code, text, err)
	}

	if code, text, err := session.command("QUIT"); err != nil && code != 221 {
		return session.result(), session.failed("QUIT", code, text, err)
	}
	result := session.result()
	result.Queued = queueID(result.Replies)
	return result, nil
}

func (s Settings) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: s.Host, RootCAs: s.RootCAs, MinVersion: tls.VersionTLS12}
}

// implicitTLS is port 465 alone, the one gomail (and so the pinned GoTrue)
// turns it on for: Resend's 2465 has to be given as a STARTTLS port instead.
func implicitTLS(port int) bool { return port == 465 }

// localName is what EHLO announces, as gomail's default does.
func localName() string { return "localhost" }

// refuseCleartext says whether credentials would cross a connection in the
// clear. A localhost server is the one exception, the same one net/smtp and
// gomail make for a mail catcher next to the process.
func refuseCleartext(host string, encrypted bool) bool {
	return !encrypted && !isLocalhost(host)
}

func isLocalhost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// session is one SMTP conversation. conn is swapped for the TLS one when the
// session is upgraded, so the transcript always sees the plaintext.
type session struct {
	conn       net.Conn
	reader     *bufio.Reader
	transcript *transcript
	extensions map[string]string
}

func (s *session) start(conn net.Conn) {
	s.conn = conn
	s.reader = bufio.NewReader(conn)
	s.extensions = map[string]string{}
}

// reply reads one reply, a multiline one included, and keeps it whole.
func (s *session) reply() (int, string, error) {
	var lines []string
	for {
		line, err := s.reader.ReadString('\n')
		if err != nil {
			return 0, strings.Join(lines, "\n"), fmt.Errorf("reading the server's answer: %w", err)
		}
		line = strings.TrimRight(line, "\r\n")
		s.transcript.add(line)
		if len(line) < 4 {
			lines = append(lines, line)
			return 0, strings.Join(lines, "\n"), fmt.Errorf("the server answered %q, which is not a reply", line)
		}
		lines = append(lines, line)
		if line[3] != '-' {
			code, err := strconv.Atoi(line[:3])
			if err != nil {
				return 0, strings.Join(lines, "\n"), fmt.Errorf("the server answered %q, which is not a reply", line)
			}
			if code < 400 {
				s.rememberExtensions(lines)
			}
			return code, strings.Join(lines, "\n"), nil
		}
	}
}

// command sends one line and reads its reply.
func (s *session) command(format string, args ...any) (int, string, error) {
	line := fmt.Sprintf(format, args...)
	if _, err := fmt.Fprintf(s.conn, "%s\r\n", line); err != nil {
		return 0, "", fmt.Errorf("sending %s: %w", firstWord(line), err)
	}
	return s.reply()
}

// writeData sends the message body and its terminating dot, dot-stuffed as
// RFC 5321 wants.
func (s *session) writeData(body []byte) error {
	stuffed := bytes.ReplaceAll(body, []byte("\r\n."), []byte("\r\n.."))
	if _, err := s.conn.Write(stuffed); err != nil {
		return err
	}
	_, err := s.conn.Write([]byte(".\r\n"))
	return err
}

// rememberExtensions keeps what an EHLO answer listed, keyed by its keyword.
func (s *session) rememberExtensions(lines []string) {
	for _, line := range lines {
		keyword, rest, _ := strings.Cut(strings.TrimSpace(line[4:]), " ")
		if keyword != "" {
			s.extensions[strings.ToUpper(keyword)] = rest
		}
	}
}

func (s *session) supports(keyword string) bool {
	_, ok := s.extensions[keyword]
	return ok
}

// authenticate runs gomail's mechanism: CRAM-MD5, then LOGIN alone, then PLAIN.
func (s *session) authenticate(settings Settings) (int, string, error) {
	mechanisms := strings.ToUpper(s.extensions["AUTH"])
	switch {
	case strings.Contains(mechanisms, "CRAM-MD5"):
		return s.authenticateCRAMMD5(settings)
	case strings.Contains(mechanisms, "LOGIN") && !strings.Contains(mechanisms, "PLAIN"):
		return s.authenticateLogin(settings)
	default:
		secret := "\x00" + settings.User + "\x00" + settings.Password
		return s.command("AUTH PLAIN %s", base64.StdEncoding.EncodeToString([]byte(secret)))
	}
}

func (s *session) authenticateLogin(settings Settings) (int, string, error) {
	code, text, err := s.command("AUTH LOGIN")
	if err != nil || code != 334 {
		return code, text, err
	}
	code, text, err = s.command("%s", base64.StdEncoding.EncodeToString([]byte(settings.User)))
	if err != nil || code != 334 {
		return code, text, err
	}
	return s.command("%s", base64.StdEncoding.EncodeToString([]byte(settings.Password)))
}

func (s *session) authenticateCRAMMD5(settings Settings) (int, string, error) {
	code, text, err := s.command("AUTH CRAM-MD5")
	if err != nil || code != 334 {
		return code, text, err
	}
	challenge, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(lastLine(text), "334")))
	if err != nil {
		return code, text, fmt.Errorf("the server's CRAM-MD5 challenge is not base64: %w", err)
	}
	mac := hmac.New(md5.New, []byte(settings.Password))
	mac.Write(challenge)
	answer := settings.User + " " + fmt.Sprintf("%x", mac.Sum(nil))
	return s.command("%s", base64.StdEncoding.EncodeToString([]byte(answer)))
}

// failed builds the error a person reads: the step, then the server's own
// words.
func (s *session) failed(step string, code int, text string, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", step, err)
	}
	return fmt.Errorf("%s refused: %s", step, lastLine(text))
}

func (s *session) result() Result {
	return s.transcript.result()
}

func lastLine(text string) string {
	lines := strings.Split(text, "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func firstWord(line string) string {
	word, _, _ := strings.Cut(line, " ")
	return word
}

// message is the RFC 5322 message: one text part, a date, and the addresses.
func message(settings Settings, to, subject, body string) []byte {
	var buffer bytes.Buffer
	from := settings.From
	if settings.FromName != "" {
		from = fmt.Sprintf("%s <%s>", settings.FromName, settings.From)
	}
	for _, header := range [][2]string{
		{"From", from},
		{"To", to},
		{"Subject", subject},
		{"Date", time.Now().UTC().Format(time.RFC1123Z)},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
	} {
		fmt.Fprintf(&buffer, "%s: %s\r\n", header[0], header[1])
	}
	buffer.WriteString("\r\n")
	buffer.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	buffer.WriteString("\r\n")
	return buffer.Bytes()
}

// queueID is the id the server gave the message, when its last reply carries
// one: Postfix, Resend and Mailpit all answer 250 with one after DATA.
func queueID(replies []string) string {
	for i := len(replies) - 1; i >= 0; i-- {
		reply := replies[i]
		// A line with a dash after the code continues a reply, so it is not
		// the answer a message's queue id is in.
		if len(reply) < 3 || reply[:3] != "250" || (len(reply) > 3 && reply[3] == '-') {
			continue
		}
		if _, rest, found := strings.Cut(reply, "queued as "); found {
			return strings.TrimSuffix(rest, ")")
		}
		return strings.TrimSpace(strings.TrimPrefix(reply, "250"))
	}
	return ""
}

// transcript keeps the server's side of the conversation. What the client sent
// is not kept: an AUTH line is the password in base64.
type transcript struct {
	lines []string
}

func (t *transcript) add(line string) { t.lines = append(t.lines, line) }

func (t *transcript) result() Result {
	return Result{Replies: append([]string(nil), t.lines...)}
}
