package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeSMTPServer struct {
	ln           net.Listener
	advertiseTLS bool
	implicitTLS  bool
	tlsConfig    *tls.Config
	wg           sync.WaitGroup
	done         chan struct{}
	mu           sync.Mutex
	authSeen     bool
	authAfterTLS bool
	mailFrom     string
	rcptTo       string
	data         string
}

func newFakeSMTPServer(t *testing.T, advertiseTLS bool, tlsConfig *tls.Config) *fakeSMTPServer {
	t.Helper()
	return newFakeSMTPServerMode(t, advertiseTLS, false, tlsConfig)
}

func newFakeSMTPServerMode(t *testing.T, advertiseTLS, implicitTLS bool, tlsConfig *tls.Config) *fakeSMTPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeSMTPServer{
		ln:           ln,
		advertiseTLS: advertiseTLS,
		implicitTLS:  implicitTLS,
		tlsConfig:    tlsConfig,
		done:         make(chan struct{}),
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer close(s.done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		s.handle(conn)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		s.wg.Wait()
	})
	return s
}

func (s *fakeSMTPServer) handle(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)
	writeLine := func(line string) bool {
		if _, err := writer.WriteString(line + "\r\n"); err != nil {
			return false
		}
		return writer.Flush() == nil
	}
	tlsActive := false
	if s.implicitTLS {
		tlsConn := tls.Server(conn, s.tlsConfig)
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		conn = tlsConn
		reader = bufio.NewReader(conn)
		writer = bufio.NewWriter(conn)
		tlsActive = true
	}
	if !writeLine("220 localhost ESMTP") {
		return
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			if s.advertiseTLS {
				writeLine("250-localhost")
				writeLine("250-STARTTLS")
				writeLine("250 AUTH PLAIN")
			} else {
				writeLine("250-localhost")
				writeLine("250 AUTH PLAIN")
			}
		case upper == "STARTTLS":
			if !s.advertiseTLS {
				writeLine("502 Command not implemented")
				continue
			}
			if !writeLine("220 Ready to start TLS") {
				return
			}
			tlsConn := tls.Server(conn, s.tlsConfig)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			reader = bufio.NewReader(conn)
			writer = bufio.NewWriter(conn)
			tlsActive = true
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			s.mu.Lock()
			s.authSeen = true
			s.authAfterTLS = tlsActive
			s.mu.Unlock()
			writeLine("235 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			s.mu.Lock()
			s.mailFrom = strings.TrimSpace(commandArgument(cmd))
			s.mu.Unlock()
			writeLine("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			s.mu.Lock()
			s.rcptTo = strings.TrimSpace(commandArgument(cmd))
			s.mu.Unlock()
			writeLine("250 OK")
		case upper == "DATA":
			writeLine("354 End data with <CR><LF>.<CR><LF>")
			var data strings.Builder
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if line == ".\r\n" || line == ".\n" {
					break
				}
				data.WriteString(line)
			}
			s.mu.Lock()
			s.data = data.String()
			s.mu.Unlock()
			writeLine("250 OK")
		case upper == "QUIT":
			writeLine("221 Bye")
			return
		case upper == "RSET", upper == "NOOP":
			writeLine("250 OK")
		default:
			writeLine("250 OK")
		}
	}
}

func commandArgument(cmd string) string {
	idx := strings.Index(cmd, ":")
	if idx == -1 {
		return ""
	}
	value := strings.TrimSpace(cmd[idx+1:])
	value = strings.TrimPrefix(value, "<")
	return strings.TrimSuffix(value, ">")
}

func testCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func testSenderConfig(host string, port int) Config {
	return Config{
		SMTPHost:       host,
		SMTPPort:       port,
		SMTPFrom:       "jobs@example.com",
		SMTPFromName:   "Jobs",
		SMTPUsername:   "user",
		SMTPPassword:   "secret",
		DialTimeout:    2 * time.Second,
		MessageTimeout: 5 * time.Second,
	}
}

