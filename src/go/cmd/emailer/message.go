package main

import (
	"bytes"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"
)

// BuildMessage renders an RFC 5322 / MIME email for the given envelope.
func BuildMessage(env Envelope, fromAddress, fromName string, now time.Time) ([]byte, error) {
	if containsCRLF(fromAddress) || containsCRLF(fromName) || containsCRLF(env.Subject) {
		return nil, fmt.Errorf("header value contains CR or LF")
	}
	fromAddr, err := mail.ParseAddress(fromAddress)
	if err != nil {
		return nil, fmt.Errorf("invalid from address: %w", err)
	}
	toAddr, err := mail.ParseAddress(env.To)
	if err != nil {
		return nil, fmt.Errorf("invalid to address: %w", err)
	}

	var headers bytes.Buffer
	from := fromAddr.Address
	if strings.TrimSpace(fromName) != "" {
		from = (&mail.Address{Name: fromName, Address: fromAddr.Address}).String()
	}
	headers.WriteString("From: " + from + "\r\n")
	headers.WriteString("To: " + toAddr.Address + "\r\n")
	headers.WriteString("Subject: " + mime.QEncoding.Encode("UTF-8", env.Subject) + "\r\n")
	headers.WriteString("Date: " + now.UTC().Format(time.RFC1123Z) + "\r\n")
	headers.WriteString("MIME-Version: 1.0\r\n")
	if env.ReplyTo != "" {
		replyAddr, err := mail.ParseAddress(env.ReplyTo)
		if err != nil {
			return nil, fmt.Errorf("invalid reply_to address: %w", err)
		}
		headers.WriteString("Reply-To: " + replyAddr.Address + "\r\n")
	}

	if env.Text == "" {
		headers.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
		headers.WriteString("Content-Transfer-Encoding: quoted-printable\r\n")
		headers.WriteString("\r\n")
		if err := writeQuotedPrintable(&headers, []byte(env.HTML)); err != nil {
			return nil, err
		}
		return headers.Bytes(), nil
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	textPart, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"text/plain; charset=UTF-8"},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return nil, err
	}
	if err := writeQuotedPrintable(textPart, []byte(env.Text)); err != nil {
		return nil, err
	}
	htmlPart, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"text/html; charset=UTF-8"},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return nil, err
	}
	if err := writeQuotedPrintable(htmlPart, []byte(env.HTML)); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	headers.WriteString("Content-Type: multipart/alternative; boundary=\"" + writer.Boundary() + "\"\r\n")
	headers.WriteString("\r\n")
	headers.Write(body.Bytes())
	return headers.Bytes(), nil
}

func writeQuotedPrintable(dst interface{ Write([]byte) (int, error) }, content []byte) error {
	w := quotedprintable.NewWriter(dst)
	if _, err := w.Write(content); err != nil {
		return err
	}
	return w.Close()
}
