// ResumeRemoteSession 源解析分支的纯逻辑用例（票 19）：分叉续开先按会话键
// 反查源行——有行走既有路径（cwd 来自源行）；无行（可续开列表里“从未被
// Hermes 记录”的终端会话）且请求带 folder 时，以请求里的 session_id 为源
// claude 会话键、folder 为 cwd 建目标行；缺 folder 维持 404 未记录文案；
// folder 越白名单 409。全部用内存假依赖，不碰网络与数据库。
package agentserver_test

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// fakeAgentTokens 是代理 Token 行反查的假实现（AgentTokenReader）：
// 单行表，属主与 public_id 不匹配一律 ErrNotFound。
type fakeAgentTokens struct {
	mu  sync.Mutex
	tok *model.APIToken
}

func (f *fakeAgentTokens) GetAgentTokenByPublicID(_ context.Context, userID, publicID string, _ time.Time) (*model.APIToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tok == nil || f.tok.UserID != userID || f.tok.PublicID != publicID {
		return nil, model.ErrNotFound
	}
	out := *f.tok
	return &out, nil
}

func (f *fakeAgentTokens) ListValidAgentTokensByUser(_ context.Context, userID string, _ time.Time) ([]model.APIToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tok == nil || f.tok.UserID != userID {
		return nil, nil
	}
	out := *f.tok
	return []model.APIToken{out}, nil
}

// fakeSessionRepo 同时扮演会话行的读取（AgentSessionReader）与管理
// （AgentSessionAdmin）：真实装配里两者是同一个仓储，假实现也保持一份
// 状态——CreateClaudeSession 落下的行立刻能被 ResumeSession 的目标行读取
// 读到，分叉链路才能在内存里走通。
type fakeSessionRepo struct {
	mu          sync.Mutex
	rows        map[string]model.ClaudeSession // 按行 ID
	purposes    map[string]string              // 按 Token 行 ID 存用途
	revoked     map[string]bool                // 票 71 重验：按 Token 行 ID 标记已撤销/过期
	created     []model.ClaudeSession          // CreateClaudeSession 的落行记录
	errListRows error                          // ListAgentSessionRowsByToken 的注入错误（票 64）
}

func newFakeSessionRepo() *fakeSessionRepo {
	return &fakeSessionRepo{rows: map[string]model.ClaudeSession{}, purposes: map[string]string{}, revoked: map[string]bool{}}
}

// seed 播种一行既有会话（带其 Token 的用途）。
func (f *fakeSessionRepo) seed(row model.ClaudeSession, purpose string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[row.ID] = row
	f.purposes[row.APITokenID] = purpose
}

// createdRows 返回落行记录的副本（调用方改动不进仓储，不可变约定）。
func (f *fakeSessionRepo) createdRows() []model.ClaudeSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]model.ClaudeSession(nil), f.created...)
}

func (f *fakeSessionRepo) GetOwnedSession(_ context.Context, userID, rowID string) (*model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[rowID]
	if !ok || row.UserID != userID {
		return nil, model.ErrNotFound
	}
	return &row, nil
}

func (f *fakeSessionRepo) TokenPurposeByID(_ context.Context, _ string, tokenID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.purposes[tokenID]; ok {
		return p, nil
	}
	return model.APITokenPurposeHooks, nil
}

func (f *fakeSessionRepo) CreateClaudeSession(_ context.Context, sess *model.ClaudeSession) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[sess.ID] = *sess
	f.created = append(f.created, *sess)
	return nil
}

// UpdateAgentSessionModel 两列同写（票 58）：属主条件与不存在语义同真仓储。
func (f *fakeSessionRepo) UpdateAgentSessionModel(_ context.Context, userID, rowID, modelName, effort string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[rowID]
	if !ok || row.UserID != userID {
		return model.ErrNotFound
	}
	row.Model = modelName
	row.Effort = effort
	f.rows[rowID] = row
	return nil
}

func (f *fakeSessionRepo) GetOwnedSessionByAgentKey(_ context.Context, userID, tokenID, sessionKey string) (*model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.UserID == userID && row.APITokenID == tokenID && row.SessionKey == sessionKey {
			out := row
			return &out, nil
		}
	}
	return nil, model.ErrNotFound
}

