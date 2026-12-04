package testkit

import (
	"context"
	"regexp"
	"sync"

	"git.podcode.net/podcode/hermes/pkg/mail"
)

// MailRecorder 是记录型假邮件渠道：实现 services/account.MailSender，
// 只把调用记进切片，供断言“邮件是否发出、发给谁、内容是什么”。
type MailRecorder struct {
	mu       sync.Mutex
	messages []mail.Message
}

// NewMailRecorder 返回空的假渠道。
func NewMailRecorder() *MailRecorder {
	return &MailRecorder{}
}

// Send 记下一封邮件，恒定成功。
func (r *MailRecorder) Send(_ context.Context, msg mail.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, msg)
	return nil
}

// Sent 返回已发出的邮件副本（不共享底层数组）。
func (r *MailRecorder) Sent() []mail.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]mail.Message, len(r.messages))
	copy(out, r.messages)
	return out
}

// Reset 清空记录：用例内分段断言时使用。
func (r *MailRecorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = nil
}

// codePattern 从验证码邮件正文里截取验证码：模板行是“验证码：<6 位数字>”。
var codePattern = regexp.MustCompile(`验证码：(\d{6})`)

// LastCode 返回最后一封邮件里的 6 位验证码；没有邮件或没有验证码时返回空串。
// 黑盒用例借此完成“注册 → 收码 → 验证”的全流程。
func (r *MailRecorder) LastCode() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.messages) == 0 {
		return ""
	}
	body := r.messages[len(r.messages)-1].Body
	m := codePattern.FindStringSubmatch(body)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// Last 返回最后一封邮件；没有时第二个返回值是 false。
func (r *MailRecorder) Last() (mail.Message, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.messages) == 0 {
		return mail.Message{}, false
	}
	return r.messages[len(r.messages)-1], true
}
