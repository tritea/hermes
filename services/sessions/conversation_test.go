package sessions_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
)

// TestDriverStateOf 票 68 §4.2：“谁在驱动”纯函数的表驱动用例。
func TestDriverStateOf(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time {
		v := now.Add(d)
		return &v
	}
	localRunning := &model.ClaudeSession{ID: "l", State: model.ClaudeSessionStateRunning, LastEventAt: at(-time.Minute)}
	localIdle := &model.ClaudeSession{ID: "l", State: model.ClaudeSessionStateIdle, LastEventAt: at(-time.Minute)}
	localIdleHold := &model.ClaudeSession{ID: "l", State: model.ClaudeSessionStateIdle, LastEventAt: at(-time.Minute), FollowupUntil: at(5 * time.Minute)}
	localWaiting := &model.ClaudeSession{ID: "l", State: model.ClaudeSessionStateWaiting, LastEventAt: at(-time.Minute)}
	localEnded := &model.ClaudeSession{ID: "l", State: model.ClaudeSessionStateRunning, LastEventAt: at(-time.Minute), EndedAt: at(-time.Second)}
	webRunning := &model.ClaudeSession{ID: "w", State: model.ClaudeSessionStateRunning, LastEventAt: at(-30 * time.Second)}
	webWaiting := &model.ClaudeSession{ID: "w", State: model.ClaudeSessionStateWaiting, LastEventAt: at(-30 * time.Second)}
	webIdle := &model.ClaudeSession{ID: "w", State: model.ClaudeSessionStateIdle, LastEventAt: at(-30 * time.Second)}
	webEnded := &model.ClaudeSession{ID: "w", State: model.ClaudeSessionStateRunning, LastEventAt: at(-20 * time.Second), EndedAt: at(-10 * time.Second)}
	followRunning := &model.ClaudeSession{ID: "w", State: model.ClaudeSessionStateRunning, ViewOnly: true, LastEventAt: at(-20 * time.Second)}
	windowRecent := at(-30 * time.Second)
	windowOld := at(-61 * time.Second)

	cases := []struct {
		name        string
		local       *model.ClaudeSession
		localState  string
		lastWindow  *time.Time
		web         *model.ClaudeSession
		agentOnline bool
		wantState   string
		wantUpdated *time.Time
	}{
		{
			name:  "本机 running → local_running",
			local: localRunning, localState: model.ClaudeSessionStateRunning,
			wantState: model.ConversationDriverLocalRunning, wantUpdated: localRunning.LastEventAt,
		},
		{
			name:  "本机 idle 且 followup_until 未到期 → local_waiting",
			local: localIdleHold, localState: model.ClaudeSessionStateIdle,
			wantState: model.ConversationDriverLocalWaiting, wantUpdated: localIdleHold.LastEventAt,
		},
		{
			name:  "本机 waiting → local_running",
			local: localWaiting, localState: model.ClaudeSessionStateWaiting,
			wantState: model.ConversationDriverLocalRunning, wantUpdated: localWaiting.LastEventAt,
		},
		{
			name:  "本机 idle 且挂起已到期 → none",
			local: localIdle, localState: model.ClaudeSessionStateIdle,
			wantState: model.ConversationDriverNone, wantUpdated: localIdle.LastEventAt,
		},
		{
			name:  "本机 ended → none",
			local: localEnded, localState: model.ClaudeSessionStateEnded,
			wantState: model.ConversationDriverNone, wantUpdated: localEnded.LastEventAt,
		},
		{
			name: "网页行 running 未结束 → web_running",
			web:  webRunning, agentOnline: true,
			wantState: model.ConversationDriverWebRunning, wantUpdated: webRunning.LastEventAt,
		},
		{
			name: "网页行 waiting 未结束 → web_running",
			web:  webWaiting, agentOnline: true,
			wantState: model.ConversationDriverWebRunning, wantUpdated: webWaiting.LastEventAt,
		},
		{
			name: "网页行 idle → none",
			web:  webIdle, agentOnline: true,
			wantState: model.ConversationDriverNone, wantUpdated: webIdle.LastEventAt,
		},
		{
			name: "网页行 ended_at 非空 → none（代理离线已标结束）",
			web:  webEnded, agentOnline: false,
			wantState: model.ConversationDriverNone, wantUpdated: webEnded.LastEventAt,
		},
		{
			name: "网页行 running 但代理离线（agentOnline=false）→ none",
			web:  webRunning, agentOnline: false,
			wantState: model.ConversationDriverNone, wantUpdated: webRunning.LastEventAt,
		},
		{
			name:  "网页 running 且本机 running → web_running（优先级）",
			local: localRunning, localState: model.ClaudeSessionStateRunning, web: webRunning, agentOnline: true,
			wantState: model.ConversationDriverWebRunning, wantUpdated: webRunning.LastEventAt,
		},
		{
			name:  "本机挂起且网页 running → web_running 优先",
			local: localIdleHold, localState: model.ClaudeSessionStateIdle, web: webRunning, agentOnline: true,
			wantState: model.ConversationDriverWebRunning,
		},
		{
			name:  "本机 running 且挂起未到期 → local_waiting 优先于 local_running",
			local: localIdleHold, localState: model.ClaudeSessionStateRunning,
			wantState: model.ConversationDriverLocalWaiting,
		},
		{
			name: "跟随行（view_only）永不 web_running：没有本机行 → none",
			web:  followRunning, agentOnline: true,
			wantState: model.ConversationDriverNone,
		},
		{
			name:  "跟随行（view_only）+ 本机 running → local_running",
			local: localRunning, localState: model.ClaudeSessionStateRunning, web: followRunning, agentOnline: true,
			wantState: model.ConversationDriverLocalRunning,
		},
		{
			name: "没有本机行、30 秒内有 local_window → local_running",
			web:  webIdle, agentOnline: true, lastWindow: windowRecent,
			wantState: model.ConversationDriverLocalRunning, wantUpdated: windowRecent,
		},
		{
			name:       "没有本机行、61 秒前的 local_window → none",
			lastWindow: windowOld,
			wantState:  model.ConversationDriverNone, wantUpdated: windowOld,
		},
		{
			name:       "没有本机行、没有网页行、60 秒内 local_window → local_running",
			lastWindow: windowRecent,
			wantState:  model.ConversationDriverLocalRunning, wantUpdated: windowRecent,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, updated := servicessessions.DriverStateOf(tc.local, tc.localState, tc.lastWindow, tc.web, tc.agentOnline, now)
			assert.Equal(t, tc.wantState, got)
			if tc.wantUpdated != nil {
				require.NotNil(t, updated)
				assert.True(t, updated.Equal(*tc.wantUpdated))
			}
		})
	}

	// updated_at 取本机行 last_event_at、网页行 last_event_at、最近一条
	// local_window 消息时间三者的最大值。
	latest := now.Add(-time.Second)
	_, updated := servicessessions.DriverStateOf(
		&model.ClaudeSession{LastEventAt: at(-2 * time.Minute)},
		model.ClaudeSessionStateIdle, &latest,
		&model.ClaudeSession{State: model.ClaudeSessionStateIdle, LastEventAt: at(-time.Minute)}, true, now)
	require.NotNil(t, updated)
	assert.True(t, updated.Equal(latest), "update_at 取三者最大值")
}

