package mail

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer offers STARTTLS, asks for a user and a password over it, and takes
// the message only after both. What it is asked is kept for a test to read.
type fakeServer struct {
	t *testing.T

	// requireSTARTTLS refuses AUTH and the envelope commands before STARTTLS,
	// as a server that will not carry a password in the clear does.
	requireSTARTTLS bool
	// user and password are what AUTH has to carry; an empty user turns
	// authentication off.
	user     string
	password string
	// failAuth refuses every credential, for the refusal a person reads.
	failAuth bool
	// rejectRcpt refuses the recipient, for a refusal after MAIL FROM.
	rejectRcpt string
	// implicitTLS speaks TLS from the first byte, as port 465 does.
	implicitTLS bool
	// startTLSPort is the port the server pretends to listen on, which is what
	// tells the client whether to use implicit TLS.
	port int

	// The transcript, in order, and the message the server took.
	mu       sync.Mutex
	commands []string
	message  string
	authUser string

	listener net.Listener
	cert     tls.Certificate
	root     *x509.CertPool
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	server := &fakeServer{t: t, requireSTARTTLS: true, user: "resend", password: "re_test_password"}
	server.cert, server.root = selfSigned(t)
	return server
}

// start begins listening and returns the port and the authority to trust.
func (s *fakeServer) start() (port int, roots *x509.CertPool) {
	s.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.t.Fatalf("listen: %v", err)
	}
	s.listener = listener
	s.t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, s.root
}

func (s *fakeServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	var reader *bufio.Reader
	encrypted := false

	if s.implicitTLS {
		secured := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.cert}})
		if err := secured.Handshake(); err != nil {
			return
		}
		conn = secured
		encrypted = true
	}
	reader = bufio.NewReader(conn)
	write := func(line string) { _, _ = fmt.Fprintf(conn, "%s\r\n", line) }

	write("220 fake.test ESMTP ready")
	authenticated := s.user == ""
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.record(line)
		verb, rest, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			write("250-fake.test greets you")
			write("250-SIZE 10485760")
			if !encrypted {
				write("250-STARTTLS")
			}
			if encrypted && s.user != "" {
				write("250-AUTH PLAIN LOGIN")
			}
			write("250 SMTPUTF8")
		case "STARTTLS":
			if encrypted {
				write("503 5.5.1 TLS is already on")
				continue
			}
			write("220 2.0.0 ready to start TLS")
			secured := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.cert}})
			if err := secured.Handshake(); err != nil {
				return
			}
			conn = secured
			reader = bufio.NewReader(conn)
			encrypted = true
		case "AUTH":
			if !encrypted {
				write("530 5.7.0 must issue a STARTTLS command first")
				continue
			}
			mechanism, argument, _ := strings.Cut(rest, " ")
			switch strings.ToUpper(mechanism) {
			case "PLAIN":
				user, password, err := decodePlain(argument)
				if err != nil || !s.credentialsMatch(user, password) {
					write("535 5.7.8 authentication failed")
					continue
				}
				s.authUser = user
				authenticated = true
				write("235 2.7.0 authentication successful")
			case "LOGIN":
				write("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
				userLine, _ := reader.ReadString('\n')
				userLine = strings.TrimRight(userLine, "\r\n")
				user, _ := base64.StdEncoding.DecodeString(userLine)
				write("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
				passwordLine, _ := reader.ReadString('\n')
				passwordLine = strings.TrimRight(passwordLine, "\r\n")
				password, _ := base64.StdEncoding.DecodeString(passwordLine)
				if !s.credentialsMatch(string(user), string(password)) {
					write("535 5.7.8 authentication failed")
					continue
				}
				s.authUser = string(user)
				authenticated = true
				write("235 2.7.0 authentication successful")
			default:
				write("504 5.5.4 mechanism not supported")
			}
		case "MAIL":
			if s.requireSTARTTLS && !authenticated {
				write("530 5.7.0 authentication required")
				continue
			}
			write("250 2.1.0 sender ok")
		case "RCPT":
			if s.rejectRcpt != "" {
				write("550 5.1.1 <" + s.rejectRcpt + ">: Recipient address rejected: User unknown in virtual mailbox table")
				continue
			}
			write("250 2.1.5 recipient ok")
		case "DATA":
			write("354 end data with <CR><LF>.<CR><LF>")
			var body strings.Builder
			for {
				dataLine, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dataLine, "\r\n") == "." {
					break
				}
				body.WriteString(dataLine)
			}
			s.mu.Lock()
			s.message = body.String()
			s.mu.Unlock()
			write("250 2.0.0 Ok: queued as 4Wx7Yz1")
		case "QUIT":
			write("221 2.0.0 bye")
			return
		default:
			write("500 5.5.2 command not recognized")
		}
	}
}

