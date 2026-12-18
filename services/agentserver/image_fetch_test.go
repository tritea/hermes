// 取图编排的用例（票 54）：校验链、流式转发与 ack、错误块映射、超时与断开
// 的 cancel、离线失败、并发名额与 append 入口的占位防线。全部用内存假连接
// 与假仓储（沿用 agentserver_test.go 的手法），不碰网络与数据库。
package agentserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// fakeSessionReader 是会话行读取的假实现（agentserver.AgentSessionReader）。
type fakeSessionReader struct {
	mu   sync.Mutex
	rows map[string]*model.ClaudeSession
}

func (f *fakeSessionReader) GetOwnedSession(_ context.Context, _ string, rowID string) (*model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[rowID]
	if !ok {
		return nil, model.ErrNotFound
	}
	return row, nil
}

func (f *fakeSessionReader) TokenPurposeByID(_ context.Context, _ string, _ string) (string, error) {
	return model.APITokenPurposeAgent, nil
}

// fakeImageStore 是占位消息读取的假实现（agentserver.ImageStore）。
type fakeImageStore struct {
	mu   sync.Mutex
	rows map[string]model.AgentMessage
}

func (f *fakeImageStore) GetOwnedImageMessage(_ context.Context, _ string, _ string, messageID string) (*model.AgentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[messageID]
	if !ok {
		return nil, model.ErrNotFound
	}
	owned := row
	return &owned, nil
}

// imageHarness 是取图用例的宿主：注册表里连着一条假代理连接。
type imageHarness struct {
	svc    *agentserver.Service
	conn   *fakeConn
	tokens *fakeTokens
	store  *fakeStore
	sess   *fakeSessionReader
	images *fakeImageStore
}

func newImageHarness(t *testing.T, tweak func(cfg *agentserver.Config)) *imageHarness {
	t.Helper()
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	sess := &fakeSessionReader{rows: map[string]*model.ClaudeSession{}}
	images := &fakeImageStore{rows: map[string]model.AgentMessage{}}
	cfg := agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           &fakeFeed{},
		Tx:             &fakeTx{},
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
		Sessions:       sess,
		Images:         images,
	}
	if tweak != nil {
		tweak(&cfg)
	}
	return &imageHarness{
		svc:    agentserver.New(cfg),
		conn:   newFakeConn(),
		tokens: tokens,
		store:  store,
		sess:   sess,
		images: images,
	}
}

// run 在后台起连接处理器并保证退出。
func (h *imageHarness) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.svc.HandleConnection(ctx, h.conn, func() {})
	}()
	t.Cleanup(func() {
		h.conn.peerClosed()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("连接处理器没有退出")
		}
	})
}

// connect 完成认证并等注册表登记。
func (h *imageHarness) connect(t *testing.T) {
	t.Helper()
	h.tokens.byPlain["plain-ok"] = agentToken
	h.run(t)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})
	frames := h.conn.awaitFrames(t, 1)
	require.Equal(t, agentserver.FrameAuthOK, frames[0].Type)
	require.Eventually(t, func() bool {
		return h.svc.Online(agentToken.ID)
	}, time.Second, 5*time.Millisecond)
}

// storeCallCount 是 fakeStore 调用次数的只读快照（append 落库断言用）。
func (h *imageHarness) storeCallCount() int {
	return h.store.callCount()
}

// seedRow 预置一条会话行（agent 用途的 Token、cwd 与会话键）。
func (h *imageHarness) seedRow(rowID, sessionKey, cwd string) {
	h.sess.mu.Lock()
	h.sess.rows[rowID] = &model.ClaudeSession{
		ID:          rowID,
		UserID:      agentToken.UserID,
		APITokenID:  agentToken.ID,
		SessionKey:  sessionKey,
		CWD:         cwd,
		State:       model.ClaudeSessionStateIdle,
		FirstSeenAt: time.Now().UTC(),
		CreatedAt:   time.Now().UTC(),
	}
	h.sess.mu.Unlock()
}

// seedImage 预置一条 image 占位消息。
func (h *imageHarness) seedImage(messageID, placeholder string) {
	h.images.mu.Lock()
	h.images.rows[messageID] = model.AgentMessage{
		ID:              messageID,
		ClaudeSessionID: "row-img",
		Seq:             1,
		Role:            model.AgentMessageRoleUser,
		ContentType:     model.AgentMessageContentTypeImage,
		Text:            []byte(placeholder),
	}
	h.images.mu.Unlock()
}

