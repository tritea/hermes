// conversation_last_prompt_test.go：票 72 对话读取模型的 last_prompt（最近
// 一条用户提问）服务层用例：详情与列表带字段、经网页行查询、规范化、
// 没有网页行/没有消息为空串、查询失败降级。
package sessions_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
)

type promptCall struct {
	userID    string
	sessionID string
}

type fakeLastPromptReader struct {
	textBySession map[string]string
	err           error
	calls         []promptCall
}

func (f *fakeLastPromptReader) LastUserMessageText(_ context.Context, userID, sessionID string) (string, error) {
	f.calls = append(f.calls, promptCall{userID: userID, sessionID: sessionID})
	if f.err != nil {
		return "", f.err
	}
	return f.textBySession[sessionID], nil
}

func newPromptSvc(store *fakeStore, reader servicessessions.LastPromptReader,
	dir *fakeAgentDirectory, toks []model.APIToken, now time.Time) *servicessessions.Service {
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
		LastPrompt:    reader,
	})
}

func TestConversationOf_LastPrompt(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	localRow := model.ClaudeSession{
		ID: "local-1", SessionKey: "key-1", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	}
	webRow := model.ClaudeSession{
		ID: "follow-1", APITokenID: "tok-agent", SessionKey: "key-1", CWD: "/work/demo",
		ViewOnly: true, State: model.ClaudeSessionStateEnded,
	}
	tok := model.APIToken{ID: "tok-agent", UserID: "u", PublicID: "pub-agent", Purpose: model.APITokenPurposeAgent}
	dir := &fakeAgentDirectory{
		online:  map[string]bool{"tok-agent": true},
		folders: map[string][]string{"tok-agent": {"/work"}},
	}
	store := &fakeStore{
		detail:        &model.ClaudeSessionView{ClaudeSession: localRow, TokenPurpose: model.APITokenPurposeHooks},
		webRowOfLocal: &webRow,
		hookRows:      []model.ClaudeSession{localRow},
	}
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"多行与空白折叠", "  请检查\n  日志  ", "请检查 日志"},
		{"插话固定说明前缀剥掉", model.InstructionDeliveryHead + "\n继续查日志", "继续查日志"},
		{"超长截到 120 加省略号", strings.Repeat("长", 130), strings.Repeat("长", 120) + "…"},
		{"没有用户消息", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := &fakeLastPromptReader{textBySession: map[string]string{"follow-1": tc.raw}}
			svc := newPromptSvc(store, reader, dir, []model.APIToken{tok}, now)
			conv, err := svc.ConversationOf(context.Background(), "u", "local-1")
			require.NoError(t, err)
			assert.Equal(t, tc.want, conv.LastPrompt)
			assert.Equal(t, []promptCall{{userID: "u", sessionID: "follow-1"}}, reader.calls,
				"按对话的网页行查询")
		})
	}

	// 没有网页行（只有本机行）：不查询、为空串。
	reader := &fakeLastPromptReader{textBySession: map[string]string{"local-1": "本机行不该被当作消息源"}}
	storeNoWeb := &fakeStore{
		detail:   &model.ClaudeSessionView{ClaudeSession: localRow, TokenPurpose: model.APITokenPurposeHooks},
		hookRows: []model.ClaudeSession{localRow},
	}
	svc := newPromptSvc(storeNoWeb, reader, dir, []model.APIToken{tok}, now)
	conv, err := svc.ConversationOf(context.Background(), "u", "local-1")
	require.NoError(t, err)
	assert.Empty(t, conv.LastPrompt)
	assert.Empty(t, reader.calls, "没有网页行时不查询消息")

	// 查询失败降级为空串，详情照常返回。
	failing := &fakeLastPromptReader{err: errors.New("boom")}
	svc = newPromptSvc(store, failing, dir, []model.APIToken{tok}, now)
	conv, err = svc.ConversationOf(context.Background(), "u", "local-1")
	require.NoError(t, err, "附加查询失败不拖垮详情")
	assert.Empty(t, conv.LastPrompt)
}

func TestListConversations_LastPrompt(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	webA := model.ClaudeSession{
		ID: "web-a", APITokenID: "tok-a", SessionKey: "key-a", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	webB := model.ClaudeSession{
		ID: "web-b", APITokenID: "tok-a", SessionKey: "key-b", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateIdle, LastEventAt: &at,
	}
	localOnly := model.ClaudeSession{
		ID: "local-only", SessionKey: "key-c", CWD: "/work/demo", ProjectName: "demo",
		State: model.ClaudeSessionStateRunning, LastEventAt: &at,
	}
	tok := model.APIToken{ID: "tok-a", UserID: "u", PublicID: "pub-a"}
	dir := &fakeAgentDirectory{online: map[string]bool{"tok-a": true}, folders: map[string][]string{"tok-a": {"/work"}}}
	store := &fakeStore{
		webRows:      []model.ClaudeSession{webA, webB},
		unlinkedRows: []model.ClaudeSession{localOnly},
	}
	reader := &fakeLastPromptReader{textBySession: map[string]string{
		"web-a":      model.InstructionDeliveryHead + "\n问题 A",
		"web-b":      strings.Repeat("乙", 130),
		"local-only": "本机行不该被查询",
	}}
	svc := newPromptSvc(store, reader, dir, []model.APIToken{tok}, now)
	items, total, err := svc.ListConversations(context.Background(), "u", "pub-a", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	byID := map[string]model.ConversationView{}
	for _, it := range items {
		byID[it.ID] = it
	}
	assert.Equal(t, "问题 A", byID["web-a"].LastPrompt, "各自的网页行取各自最近提问")
	assert.Equal(t, strings.Repeat("乙", 120)+"…", byID["web-b"].LastPrompt)
	assert.Empty(t, byID["local-only"].LastPrompt, "没有网页行的对话为空串")
	for _, call := range reader.calls {
		assert.NotEqual(t, "local-only", call.sessionID, "只按网页行查询")
	}

	// 查询失败降级为空串，列表照常返回。
	failing := &fakeLastPromptReader{err: errors.New("boom")}
	svc = newPromptSvc(store, failing, dir, []model.APIToken{tok}, now)
	items, total, err = svc.ListConversations(context.Background(), "u", "pub-a", servicessessions.ListConversationsInput{})
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	for _, it := range items {
		assert.Empty(t, it.LastPrompt)
	}
}
