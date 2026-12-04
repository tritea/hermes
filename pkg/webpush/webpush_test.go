// webpush 用例（tech-patterns 4.14）：用 httptest 假推送端点断言请求
// 形态（payload、TTL/Urgency/VAPID 头）与 404/410 的哨兵错误。
package webpush

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// captured 记录假端点收到的一次请求。
type captured struct {
	header http.Header
	body   []byte
}

// endpointStub 起一个假推送端点：记录请求，按给定状态码回应。
func endpointStub(t *testing.T, status int, mu *sync.Mutex, seen *[]captured) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		*seen = append(*seen, captured{header: r.Header.Clone(), body: raw})
		mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// testSubscriptionKeys 生成一对合法的客户端订阅密钥：webpush-go 在发请求
// 之前就要用它们做内容加密（RFC 8291），残缺的密钥在加密一步就失败。
func testSubscriptionKeys(t *testing.T) (p256dh, auth string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成订阅密钥失败: %v", err)
	}
	pub := elliptic.Marshal(elliptic.P256(), key.PublicKey.X, key.PublicKey.Y)
	authRaw := make([]byte, 16)
	if _, err := rand.Read(authRaw); err != nil {
		t.Fatalf("生成 auth 失败: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(pub), base64.RawURLEncoding.EncodeToString(authRaw)
}

func TestSend_PayloadAndHeaders(t *testing.T) {
	var mu sync.Mutex
	var seen []captured
	srv := endpointStub(t, http.StatusCreated, &mu, &seen)

	priv, pub, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("生成 VAPID 密钥失败: %v", err)
	}
	p256dh, auth := testSubscriptionKeys(t)
	client := NewClient("mailto:ops@hermes.test", pub, priv)
	err = client.Send(context.Background(),
		Subscription{Endpoint: srv.URL + "/push/abc", P256DH: p256dh, Auth: auth},
		[]byte(`{"title":"t","body":"b","url":"/"}`))
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 {
		t.Fatalf("期望 1 次请求，得到 %d", len(seen))
	}
	req := seen[0]
	if len(req.body) == 0 {
		t.Fatalf("载荷为空")
	} // 内容加密后是密文：断言非空即可（RFC 8291 每次随机加密）
	// VAPID 的 Authorization 头必须带 token 形态（tech-patterns 4.14）。
	if got := req.header.Get("Authorization"); len(got) < 20 || !contains(got, "vapid") {
		t.Fatalf("Authorization 头不像 VAPID JWT: %q", got)
	}
	if got := req.header.Get("TTL"); got == "" {
		t.Fatalf("缺少 TTL 头")
	}
	if got := req.header.Get("Urgency"); got != "high" {
		t.Fatalf("Urgency 头应是 high，得到 %q", got)
	}
}

func TestSend_SubscriptionGone(t *testing.T) {
	for _, status := range []int{404, 410} {
		var mu sync.Mutex
		var seen []captured
		srv := endpointStub(t, status, &mu, &seen)
		priv, pub, err := GenerateVAPIDKeys()
		if err != nil {
			t.Fatalf("生成 VAPID 密钥失败: %v", err)
		}
		p256dh, auth := testSubscriptionKeys(t)
		client := NewClient("mailto:ops@hermes.test", pub, priv)
		err = client.Send(context.Background(),
			Subscription{Endpoint: srv.URL, P256DH: p256dh, Auth: auth}, []byte(`{}`))
		if !errors.Is(err, ErrSubscriptionGone) {
			t.Fatalf("status %d 应返回 ErrSubscriptionGone，得到 %v", status, err)
		}
	}
}

func TestSend_OtherStatusesAreErrors(t *testing.T) {
	var mu sync.Mutex
	var seen []captured
	srv := endpointStub(t, http.StatusInternalServerError, &mu, &seen)
	priv, pub, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("生成 VAPID 密钥失败: %v", err)
	}
	p256dh, auth := testSubscriptionKeys(t)
	client := NewClient("mailto:ops@hermes.test", pub, priv)
	err = client.Send(context.Background(),
		Subscription{Endpoint: srv.URL, P256DH: p256dh, Auth: auth}, []byte(`{}`))
	if err == nil || errors.Is(err, ErrSubscriptionGone) {
		t.Fatalf("500 应是普通错误，得到 %v", err)
	}
}

func TestGenerateVAPIDKeys(t *testing.T) {
	priv, pub, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("生成密钥失败: %v", err)
	}
	if len(priv) < 40 || len(pub) < 40 {
		t.Fatalf("密钥长度不像 base64url 的 32 字节: priv=%d pub=%d", len(priv), len(pub))
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