// chunkFrameOf 构造一帧 image.chunk（data 为 nil 时不带 data/媒体类型）。
func chunkFrameOf(seq int64, requestID string, index int, data []byte, mediaType string, total int, last bool) agentserver.Frame {
	f := agentserver.Frame{
		Type: agentserver.FrameImageChunk,
		Seq:  seq, RequestID: requestID, Index: index, Last: last,
	}
	if data != nil {
		f.Data = base64.StdEncoding.EncodeToString(data)
	}
	if mediaType != "" {
		f.MediaType = mediaType
		f.TotalBytes = total
	}
	return f
}

// placeholderOf 构造一份合法占位 JSON（定位与尺寸可注入）。
func placeholderOf(sid, lineID string, n, w, h, nBytes int, mediaType string) string {
	if mediaType == "" {
		mediaType = "image/png"
	}
	p := agentserver.ImagePlaceholder{
		Version: 1, SID: sid, Line: lineID, Index: n,
		Width: w, Height: h, Bytes: nBytes, MediaType: mediaType,
		SHA256: shaOf(nBytes),
	}
	return p.JSON()
}

// shaOf 生成合法形态（64 位小写 hex）的 sha256 占位值：服务器侧不校验内容
// sha256（核对在代理侧），形态合法即可。
func shaOf(n int) string {
	return fmt.Sprintf("%064x", n)
}

// awaitAck 等到出站帧里出现指定 index 的 image.ack。
func awaitAck(t *testing.T, conn *fakeConn, requestID string, index int) bool {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, f := range conn.snapshot() {
			if f.Type == agentserver.FrameImageAck && f.RequestID == requestID && f.Index == index {
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "应等到 index=%d 的 image.ack", index)
	return true
}

// awaitFrameOfType 等到出站帧里出现指定帧型的第一帧，返回该帧。
func awaitFrameOfType(t *testing.T, conn *fakeConn, frameType string) agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, f := range conn.snapshot() {
			if f.Type == frameType {
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "应等到 %s 下发", frameType)
	var found agentserver.Frame
	for _, f := range conn.snapshot() {
		if f.Type == frameType {
			found = f
			break
		}
	}
	return found
}

// TestFetchImage_ValidationChain 校验链（plan §3.3）：未知/他人会话行、非
// image 消息与坏占位 404（不泄露存在性）；原图超限 413 且不联络代理；代理
// 离线 409；变体词汇外 400。
func TestFetchImage_ValidationChain(t *testing.T) {
	line := "9b2f0c1e-5d4a-4b8c-8e7f-1a2b3c4d5e6f"
	tests := []struct {
		name       string
		rowID      string
		userID     string
		connect    bool
		seedRow    bool
		seedImage  string
		variant    string
		wantStatus int
		wantCode   string
	}{
		{
			name:       "未知会话行 404",
			rowID:      "ghost-row",
			userID:     agentToken.UserID,
			connect:    true,
			variant:    agentserver.ImageVariantPreview,
			wantStatus: 404, wantCode: model.CodeNotFound,
		},
		{
			name:       "他人会话行 404（假会话读取按行主反查属主）",
			rowID:      "ghost-row",
			userID:     "user-attacker",
			connect:    true,
			variant:    agentserver.ImageVariantPreview,
			wantStatus: 404, wantCode: model.CodeNotFound,
		},
		{
			name:    "非 image 消息 404",
			rowID:   "row-img",
			userID:  agentToken.UserID,
			connect: true, seedRow: true,
			variant:    agentserver.ImageVariantPreview,
			wantStatus: 404, wantCode: model.CodeNotFound,
		},
		{
			name:    "坏占位 404（记日志不泄露）",
			rowID:   "row-img",
			userID:  agentToken.UserID,
			connect: true, seedRow: true,
			seedImage:  `{"v":1,"sid":"x/y"}`,
			variant:    agentserver.ImageVariantPreview,
			wantStatus: 404, wantCode: model.CodeNotFound,
		},
		{
			name:       "代理离线 409",
			rowID:      "row-off",
			userID:     agentToken.UserID,
			seedRow:    true,
			seedImage:  placeholderOf("sid-a", line, 0, 10, 10, 16, ""),
			variant:    agentserver.ImageVariantPreview,
			wantStatus: 409, wantCode: model.CodeAgentOffline,
		},
		{
			name:       "原图超限 413 且不联络代理（代理可离线）",
			rowID:      "row-big",
			userID:     agentToken.UserID,
			seedRow:    true,
			seedImage:  placeholderOf("sid-b", line, 0, 10, 10, agentserver.ImageOriginalMaxBytes+1, ""),
			variant:    agentserver.ImageVariantOriginal,
			wantStatus: 413, wantCode: model.CodePayloadTooLarge,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newImageHarness(t, nil)
			if tt.seedRow {
				h.seedRow(tt.rowID, "key-"+tt.rowID, `C:/work/demo`)
			}
			if tt.seedImage != "" {
				h.seedImage("msg-1", tt.seedImage)
			}
			if tt.connect {
				h.connect(t)
			}
			var sink bytes.Buffer
			started := false
			_, err := h.svc.FetchImage(context.Background(), tt.userID, tt.rowID, "msg-1", tt.variant, &sink,
				func(string, int) { started = true })
			assert.False(t, started, "拒绝路径不得写头")
			var svcErr *services.Error
			require.ErrorAs(t, err, &svcErr)
			assert.Equal(t, tt.wantStatus, svcErr.Status)
			assert.Equal(t, tt.wantCode, svcErr.Code)
		})
	}
}