// fakeAgentDirectory 同时实现 AgentPresence 与 AgentFolderReader。
type fakeAgentDirectory struct {
	online  map[string]bool
	folders map[string][]string
}

func (f *fakeAgentDirectory) Online(tokenID string) bool { return f.online[tokenID] }

func (f *fakeAgentDirectory) LastFolders(tokenID string) ([]string, bool) {
	got, ok := f.folders[tokenID]
	return got, ok
}

// fakeSessionAgentTokens 实现 AgentTokenReader。
type fakeSessionAgentTokens struct {
	toks []model.APIToken
}

func (f *fakeSessionAgentTokens) GetAgentTokenByPublicID(_ context.Context, userID, publicID string, _ time.Time) (*model.APIToken, error) {
	for i := range f.toks {
		if f.toks[i].UserID == userID && f.toks[i].PublicID == publicID {
			out := f.toks[i]
			return &out, nil
		}
	}
	return nil, model.ErrNotFound
}

func (f *fakeSessionAgentTokens) ListValidAgentTokensByUser(_ context.Context, userID string, _ time.Time) ([]model.APIToken, error) {
	out := make([]model.APIToken, 0, len(f.toks))
	for _, tok := range f.toks {
		if tok.UserID == userID {
			out = append(out, tok)
		}
	}
	return out, nil
}