func (s *fakeServer) credentialsMatch(user, password string) bool {
	if s.failAuth {
		return false
	}
	return user == s.user && password == s.password
}

func (s *fakeServer) record(line string) {
	// An AUTH line carries the password in base64: what the server was asked is
	// worth keeping, the credential in it is not.
	if strings.HasPrefix(strings.ToUpper(line), "AUTH ") {
		line = "AUTH (credentials)"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, line)
}

func (s *fakeServer) transcript() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *fakeServer) taken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.message
}

// decodePlain reads an AUTH PLAIN argument, which is \0user\0password.
func decodePlain(argument string) (user, password string, err error) {
	decoded, err := base64.StdEncoding.DecodeString(argument)
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(string(decoded), "\x00")
	if len(parts) != 3 {
		return "", "", errors.New("not a PLAIN argument")
	}
	return parts[1], parts[2], nil
}

// selfSigned makes a certificate for 127.0.0.1 and the authority that signs it,
// which is what the platform's own authority is for.
func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool) {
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
		DNSNames:              []string{"fake.test", "localhost"},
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
	roots := x509.NewCertPool()
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse the certificate: %v", err)
	}
	roots.AddCert(parsed)
	return certificate, roots
}

// settingsFor is what the platform would hand the sender: the server, the
// credentials and the authority it is signed with.
func settingsFor(port int, roots *x509.CertPool) Settings {
	return Settings{
		Host:     "127.0.0.1",
		Port:     port,
		User:     "resend",
		Password: "re_test_password",
		From:     "noreply@example.test",
		FromName: "Sibilla",
		RootCAs:  roots,
		Timeout:  10 * time.Second,
	}
}

func TestSendThroughAServerThatRequiresSTARTTLSAndAuthentication(t *testing.T) {
	server := newFakeServer(t)
	port, roots := server.start()

	result, err := Send(context.Background(), settingsFor(port, roots), "someone@example.test", "Sibilla test mail", "Hello.")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if server.authUser != "resend" {
		t.Errorf("the server authenticated %q, want resend", server.authUser)
	}
	if got := server.taken(); !strings.Contains(got, "Subject: Sibilla test mail") || !strings.Contains(got, "Hello.") {
		t.Errorf("the server took %q, want the subject and the body", got)
	}
	if result.Queued != "4Wx7Yz1" {
		t.Errorf("queue id = %q, want 4Wx7Yz1", result.Queued)
	}
	if !strings.Contains(strings.Join(result.Replies, "\n"), "235 2.7.0 authentication successful") {
		t.Errorf("the replies do not hold the authentication: %v", result.Replies)
	}
	// The password is in no reply, and not in the message either.
	if strings.Contains(strings.Join(result.Replies, "\n"), "re_test_password") {
		t.Error("the password is in the server's replies")
	}

	// The order a server that refuses a password in the clear demands: EHLO,
	// STARTTLS, EHLO again, AUTH, then the envelope.
	transcript := strings.Join(server.transcript(), "\n")
	startTLS := strings.Index(transcript, "STARTTLS")
	auth := strings.Index(transcript, "AUTH")
	mailFrom := strings.Index(transcript, "MAIL FROM")
	if startTLS < 0 || auth < 0 || mailFrom < 0 || !(startTLS < auth && auth < mailFrom) {
		t.Errorf("the conversation is not STARTTLS, then AUTH, then MAIL FROM:\n%s", transcript)
	}
}

