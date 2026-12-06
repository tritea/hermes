package mail

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeOverride 是可控的数据库覆盖。
type fakeOverride struct {
	cfg SMTPConfig
	ok  bool
	err error
}

func (f fakeOverride) SMTPOverride(context.Context) (SMTPConfig, bool, error) {
	return f.cfg, f.ok, f.err
}

// recordingSender 记下收到的配置与邮件（Provider 的假发信器）。
type recordingSender struct {
	cfg     SMTPConfig
	msgs    []Message
	sendErr error
}

func (s *recordingSender) Send(_ context.Context, msg Message) error {
	s.msgs = append(s.msgs, msg)
	return s.sendErr
}

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// baseConfig 是配置里的兜底 SMTP。
func baseConfig() SMTPConfig {
	return SMTPConfig{
		Host: "smtp.config", Port: 587, Username: "config-user",
		Password: "config-pass", From: "Hermes <config@x.test>", Encryption: "starttls",
	}
}

// TestProvider_OverrideWinsAndFallsBack：覆盖里的非空字段胜出，缺项
// 回退配置（api.md 第 13 节的 SMTP 运行时覆盖）。
func TestProvider_OverrideWinsAndFallsBack(t *testing.T) {
	override := SMTPConfig{
		Host: "smtp.override", Port: 2525, Username: "override-user",
		Encryption: "smtps", // Password 与 From 缺省，应回退配置
	}
	p := NewProvider(baseConfig(), fakeOverride{cfg: override, ok: true}, quietLog())
	var recorded []SMTPConfig
	p.newSender = func(cfg SMTPConfig) Sender {
		recorded = append(recorded, cfg)
		return &recordingSender{cfg: cfg}
	}

	require.NoError(t, p.Send(context.Background(), Message{To: "u@x.test", Subject: "s", Body: "b"}))
	require.Len(t, recorded, 1)
	assert.Equal(t, SMTPConfig{
		Host: "smtp.override", Port: 2525, Username: "override-user",
		Password: "config-pass", From: "Hermes <config@x.test>", Encryption: "smtps",
	}, recorded[0])
}

// TestProvider_FallsBackOnMissingOverrideOrReadError：没有覆盖或读取失败
// 时用配置发信（失败即退回，不让发信整体不可用）。
func TestProvider_FallsBackOnMissingOverrideOrReadError(t *testing.T) {
	cases := []struct {
		name     string
		override OverrideReader
	}{
		{name: "no_override", override: fakeOverride{ok: false}},
		{name: "read_error", override: fakeOverride{ok: false, err: errors.New("db down")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProvider(baseConfig(), tc.override, quietLog())
			var recorded SMTPConfig
			p.newSender = func(cfg SMTPConfig) Sender {
				recorded = cfg
				return &recordingSender{}
			}
			require.NoError(t, p.Send(context.Background(), Message{To: "u@x.test"}))
			assert.Equal(t, baseConfig(), recorded)
		})
	}
}

// TestProvider_ReusesSenderUntilConfigChanges：同一生效配置复用发信器，
// 覆盖变化时重建。
func TestProvider_ReusesSenderUntilConfigChanges(t *testing.T) {
	reader := &mutableOverride{cfg: SMTPConfig{Host: "one"}}
	p := NewProvider(baseConfig(), reader, quietLog())
	calls := 0
	p.newSender = func(cfg SMTPConfig) Sender {
		calls++
		return &recordingSender{}
	}
	ctx := context.Background()
	require.NoError(t, p.Send(ctx, Message{}))
	require.NoError(t, p.Send(ctx, Message{}))
	assert.Equal(t, 1, calls, "配置没变时复用发信器")

	reader.cfg = SMTPConfig{Host: "two"}
	require.NoError(t, p.Send(ctx, Message{}))
	assert.Equal(t, 2, calls, "配置变化后重建发信器")
}

// mutableOverride 允许用例中途换覆盖。
type mutableOverride struct {
	cfg SMTPConfig
}

func (m *mutableOverride) SMTPOverride(context.Context) (SMTPConfig, bool, error) {
	return m.cfg, true, nil
}

// fakeCodec 是记录级加密的最小编码器：前缀标记密文，测试口令不落明文。
type fakeCodec struct{}

func (fakeCodec) Seal(_, _, _, _ string, plaintext []byte) ([]byte, error) {
	return append([]byte("sealed:"), plaintext...), nil
}

func (fakeCodec) Open(_, _, _, _ string, blob []byte) ([]byte, error) {
	return []byte(strings.TrimPrefix(string(blob), "sealed:")), nil
}

// TestSMTPOverride_RoundTripAndHidesPassword：覆盖编码后口令不是明文，
// 解码后原样还原；空口令不写入（回退配置）。
func TestSMTPOverride_RoundTripAndHidesPassword(t *testing.T) {
	cfg := SMTPConfig{
		Host: "smtp.override", Port: 2525, Username: "u", Password: "super-secret",
		From: "Hermes <h@x.test>", Encryption: "starttls",
	}
	value, err := SMTPOverrideToSetting(cfg, fakeCodec{})
	require.NoError(t, err)
	require.NotContains(t, value["password"], "super-secret", "口令必须是密文")
	blob, err := base64.StdEncoding.DecodeString(value["password"].(string))
	require.NoError(t, err)
	assert.Equal(t, "sealed:super-secret", string(blob))

	decoded, ok, err := SMTPOverrideFromSetting(value, fakeCodec{})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, cfg, decoded)

	// 空口令不落库：缺项由发信时回退配置。
	noPass := cfg
	noPass.Password = ""
	value, err = SMTPOverrideToSetting(noPass, fakeCodec{})
	require.NoError(t, err)
	_, hasPassword := value["password"]
	assert.False(t, hasPassword)
}

// TestSMTPOverrideFromSetting_EmptyAndNumeric：nil/全空按“没有覆盖”，
// JSON 读回的 float64 端口能还原。
func TestSMTPOverrideFromSetting_EmptyAndNumeric(t *testing.T) {
	_, ok, err := SMTPOverrideFromSetting(nil, fakeCodec{})
	require.NoError(t, err)
	assert.False(t, ok)

	_, ok, err = SMTPOverrideFromSetting(map[string]any{}, fakeCodec{})
	require.NoError(t, err)
	assert.False(t, ok)

	cfg, ok, err := SMTPOverrideFromSetting(map[string]any{
		"host": "smtp.x", "port": float64(465), "encryption": "smtps",
	}, fakeCodec{})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 465, cfg.Port)
	assert.Equal(t, "smtps", cfg.Encryption)
}