// newConversationSvc 构造带对话依赖的会话视图服务。
func newConversationSvc(store *fakeStore, dir *fakeAgentDirectory, toks []model.APIToken, now time.Time) *servicessessions.Service {
	store.publicIDs = map[string]string{}
	for _, tok := range toks {
		store.publicIDs[tok.ID] = tok.PublicID
	}
	if dir == nil {
		dir = &fakeAgentDirectory{online: map[string]bool{}, folders: map[string][]string{}}
	}
	return servicessessions.New(servicessessions.Config{
		Clock:         clock.NewFake(now),
		Sessions:      store,
		Instructions:  store,
		Events:        store,
		AgentPresence: dir,
		Tokens:        store,
		AgentTokens:   &fakeSessionAgentTokens{toks: toks},
		AgentFolders:  dir,
		LocalWindow:   store,
	})
}

// TestConversationOf_MergesLocalAndFollowRow 票 68：传本机行与传跟随行得到
// 同一份 conversation 块；id 是跟随行、成员行集合齐备、agent_id 反查、
// view_only 取规范行、driver 按两行状态计算。
func TestConversationOf_MergesLocalAndFollowRow(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	localAt := now.Add(-2 * time.Minute)
	webAt := now.Add(-time.Minute)
	localRow := model.ClaudeSession{
		ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateRunning, LastEventAt: &localAt,
	}
	webRow := model.ClaudeSession{
		ID: "follow-1", APITokenID: "tok-agent", SessionKey: "key-1", CWD: "/work/demo",
		ViewOnly: true, State: model.ClaudeSessionStateEnded, LastEventAt: &webAt,
	}
	tok := model.APIToken{ID: "tok-agent", UserID: "u", PublicID: "pub-agent", Purpose: model.APITokenPurposeAgent}
	dir := &fakeAgentDirectory{online: map[string]bool{"tok-agent": true}, folders: map[string][]string{"tok-agent": {"/work"}}}

	store := &fakeStore{
		detail:        &model.ClaudeSessionView{ClaudeSession: localRow, TokenPurpose: model.APITokenPurposeHooks},
		webRowOfLocal: &webRow,
		hookRows:      []model.ClaudeSession{localRow},
	}
	svc := newConversationSvc(store, dir, []model.APIToken{tok}, now)
	fromLocal, err := svc.ConversationOf(context.Background(), "u", "local-1")
	require.NoError(t, err)

	store.detail = &model.ClaudeSessionView{ClaudeSession: webRow, TokenPurpose: model.APITokenPurposeAgent}
	fromWeb, err := svc.ConversationOf(context.Background(), "u", "follow-1")
	require.NoError(t, err)

	assert.Equal(t, fromLocal, fromWeb, "传本机行与传跟随行得到同一份块")
	assert.Equal(t, "follow-1", fromLocal.ID, "规范行优先网页行")
	assert.Equal(t, "follow-1", fromLocal.WebSessionID)
	assert.Equal(t, "local-1", fromLocal.LocalSessionID)
	assert.Equal(t, []string{"follow-1", "local-1"}, fromLocal.RowIDs)
	assert.Equal(t, "pub-agent", fromLocal.AgentID, "agent_id 由网页行接入码反查")
	assert.True(t, fromLocal.ViewOnly)
	assert.True(t, fromLocal.Driver.AgentOnline)
	assert.Equal(t, model.ConversationDriverLocalRunning, fromLocal.Driver.State, "本机行在跑（网页跟随行不算 web_running）")
	require.NotNil(t, fromLocal.Driver.UpdatedAt)
	assert.True(t, fromLocal.Driver.UpdatedAt.Equal(webAt), "updated_at 取两行最近事件最大")
}