func (f *fakeSessionRepo) GetOwnedSessionBySessionKey(_ context.Context, userID, sessionKey string) (*model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.UserID == userID && row.SessionKey == sessionKey {
			out := row
			return &out, nil
		}
	}
	return nil, model.ErrNotFound
}

func (f *fakeSessionRepo) CountRunningSessionsByTokens(_ context.Context, _ string, _ []string) (map[string]int64, error) {
	return map[string]int64{}, nil
}

// GetViewOnlyRowOfLocal 票 65：按 (属主, 代理 Token, follows_session_id,
// view_only=true) 取只读跟随行。
func (f *fakeSessionRepo) GetViewOnlyRowOfLocal(_ context.Context, userID, tokenID, localRowID string) (*model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.UserID == userID && row.APITokenID == tokenID && row.FollowsSessionID == localRowID && row.ViewOnly {
			out := row
			return &out, nil
		}
	}
	return nil, model.ErrNotFound
}

// GetViewOnlyRowByKey 票 65：按 (属主, 代理 Token, session_key, view_only=true)
// 取电脑条目的只读跟随行。
func (f *fakeSessionRepo) GetViewOnlyRowByKey(_ context.Context, userID, tokenID, sessionKey string) (*model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.UserID == userID && row.APITokenID == tokenID && row.SessionKey == sessionKey && row.ViewOnly {
			out := row
			return &out, nil
		}
	}
	return nil, model.ErrNotFound
}

// CreateViewOnlyRow 票 65：撞唯一键 (api_token_id, session_key, agent_id) 时
// 返回既有行与 created=false，不改既有行。
func (f *fakeSessionRepo) CreateViewOnlyRow(_ context.Context, row *model.ClaudeSession) (*model.ClaudeSession, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.rows {
		if existing.APITokenID == row.APITokenID && existing.SessionKey == row.SessionKey && existing.AgentID == row.AgentID {
			out := existing
			return &out, false, nil
		}
	}
	f.rows[row.ID] = *row
	out := *row
	return &out, true, nil
}

// FollowRowIDOfLocal 票 65：按 follows_session_id 找跟随行 ID，没有回空串。
func (f *fakeSessionRepo) FollowRowIDOfLocal(_ context.Context, userID, localRowID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.UserID == userID && row.FollowsSessionID == localRowID {
			return row.ID, nil
		}
	}
	return "", nil
}

// ClearViewOnly 票 65：清只读标记，title 非空指针时同写；不存在回 ErrNotFound。
func (f *fakeSessionRepo) ClearViewOnly(_ context.Context, userID, rowID string, title *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[rowID]
	if !ok || row.UserID != userID {
		return model.ErrNotFound
	}
	row.ViewOnly = false
	if title != nil {
		row.Title = *title
	}
	f.rows[rowID] = row
	return nil
}

// TouchViewOnlySessionLastEventAt 票 65 审查：只读行刷新 last_event_at。
func (f *fakeSessionRepo) TouchViewOnlySessionLastEventAt(_ context.Context, userID, rowID string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[rowID]
	if !ok || row.UserID != userID || !row.ViewOnly {
		return nil
	}
	t := at
	row.LastEventAt = &t
	f.rows[rowID] = row
	return nil
}

// rowByID 取一行副本（票 65 用例断言落行字段用）。
func (f *fakeSessionRepo) rowByID(rowID string) (model.ClaudeSession, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[rowID]
	return row, ok
}

// rowsSnapshot 返回全部行的副本（按 ID 排序的前置：调用方自己比对）。
func (f *fakeSessionRepo) rowsSnapshot() map[string]model.ClaudeSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]model.ClaudeSession, len(f.rows))
	for id, row := range f.rows {
		out[id] = row
	}
	return out
}

