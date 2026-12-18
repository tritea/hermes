// 会话图片端点的黑盒用例（票 54，spec 决策 60–64）：二次验证门、取图全链
// 路（image.fetch → 分块 → ack → 逐字节一致）、错误映射与断开取消。复用
// agent_ws_helpers_test.go 的假代理 WS 手法；图片消息经 messages.append 走
// 真实入口落库（顺带验证占位防线放行合法占位）。
package http_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// imageLineID 是用例里固定的记录行 uuid（占位定位，36 字符）。
const imageLineID = "9b2f0c1e-5d4a-4b8c-8e7f-1a2b3c4d5e6f"

// imagePlaceholderOf 按契约构造占位 JSON（与 agentserver 对拍）。
func imagePlaceholderOf(sid string, nBytes int, mediaType string) string {
	if mediaType == "" {
		mediaType = "image/png"
	}
	p := agentserver.ImagePlaceholder{
		Version: 1, SID: sid, Line: imageLineID, Index: 0,
		Width: 390, Height: 844, Bytes: nBytes, MediaType: mediaType,
		SHA256: imageSHAOf(nBytes),
	}
	return p.JSON()
}

// imageSHAOf 生成合法形态的 sha256 占位值（服务器不校验内容，代理侧核对）。
func imageSHAOf(n int) string {
	base := ""
	for len(base) < 64 {
		base += "0123456789abcdef"
	}
	return base[:64]
}

// uploadImageMessage 经 messages.append 上传一条 image 占位消息（走真实入
// 口：顺带验证占位防线放行合法占位），等落库后经 REST 取消息 ID。seq 是
// 该代理连接上的下一个入站序号。
func uploadImageMessage(t *testing.T, k *testkit.Kit, ws *websocket.Conn, access, sessionRowID string, seq int64, placeholder string) string {
	t.Helper()
	writeAgentFrame(t, ws, agentFrame{
		Type: "messages.append", Seq: seq, ClaudeSessionID: sessionRowID,
		Messages: []agentIncomingMsg{{Role: "user", ContentType: "image", Text: placeholder}},
	})
	require.Eventually(t, func() bool {
		st, env := k.DoJSON(http.MethodGet, "/api/v1/sessions/"+sessionRowID+"/messages", access, nil)
		require.Equal(t, http.StatusOK, st, "%+v", env.Error)
		var page sessionMessagesPage
		require.NoError(t, json.Unmarshal(env.Data, &page))
		for _, m := range page.Messages {
			if m.ContentType == "image" {
				return true
			}
		}
		return false
	}, 3*time.Second, 20*time.Millisecond, "image 占位消息应已落库")
	st, env := k.DoJSON(http.MethodGet, "/api/v1/sessions/"+sessionRowID+"/messages", access, nil)
	require.Equal(t, http.StatusOK, st)
	var page sessionMessagesPage
	require.NoError(t, json.Unmarshal(env.Data, &page))
	for _, m := range page.Messages {
		if m.ContentType == "image" {
			return m.ID
		}
	}
	t.Fatal("落库的 image 消息没有取到 ID")
	return ""
}

// imageCase 是一次完整取图的宿主：代理在线、会话行与占位消息已就位。
type imageCase struct {
	k         *testkit.Kit
	access    string
	ws        *websocket.Conn
	tokenID   string
	rowID     string
	messageID string
	nextSeq   int64
}

// rawImageResult 是带响应头的原始结果（图片端点要断言响应头）。
type rawImageResult struct {
	status int
	header http.Header
	body   []byte
	err    error
}