// A server that offers no STARTTLS and takes AUTH anyway is the one a password
// must not go to. A loopback server is the exception net/smtp makes too, so the
// decision is checked where it is made.
func TestCredentialsAreRefusedInTheClear(t *testing.T) {
	cases := []struct {
		host      string
		encrypted bool
		refuse    bool
	}{
		{"smtp.resend.com", true, false},
		{"smtp.resend.com", false, true},
		{"127.0.0.1", false, false},
		{"localhost", false, false},
		{"::1", false, false},
	}
	for _, test := range cases {
		if got := refuseCleartext(test.host, test.encrypted); got != test.refuse {
			t.Errorf("refuseCleartext(%q, %v) = %v, want %v", test.host, test.encrypted, got, test.refuse)
		}
	}
}

// A server with no STARTTLS extension is what a sender meets before it has any
// credentials to give: the envelope still goes through, which is the open relay
// and the test catcher.
func TestSendWithoutSTARTTLSStillSendsWithNoCredentials(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	took := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprintf(conn, "220 plain.test ESMTP\r\n")
		reader := bufio.NewReader(conn)
		var body strings.Builder
		inData := false
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if strings.TrimRight(line, "\r\n") == "." {
					took <- body.String()
					inData = false
					_, _ = fmt.Fprintf(conn, "250 Ok: queued as plain1\r\n")
					continue
				}
				body.WriteString(line)
				continue
			}
			switch {
			case strings.HasPrefix(strings.ToUpper(line), "EHLO"):
				_, _ = fmt.Fprintf(conn, "250-plain.test greets you\r\n250 SMTPUTF8\r\n")
			case strings.HasPrefix(strings.ToUpper(line), "DATA"):
				inData = true
				_, _ = fmt.Fprintf(conn, "354 go ahead\r\n")
			case strings.HasPrefix(strings.ToUpper(line), "QUIT"):
				_, _ = fmt.Fprintf(conn, "221 bye\r\n")
				return
			default:
				_, _ = fmt.Fprintf(conn, "250 ok\r\n")
			}
		}
	}()

	settings := settingsFor(listener.Addr().(*net.TCPAddr).Port, nil)
	settings.User, settings.Password = "", ""
	result, err := Send(context.Background(), settings, "someone@example.test", "subject", "body")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if result.Queued != "plain1" {
		t.Errorf("queue id = %q, want plain1", result.Queued)
	}
	select {
	case message := <-took:
		if !strings.Contains(message, "subject") {
			t.Errorf("the server took %q", message)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server took no message")
	}
}

func TestSendReportsARefusedAuthentication(t *testing.T) {
	server := newFakeServer(t)
	server.failAuth = true
	port, roots := server.start()

	_, err := Send(context.Background(), settingsFor(port, roots), "someone@example.test", "subject", "body")
	if err == nil {
		t.Fatal("Send accepted a refused authentication")
	}
	if !strings.Contains(err.Error(), "535") {
		t.Errorf("the error does not carry the server's answer: %v", err)
	}
	if strings.Contains(err.Error(), "re_test_password") {
		t.Errorf("the error carries the password: %v", err)
	}
	if got := server.taken(); got != "" {
		t.Errorf("the server took a message after refusing the credentials: %q", got)
	}
}

func TestSendReportsARefusedRecipient(t *testing.T) {
	server := newFakeServer(t)
	server.rejectRcpt = "nobody@example.test"
	port, roots := server.start()

	_, err := Send(context.Background(), settingsFor(port, roots), "nobody@example.test", "subject", "body")
	if err == nil {
		t.Fatal("Send accepted a refused recipient")
	}
	if !strings.Contains(err.Error(), "Recipient address rejected") {
		t.Errorf("the error does not carry the server's answer: %v", err)
	}
	if got := server.taken(); got != "" {
		t.Errorf("the server took a message for a refused recipient: %q", got)
	}
}

func TestSendWithoutCredentialsSkipsAuthentication(t *testing.T) {
	server := newFakeServer(t)
	server.user = ""
	port, roots := server.start()

	settings := settingsFor(port, roots)
	settings.User, settings.Password = "", ""
	result, err := Send(context.Background(), settings, "someone@example.test", "subject", "body")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if result.Queued == "" {
		t.Error("the server took the message with no queue id")
	}
	for _, line := range server.transcript() {
		if strings.HasPrefix(strings.ToUpper(line), "AUTH") {
			t.Errorf("the client authenticated with no credentials: %s", line)
		}
	}
}