// ListAgentSessionRowsByToken 返回该 Token 名下 cwd 非空的全部行，按
// created_at 升序（票 64：follow 帧清单的假实现）；errListRows 非空时返回
// 注入错误（follow 的失败路径用例）。
func (f *fakeSessionRepo) ListAgentSessionRowsByToken(_ context.Context, tokenID string) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errListRows != nil {
		return nil, f.errListRows
	}
	rows := make([]model.ClaudeSession, 0, len(f.rows))
	for _, row := range f.rows {
		if row.APITokenID == tokenID && row.CWD != "" {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].CreatedAt.Before(rows[j].CreatedAt)
	})
	return rows, nil
}

// ListHookRowsBySessionKey 票 67：按 (属主, 会话键) 返回 hooks 用途的行，
// last_event_at 最新的在前（假实现按预置顺序返回；播种时自己排好）。
func (f *fakeSessionRepo) ListHookRowsBySessionKey(_ context.Context, userID, sessionKey string) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []model.ClaudeSession
	for _, row := range f.rows {
		if row.UserID == userID && row.SessionKey == sessionKey && f.purposes[row.APITokenID] == model.APITokenPurposeHooks &&
			!f.revoked[row.APITokenID] {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].CreatedAt.After(rows[j].CreatedAt)
	})
	return rows, nil
}

// ListWebRowsByToken 票 68：属主某代理 Token 名下 agent_id 为空的网页行。
func (f *fakeSessionRepo) ListWebRowsByToken(_ context.Context, userID, tokenID string) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []model.ClaudeSession
	for _, row := range f.rows {
		if row.UserID == userID && row.APITokenID == tokenID && row.AgentID == "" {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt.Before(rows[j].CreatedAt) })
	return rows, nil
}

// ListHookRowsLinkedToToken 票 68：被该 Token 网页行 follows_session_id 指向
// 的 hooks 主行。
func (f *fakeSessionRepo) ListHookRowsLinkedToToken(_ context.Context, userID, tokenID string) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	followed := map[string]bool{}
	for _, row := range f.rows {
		if row.UserID == userID && row.APITokenID == tokenID && row.FollowsSessionID != "" {
			followed[row.FollowsSessionID] = true
		}
	}
	var rows []model.ClaudeSession
	for _, row := range f.rows {
		if row.UserID == userID && row.AgentID == "" && followed[row.ID] &&
			f.purposes[row.APITokenID] == model.APITokenPurposeHooks {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
	return rows, nil
}

// ListUnlinkedHookRows 票 68：没有任何跟随行指向的 hooks 主行。
func (f *fakeSessionRepo) ListUnlinkedHookRows(_ context.Context, userID string) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pointed := map[string]bool{}
	for _, row := range f.rows {
		if row.UserID == userID && row.FollowsSessionID != "" {
			pointed[row.FollowsSessionID] = true
		}
	}
	var rows []model.ClaudeSession
	for _, row := range f.rows {
		if row.UserID == userID && row.AgentID == "" && !pointed[row.ID] &&
			f.purposes[row.APITokenID] == model.APITokenPurposeHooks {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
	return rows, nil
}

// ListHookMainRows 票 68 审查第 4 条：属主全部 hooks 主行。
func (f *fakeSessionRepo) ListHookMainRows(_ context.Context, userID string) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []model.ClaudeSession
	for _, row := range f.rows {
		if row.UserID == userID && row.AgentID == "" && f.purposes[row.APITokenID] == model.APITokenPurposeHooks {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rowNewer(&rows[i], &rows[j]) })
	return rows, nil
}

// ListFollowRowsByUser 票 68 审查第 4 条：属主全部带 follows_session_id
// 指向的网页行，最新创建的在前。
func (f *fakeSessionRepo) ListFollowRowsByUser(_ context.Context, userID string) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []model.ClaudeSession
	for _, row := range f.rows {
		if row.UserID == userID && row.AgentID == "" && row.FollowsSessionID != "" {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].CreatedAt.After(rows[j].CreatedAt)
		}
		return rows[i].ID > rows[j].ID
	})
	return rows, nil
}

// ListHookSubAgentRows 票 68 审查第 8 条：属主 hooks 用途的子代理行。
func (f *fakeSessionRepo) ListHookSubAgentRows(_ context.Context, userID string) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []model.ClaudeSession
	for _, row := range f.rows {
		if row.UserID == userID && row.AgentID != "" && f.purposes[row.APITokenID] == model.APITokenPurposeHooks {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rowNewer(&rows[i], &rows[j]) })
	return rows, nil
}

