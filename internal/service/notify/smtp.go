package notify

import (
	"crypto/tls"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"
)

// LoadSMTPConfigFromEnv loads optional SMTP settings from PHG_SMTP_* environment variables.
func LoadSMTPConfigFromEnv() SMTPConfig {
	port := 587
	if raw := strings.TrimSpace(os.Getenv("PHG_SMTP_PORT")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 && p <= 65535 {
			port = p
		}
	}
	host := strings.TrimSpace(os.Getenv("PHG_SMTP_HOST"))
	user := strings.TrimSpace(os.Getenv("PHG_SMTP_USER"))
	pass := os.Getenv("PHG_SMTP_PASS")
	from := strings.TrimSpace(os.Getenv("PHG_SMTP_FROM"))
	if from == "" {
		from = user
	}
	return SMTPConfig{
		Host: host,
		Port: port,
		User: user,
		Pass: pass,
		From: from,
	}
}

// sendEmailSMTP sends a UTF-8 plain text email via stdlib net/smtp with bounded dial/IO timeouts.
func sendEmailSMTP(cfg SMTPConfig, to, subject, body string) error {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return fmt.Errorf("notify: SMTP host not configured")
	}
	port := cfg.Port
	if port <= 0 {
		port = 587
	}
	from := sanitizeHeaderValue(cfg.From)
	if from == "" {
		from = sanitizeHeaderValue(cfg.User)
	}
	if from == "" {
		return fmt.Errorf("notify: SMTP sender address missing")
	}
	cleanTo := sanitizeHeaderValue(to)
	if cleanTo == "" || !strings.Contains(cleanTo, "@") {
		return fmt.Errorf("notify: invalid recipient email")
	}

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: 8 * time.Second}

	var conn net.Conn
	var err error
	if port == 465 {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("notify: smtp dial %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("notify: smtp client: %w", err)
	}
	defer func() {
		_ = client.Quit()
		_ = client.Close()
	}()

	if port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{
				ServerName: host,
				MinVersion: tls.VersionTLS12,
			}); err != nil {
				return fmt.Errorf("notify: smtp starttls: %w", err)
			}
		}
	}

	if cfg.User != "" {
		auth := smtp.PlainAuth("", cfg.User, cfg.Pass, host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("notify: smtp auth: %w", err)
		}
	}

	if err := client.Mail(from); err != nil {
		return fmt.Errorf("notify: smtp MAIL FROM: %w", err)
	}
	if err := client.Rcpt(cleanTo); err != nil {
		return fmt.Errorf("notify: smtp RCPT TO: %w", err)
	}
	wc, err := client.Data()
	if err != nil {
		return fmt.Errorf("notify: smtp DATA: %w", err)
	}

	encodedSubject := mime.QEncoding.Encode("utf-8", sanitizeHeaderValue(subject))
	msg := fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		from, cleanTo, encodedSubject, body,
	)
	if _, err := wc.Write([]byte(msg)); err != nil {
		_ = wc.Close()
		return fmt.Errorf("notify: smtp write: %w", err)
	}
	if err := wc.Close(); err != nil {
		return fmt.Errorf("notify: smtp close data: %w", err)
	}
	return nil
}

func sanitizeHeaderValue(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	return strings.TrimSpace(v)
}
