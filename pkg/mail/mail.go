// Package mail 是邮件渠道驱动（go-mail）：模板嵌入二进制，
// Sender 接口由使用方（services/account）定义并注入，测试里换成记录型假实现。
package mail

import (
	"context"
	"fmt"
	"time"

	gomail "github.com/wneessen/go-mail"
)

// Message 是一封待发送的邮件：纯文本正文（v1 的模板只有纯文本）。
type Message struct {
	To      string
	Subject string
	Body    string
}

// SMTPConfig 是生产装配用的 SMTP 账号，取值来自配置的 mail.smtp。
type SMTPConfig struct {
	Host       string
	Port       int
	Username   string
	Password   string
	From       string
	Encryption string // starttls | smtps | none
}

// sendTimeout 是单次发信的上限：注册与找回都是同步发信，不能拖住请求太久。
const sendTimeout = 10 * time.Second

// SMTPSender 通过 SMTP 发信。它的 Send 方法满足 services/account
// 定义的 MailSender 接口（接口定义在使用方）。
type SMTPSender struct {
	cfg SMTPConfig
}

// NewSMTPSender 返回使用给定账号的发信器。构造时不连接，
// 连接失败发生在每次 Send。
func NewSMTPSender(cfg SMTPConfig) *SMTPSender {
	return &SMTPSender{cfg: cfg}
}

// Send 发送一封纯文本邮件。加密方式：starttls 在 587 上必须升级成功，
// smtps 走 465 隐式 TLS，none 只在内网/本机调试时使用。
func (s *SMTPSender) Send(ctx context.Context, msg Message) error {
	opts := []gomail.Option{
		gomail.WithPort(s.cfg.Port),
		gomail.WithTimeout(sendTimeout),
	}
	switch s.cfg.Encryption {
	case "smtps":
		opts = append(opts, gomail.WithSSL())
	case "none":
		opts = append(opts, gomail.WithTLSPolicy(gomail.NoTLS))
	case "starttls", "":
		opts = append(opts, gomail.WithTLSPolicy(gomail.TLSMandatory))
	default:
		return fmt.Errorf("mail.smtp.encryption 取值 %q 不合法，必须是 starttls、smtps 或 none", s.cfg.Encryption)
	}
	if s.cfg.Username != "" {
		opts = append(opts,
			gomail.WithSMTPAuth(gomail.SMTPAuthPlain),
			gomail.WithUsername(s.cfg.Username),
			gomail.WithPassword(s.cfg.Password),
		)
	}
	client, err := gomail.NewClient(s.cfg.Host, opts...)
	if err != nil {
		return fmt.Errorf("failed to create mail client: %w", err)
	}
	m := gomail.NewMsg()
	if err := m.From(s.cfg.From); err != nil {
		return fmt.Errorf("发件人地址不合法 %q: %w", s.cfg.From, err)
	}
	if err := m.To(msg.To); err != nil {
		return fmt.Errorf("收件人地址不合法 %q: %w", msg.To, err)
	}
	m.Subject(msg.Subject)
	m.SetBodyString(gomail.TypeTextPlain, msg.Body)
	if err := client.DialAndSendWithContext(ctx, m); err != nil {
		return fmt.Errorf("failed to send mail to %s: %w", msg.To, err)
	}
	return nil
}
