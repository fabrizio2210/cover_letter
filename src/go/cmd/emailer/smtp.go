package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"time"
)

// MailSender delivers a validated envelope.
type MailSender interface {
	Send(ctx context.Context, env Envelope) error
}

type SMTPSender struct {
	cfg       Config
	now       func() time.Time
	tlsConfig func(host string) *tls.Config
}

func NewSMTPSender(cfg Config) *SMTPSender {
	return &SMTPSender{
		cfg: cfg,
		now: time.Now,
		tlsConfig: func(host string) *tls.Config {
			return &tls.Config{ServerName: host}
		},
	}
}

func (s *SMTPSender) Send(ctx context.Context, env Envelope) error {
	if err := validateEnvelope(&env); err != nil {
		return err
	}

	address := net.JoinHostPort(s.cfg.SMTPHost, strconv.Itoa(s.cfg.SMTPPort))
	dialer := &net.Dialer{Timeout: s.cfg.DialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("dial smtp: %w", err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(s.cfg.MessageTimeout)); err != nil {
		return fmt.Errorf("set smtp deadline: %w", err)
	}

	clientConn := conn
	if s.cfg.SMTPTLSMode == "implicit" {
		tlsConn := tls.Client(conn, s.tlsConfig(s.cfg.SMTPHost))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("implicit tls: %w", err)
		}
		clientConn = tlsConn
	}

	client, err := smtp.NewClient(clientConn, s.cfg.SMTPHost)
	if err != nil {
		return fmt.Errorf("create smtp client: %w", err)
	}

	if s.cfg.SMTPTLSMode != "implicit" {
		if err := client.StartTLS(s.tlsConfig(s.cfg.SMTPHost)); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
	}
	auth := smtp.PlainAuth("", s.cfg.SMTPUsername, s.cfg.SMTPPassword, s.cfg.SMTPHost)
	if err := client.Auth(auth); err != nil {
		return fmt.Errorf("smtp auth: %w", err)
	}
	if err := client.Mail(s.cfg.SMTPFrom); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	if err := client.Rcpt(env.To); err != nil {
		return fmt.Errorf("smtp rcpt to: %w", err)
	}
	dataWriter, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	message, err := BuildMessage(env, s.cfg.SMTPFrom, s.cfg.SMTPFromName, s.now())
	if err != nil {
		return fmt.Errorf("build message: %w", err)
	}
	if _, err := dataWriter.Write(message); err != nil {
		return fmt.Errorf("smtp write data: %w", err)
	}
	if err := dataWriter.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("smtp quit: %w", err)
	}
	return nil
}