// rowNewer 报告 a 是否比 b 更新（last_event_at 最新优先、空值排后，并列
// created_at 更新优先）。
func rowNewer(a, b *model.ClaudeSession) bool {
	switch {
	case a.LastEventAt != nil && b.LastEventAt == nil:
		return true
	case a.LastEventAt == nil && b.LastEventAt != nil:
		return false
	case a.LastEventAt != nil && b.LastEventAt != nil && !a.LastEventAt.Equal(*b.LastEventAt):
		return a.LastEventAt.After(*b.LastEventAt)
	}
	return a.CreatedAt.After(b.CreatedAt)
}

// ListActiveAgentSessions 返回该属主名下 purpose=agent Token 的全部未结束
// 会话行（票 23 停止全部的清单来源；假实现不筛状态——用例自己播种）。
func (f *fakeSessionRepo) ListActiveAgentSessions(_ context.Context, userID string) ([]model.ClaudeSession, error) {
	return nil, nil
}

func (f *fakeSessionRepo) AgentSessionKeysOwned(_ context.Context, userID string, keys []string) (map[string]bool, error) {
	return f.sessionKeysOwnedByPurpose(userID, keys, model.APITokenPurposeAgent), nil
}

// HookSessionKeysOwned 同形，只认 hook 用途（票 47）。
func (f *fakeSessionRepo) HookSessionKeysOwned(_ context.Context, userID string, keys []string) (map[string]bool, error) {
	return f.sessionKeysOwnedByPurpose(userID, keys, model.APITokenPurposeHooks), nil
}

// sessionKeysOwnedByPurpose 按播种的行与用途复刻仓储的归属查询。
func (f *fakeSessionRepo) sessionKeysOwnedByPurpose(userID string, keys []string, purpose string) map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := make(map[string]bool, len(keys))
	for _, k := range keys {
		want[k] = true
	}
	owned := map[string]bool{}
	for _, row := range f.rows {
		if row.UserID != userID || !want[row.SessionKey] {
			continue
		}
		if f.purposes[row.APITokenID] == purpose {
			owned[row.SessionKey] = true
		}
	}
	return owned
}

// remoteHarness 在 harness 上补远程入口（票 05b）的依赖：Token 反查假实现
// 与既是读取又是管理的会话行假仓储；目标行的 Token 用途预置为 agent。
type remoteHarness struct {
	*harness
	repo *fakeSessionRepo
}

func newRemoteHarness(t *testing.T) *remoteHarness {
	t.Helper()
	repo := newFakeSessionRepo()
	repo.purposes[agentToken.ID] = model.APITokenPurposeAgent
	tok := agentToken
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	svc := agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           feed,
		Tx:             &fakeTx{},
		Sessions:       repo,
		States:         &fakeStates{},
		AgentTokens:    &fakeAgentTokens{tok: &tok},
		SessionAdmin:   repo,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	return &remoteHarness{
		harness: &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
		repo:    repo,
	}
}

// announce 经连接上报白名单（与 commandHarness 同一帧路径）。
func (h *remoteHarness) announce(t *testing.T, folders ...string) {
	t.Helper()
	h.conn.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 1,
		Folders: folders, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		_, ok := h.svc.Announced(agentToken.ID)
		return ok
	}, time.Second, 5*time.Millisecond, "白名单上报应已登记")
}

// businessFrames 取快照里的业务帧（剔除认证回执与票 64 的 session.follow）：
// 远程入口用例关心的是指令帧本身。
func businessFrames(all []agentserver.Frame) []agentserver.Frame {
	out := make([]agentserver.Frame, 0, len(all))
	for _, f := range all {
		switch f.Type {
		case agentserver.FrameAuthOK, agentserver.FrameSessionFollow:
			continue
		}
		out = append(out, f)
	}
	return out
}

