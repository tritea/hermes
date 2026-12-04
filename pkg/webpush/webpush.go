// Package webpush 是浏览器推送渠道驱动（RFC 8291 + VAPID，
// tech-patterns 4.14）：把一条载荷送到一个推送订阅。响应体必须读完并
// 关闭；404/410 以哨兵错误 ErrSubscriptionGone 返回，调用方据此把订阅
// 标为禁用。密钥是 base64url 字符串，直接来自配置（webpush.vapid_*）。
package webpush

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	webpushlib "github.com/SherClockHolmes/webpush-go"
)

// ErrSubscriptionGone 表示推送端已不再接受这条订阅（HTTP 404/410）：
// 订阅过期或被用户撤回，调用方应把订阅行标为禁用。
var ErrSubscriptionGone = errors.New("webpush: subscription gone")

// Subscription 是一条推送订阅的驱动视图：与存储行解耦，
// services 层负责换型（model.PushSubscription → 本结构）。
type Subscription struct {
	Endpoint string
	P256DH   string
	Auth     string
}

// Client 是 VAPID 推送客户端：构造时不连网，每次 Send 独立发一条。
type Client struct {
	subject    string
	publicKey  string
	privateKey string
	ttl        time.Duration
}

// NewClient 按 VAPID 凭据构造客户端。subject 是 mailto: 联系方式，
// 公私钥是 base64url 字符串（webpush.GenerateVAPIDKeys 的产物）。
func NewClient(subject, publicKey, privateKey string) *Client {
	return &Client{subject: subject, publicKey: publicKey, privateKey: privateKey, ttl: sendTTL}
}

// sendTTL 是消息在推送服务里的留存时间：提醒是短时效消息，过了就没意义。
const sendTTL = 60 * time.Second

// Send 把 payload（JSON）送到一条订阅。404/410 返回 ErrSubscriptionGone；
// 其它非 2xx 返回带状态码的错误。响应体读完并关闭（tech-patterns 4.14）。
func (c *Client) Send(ctx context.Context, sub Subscription, payload []byte) error {
	resp, err := webpushlib.SendNotificationWithContext(ctx, payload,
		&webpushlib.Subscription{
			Endpoint: sub.Endpoint,
			Keys:     webpushlib.Keys{Auth: sub.Auth, P256dh: sub.P256DH},
		},
		&webpushlib.Options{
			Subscriber:      c.subject,
			VAPIDPublicKey:  c.publicKey,
			VAPIDPrivateKey: c.privateKey,
			TTL:             int(sendTTL.Seconds()),
			Urgency:         webpushlib.UrgencyHigh,
		})
	if err != nil {
		return fmt.Errorf("webpush: failed to send notification: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound {
		return ErrSubscriptionGone
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webpush: status %d", resp.StatusCode)
	}
	return nil
}

// GenerateVAPIDKeys 生成一对 base64url 的 VAPID 密钥：
// 返回（私钥, 公钥）。部署引导用：生成后填进配置。
func GenerateVAPIDKeys() (privateKey, publicKey string, err error) {
	priv, pub, err := webpushlib.GenerateVAPIDKeys()
	if err != nil {
		return "", "", fmt.Errorf("webpush: failed to generate VAPID keys: %w", err)
	}
	return priv, pub, nil
}