// TestGet_Conversation_TakenOverMatchesLocalEntry 票 68 审查第 1 条：从本机
// 行入口打开的 conversation 块与从无 follows 指针的接管网页行入口得到同一
// 份块；同键多条主行时一律取最新的主行，不再固定成请求行自身。
func TestGet_Conversation_TakenOverMatchesLocalEntry(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	newerAt := now.Add(-time.Minute)
	olderAt := now.Add(-time.Hour)
	localNew := model.ClaudeSession{
		ID: "local-new", SessionKey: "key-1", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateRunning, LastEventAt: &newerAt,
	}
	localOld := model.ClaudeSession{
		ID: "local-old", SessionKey: "key-1", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateIdle, LastEventAt: &olderAt,
	}
	taken := model.ClaudeSession{
		ID: "web-taken", APITokenID: "tok-agent", SessionKey: "key-1", CWD: "/work/demo",
		ProjectName: "demo", ViewOnly: false, State: model.ClaudeSessionStateIdle,
		FollowsSessionID: "", // 票 65 之前接管的行没有 follows 指针
	}
	tok := model.APIToken{ID: "tok-agent", UserID: "u", PublicID: "pub-agent"}
	dir := &fakeAgentDirectory{
		online:  map[string]bool{"tok-agent": true},
		folders: map[string][]string{"tok-agent": {"/work"}},
	}
	store := &fakeStore{
		hookRows:       []model.ClaudeSession{localNew, localOld}, // 最新在前
		webRowsByToken: map[string][]model.ClaudeSession{"tok-agent": {taken}},
	}
	svc := newConversationSvc(store, dir, []model.APIToken{tok}, now)
	ctx := context.Background()

	store.detail = &model.ClaudeSessionView{ClaudeSession: localOld, TokenPurpose: model.APITokenPurposeHooks}
	fromLocal, err := svc.ConversationOf(ctx, "u", localOld.ID)
	require.NoError(t, err)

	store.detail = &model.ClaudeSessionView{ClaudeSession: taken, TokenPurpose: model.APITokenPurposeAgent}
	fromWeb, err := svc.ConversationOf(ctx, "u", taken.ID)
	require.NoError(t, err)

	assert.Equal(t, fromWeb, fromLocal, "本机行入口（哪怕传旧主行）与接管网页行入口同一份块")
	assert.Equal(t, "web-taken", fromLocal.ID, "规范行取所属助手的网页行")
	assert.Equal(t, "web-taken", fromLocal.WebSessionID)
	assert.Equal(t, "local-new", fromLocal.LocalSessionID, "local 一律取同键最新主行")
	assert.Equal(t, []string{"web-taken", "local-new"}, fromLocal.RowIDs)
	assert.Equal(t, "pub-agent", fromLocal.AgentID)
}

