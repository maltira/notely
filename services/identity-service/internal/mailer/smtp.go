package mailer

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

const defaultSMTPTimeout = 10 * time.Second

// Sender описывает отправку сервисных писем (2FA-коды и сброс пароля).
type Sender interface {
	SendTwoFactorCode(ctx context.Context, toEmail, code string) error
	SendPasswordReset(ctx context.Context, toEmail, resetLink, token string) error
}

// SMTPSender отправляет письма по SMTP с учётом контекста/таймаута и RFC 2047 кодирования Subject.
type SMTPSender struct {
	host string
	port int
	from string
	pass string
}

func NewSMTPSender(host string, port int, from, pass string) *SMTPSender {
	return &SMTPSender{
		host: host,
		port: port,
		from: from,
		pass: pass,
	}
}

func (s *SMTPSender) SendTwoFactorCode(ctx context.Context, toEmail, code string) error {
	subject := "Код подтверждения входа Notely"
	body := fmt.Sprintf("Ваш одноразовый код для входа в Notely: %s\r\n\r\nЕсли вы не запрашивали вход, просто проигнорируйте это письмо.", code)
	return s.send(ctx, toEmail, subject, body)
}

func (s *SMTPSender) SendPasswordReset(ctx context.Context, toEmail, resetLink, token string) error {
	subject := "Сброс пароля Notely"
	body := fmt.Sprintf("Для сброса пароля перейдите по ссылке:\r\n%s\r\n\r\nКод сброса: %s\r\nЕсли вы не запрашивали сброс пароля, проигнорируйте это письмо.", resetLink, token)
	return s.send(ctx, toEmail, subject, body)
}

func (s *SMTPSender) send(ctx context.Context, to, subject, body string) error {
	if strings.ContainsAny(to, "\r\n") || strings.ContainsAny(s.from, "\r\n") {
		return errors.New("invalid email header characters")
	}

	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultSMTPTimeout)
		defer cancel()
		deadline, _ = ctx.Deadline()
	}

	addr := net.JoinHostPort(s.host, strconv.Itoa(s.port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("smtp dial %s: %w", addr, err)
	}
	_ = conn.SetDeadline(deadline)

	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp new client: %w", err)
	}
	defer func() { _ = client.Close() }()

	if s.pass != "" {
		if err := client.Auth(smtp.PlainAuth("", s.from, s.pass, s.host)); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := client.Mail(s.from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("smtp rcpt to: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}

	encodedSubject := mime.QEncoding.Encode("utf-8", subject)
	msg := fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		s.from, to, encodedSubject, body,
	)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	return client.Quit()
}
