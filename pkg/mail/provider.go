package mail

import (
	"context"
	"log/slog"
	"sync"
)

// OverrideReader 提供数据库里的 SMTP 覆盖（api.md 第 13 节）。
// 返回 false 表示没有覆盖；错误表示读取或解密失败，Provider 会回退到配置。
type OverrideReader interface {
	SMTPOverride(ctx context.Context) (SMTPConfig, bool, error)
}

// Sender 是一封邮件的发送能力（SMTPSender 的通用形态，测试可替换）。
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// Provider 是运行时解析 SMTP 配置的发信器：每次发送先读数据库覆盖，
// 覆盖里的非空字段胜出，缺项回退到配置，再按合并结果构造/复用发信器。
// 配置或覆盖变化时自动重建发信器；读取覆盖失败时按配置发信（失败即退回）。
type Provider struct {
	base      SMTPConfig
	overrides OverrideReader
	log       *slog.Logger

	mu        sync.Mutex
	cached    Sender
	cachedCfg SMTPConfig
	hasCache  bool

	// newSender 是发信器工厂：生产用 SMTPSender，测试注入记录型假实现。
	newSender func(SMTPConfig) Sender
}

// NewProvider 返回使用配置为兜底、按次解析数据库覆盖的发信器。
func NewProvider(base SMTPConfig, overrides OverrideReader, log *slog.Logger) *Provider {
	if log == nil {
		log = slog.Default()
	}
	return &Provider{
		base:      base,
		overrides: overrides,
		log:       log,
		newSender: func(cfg SMTPConfig) Sender { return NewSMTPSender(cfg) },
	}
}

// Send 解析当前生效的 SMTP 配置并发送一封邮件。
func (p *Provider) Send(ctx context.Context, msg Message) error {
	return p.senderFor(p.effective(ctx)).Send(ctx, msg)
}

// effective 计算当前生效的配置：数据库覆盖优先，缺项回退配置。
func (p *Provider) effective(ctx context.Context) SMTPConfig {
	if p.overrides == nil {
		return p.base
	}
	override, ok, err := p.overrides.SMTPOverride(ctx)
	if err != nil {
		// 读不到覆盖不该让发信整体失败：按配置继续（失败即退回）。
		p.log.Warn("failed to read SMTP override; using config", "err", err)
		return p.base
	}
	if !ok {
		return p.base
	}
	return MergeSMTP(p.base, override)
}

// senderFor 返回匹配该配置的发信器：配置没变就复用，变了就重建。
func (p *Provider) senderFor(cfg SMTPConfig) Sender {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hasCache && p.cachedCfg == cfg {
		return p.cached
	}
	p.cached = p.newSender(cfg)
	p.cachedCfg = cfg
	p.hasCache = true
	return p.cached
}