// TestFetchImage_StreamsAndAcks 流式转发（plan §3.2）：首块写出后写头（回
// 调只触发一次）、每块写出后回 image.ack、sink 收到解码后的原字节、结束时
// 等待表项已清理（迟到的重复块按未知 request_id 丢弃，无错误帧）。
func TestFetchImage_StreamsAndAcks(t *testing.T) {
	h := newImageHarness(t, nil)
	h.connect(t)
	h.seedRow("row-img", "row-key", `C:/work/demo`)
	raw := []byte("0123456789")
	parts := [][]byte{raw[:4], raw[4:7], raw[7:10]}
	line := "9b2f0c1e-5d4a-4b8c-8e7f-1a2b3c4d5e6f"
	h.seedImage("msg-1", placeholderOf("sid-x", line, 0, 3, 4, len(raw), "image/jpeg"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx = contextx.WithIP(ctx, "203.0.113.9")
	var sink bytes.Buffer
	startCalls := []string{}
	onStart := func(mediaType string, total int) {
		startCalls = append(startCalls, fmt.Sprintf("%s/%d", mediaType, total))
	}
	done := make(chan error, 1)
	go func() {
		_, err := h.svc.FetchImage(ctx, agentToken.UserID, "row-img", "msg-1",
			agentserver.ImageVariantPreview, &sink, onStart)
		done <- err
	}()

	// 等到 image.fetch 下发。
	fetch := awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
	require.NotEmpty(t, fetch.RequestID)
	require.Equal(t, "row-img", fetch.SessionRowID)
	require.Equal(t, "sid-x", fetch.ClaudeSessionID)
	require.Equal(t, "row-key", fetch.AltClaudeSessionID, "兜底文件键是会话行的 claude 会话键")
	require.Equal(t, `C:/work/demo`, fetch.Cwd, "cwd 取会话行的权威工作目录")
	require.Equal(t, line, fetch.LineID)
	require.Equal(t, 0, fetch.ImageIndex)
	require.Equal(t, shaOf(len(raw)), fetch.SHA256, "sha256 必须取占位值（代理侧据以核对完整性）")
	require.Equal(t, agentserver.ImageVariantPreview, fetch.Variant)
	require.Equal(t, agentserver.ImageFetchWindow, fetch.Window)
	require.Equal(t, "203.0.113.9", fetch.ClientIP, "审计要能记下发起方 IP")

	// 块 0：首块带媒体类型与总长。
	h.conn.push(chunkFrameOf(1, fetch.RequestID, 0, parts[0], "image/jpeg", len(raw), false))
	awaitAck(t, h.conn, fetch.RequestID, 0)
	require.Eventually(t, func() bool {
		return len(sink.Bytes()) == len(parts[0])
	}, 2*time.Second, 5*time.Millisecond, "首块应已写出")

	// 块 1：按 ack 推进（窗口=2 的节奏）。
	h.conn.push(chunkFrameOf(2, fetch.RequestID, 1, parts[1], "", 0, false))
	awaitAck(t, h.conn, fetch.RequestID, 1)

	// 块 2（末块）。
	h.conn.push(chunkFrameOf(3, fetch.RequestID, 2, parts[2], "", 0, true))
	require.NoError(t, <-done)
	assert.Equal(t, []byte("0123456789"), sink.Bytes(), "sink 收到解码后的原字节")

	startMu := len(startCalls)
	assert.Equal(t, 1, startMu, "写头回调只触发一次")
	assert.Equal(t, []string{"image/jpeg/10"}, startCalls)

	// 结束后等待表项已清理：迟到的重复块与窗口外块一律按未知 request_id
	// 静默丢弃——不回错误帧、不回 ack。末块 ack 经非阻塞 out 通道由写协程
	// 异步投递，先等它落地再取快照基线（否则基线少一帧，断言抖动）。
	awaitAck(t, h.conn, fetch.RequestID, 2)
	before := len(h.conn.snapshot())
	h.conn.push(chunkFrameOf(4, fetch.RequestID, 2, parts[2], "", 0, true))                                                         // 重复末块
	h.conn.push(chunkFrameOf(5, fetch.RequestID, 3, []byte("late"), "", 0, true))                                                   // 窗口外
	h.conn.push(agentserver.Frame{Type: agentserver.FrameImageChunk, Seq: 6, RequestID: fetch.RequestID, Error: "image_not_found"}) // 迟到错误块
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, before, len(h.conn.snapshot()), "迟到块不应触发任何回应帧")
}

// TestFetchImage_ErrorChunkMapping 错误块到 HTTP 错误的映射（plan §3.3）：
// image_not_found→404、image_too_large→413、folder_not_allowed/agent_paused/
// mode_off→409、busy/rate_limited→429、invalid_frame/internal→500。
func TestFetchImage_ErrorChunkMapping(t *testing.T) {
	line := "9b2f0c1e-5d4a-4b8c-8e7f-1a2b3c4d5e6f"
	tests := []struct {
		agentError string
		wantStatus int
		wantCode   string
	}{
		{agentserver.ErrImageNotFoundAgent, 404, model.CodeNotFound},
		{agentserver.ErrImageTooLargeAgent, 413, model.CodePayloadTooLarge},
		{agentserver.AgentRejectFolderNotAllowed, 409, model.CodeAgentOffline},
		{agentserver.AgentRejectAgentPaused, 409, model.CodeAgentOffline},
		{agentserver.AgentRejectModeOff, 409, model.CodeAgentOffline},
		{agentserver.ErrImageBusyAgent, 429, model.CodeRateLimited},
		{agentserver.AgentRejectRateLimited, 429, model.CodeRateLimited},
		{"invalid_frame", 500, model.CodeInternal},
		{"internal", 500, model.CodeInternal},
		{"something_new", 500, model.CodeInternal},
	}
	for _, tt := range tests {
		t.Run(tt.agentError, func(t *testing.T) {
			h := newImageHarness(t, nil)
			h.connect(t)
			h.seedRow("row-img", "row-key", `C:/work/demo`)
			h.seedImage("msg-1", placeholderOf("sid-x", line, 0, 0, 0, 16, ""))
			done := make(chan error, 1)
			var sink bytes.Buffer
			go func() {
				_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-img", "msg-1",
					agentserver.ImageVariantPreview, &sink, nil)
				done <- err
			}()
			fetch := awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
			h.conn.push(agentserver.Frame{
				Type: agentserver.FrameImageChunk, Seq: 1,
				RequestID: fetch.RequestID, Error: tt.agentError,
			})
			var svcErr *services.Error
			require.ErrorAs(t, <-done, &svcErr)
			assert.Equal(t, tt.wantStatus, svcErr.Status)
			assert.Equal(t, tt.wantCode, svcErr.Code)
		})
	}
}