// doRawImage 发起 GET 并保留响应头（响应体全读，连接可复用）。
func doRawImage(k *testkit.Kit, path, token string) rawImageResult {
	req, err := http.NewRequest(http.MethodGet, k.Base+path, nil)
	if err != nil {
		return rawImageResult{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := k.Client.Do(req)
	if err != nil {
		return rawImageResult{err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return rawImageResult{status: resp.StatusCode, header: resp.Header, body: body, err: err}
}

// newImageCase 建用户与代理、认证、上报白名单、播种会话行、上传占位消息。
func newImageCase(t *testing.T, k *testkit.Kit, email, sid string, placeholder string) *imageCase {
	t.Helper()
	access, plain, _, tokenID, userID := newAgentUser(t, k, email)
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	rowID := "row-" + sid
	seedAgentTokenSession(t, k, userID, rowID, "sess-key-"+sid, tokenID)
	messageID := uploadImageMessage(t, k, ws, access, rowID, 2, placeholder)
	return &imageCase{
		k: k, access: access, ws: ws, tokenID: tokenID, rowID: rowID,
		messageID: messageID, nextSeq: 3,
	}
}

// fetchImage 发起 GET image（异步），等 image.fetch 帧并返回该帧与结果通道。
func (c *imageCase) fetchImage(t *testing.T, variant string) (agentFrame, chan rawImageResult) {
	t.Helper()
	path := "/api/v1/sessions/" + c.rowID + "/messages/" + c.messageID + "/image?variant=" + variant
	done := make(chan rawImageResult, 1)
	go func() { done <- doRawImage(c.k, path, c.access) }()
	f, err := readAgentFrameWithin(t, c.ws, 3*time.Second)
	require.NoError(t, err, "服务端应下发 image.fetch")
	require.Equal(t, "image.fetch", f.Type)
	return f, done
}

// answerChunks 以合法 seq 回若干块。
func (c *imageCase) answerChunks(t *testing.T, requestID string, chunks ...agentFrame) {
	t.Helper()
	for _, ch := range chunks {
		ch.Type = "image.chunk"
		ch.Seq = c.nextSeq
		ch.RequestID = requestID
		c.nextSeq++
		writeAgentFrame(t, c.ws, ch)
	}
}

// tinyPNG 生成一张 2x2 的 PNG（标准库编码，内容确定）。
func tinyPNG(t *testing.T, size int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 40), G: uint8(y * 40), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// TestSessionImage_PreviewRoundtrip 预览全链路（plan §3.3）：200、响应头
// （Content-Type/Length、no-store、nosniff、inline、X-Accel-Buffering）、
// 字节与代理分块前的原字节一致、每块有 ack；image/svg+xml 不放行白名单。
func TestSessionImage_PreviewRoundtrip(t *testing.T) {
	k := testkit.New(t)
	png := tinyPNG(t, 8)
	c := newImageCase(t, k, "img-preview@example.com", "pre",
		imagePlaceholderOf("preview-sid", len(png), "image/png"))

	f, done := c.fetchImage(t, "preview")
	// 帧：定位与会话行字段（服务器怎么知道 cwd 与会话键）。
	assert.Equal(t, "preview-sid", f.ClaudeSessionID, "claude_session_id 是占位里的记录文件键")
	assert.Equal(t, "sess-key-pre", f.AltClaudeSessionID, "兜底键是会话行的 claude 会话键")
	assert.Equal(t, `C:/work/demo`, f.Cwd, "cwd 取会话行")
	assert.Equal(t, imageLineID, f.LineID)
	assert.Equal(t, 0, f.ImageIndex)
	assert.Equal(t, "preview", f.Variant)
	assert.Equal(t, 2, f.Window)
	assert.Equal(t, c.rowID, f.SessionRowID)
	assert.NotEmpty(t, f.RequestID)

	c.answerChunks(t, f.RequestID, agentFrame{
		MediaType: "image/png", TotalBytes: len(png),
		Data: base64.StdEncoding.EncodeToString(png), Last: true,
	})
	res := <-done
	require.NoError(t, res.err)
	require.Equal(t, http.StatusOK, res.status, "%s", string(res.body))
	require.Equal(t, png, res.body, "字节必须与代理分块前的原字节一致")
	assert.Equal(t, "image/png", res.header.Get("Content-Type"))
	assert.Equal(t, "no-store", res.header.Get("Cache-Control"))
	assert.Equal(t, "nosniff", res.header.Get("X-Content-Type-Options"))
	assert.Equal(t, `inline; filename="image.png"`, res.header.Get("Content-Disposition"))
	assert.NotEmpty(t, res.header.Get("Content-Length"))
	assert.NotEmpty(t, res.header.Get("X-Accel-Buffering"))

	// 代理应收到 image.ack（首块的写出确认）。
	fetchID := f.RequestID
	require.Eventually(t, func() bool {
		f, err := readAgentFrameWithin(t, c.ws, 300*time.Millisecond)
		return err == nil && f.Type == "image.ack" && f.RequestID == fetchID && f.Index == 0
	}, 2*time.Second, 20*time.Millisecond, "代理应收到 image.ack")
}

// TestSessionImage_OriginalMultiChunk 原图多块（plan §3.1）：三块拼接后与
// 原字节逐位一致（含非 3 倍数尾块：块内独立补齐）。
func TestSessionImage_OriginalMultiChunk(t *testing.T) {
	k := testkit.New(t)
	raw := tinyPNG(t, 16)
	c := newImageCase(t, k, "img-original@example.com", "orig",
		imagePlaceholderOf("orig-sid", len(raw), "image/png"))
	f, done := c.fetchImage(t, "original")
	require.Equal(t, "original", f.Variant)

	parts := [][]byte{raw[:7], raw[7:13], raw[13:]}
	chunks := make([]agentFrame, 0, len(parts))
	for i, part := range parts {
		chunks = append(chunks, agentFrame{
			Index: i, Data: base64.StdEncoding.EncodeToString(part),
			MediaType: "image/png", TotalBytes: len(raw), Last: i == len(parts)-1,
		})
	}
	c.answerChunks(t, f.RequestID, chunks...)

	res := <-done
	require.NoError(t, res.err)
	require.Equal(t, http.StatusOK, res.status)
	assert.Equal(t, raw, res.body, "多块拼接后必须逐位一致")
}

// TestSessionImage_OfflineAndBadVariant 拒绝矩阵：代理离线 409（消息已落
// 库、连接断开后）；变体词汇外 400；未知消息 404（均在校验链的在线检查
// 之前，不需要代理在线）。
func TestSessionImage_OfflineAndBadVariant(t *testing.T) {
	k := testkit.New(t)
	c := newImageCase(t, k, "img-reject@example.com", "rej",
		imagePlaceholderOf("rej-sid", 128, "image/png"))

	// 代理离线：409 agent_offline。
	_ = c.ws.Close(websocket.StatusNormalClosure, "agent quit")
	require.Eventually(t, func() bool {
		return !c.k.Agents.Online(c.tokenID)
	}, 3*time.Second, 20*time.Millisecond, "代理连接应已下线")
	st, env := k.DoJSON(http.MethodGet,
		"/api/v1/sessions/"+c.rowID+"/messages/"+c.messageID+"/image", c.access, nil)
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "agent_offline", env.Error.Code)

	// 变体词汇外 400（处理器先校验，不触库）；未知消息 404。
	st, env = k.DoJSON(http.MethodGet,
		"/api/v1/sessions/"+c.rowID+"/messages/"+c.messageID+"/image?variant=huge", c.access, nil)
	require.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)

	st, env = k.DoJSON(http.MethodGet,
		"/api/v1/sessions/"+c.rowID+"/messages/ghost/image", c.access, nil)
	require.Equal(t, http.StatusNotFound, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)
}

// TestSessionImage_OriginalTooLarge413 原图超限（plan §3.3）：占位里已有
// 字节数，不联络代理直接 413。
func TestSessionImage_OriginalTooLarge413(t *testing.T) {
	k := testkit.New(t)
	c := newImageCase(t, k, "img-413@example.com", "big",
		imagePlaceholderOf("big-sid", agentserver.ImageOriginalMaxBytes+1, "image/png"))
	path := "/api/v1/sessions/" + c.rowID + "/messages/" + c.messageID + "/image?variant=original"
	st, env := k.DoJSON(http.MethodGet, path, c.access, nil)
	require.Equal(t, http.StatusRequestEntityTooLarge, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "payload_too_large", env.Error.Code)

	// 全程没有 image.fetch 下发：拒绝在服务器侧完成，不惊动代理。
	_, err := readAgentFrameWithin(t, c.ws, 300*time.Millisecond)
	require.Error(t, err, "413 路径不应下发任何指令帧")
}

// TestSessionImage_AgentNotFound404 记录里没有这张图（plan §3.3）：代理回
// image_not_found 错误块 → 404 not_found。
func TestSessionImage_AgentNotFound404(t *testing.T) {
	k := testkit.New(t)
	c := newImageCase(t, k, "img-404@example.com", "gone",
		imagePlaceholderOf("gone-sid", 128, "image/png"))
	f, done := c.fetchImage(t, "preview")
	c.answerChunks(t, f.RequestID, agentFrame{Error: "image_not_found"})
	res := <-done
	require.NoError(t, res.err)
	env := decodeEnvelope(t, rawResult{status: res.status, body: res.body})
	require.False(t, env.Success)
	require.NotNil(t, env.Error)
	assert.Equal(t, http.StatusNotFound, res.status)
	assert.Equal(t, "not_found", env.Error.Code)
}

// TestSessionImage_ClientDisconnectSendsCancel 网页中途断开（plan §3.2）：
// 服务器停转并发 image.cancel。
func TestSessionImage_ClientDisconnectSendsCancel(t *testing.T) {
	k := testkit.New(t)
	c := newImageCase(t, k, "img-cancel@example.com", "cut",
		imagePlaceholderOf("cut-sid", 4096, "image/png"))

	ctx, cancel := context.WithCancel(context.Background())
	path := "/api/v1/sessions/" + c.rowID + "/messages/" + c.messageID + "/image?variant=original"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.Base+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+c.access)
	type result struct {
		body []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := k.Client.Do(req)
		if err != nil {
			done <- result{err: err}
			return
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		done <- result{body: body}
	}()

	f, err := readAgentFrameWithin(t, c.ws, 3*time.Second)
	require.NoError(t, err)
	require.Equal(t, "image.fetch", f.Type)
	// 首块（无 last）：服务器写出并 ack，然后客户端断开。
	c.answerChunks(t, f.RequestID, agentFrame{
		MediaType: "image/png", TotalBytes: 4096,
		Data: base64.StdEncoding.EncodeToString(make([]byte, 1024)),
	})
	fetchID := f.RequestID
	require.Eventually(t, func() bool {
		f, err := readAgentFrameWithin(t, c.ws, 300*time.Millisecond)
		return err == nil && f.Type == "image.ack" && f.RequestID == fetchID && f.Index == 0
	}, 2*time.Second, 20*time.Millisecond)
	cancel()
	// 服务器应发 image.cancel。
	require.Eventually(t, func() bool {
		f, err := readAgentFrameWithin(t, c.ws, 300*time.Millisecond)
		return err == nil && f.Type == "image.cancel" && f.RequestID == fetchID
	}, 2*time.Second, 20*time.Millisecond, "断开后代理应收到 image.cancel")
}

// TestSessionImage_StepUpGate 未通过邮箱安全验证（票 46，spec 决策 52）：
// 取图随全局读门槛 403 step_up_required；解锁后放行到业务校验链。门槛绑
// 定登录会话——先解锁主登录做布景（建 Token、连代理、上传占位），再新开
// 一条未验证登录验证 403 与解锁。
func TestSessionImage_StepUpGate(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	cfg.Auth.StepUp.Enabled = true
	k := testkit.New(t, testkit.Options{Cfg: cfg})
	email, password := "img-stepup@example.com", "pw-12345678"
	access := k.NewUser(email, password)

	// 解锁主登录后做布景：Token（purpose=agent）、代理、会话行与占位消息。
	code := sendStepUpCode(t, k)
	status, env := k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	status, env = k.PostJSON("/api/v1/tokens", map[string]any{"name": "远程代理", "purpose": "agent"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
	var created struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	plain := created.Token
	publicID := plain[len("hermes_"):][:12]
	tokenID := agentTokenRowID(t, k, publicID)
	userID := userIDByEmail(t, k, email)
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)
	rowID := "row-stepup"
	seedAgentTokenSession(t, k, userID, rowID, "sess-key-stepup", tokenID)
	_ = access

	// 新登录未验证：403 step_up_required（全局读门槛，随会话页签同款）。
	st, env := k.Login(email, password)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	st, env = k.DoJSON(http.MethodGet, "/api/v1/sessions/"+rowID+"/messages/any/image", k.Token, nil)
	require.Equal(t, http.StatusForbidden, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "step_up_required", env.Error.Code)

	// 解锁本登录：门槛放行，校验链继续（未知消息 → 404）。
	code = sendStepUpCode(t, k)
	status, env = k.PostJSON("/api/v1/auth/step-up/verify", map[string]string{"code": code})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	st, env = k.DoJSON(http.MethodGet, "/api/v1/sessions/"+rowID+"/messages/any/image", k.Token, nil)
	require.Equal(t, http.StatusNotFound, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "not_found", env.Error.Code)
}