// Port 465 is the one gomail turns implicit TLS on for, and so the one this
// sender does too: the platform sends what a project's auth sends.
func TestSendSpeaksTLSFromTheFirstByteOnPort465(t *testing.T) {
	server := newFakeServer(t)
	server.implicitTLS = true
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		server.serve(conn)
	}()

	settings := settingsFor(listener.Addr().(*net.TCPAddr).Port, server.root)
	settings.Port = 465
	settings.Host = "127.0.0.1"
	result, err := sendTo(context.Background(), settings, listener.Addr().String(), 10*time.Second,
		"someone@example.test", "subject", "body")
	if err != nil {
		t.Fatalf("sendTo: %v", err)
	}
	if result.Queued == "" {
		t.Errorf("the server took no message: %v", result.Replies)
	}
	// No STARTTLS was asked for: the connection was encrypted from the start.
	for _, line := range server.transcript() {
		if strings.HasPrefix(strings.ToUpper(line), "STARTTLS") {
			t.Error("the client asked for STARTTLS on an implicit-TLS port")
		}
	}
}

// Port 2587, Resend's other STARTTLS one, is not 465, so it starts in the clear
// and upgrades: a provider's ports are what the configuration carries.
func TestImplicitTLSIsPort465Alone(t *testing.T) {
	for port, want := range map[int]bool{465: true, 587: false, 2587: false, 2465: false, 25: false} {
		if got := implicitTLS(port); got != want {
			t.Errorf("implicitTLS(%d) = %v, want %v", port, got, want)
		}
	}
}

func TestSendWithoutAServerOrASenderIsRefused(t *testing.T) {
	cases := []struct {
		name     string
		settings Settings
		to       string
		want     string
	}{
		{"no host", Settings{From: "a@b.test"}, "c@d.test", "no mail server"},
		{"no sender", Settings{Host: "smtp.example.test", Port: 587}, "c@d.test", "no sender address"},
		{"no recipient", Settings{Host: "smtp.example.test", Port: 587, From: "a@b.test"}, "", "no recipient"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := Send(context.Background(), test.settings, test.to, "subject", "body")
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Send = %v, want %q", err, test.want)
			}
		})
	}
}

// A message is what an RFC 5322 reader expects: a date, the addresses, and the
// body's newlines as the wire wants them.
func TestTheMessageIsWellFormed(t *testing.T) {
	body := message(Settings{From: "noreply@example.test", FromName: "Sibilla"}, "someone@example.test", "Hello", "line one\nline two\n")
	text := string(body)
	for _, want := range []string{
		"From: Sibilla <noreply@example.test>\r\n",
		"To: someone@example.test\r\n",
		"Subject: Hello\r\n",
		"Date: ",
		"MIME-Version: 1.0\r\n",
		"\r\nline one\r\nline two\r\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the message does not hold %q:\n%s", want, text)
		}
	}
	// No bare newline: SMTP carries CRLF, and a bare one is what a server
	// rewrites or refuses.
	for i, char := range text {
		if char == '\n' && (i == 0 || text[i-1] != '\r') {
			t.Errorf("the message has a bare newline at %d:\n%q", i, text)
		}
	}
}

func TestQueueIDReadsWhatServersAnswer(t *testing.T) {
	cases := []struct{ reply, want string }{
		{"250 2.0.0 Ok: queued as 4Wx7Yz1", "4Wx7Yz1"},
		{"250 2.0.0 Ok: queued as 4Wx7Yz1 (some text)", "4Wx7Yz1 (some text"},
		{"250 Message accepted", "Message accepted"},
		{"250-accepted", ""},
	}
	for _, test := range cases {
		if got := queueID([]string{"220 ready", test.reply}); got != test.want {
			t.Errorf("queueID(%q) = %q, want %q", test.reply, got, test.want)
		}
	}
	if got := queueID(nil); got != "" {
		t.Errorf("queueID(nil) = %q, want empty", got)
	}
}

func TestPortsAndHostsAreAddresses(t *testing.T) {
	if got := net.JoinHostPort("smtp.resend.com", strconv.Itoa(587)); got != "smtp.resend.com:587" {
		t.Errorf("address = %q", got)
	}
}