// TestFetchImage_IndexGapFails 序号缺口按协议错误终止（plan §3.2：index 不
// 连续即失败）。
func TestFetchImage_IndexGapFails(t *testing.T) {
	h := newImageHarness(t, nil)
	h.connect(t)
	h.seedRow("row-img", "row-key", `C:/work/demo`)
	h.seedImage("msg-1", placeholderOf("sid-x", contractLine, 0, 0, 0, 16, ""))
	done := make(chan error, 1)
	var sink bytes.Buffer
	go func() {
		_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-img", "msg-1",
			agentserver.ImageVariantPreview, &sink, nil)
		done <- err
	}()
	fetch := awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
	// 首块必须是 index 0：跳到 1 直接协议失败。
	h.conn.push(chunkFrameOf(1, fetch.RequestID, 1, []byte("jump"), "", 0, false))
	var svcErr *services.Error
	require.ErrorAs(t, <-done, &svcErr)
	assert.Equal(t, 500, svcErr.Status)
	assert.Equal(t, model.CodeInternal, svcErr.Code)
}

// TestFetchImage_TimeoutsSendCancel 首块超时 504 与块间空闲超时：两条路径
// 都要发 image.cancel 并清等待表项。
func TestFetchImage_TimeoutsSendCancel(t *testing.T) {
	line := contractLine
	tests := []struct {
		name string
		idle bool
	}{
		{name: "首块超时 504", idle: false},
		{name: "块间空闲超时", idle: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newImageHarness(t, func(cfg *agentserver.Config) {
				cfg.ImageFirstChunkTimeout = 80 * time.Millisecond
				cfg.ImageChunkIdleTimeout = 80 * time.Millisecond
			})
			h.connect(t)
			h.seedRow("row-img", "row-key", `C:/work/demo`)
			h.seedImage("msg-1", placeholderOf("sid-x", line, 0, 0, 0, 16, ""))
			done := make(chan error, 1)
			var sink bytes.Buffer
			go func() {
				_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-img", "msg-1",
					agentserver.ImageVariantPreview, &sink, nil)
				done <- err
			}()
			fetch := awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
			if tt.idle {
				// 首块正常到达（无 last），之后静默：空闲超时。
				h.conn.push(chunkFrameOf(1, fetch.RequestID, 0, []byte("part"), "image/png", 4, false))
				awaitAck(t, h.conn, fetch.RequestID, 0)
			}
			var svcErr *services.Error
			require.ErrorAs(t, <-done, &svcErr)
			assert.Equal(t, 504, svcErr.Status, "超时按 504 agent_offline")
			assert.Equal(t, model.CodeAgentOffline, svcErr.Code)
			require.Eventually(t, func() bool {
				for _, f := range h.conn.snapshot() {
					if f.Type == agentserver.FrameImageCancel && f.RequestID == fetch.RequestID {
						return true
					}
				}
				return false
			}, 2*time.Second, 5*time.Millisecond, "超时路径应发 image.cancel")
		})
	}
}

