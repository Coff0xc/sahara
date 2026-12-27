package notify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/smtp"
	"net/textproto"
	"slices"
	"strings"
	"time"
)

const mailSubject = "Sahara security notification"

type mailContent struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

func (r *mailRelay) message(id string, created float64, body []byte) ([]byte, error) {
	var content mailContent
	if json.Unmarshal(body, &content) != nil || content.Subject != mailSubject || len(content.Text) == 0 || len(content.Text) > 2048 {
		return nil, errPayload
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Date: %s\r\nFrom: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%x@%s>\r\n",
		time.Unix(int64(created), 0).UTC().Format(time.RFC1123Z), r.from, r.to, mailSubject, sha256.Sum256([]byte(id)), r.domain)
	buf.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(content.Text + "\r\n"))
	for len(encoded) > 0 {
		n := min(76, len(encoded))
		buf.WriteString(encoded[:n])
		buf.WriteString("\r\n")
		encoded = encoded[n:]
	}
	return buf.Bytes(), nil
}

// Cap all inbound traffic including TLS certificates and multiline replies.
type boundedMailConn struct {
	net.Conn
	reader io.Reader
}

func (c *boundedMailConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// Return a closed error vocabulary, never remote response text. A lost
// final DATA reply is ambiguous and requires operator review before replay.
func mailFailure(err error, stage string) (string, bool) {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		if reply.Code >= 400 && reply.Code < 500 {
			return "smtp_temporary", false
		}
		if reply.Code >= 500 && reply.Code < 600 {
			switch stage {
			case "recipient":
				return "smtp_recipient_rejected", true
			case "auth":
				return "smtp_auth", true
			}
			return "smtp_rejected", true
		}
	}
	if stage == "receipt" {
		return "smtp_receipt_unknown", true
	}
	return "smtp_transport", false
}

func (m *Manager) sendMail(ctx context.Context, id string, created float64, body []byte) (string, bool) {
	r := m.mail
	if r == nil {
		return "key_unavailable", true
	}
	message, err := r.message(id, created, body)
	if err != nil {
		return "payload_invalid", true
	}
	defer clear(message)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := m.mailDial(ctx, "tcp", net.JoinHostPort(r.relay, "465"))
	if err != nil {
		return "smtp_transport", false
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if raw.SetDeadline(deadline) != nil {
		return "smtp_transport", false
	}
	secure := tls.Client(&boundedMailConn{raw, io.LimitReader(raw, 256<<10)}, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: r.relay, RootCAs: m.mailRoots})
	if err = secure.HandshakeContext(ctx); err != nil {
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) {
			return "smtp_certificate", true
		}
		return "smtp_tls", false
	}
	client, err := smtp.NewClient(secure, r.relay)
	if err != nil {
		return mailFailure(err, "greeting")
	}
	defer client.Close()
	if err = client.Hello("sahara.invalid"); err != nil {
		return mailFailure(err, "hello")
	}
	if r.username != "" {
		ok, auth := client.Extension("AUTH")
		if !ok || !slices.Contains(strings.Fields(strings.ToUpper(auth)), "PLAIN") {
			return "smtp_auth", true
		}
		if err = client.Auth(smtp.PlainAuth("", r.username, r.password, r.relay)); err != nil {
			return mailFailure(err, "auth")
		}
	}
	if err = client.Mail(r.from); err != nil {
		return mailFailure(err, "sender")
	}
	if err = client.Rcpt(r.to); err != nil {
		return mailFailure(err, "recipient")
	}
	data, err := client.Data()
	if err != nil {
		return mailFailure(err, "data")
	}
	if _, err = data.Write(message); err != nil {
		return mailFailure(err, "data")
	}
	if err = data.Close(); err != nil {
		return mailFailure(err, "receipt")
	}
	// A QUIT failure must never duplicate a message already accepted.
	_ = client.Quit()
	return "", false
}
