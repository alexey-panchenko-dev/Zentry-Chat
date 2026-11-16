package auth

import (
	"context"
	"crypto/tls"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strings"
	"time"
)

// SMTPMailer supports STARTTLS (587), implicit TLS (465), and loopback-only
// unencrypted delivery for a local test mailbox. No codes are logged.
type SMTPMailer struct {
	Host, Port, Username, Password, From string
	AllowInsecure                        bool
}

func MailerFromEnv() ResetMailer {
	host := strings.TrimSpace(os.Getenv("SMTP_HOST"))
	from := strings.TrimSpace(os.Getenv("SMTP_FROM"))
	if host == "" || from == "" {
		return nil
	}
	parsed, err := mail.ParseAddress(from)
	if err != nil || parsed.Address != from {
		return nil
	}
	port := os.Getenv("SMTP_PORT")
	if port == "" {
		port = "587"
	}
	return &SMTPMailer{Host: host, Port: port, Username: os.Getenv("SMTP_USERNAME"), Password: os.Getenv("SMTP_PASSWORD"), From: from, AllowInsecure: os.Getenv("SMTP_ALLOW_INSECURE") == "true"}
}

func (m *SMTPMailer) SendReset(ctx context.Context, to, code string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	addr := net.JoinHostPort(m.Host, m.Port)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	tlsConfig := &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12}
	if m.Port == "465" {
		secure := tls.Client(conn, tlsConfig)
		if err = secure.HandshakeContext(ctx); err != nil {
			return err
		}
		conn = secure
	}
	client, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if m.Port != "465" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err = client.StartTLS(tlsConfig); err != nil {
				return err
			}
		} else {
			ip := net.ParseIP(m.Host)
			if !m.AllowInsecure && m.Host != "localhost" && (ip == nil || !ip.IsLoopback()) {
				return fmt.Errorf("SMTP server must support TLS")
			}
		}
	}
	if m.Username != "" {
		if err = client.Auth(smtp.PlainAuth("", m.Username, m.Password, m.Host)); err != nil {
			return err
		}
	}
	if err = client.Mail(m.From); err != nil {
		return err
	}
	if err = client.Rcpt(to); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	message := "From: Zently <" + m.From + ">\r\nTo: " + to + "\r\nSubject: " + mime.QEncoding.Encode("utf-8", "Код для изменения пароля Zently") + "\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\nКод для изменения пароля: " + code + "\r\n\r\nКод действует 5 минут и может быть использован один раз.\r\nЕсли вы не запрашивали изменение пароля, проигнорируйте это письмо.\r\n"
	if _, err = writer.Write([]byte(message)); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	// DATA acceptance means delivery was queued; a failed QUIT must not invalidate it.
	_ = client.Quit()
	return nil
}