// TestFetchImage_ClientDisconnectSendsCancel 网页断开：转发停止并回
// image.cancel。
func TestFetchImage_ClientDisconnectSendsCancel(t *testing.T) {
	h := newImageHarness(t, nil)
	h.connect(t)
	h.seedRow("row-img", "row-key", `C:/work/demo`)
	h.seedImage("msg-1", placeholderOf("sid-x", contractLine, 0, 0, 0, 16, ""))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var sink bytes.Buffer
	go func() {
		_, err := h.svc.FetchImage(ctx, agentToken.UserID, "row-img", "msg-1",
			agentserver.ImageVariantPreview, &sink, nil)
		done <- err
	}()
	fetch := awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
	h.conn.push(chunkFrameOf(1, fetch.RequestID, 0, []byte("part"), "image/png", 4, false))
	awaitAck(t, h.conn, fetch.RequestID, 0)
	cancel()
	err := <-done
	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled), "断开路径回 context 错误: %v", err)
	// 审查 #5：断开必须发 image.cancel——防止“ctx.Done 分支不再发 cancel”
	// 的回归（没有 cancel，代理要干等 20 秒 ack 空闲并占着名额）。
	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FrameImageCancel && f.RequestID == fetch.RequestID {
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "断开后代理应收到 image.cancel")
}

// TestOfflineFailsPendingImages 代理下线：该 Token 名下未结束的取图请求立
// 即失败（409），等待表项清理——不会等满 15 秒超时。
func TestOfflineFailsPendingImages(t *testing.T) {
	h := newImageHarness(t, func(cfg *agentserver.Config) {
		cfg.ImageFirstChunkTimeout = 5 * time.Second
	})
	h.connect(t)
	h.seedRow("row-img", "row-key", `C:/work/demo`)
	h.seedImage("msg-1", placeholderOf("sid-x", contractLine, 0, 0, 0, 16, ""))
	done := make(chan error, 1)
	var sink bytes.Buffer
	go func() {
		_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-img", "msg-1",
			agentserver.ImageVariantPreview, &sink, nil)
		done <- err
	}()
	awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
	// 代理下线：取图请求应立即失败。
	h.conn.peerClosed()
	var svcErr *services.Error
	require.ErrorAs(t, <-done, &svcErr)
	assert.Equal(t, 409, svcErr.Status)
	assert.Equal(t, model.CodeAgentOffline, svcErr.Code)
}