// TestConversationOf_TakenOverRowViewOnlyFalse 票 68：已接管行（view_only=false）
// 的 view_only 为假，网页在跑时 driver=web_running。
func TestConversationOf_TakenOverRowViewOnlyFalse(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	webAt := now.Add(-time.Minute)
	webRow := model.ClaudeSession{
		ID: "row-agent", APITokenID: "tok-agent", SessionKey: "key-1", CWD: "/work/demo",
		ViewOnly: false, State: model.ClaudeSessionStateRunning, LastEventAt: &webAt,
	}
	localRow := model.ClaudeSession{ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", State: model.ClaudeSessionStateIdle}
	tok := model.APIToken{ID: "tok-agent", UserID: "u", PublicID: "pub-agent"}
	dir := &fakeAgentDirectory{online: map[string]bool{"tok-agent": true}}
	store := &fakeStore{
		detail:   &model.ClaudeSessionView{ClaudeSession: webRow, TokenPurpose: model.APITokenPurposeAgent},
		hookRows: []model.ClaudeSession{localRow},
	}
	svc := newConversationSvc(store, dir, []model.APIToken{tok}, now)
	conv, err := svc.ConversationOf(context.Background(), "u", "row-agent")
	require.NoError(t, err)
	assert.False(t, conv.ViewOnly)
	assert.Equal(t, model.ConversationDriverWebRunning, conv.Driver.State)
	assert.Equal(t, "local-1", conv.LocalSessionID)
}

// TestConversationOf_CoveringAgentWithoutWebRow 主会话补充：没有网页行时
// agent_id 按目录被哪台助手的允许文件夹覆盖来定（多个都覆盖取 Token 清单
// 里第一个），都没有覆盖才是空。
func TestConversationOf_CoveringAgentWithoutWebRow(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	localRow := model.ClaudeSession{
		ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	}
	tokA := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	tokB := model.APIToken{ID: "tok-b", UserID: "u", PublicID: "pub-b"}
	dir := &fakeAgentDirectory{
		online:  map[string]bool{"tok-a": true, "tok-b": false},
		folders: map[string][]string{"tok-a": {"/work"}, "tok-b": {"/work/demo"}},
	}
	store := &fakeStore{
		detail: &model.ClaudeSessionView{ClaudeSession: localRow, TokenPurpose: model.APITokenPurposeHooks},
	}
	svc := newConversationSvc(store, dir, []model.APIToken{tokA, tokB}, now)
	conv, err := svc.ConversationOf(context.Background(), "u", "local-1")
	require.NoError(t, err)
	assert.Equal(t, "pub-a", conv.AgentID, "多个助手都覆盖时取 Token 清单里第一个")
	assert.True(t, conv.Driver.AgentOnline)
	assert.Equal(t, "local-1", conv.ID, "没有网页行时规范行是本机行")
	assert.Empty(t, conv.WebSessionID)
	assert.Equal(t, []string{"local-1"}, conv.RowIDs)

	// 没有助手覆盖目录：agent_id 为空（传输层输出 null）、离线。
	store.detail = &model.ClaudeSessionView{
		ClaudeSession: model.ClaudeSession{ID: "local-out", SessionKey: "k-out", CWD: "/elsewhere", State: model.ClaudeSessionStateRunning},
		TokenPurpose:  model.APITokenPurposeHooks,
	}
	conv, err = svc.ConversationOf(context.Background(), "u", "local-out")
	require.NoError(t, err)
	assert.Empty(t, conv.AgentID)
	assert.False(t, conv.Driver.AgentOnline)
}

// TestConversationOf_DegradesOnQueryError 票 68 §3 B 第 5 步：附加查询失败
// 降级为按已知的那一行算，不报错。
func TestConversationOf_DegradesOnQueryError(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	localRow := model.ClaudeSession{
		ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", State: model.ClaudeSessionStateRunning,
	}
	store := &fakeStore{
		detail:    &model.ClaudeSessionView{ClaudeSession: localRow, TokenPurpose: model.APITokenPurposeHooks},
		webRowErr: assertAnError("boom"),
	}
	svc := newConversationSvc(store, nil, nil, now)
	conv, err := svc.ConversationOf(context.Background(), "u", "local-1")
	require.NoError(t, err, "附加查询失败不拖垮详情")
	assert.Equal(t, "local-1", conv.ID)
	assert.Equal(t, model.ConversationDriverLocalRunning, conv.Driver.State, "按已知的本机行算")
}

type assertError string

func (e assertError) Error() string  { return string(e) }
func assertAnError(msg string) error { return assertError(msg) }

// TestGet_Conversation 票 68：Get 详情末尾补 conversation 块。
func TestGet_Conversation(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	localRow := model.ClaudeSession{ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", State: model.ClaudeSessionStateRunning}
	store := &fakeStore{
		detail: &model.ClaudeSessionView{ClaudeSession: localRow, TokenPurpose: model.APITokenPurposeHooks},
	}
	svc := newConversationSvc(store, nil, nil, now)
	view, _, err := svc.Get(context.Background(), "u", "local-1")
	require.NoError(t, err)
	require.NotNil(t, view.Conversation)
	assert.Equal(t, "local-1", view.Conversation.ID)
	assert.Equal(t, "local-1", view.Conversation.LocalSessionID)
}

// listConvSvc 构造带列表依赖的服务。
func listConvSvc(store *fakeStore, dir *fakeAgentDirectory, toks []model.APIToken, now time.Time) *servicessessions.Service {
	store.publicIDs = map[string]string{}
	for _, tok := range toks {
		store.publicIDs[tok.ID] = tok.PublicID
	}
	if dir == nil {
		dir = &fakeAgentDirectory{online: map[string]bool{}, folders: map[string][]string{}}
	}
	return servicessessions.New(servicessessions.Config{
		Clock:         clock.NewFake(now),
		Sessions:      store,
		Instructions:  store,
		Events:        store,
		AgentPresence: dir,
		Tokens:        store,
		AgentTokens:   &fakeSessionAgentTokens{toks: toks},
		AgentFolders:  dir,
		LocalWindow:   store,
	})
}

// TestListConversations_MergesLocalAndFollowRow 票 68：本机行 + 跟随行只回一条，
// id 是跟随行、driver 按两行状态算。
func TestListConversations_MergesLocalAndFollowRow(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	local := model.ClaudeSession{
		ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", ProjectName: "demo", Title: "本机标题",
		State: model.ClaudeSessionStateRunning, LastEventAt: &at,
	}
	web := model.ClaudeSession{
		ID: "follow-1", APITokenID: "tok-a", SessionKey: "key-1", CWD: "/work/demo", ProjectName: "demo",
		ViewOnly: true, State: model.ClaudeSessionStateEnded, LastEventAt: &at,
	}
	tok := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	dir := &fakeAgentDirectory{online: map[string]bool{"tok-a": true}, folders: map[string][]string{"tok-a": {"/work"}}}
	store := &fakeStore{webRows: []model.ClaudeSession{web}, linkedRows: []model.ClaudeSession{local}}
	svc := listConvSvc(store, dir, []model.APIToken{tok}, now)

	items, total, err := svc.ListConversations(context.Background(), "u", "pub-a", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	assert.Equal(t, "follow-1", items[0].ID)
	assert.Equal(t, "follow-1", items[0].WebSessionID)
	assert.Equal(t, "local-1", items[0].LocalSessionID)
	assert.Equal(t, []string{"follow-1", "local-1"}, items[0].RowIDs)
	assert.True(t, items[0].ViewOnly)
	assert.True(t, items[0].Driver.AgentOnline)
	assert.Equal(t, model.ConversationDriverLocalRunning, items[0].Driver.State)
	assert.Equal(t, "demo", items[0].DisplayName)
}

// TestListConversations_LocalOnlyAndCoverage 票 68：只有本机行时 id 是本机行，
// 目录不在助手允许文件夹内且无跟随行时不回。
func TestListConversations_LocalOnlyAndCoverage(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	covered := model.ClaudeSession{
		ID: "local-in", SessionKey: "key-in", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	outside := model.ClaudeSession{
		ID: "local-out", SessionKey: "key-out", CWD: "/elsewhere", ProjectName: "elsewhere",
		State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	tok := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	dir := &fakeAgentDirectory{online: map[string]bool{}, folders: map[string][]string{"tok-a": {"/work"}}}
	store := &fakeStore{unlinkedRows: []model.ClaudeSession{covered, outside}}
	svc := listConvSvc(store, dir, []model.APIToken{tok}, now)

	items, total, err := svc.ListConversations(context.Background(), "u", "pub-a", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	assert.Equal(t, "local-in", items[0].ID, "只有本机行时规范行是本机行")
	assert.Empty(t, items[0].WebSessionID)
	assert.Equal(t, "local-in", items[0].LocalSessionID)
	assert.Equal(t, model.ConversationDriverNone, items[0].Driver.State)
	assert.False(t, items[0].Driver.AgentOnline)
}

// TestListConversations_TwoAssistantsFirstCoveringWins 票 68：同一本机行被两个
// 助手覆盖时只在 Token 清单里第一个助手下。
func TestListConversations_TwoAssistantsFirstCoveringWins(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	local := model.ClaudeSession{
		ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	tokA := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	tokB := model.APIToken{ID: "tok-b", UserID: "u", PublicID: "pub-b"}
	dir := &fakeAgentDirectory{
		online:  map[string]bool{"tok-a": true, "tok-b": true},
		folders: map[string][]string{"tok-a": {"/work"}, "tok-b": {"/work/demo"}},
	}
	store := &fakeStore{unlinkedRows: []model.ClaudeSession{local}}
	svc := listConvSvc(store, dir, []model.APIToken{tokA, tokB}, now)

	items, total, err := svc.ListConversations(context.Background(), "u", "pub-b", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, items, "第二个助手不回同一本机行")

	items, total, err = svc.ListConversations(context.Background(), "u", "pub-a", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	assert.Equal(t, "local-1", items[0].ID)
}

// TestListConversations_SubAgentSeparate 票 68：子代理行单独成条、不与主会话
// 合并（即使共享会话键）。
func TestListConversations_SubAgentSeparate(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	web := model.ClaudeSession{
		ID: "web-1", APITokenID: "tok-a", SessionKey: "key-1", CWD: "/work/demo",
		State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	local := model.ClaudeSession{
		ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	sub := model.ClaudeSession{
		ID: "sub-1", SessionKey: "key-1", AgentID: "agent-7", CWD: "/work/demo",
		State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	tok := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	dir := &fakeAgentDirectory{online: map[string]bool{"tok-a": true}, folders: map[string][]string{"tok-a": {"/work"}}}
	store := &fakeStore{
		webRows:      []model.ClaudeSession{web},
		linkedRows:   []model.ClaudeSession{local},
		subAgentRows: []model.ClaudeSession{sub},
	}
	svc := listConvSvc(store, dir, []model.APIToken{tok}, now)

	items, total, err := svc.ListConversations(context.Background(), "u", "pub-a", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	require.Len(t, items, 2)
	byID := map[string]model.ConversationView{}
	for _, it := range items {
		byID[it.ID] = it
	}
	main, ok := byID["web-1"]
	require.True(t, ok, "主会话规范行是网页行")
	assert.False(t, main.SubAgent)
	subConv, ok := byID["sub-1"]
	require.True(t, ok, "子代理行单独成条")
	assert.True(t, subConv.SubAgent)
	assert.Equal(t, "local-1", main.LocalSessionID)
	assert.Equal(t, "sub-1", subConv.LocalSessionID, "子代理行本身就是本机行，不归并主会话的本机行")
}

// TestListConversations_OwnershipNewestFollowWins 票 68 审查第 4 条：同一
// 会话键在两个助手下各有网页行、且都指向同一条本机行时，按最新创建的跟随
// 行定归属助手 B；A 的列表只有自己的网页行（不并进本机行），B 的列表有
// 网页行 + 本机行；从本机行打开详情用的是 B 的网页行。
func TestListConversations_OwnershipNewestFollowWins(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	olderAt := now.Add(-time.Hour)
	newerAt := now.Add(-time.Minute)
	local := model.ClaudeSession{
		ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", State: model.ClaudeSessionStateRunning,
		LastEventAt: &newerAt,
	}
	webA := model.ClaudeSession{
		ID: "web-a", APITokenID: "tok-a", SessionKey: "key-1", CWD: "/work/demo",
		ViewOnly: true, FollowsSessionID: "local-1", State: model.ClaudeSessionStateEnded,
		CreatedAt: olderAt, LastEventAt: &olderAt,
	}
	webB := model.ClaudeSession{
		ID: "web-b", APITokenID: "tok-b", SessionKey: "key-1", CWD: "/work/demo",
		ViewOnly: true, FollowsSessionID: "local-1", State: model.ClaudeSessionStateEnded,
		CreatedAt: newerAt, LastEventAt: &newerAt,
	}
	tokA := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	tokB := model.APIToken{ID: "tok-b", UserID: "u", PublicID: "pub-b"}
	dir := &fakeAgentDirectory{
		online:  map[string]bool{"tok-a": true, "tok-b": true},
		folders: map[string][]string{"tok-a": {"/work"}, "tok-b": {"/work"}},
	}
	store := &fakeStore{
		hookMainRows: []model.ClaudeSession{local},
		followRows:   []model.ClaudeSession{webB, webA}, // 最新在前
		webRowsByToken: map[string][]model.ClaudeSession{
			"tok-a": {webA},
			"tok-b": {webB},
		},
		hookRows: []model.ClaudeSession{local},
	}
	svc := listConvSvc(store, dir, []model.APIToken{tokA, tokB}, now)
	ctx := context.Background()

	itemsA, totalA, err := svc.ListConversations(ctx, "u", "pub-a", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), totalA)
	require.Len(t, itemsA, 1)
	assert.Equal(t, "web-a", itemsA[0].ID, "A 只列自己的网页行")
	assert.Empty(t, itemsA[0].LocalSessionID, "本机行归属最新的跟随行助手 B，不并进主会话 A")

	itemsB, totalB, err := svc.ListConversations(ctx, "u", "pub-b", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), totalB)
	require.Len(t, itemsB, 1)
	assert.Equal(t, "web-b", itemsB[0].ID)
	assert.Equal(t, "local-1", itemsB[0].LocalSessionID, "归属助手 B 的列表含本机成员")

	store.detail = &model.ClaudeSessionView{ClaudeSession: local, TokenPurpose: model.APITokenPurposeHooks}
	conv, err := svc.ConversationOf(ctx, "u", "local-1")
	require.NoError(t, err)
	assert.Equal(t, "web-b", conv.ID, "本机行详情取归属助手 B 的网页行")
	assert.Equal(t, "pub-b", conv.AgentID)
}

// TestListConversations_OpenAndFolderFilter 票 68：open=1 只回网页行未结束的；
// folder 精确匹配（大小写/分隔符归一），subtree=1 子树匹配。
func TestListConversations_OpenAndFolderFilter(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	endedAt := now.Add(-time.Second)
	running := model.ClaudeSession{
		ID: "web-run", APITokenID: "tok-a", SessionKey: "k1", CWD: `C:/Work/Demo`,
		State: model.ClaudeSessionStateRunning, LastEventAt: &at,
	}
	idle := model.ClaudeSession{
		ID: "web-idle", APITokenID: "tok-a", SessionKey: "k2", CWD: `C:\work\demo\sub`,
		State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	ended := model.ClaudeSession{
		ID: "web-ended", APITokenID: "tok-a", SessionKey: "k3", CWD: `C:/work/demo`,
		State: model.ClaudeSessionStateEnded, EndedAt: &endedAt, LastEventAt: &at,
	}
	localOnly := model.ClaudeSession{
		ID: "local-1", SessionKey: "k4", CWD: `C:/work/demo`, State: model.ClaudeSessionStateIdle,
		LastEventAt: &at,
	}
	tok := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	dir := &fakeAgentDirectory{online: map[string]bool{"tok-a": true}, folders: map[string][]string{"tok-a": {`C:/work`}}}
	store := &fakeStore{
		webRows:      []model.ClaudeSession{running, idle, ended},
		unlinkedRows: []model.ClaudeSession{localOnly},
	}
	svc := listConvSvc(store, dir, []model.APIToken{tok}, now)
	ctx := context.Background()

	// open=1：只回网页行未结束且状态 running/waiting/idle 的（localOnly 无网页行不算）。
	items, _, err := svc.ListConversations(ctx, "u", "pub-a", servicessessions.ListConversationsInput{Open: true})
	require.NoError(t, err)
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	assert.ElementsMatch(t, []string{"web-run", "web-idle"}, ids)

	// folder 精确匹配：Windows 下大小写与分隔符归一命中根目录的三条（含
	// localOnly）；非 Windows 按平台语义大小写敏感、反斜杠不是分隔符，同一
	// 字符串不命中（产品实现的 Windows 语义由 GOOS 分支保留）。
	wantExact := []string{}
	wantSubtree := []string{}
	if runtime.GOOS == "windows" {
		wantExact = []string{"web-run", "web-ended", "local-1"}
		wantSubtree = []string{"web-run", "web-idle", "web-ended", "local-1"}
	}
	items, _, err = svc.ListConversations(ctx, "u", "pub-a", servicessessions.ListConversationsInput{Folder: `c:\work\demo`})
	require.NoError(t, err)
	ids = nil
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	assert.ElementsMatch(t, wantExact, ids)

	// subtree=1：Windows 下根目录子树内的 web-idle 也在内。
	items, _, err = svc.ListConversations(ctx, "u", "pub-a", servicessessions.ListConversationsInput{Folder: `c:/work/demo`, Subtree: true})
	require.NoError(t, err)
	ids = nil
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	assert.ElementsMatch(t, wantSubtree, ids)
}

// TestListConversations_PaginationAndSort 票 68：按 driver.updated_at 倒序
// （并列按 id），分页 total 为过滤后的总数。
func TestListConversations_PaginationAndSort(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	t1, t2 := now.Add(-3*time.Minute), now.Add(-time.Minute)
	rows := []model.ClaudeSession{
		{ID: "web-a", APITokenID: "tok-a", SessionKey: "k1", CWD: "/work", State: model.ClaudeSessionStateIdle, LastEventAt: &t2},
		{ID: "web-b", APITokenID: "tok-a", SessionKey: "k2", CWD: "/work", State: model.ClaudeSessionStateIdle, LastEventAt: &t2},
		{ID: "web-c", APITokenID: "tok-a", SessionKey: "k3", CWD: "/work", State: model.ClaudeSessionStateIdle, LastEventAt: &t1},
	}
	tok := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	dir := &fakeAgentDirectory{online: map[string]bool{"tok-a": true}, folders: map[string][]string{"tok-a": {"/work"}}}
	store := &fakeStore{webRows: rows}
	svc := listConvSvc(store, dir, []model.APIToken{tok}, now)
	ctx := context.Background()

	items, total, err := svc.ListConversations(ctx, "u", "pub-a", servicessessions.ListConversationsInput{Page: 1, Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	require.Len(t, items, 2)
	assert.Equal(t, "web-a", items[0].ID, "updated_at 并列按 id 升序")
	assert.Equal(t, "web-b", items[1].ID)

	items, total, err = svc.ListConversations(ctx, "u", "pub-a", servicessessions.ListConversationsInput{Page: 2, Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	require.Len(t, items, 1)
	assert.Equal(t, "web-c", items[0].ID, "更新的在前，旧的在后")

	// 未知助手 404；缺 agent_id 400。
	_, _, err = svc.ListConversations(ctx, "u", "pub-missing", servicessessions.ListConversationsInput{})
	require.Error(t, err)
	_, _, err = svc.ListConversations(ctx, "u", "", servicessessions.ListConversationsInput{})
	require.Error(t, err)
}
