// 按助手令牌补齐的端到端用例（票 68 审查第 3、4、5 条）：空白名单上报不补
// 不消耗；助手 A 上报后只补 A 归属的本机行；助手 B 随后上报仍补 B 的；
// 同一助手再次上报不补（不会补它后来才出现的无链接行）。
package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// backfillWSFrame 是代理 WS 的最小白盒帧形态。
type backfillWSFrame struct {
	Type          string   `json:"type,omitempty"`
	Token         string   `json:"token,omitempty"`
	Proto         int      `json:"proto,omitempty"`
	Seq           int64    `json:"seq,omitempty"`
	Folders       []string `json:"folders,omitempty"`
	ClaudeVersion string   `json:"claude_version,omitempty"`
}

func backfillWSSend(t *testing.T, ws *websocket.Conn, f backfillWSFrame) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, wsjson.Write(ctx, ws, f))
}

func backfillWSRead(t *testing.T, ws *websocket.Conn) backfillWSFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var f backfillWSFrame
	require.NoError(t, wsjson.Read(ctx, ws, &f))
	return f
}

func backfillTokenIDByPublicID(t *testing.T, k *testkit.Kit, publicID string) string {
	t.Helper()
	var tok model.APIToken
	require.NoError(t, k.DB.Where("public_id = ?", publicID).First(&tok).Error)
	return tok.ID
}

func backfillFollowCount(t *testing.T, k *testkit.Kit, tokenID, localID string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, k.DB.Model(&model.ClaudeSession{}).
		Where("api_token_id = ? AND follows_session_id = ?", tokenID, localID).Count(&n).Error)
	return n
}

// createBackfillAgentToken 在当前登录用户名下建一个 purpose=agent Token，返回
// 明文、public_id 与行 ID。
func createBackfillAgentToken(t *testing.T, k *testkit.Kit, name string) (plain, publicID, tokenID string) {
	t.Helper()
	status, env := k.PostJSON("/api/v1/tokens", map[string]any{"name": name, "purpose": "agent"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
	var created struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &created))
	plain = created.Token
	publicID = plain[len("hermes_"):][:12]
	tokenID = backfillTokenIDByPublicID(t, k, publicID)
	return plain, publicID, tokenID
}

func dialBackfillAgent(t *testing.T, k *testkit.Kit, plain string) *websocket.Conn {
	t.Helper()
	wsClient := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(k.Base, "http") + "/api/v1/agent/ws"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: wsClient})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.CloseNow() })
	backfillWSSend(t, ws, backfillWSFrame{Type: "auth", Token: plain, Proto: 1})
	require.Equal(t, "auth_ok", backfillWSRead(t, ws).Type)
	return ws
}

func TestAnnounceTriggersFollowBackfillPerToken(t *testing.T) {
	rec := testkit.NewLogRecorder()
	k := testkit.New(t, testkit.Options{Log: rec.Logger()})
	const email = "backfill@example.com"
	k.NewUser(email, "pw-12345678")

	hooksPlain := k.CreateAPIToken("本机 hook")
	hooksPublicID := hooksPlain[len("hermes_"):][:12]
	hooksTokenID := backfillTokenIDByPublicID(t, k, hooksPublicID)
	plainA, _, tokenA := createBackfillAgentToken(t, k, "助手 A")
	plainB, _, tokenB := createBackfillAgentToken(t, k, "助手 B")

	var u model.User
	require.NoError(t, k.DB.Where("email = ?", email).First(&u).Error)
	folderA, folderB := `C:/work/backfill-a`, `C:/work/backfill-b`
	now := time.Now().UTC()
	seedLocal := func(id, folder string) {
		require.NoError(t, k.DB.Create(&model.ClaudeSession{
			ID: id, UserID: u.ID, APITokenID: hooksTokenID, SessionKey: uuid.NewString(),
			CWD: folder, ProjectName: model.ProjectNameFromCWD(folder), State: model.ClaudeSessionStateRunning,
			LastEventAt: &now, FirstSeenAt: now, CreatedAt: now,
		}).Error)
	}
	seedLocal("local-a", folderA)
	seedLocal("local-b", folderB)

	// 启动时不再跑必定空跑的一轮：没有任何补齐日志/跟随行。
	assert.Zero(t, strings.Count(rec.Output(), "follow backfill finished"),
		"启动时不跑空跑的一轮补齐")
	assert.Zero(t, backfillFollowCount(t, k, tokenA, "local-a"))
	assert.Zero(t, backfillFollowCount(t, k, tokenB, "local-b"))

	// 助手 A：空白名单上报不补也不消耗；随后非空白名单补 A 的（不碰 B 的）。
	wsA := dialBackfillAgent(t, k, plainA)
	backfillWSSend(t, wsA, backfillWSFrame{Type: "whitelist.announce", Seq: 1, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		_, ok := k.Agents.Announced(tokenA)
		return ok
	}, 2*time.Second, 5*time.Millisecond, "空白名单上报应已登记")
	time.Sleep(100 * time.Millisecond)
	assert.Zero(t, backfillFollowCount(t, k, tokenA, "local-a"), "空白名单 announce 不触发补齐")

	backfillWSSend(t, wsA, backfillWSFrame{Type: "whitelist.announce", Seq: 2,
		Folders: []string{folderA}, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		return backfillFollowCount(t, k, tokenA, "local-a") == 1
	}, 3*time.Second, 10*time.Millisecond, "助手 A 第一次非空白名单上报后应补 A 的")
	require.Eventually(t, func() bool {
		return strings.Count(rec.Output(), "follow backfill finished") == 1
	}, 2*time.Second, 10*time.Millisecond, "A 的补齐轮次应完成")
	assert.Zero(t, backfillFollowCount(t, k, tokenB, "local-b"), "A 的补齐不碰 B 归属的行")

	// 助手 B 随后上报：仍补 B 的。
	wsB := dialBackfillAgent(t, k, plainB)
	backfillWSSend(t, wsB, backfillWSFrame{Type: "whitelist.announce", Seq: 1,
		Folders: []string{folderB}, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		return backfillFollowCount(t, k, tokenB, "local-b") == 1
	}, 3*time.Second, 10*time.Millisecond, "助手 B 第一次非空白名单上报后应补 B 的")
	require.Eventually(t, func() bool {
		return strings.Count(rec.Output(), "follow backfill finished") == 2
	}, 2*time.Second, 10*time.Millisecond, "B 的补齐轮次应完成")

	// 同一助手 A 再次上报（白名单改为可观测的两条，证明帧已处理）：不再补。
	seedLocal("local-a-2", folderA)
	backfillWSSend(t, wsA, backfillWSFrame{Type: "whitelist.announce", Seq: 3,
		Folders: []string{folderA, `C:/work/extra`}, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		ann, ok := k.Agents.Announced(tokenA)
		return ok && len(ann.Folders) == 2
	}, 2*time.Second, 5*time.Millisecond, "A 再次白名单上报应已处理")
	time.Sleep(250 * time.Millisecond)
	assert.Zero(t, backfillFollowCount(t, k, tokenA, "local-a-2"),
		"同一助手再次 announce 不再补")
	assert.Equal(t, 2, strings.Count(rec.Output(), "follow backfill finished"),
		"只有 A、B 各一轮补齐日志")
}