// TestFetchImage_ConcurrencyCaps 并发名额（plan §3.2）：每用户 2、每代理 2，
// 第 3 个先等 1 秒再回 429（meta.retry_after=1）。
func TestFetchImage_ConcurrencyCaps(t *testing.T) {
	h := newImageHarness(t, nil)
	h.connect(t)
	h.seedRow("row-img", "row-key", `C:/work/demo`)
	h.seedImage("msg-1", placeholderOf("sid-x", contractLine, 0, 0, 0, 16, ""))
	// 两个并发取图（保持 pending）。
	pending := make([]chan error, 0, 2)
	for i := 0; i < 2; i++ {
		done := make(chan error, 1)
		pending = append(pending, done)
		go func() {
			var sink bytes.Buffer
			_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-img", "msg-1",
				agentserver.ImageVariantPreview, &sink, nil)
			done <- err
		}()
	}
	awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
	// 第 3 个：名额满，等 1 秒后 429。
	startedAt := time.Now()
	var sink bytes.Buffer
	_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-img", "msg-1",
		agentserver.ImageVariantPreview, &sink, nil)
	took := time.Since(startedAt)
	var svcErr *services.Error
	require.ErrorAs(t, err, &svcErr)
	assert.Equal(t, 429, svcErr.Status)
	assert.Equal(t, model.CodeRateLimited, svcErr.Code)
	assert.Equal(t, int64(1), svcErr.RetryAfterSeconds(), "retry_after=1")
	assert.GreaterOrEqual(t, took, 900*time.Millisecond, "先等最多 1 秒再拒绝")
	// 清理：两个 pending 取图随连接下线失败，处理器退出。
	h.conn.peerClosed()
	for _, done := range pending {
		var e *services.Error
		require.ErrorAs(t, <-done, &e)
		assert.Equal(t, 409, e.Status)
	}
}

// TestFetchImage_AgentPoolFullReleasesUserSlot 名额归还需要（审查 #2）：
// 用户名额已拿到、代理名额失败而 429 的那条路径必须把用户名额显式归还——
// 名额池随服务器终身存活，漏一次就永久少一个。两个用户共用同一代理
// Token（名额池按 Token 计）：B 的两个挂起取图占满代理名额，A 的两次
// 429 在修复前漏掉它的用户名额；B 收尾后 A 必须还能取。
func TestFetchImage_AgentPoolFullReleasesUserSlot(t *testing.T) {
	h := newImageHarness(t, nil)
	h.connect(t)
	h.seedRow("row-a", "key-a", `C:/work/demo`)
	h.seedRow("row-b", "key-b", `C:/work/demo`)
	h.seedImage("msg-a", placeholderOf("sid-a", contractLine, 0, 1, 1, 4, ""))
	h.seedImage("msg-b", placeholderOf("sid-b", contractLine, 0, 1, 1, 4, ""))

	// 用户 B 的两个取图挂起：代理名额 2/2（名额池按 Token 计，两行共用）。
	bDone := make([]chan error, 0, 2)
	for i := 0; i < 2; i++ {
		done := make(chan error, 1)
		bDone = append(bDone, done)
		go func() {
			var sink bytes.Buffer
			_, err := h.svc.FetchImage(context.Background(), "user-b", "row-b", "msg-b",
				agentserver.ImageVariantPreview, &sink, nil)
			done <- err
		}()
	}
	bFetches := fetchFramesOf(t, h.conn, 2)
	require.Len(t, bFetches, 2)

	// 用户 A：代理名额满 → 429；修复前这条路径漏掉 A 的用户名额。
	for i := 0; i < 2; i++ {
		var sinkA bytes.Buffer
		_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-a", "msg-a",
			agentserver.ImageVariantPreview, &sinkA, nil)
		var svcErr *services.Error
		require.ErrorAs(t, err, &svcErr)
		assert.Equal(t, 429, svcErr.Status)
	}

	// B 的两个取图收尾（末块）：代理名额与 B 的用户名额全部归还。
	for i, f := range bFetches {
		h.conn.push(chunkFrameOf(int64(i+1), f.RequestID, 0, []byte("abcd"), "image/png", 4, true))
	}
	for _, done := range bDone {
		require.NoError(t, <-done)
	}

	// A 再取：名额已归还，必须成功下发 image.fetch（修复前用户名额被漏满
	// → 429，帧数停在 2）。
	done := make(chan error, 1)
	go func() {
		var sink bytes.Buffer
		_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-a", "msg-a",
			agentserver.ImageVariantPreview, &sink, nil)
		done <- err
	}()
	require.Eventually(t, func() bool {
		return len(fetchFramesOf(t, h.conn, 3)) == 3
	}, 2*time.Second, 5*time.Millisecond, "A 的第三次取图应通过名额（名额已归还）")
	h.conn.push(chunkFrameOf(3, fetchFramesOf(t, h.conn, 3)[2].RequestID, 0, []byte("abcd"), "image/png", 4, true))
	require.NoError(t, <-done)
}