func TestSMTPSenderStartTLSAuthAndDelivery(t *testing.T) {
	cert, pool := testCertificate(t)
	server := newFakeSMTPServer(t, true, &tls.Config{Certificates: []tls.Certificate{cert}})
	host, portStr, _ := net.SplitHostPort(server.ln.Addr().String())
	port := mustAtoi(t, portStr)

	sender := NewSMTPSender(testSenderConfig(host, port))
	sender.tlsConfig = func(host string) *tls.Config {
		return &tls.Config{ServerName: host, RootCAs: pool}
	}

	env := Envelope{
		ID:      "msg-1",
		Type:    TypeJobNotification,
		To:      "hr@example.com",
		Subject: "Application",
		HTML:    "<p>Hello</p>",
	}
	if err := sender.Send(context.Background(), env); err != nil {
		t.Fatalf("send failed: %v", err)
	}
	select {
	case <-server.done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server")
	}

	server.mu.Lock()
	defer server.mu.Unlock()
	if !server.authSeen || !server.authAfterTLS {
		t.Fatalf("expected AUTH after STARTTLS, got seen=%v afterTLS=%v", server.authSeen, server.authAfterTLS)
	}
	if server.mailFrom != "jobs@example.com" {
		t.Fatalf("unexpected MAIL FROM: %q", server.mailFrom)
	}
	if server.rcptTo != "hr@example.com" {
		t.Fatalf("unexpected RCPT TO: %q", server.rcptTo)
	}
	if !strings.Contains(server.data, "Subject: Application") || !strings.Contains(server.data, "Hello") {
		t.Fatalf("unexpected DATA: %q", server.data)
	}
}

func TestSMTPSenderImplicitTLSAuthAndDelivery(t *testing.T) {
	cert, pool := testCertificate(t)
	server := newFakeSMTPServerMode(t, false, true, &tls.Config{Certificates: []tls.Certificate{cert}})
	host, portStr, _ := net.SplitHostPort(server.ln.Addr().String())
	port := mustAtoi(t, portStr)

	cfg := testSenderConfig(host, port)
	cfg.SMTPTLSMode = "implicit"
	sender := NewSMTPSender(cfg)
	sender.tlsConfig = func(host string) *tls.Config {
		return &tls.Config{ServerName: host, RootCAs: pool}
	}

	env := Envelope{
		ID:      "msg-implicit",
		Type:    TypeOTP,
		To:      "user@example.com",
		Subject: "Code",
		HTML:    "<p>123456</p>",
	}
	if err := sender.Send(context.Background(), env); err != nil {
		t.Fatalf("send failed: %v", err)
	}
	select {
	case <-server.done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server")
	}

	server.mu.Lock()
	defer server.mu.Unlock()
	if !server.authSeen || !server.authAfterTLS {
		t.Fatalf("expected AUTH over implicit TLS, got seen=%v afterTLS=%v", server.authSeen, server.authAfterTLS)
	}
	if server.mailFrom != "jobs@example.com" {
		t.Fatalf("unexpected MAIL FROM: %q", server.mailFrom)
	}
	if server.rcptTo != "user@example.com" {
		t.Fatalf("unexpected RCPT TO: %q", server.rcptTo)
	}
	if !strings.Contains(server.data, "Subject: Code") || !strings.Contains(server.data, "123456") {
		t.Fatalf("unexpected DATA: %q", server.data)
	}
}

func TestSMTPSenderFailsWithoutStartTLSAndNeverAuthenticates(t *testing.T) {
	server := newFakeSMTPServer(t, false, nil)
	host, portStr, _ := net.SplitHostPort(server.ln.Addr().String())
	port := mustAtoi(t, portStr)

	sender := NewSMTPSender(testSenderConfig(host, port))
	env := Envelope{Type: TypeOTP, To: "user@example.com", Subject: "Code", HTML: "<p>1</p>"}
	err := sender.Send(context.Background(), env)
	if err == nil || !strings.Contains(err.Error(), "starttls") {
		t.Fatalf("expected starttls error, got %v", err)
	}
	select {
	case <-server.done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server")
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.authSeen {
		t.Fatal("AUTH must not be sent when STARTTLS is unavailable")
	}
}

func mustAtoi(t *testing.T, value string) int {
	t.Helper()
	var result int
	for _, r := range value {
		if r < '0' || r > '9' {
			t.Fatalf("invalid int %q", value)
		}
		result = result*10 + int(r-'0')
	}
	return result
}
