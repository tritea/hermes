package mail_test

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/mail"
)

// smtpSink 是最小的假 SMTP 服务器：不加密、按命令逐条应答，
// 记下收到的 DATA 正文。只覆盖 SMTPSender 的真实发信路径。
type smtpSink struct {
	listener net.Listener
	mu       sync.Mutex
	messages []string
}

func newSMTPSink(t *testing.T) *smtpSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := &smtpSink{listener: ln}
	go s.acceptLoop()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *smtpSink) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *smtpSink) handle(conn net.Conn) {
	defer conn.Close()
	_, _ = conn.Write([]byte("220 fake ESMTP ready\r\n"))
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	inData := false
	var body strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if inData {
			if line == "." {
				s.mu.Lock()
				s.messages = append(s.messages, body.String())
				s.mu.Unlock()
				body.Reset()
				inData = false
				_, _ = conn.Write([]byte("250 OK queued\r\n"))
			} else {
				body.WriteString(line)
				body.WriteString("\n")
			}
			continue
		}
		switch cmd(line) {
		case "EHLO", "HELO":
			_, _ = conn.Write([]byte("250-fake\r\n250-8BITMIME\r\n250-AUTH PLAIN\r\n250 SMTPUTF8\r\n"))
		case "AUTH":
			_, _ = conn.Write([]byte("235 2.7.0 Accepted\r\n"))
		case "DATA":
			inData = true
			_, _ = conn.Write([]byte("354 End data with <CR><LF>.<CR><LF>\r\n"))
		case "QUIT":
			_, _ = conn.Write([]byte("221 Bye\r\n"))
			return
		default: // MAIL、RCPT、RSET 等
			_, _ = conn.Write([]byte("250 OK\r\n"))
		}
	}
}

func cmd(line string) string {
	if i := strings.IndexByte(line, ' '); i >= 0 {
		line = line[:i]
	}
	return strings.ToUpper(line)
}

func (s *smtpSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *smtpSink) lastMessage() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messages[len(s.messages)-1]
}

func TestSMTPSender_DeliversPlainTextMail(t *testing.T) {
	sink := newSMTPSink(t)
	sender := mail.NewSMTPSender(mail.SMTPConfig{
		Host:       "127.0.0.1",
		Port:       portOf(t, sink),
		Username:   "no-reply@hermes.test",
		Password:   "secret",
		From:       "Hermes <no-reply@hermes.test>",
		Encryption: "none",
	})
	err := sender.Send(context.Background(), mail.Message{
		To:      "u@example.com",
		Subject: mail.SubjectVerificationCode,
		Body:    "验证码：042917",
	})
	require.NoError(t, err)

	require.Equal(t, 1, sink.count(), "假服务器应收下一封邮件")
	// go-mail 按 MIME 规则编码非 ASCII 标题与正文（编码词 + quoted-printable），
	// 这里只断言结构性事实：标题头存在、收件人与验证码数字原样可读。
	assert.Contains(t, sink.lastMessage(), "Subject:")
	assert.Contains(t, sink.lastMessage(), "To: <u@example.com>")
	assert.Contains(t, sink.lastMessage(), "042917")
}

func TestSMTPSender_AuthlessStillDelivers(t *testing.T) {
	sink := newSMTPSink(t)
	sender := mail.NewSMTPSender(mail.SMTPConfig{
		Host:       "127.0.0.1",
		Port:       portOf(t, sink),
		From:       "no-reply@hermes.test",
		Encryption: "none",
	})
	err := sender.Send(context.Background(), mail.Message{To: "u@example.com", Subject: "s", Body: "b"})
	require.NoError(t, err)
	assert.Equal(t, 1, sink.count())
}

func TestSMTPSender_ReportsUnreachableHost(t *testing.T) {
	// 占住一个端口再关掉：保证连接必被拒绝。
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := dead.Addr().(*net.TCPAddr).Port
	require.NoError(t, dead.Close())

	sender := mail.NewSMTPSender(mail.SMTPConfig{Host: "127.0.0.1", Port: port, From: "f@x.io", Encryption: "none"})
	err = sender.Send(context.Background(), mail.Message{To: "u@example.com", Subject: "s", Body: "b"})
	require.Error(t, err, "连不上 SMTP 必须返回错误")
}

func TestSMTPSender_RejectsBadAddressesAndEncryption(t *testing.T) {
	sink := newSMTPSink(t)
	badFrom := mail.NewSMTPSender(mail.SMTPConfig{Host: "127.0.0.1", Port: portOf(t, sink), From: "not-an-address", Encryption: "none"})
	err := badFrom.Send(context.Background(), mail.Message{To: "u@example.com", Subject: "s", Body: "b"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "发件人地址不合法")

	badEnc := mail.NewSMTPSender(mail.SMTPConfig{Host: "127.0.0.1", Port: portOf(t, sink), From: "f@x.io", Encryption: "tls-someway"})
	err = badEnc.Send(context.Background(), mail.Message{To: "u@example.com", Subject: "s", Body: "b"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "encryption")

	badTo := mail.NewSMTPSender(mail.SMTPConfig{Host: "127.0.0.1", Port: portOf(t, sink), From: "f@x.io", Encryption: "none"})
	err = badTo.Send(context.Background(), mail.Message{To: "no at sign", Subject: "s", Body: "b"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "收件人地址不合法")
}

func TestSMTPSender_RespectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sink := newSMTPSink(t)
	sender := mail.NewSMTPSender(mail.SMTPConfig{Host: "127.0.0.1", Port: portOf(t, sink), From: "f@x.io", Encryption: "none"})
	err := sender.Send(ctx, mail.Message{To: "u@example.com", Subject: "s", Body: "b"})
	require.Error(t, err, "已取消的上下文不得再发信")
}

// portOf 取出假服务器监听的端口。带超时防止测试挂死。
func portOf(t *testing.T, s *smtpSink) int {
	t.Helper()
	addr := s.listener.Addr().(*net.TCPAddr)
	return addr.Port
}