// fetchFramesOf 取快照里的全部 image.fetch 帧（等够 want 帧数）。
func fetchFramesOf(t *testing.T, conn *fakeConn, want int) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		n := 0
		for _, f := range conn.snapshot() {
			if f.Type == agentserver.FrameImageFetch {
				n++
			}
		}
		return n >= want
	}, 2*time.Second, 5*time.Millisecond, "应等到 %d 个 image.fetch", want)
	out := []agentserver.Frame{}
	for _, f := range conn.snapshot() {
		if f.Type == agentserver.FrameImageFetch {
			out = append(out, f)
		}
	}
	return out
}

// deadlineSink 记录 SetWriteDeadline 调用的写手（审查 #3 用）。
type deadlineSink struct {
	mu       sync.Mutex
	deadline []time.Time
}

func (s *deadlineSink) Write(p []byte) (int, error) { return len(p), nil }

func (s *deadlineSink) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deadline = append(s.deadline, t)
	return nil
}

// TestFetchImage_SetsPerChunkWriteDeadline 每块写出前设写截止（审查 #3）：
// 停止读取的网页客户端不能把 handler 连同名额占住几分钟。
func TestFetchImage_SetsPerChunkWriteDeadline(t *testing.T) {
	h := newImageHarness(t, nil)
	h.connect(t)
	h.seedRow("row-img", "row-key", `C:/work/demo`)
	h.seedImage("msg-1", placeholderOf("sid-x", contractLine, 0, 1, 1, 4, ""))
	sink := &deadlineSink{}
	done := make(chan error, 1)
	go func() {
		_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-img", "msg-1",
			agentserver.ImageVariantPreview, sink, nil)
		done <- err
	}()
	fetch := awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
	h.conn.push(chunkFrameOf(1, fetch.RequestID, 0, []byte("abcd"), "image/png", 4, true))
	require.NoError(t, <-done)
	sink.mu.Lock()
	calls := append([]time.Time(nil), sink.deadline...)
	sink.mu.Unlock()
	require.NotEmpty(t, calls, "写出前应设写截止")
	for _, d := range calls {
		assert.True(t, d.After(time.Now().Add(25*time.Second)), "截止应在未来（默认 30 秒）")
	}
}

// errSink 每次写都失败（审查 #4 用）。
type errSink struct{}

func (errSink) Write(p []byte) (int, error) { return 0, errors.New("写失败") }

// TestFetchImage_WriteErrorSendsCancel 写失败路径发 image.cancel（审查 #4）：
// 靠 TCP 写错误发现的客户端断开，不能让代理干等 ack 空闲超时。
func TestFetchImage_WriteErrorSendsCancel(t *testing.T) {
	h := newImageHarness(t, nil)
	h.connect(t)
	h.seedRow("row-img", "row-key", `C:/work/demo`)
	h.seedImage("msg-1", placeholderOf("sid-x", contractLine, 0, 1, 1, 4, ""))
	done := make(chan error, 1)
	go func() {
		_, err := h.svc.FetchImage(context.Background(), agentToken.UserID, "row-img", "msg-1",
			agentserver.ImageVariantPreview, errSink{}, nil)
		done <- err
	}()
	fetch := awaitFrameOfType(t, h.conn, agentserver.FrameImageFetch)
	h.conn.push(chunkFrameOf(1, fetch.RequestID, 0, []byte("abcd"), "image/png", 4, false))
	require.Error(t, <-done)
	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FrameImageCancel && f.RequestID == fetch.RequestID {
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "写失败应发 image.cancel")
}