// ResumeRemoteSession 的源解析分支（票 19 + 方案 C）：表驱动覆盖分叉与接管
// 两档 ×（有行 / 无行+folder / 无行缺 folder / 无行+folder 越白名单）。
// 分叉（mode=fork）落临时 UUID 目标行、帧 fork=true；接管（mode=takeover）
// 代理托管行原地续开（不落新行）、终端会话建 session_key=源键的目标行、
// 帧 fork=false。拒绝路径不落行不下发帧。
func TestResumeRemoteSession_ForkSourceResolution(t *testing.T) {
	const (
		termKey = "term-sess"
		ghost   = "ghost-sid"
		folder  = `C:/work/demo`
		outSide = `C:/elsewhere`
	)

	cases := []struct {
		name         string
		mode         string // 请求的续开模式
		withSource   bool   // 播种 hook 记录的终端源行（键 term-sess）
		withAgentRow bool   // 播种本代理托管的行（键 term-sess 或 busy-sid）
		folder       string // 请求里的 folder
		sid          string // 请求的会话键
		wantStatus   int
		wantCode     string
		wantRows     int    // CreateClaudeSession 次数
		wantFrame    bool   // 是否下发 session.resume
		wantFork     bool   // 期望帧的 fork 标记
		wantSrcKey   string // 期望帧的源 claude 会话键
		wantCwd      string // 期望帧与目标行的 cwd
		wantRowKey   string // 期望目标行 session_key（""=断言临时 UUID 可解析）
		wantSameRow  string // 非 "" 时：原地续开应复用该行 ID（不落新行）
	}{
		{
			name: "fork+有行：走既有路径，cwd 来自源行",
			mode: agentserver.ResumeModeFork, withSource: true, sid: termKey,
			wantStatus: 200, wantRows: 1, wantFrame: true, wantFork: true,
			wantSrcKey: termKey, wantCwd: folder, wantRowKey: "",
		},
		{
			name: "fork+无行+folder：以请求 sid 为源键、folder 为 cwd",
			mode: agentserver.ResumeModeFork, folder: folder, sid: ghost,
			wantStatus: 200, wantRows: 1, wantFrame: true, wantFork: true,
			wantSrcKey: ghost, wantCwd: folder, wantRowKey: "",
		},
		{
			name: "fork+无行缺 folder：维持 404 未记录文案，不落行不下发",
			mode: agentserver.ResumeModeFork, folder: "", sid: ghost,
			wantStatus: 404, wantCode: model.CodeNotFound, wantRows: 0, wantFrame: false,
		},
		{
			name: "fork+无行+folder 越白名单：409 不落行",
			mode: agentserver.ResumeModeFork, folder: outSide, sid: ghost,
			wantStatus: 409, wantCode: model.CodeAgentOffline, wantRows: 0, wantFrame: false,
		},
		{
			name: "takeover+代理托管行：原地续开复用原行，帧 fork=false",
			mode: agentserver.ResumeModeTakeover, withAgentRow: true, sid: termKey,
			wantStatus: 200, wantRows: 0, wantFrame: true, wantFork: false,
			wantSrcKey: termKey, wantCwd: folder, wantSameRow: "row-agent",
		},
		{
			name: "takeover+代理托管行 running：409 conflict",
			mode: agentserver.ResumeModeTakeover, withAgentRow: true, sid: "busy-sid",
			wantStatus: 409, wantCode: model.CodeConflict, wantRows: 0, wantFrame: false,
		},
		{
			name: "takeover+hook 源行：建 session_key=源键的新行，帧 fork=false",
			mode: agentserver.ResumeModeTakeover, withSource: true, sid: termKey,
			wantStatus: 200, wantRows: 1, wantFrame: true, wantFork: false,
			wantSrcKey: termKey, wantCwd: folder, wantRowKey: termKey,
		},
		{
			name: "takeover+无行+folder：目标行 session_key=源键，帧 fork=false",
			mode: agentserver.ResumeModeTakeover, folder: folder, sid: ghost,
			wantStatus: 200, wantRows: 1, wantFrame: true, wantFork: false,
			wantSrcKey: ghost, wantCwd: folder, wantRowKey: ghost,
		},
		{
			name: "takeover+无行缺 folder：404 未记录文案，不落行不下发",
			mode: agentserver.ResumeModeTakeover, folder: "", sid: ghost,
			wantStatus: 404, wantCode: model.CodeNotFound, wantRows: 0, wantFrame: false,
		},
		{
			name: "takeover+无行+folder 越白名单：409 不落行",
			mode: agentserver.ResumeModeTakeover, folder: outSide, sid: ghost,
			wantStatus: 409, wantCode: model.CodeAgentOffline, wantRows: 0, wantFrame: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRemoteHarness(t)
			if tc.withSource {
				h.repo.seed(model.ClaudeSession{
					ID: "row-term", UserID: agentToken.UserID, APITokenID: "tok-hooks",
					SessionKey: termKey, CWD: folder, State: model.ClaudeSessionStateEnded,
				}, model.APITokenPurposeHooks)
			}
			if tc.withAgentRow {
				state := model.ClaudeSessionStateIdle
				if tc.sid == "busy-sid" {
					state = model.ClaudeSessionStateRunning
				}
				h.repo.seed(model.ClaudeSession{
					ID: "row-agent", UserID: agentToken.UserID, APITokenID: agentToken.ID,
					SessionKey: tc.sid, CWD: folder, State: state,
				}, model.APITokenPurposeAgent)
			}
			h.connect(t)
			h.announce(t, `C:/work/demo`)

			targetID, err := h.svc.ResumeRemoteSession(context.Background(),
				agentToken.UserID, agentToken.PublicID, tc.sid, tc.folder, tc.mode, agentserver.ModelChoice{})

			if tc.wantStatus != 200 {
				require.Error(t, err)
				assert.Equal(t, tc.wantStatus, statusOfErr(t, err))
				assert.Equal(t, tc.wantCode, codeOfErr(t, err))
				assert.Empty(t, targetID)
				// 拒绝路径不下发业务帧：留出异步写帧的窗口再断言不出现。
				// 票 64 起 auth_ok 之后还有 session.follow（播种的托管行带
				// cwd），它们不是本用例关心的业务帧，剔除后再断言。
				time.Sleep(50 * time.Millisecond)
				assert.Empty(t, businessFrames(h.conn.snapshot()),
					"拒绝路径不下发业务帧（除认证回执与 follow 外无帧）")
				return
			}
			require.NoError(t, err)
			rows := h.repo.createdRows()
			assert.Len(t, rows, tc.wantRows, "落行次数不符")
			// 出帧是异步写：等满 session.resume（认证回执与 follow 帧不算，
			// 票 64）再断言内容。
			require.Eventually(t, func() bool {
				return len(businessFrames(h.conn.snapshot())) >= 1
			}, time.Second, 5*time.Millisecond, "应下发 session.resume")
			frames := businessFrames(h.conn.snapshot())
			f := frames[len(frames)-1]
			assert.Equal(t, agentserver.FrameSessionResume, f.Type)
			assert.Equal(t, tc.wantFork, f.Fork, "帧的 fork 标记按模式分档")
			assert.Equal(t, tc.wantSrcKey, f.ClaudeSessionID, "帧的源会话键按分支取源行或请求值")
			assert.Equal(t, tc.wantCwd, f.Cwd)
			if tc.wantSameRow != "" {
				assert.Equal(t, tc.wantSameRow, targetID, "原地接管复用原行 ID")
				assert.Equal(t, tc.wantSameRow, f.SessionRowID, "帧指向原行")
				return
			}
			assert.Equal(t, rows[0].ID, f.SessionRowID, "帧指向新建的目标行")
			assert.Equal(t, targetID, rows[0].ID, "回应与落行同一行 ID")
			assert.Equal(t, tc.wantCwd, rows[0].CWD, "目标行 cwd 与帧同源")
			assert.Equal(t, model.ClaudeSessionStateRunning, rows[0].State)
			assert.Equal(t, agentToken.ID, rows[0].APITokenID, "目标行绑当前代理 Token")
			if tc.wantRowKey == "" {
				_, parseErr := uuid.Parse(rows[0].SessionKey)
				require.NoError(t, parseErr, "分叉目标行先占临时 UUID")
			} else {
				assert.Equal(t, tc.wantRowKey, rows[0].SessionKey, "接管单线：目标行 session_key=源键")
			}
		})
	}
}
