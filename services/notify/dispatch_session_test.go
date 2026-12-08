// 通知带会话用例（票 07，spec 4.6 拍板 4：正文统一“接入 · 项目 · 短标识”，
// 用户明确保留接入名；缺项省略段、分隔符不打头不打尾）；提醒类推送标题
// 用类型文案、深链改为提醒详情 /notices/{id}；邮件加“来源：项目 · 短标识”
// 一行（缺项整行不渲染），提醒邮件链接到提醒详情。推送载荷仍是封闭三键
// {title, body, url}。黑盒风格与 push_test.go 相同：假渠道记录载荷与邮件，
// 断言渲染后的内容。
//
// 注意：本文件引用 model.RequestNotificationMeta / model.NoticeNotificationMeta
// 的 ProjectName、ShortKey 字段（票 07 的 model/仓储改动）。字段落地前
// 本包编译失败——这就是票 07 的 RED 状态。
package notify

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/mail"
)

// withSource 给默认请求行补上来源两段（票 07 落地后 meta 才有这两个字段）。
func withSource(h *harness, projectName, shortKey string) {
	h.reqs.byID[testReq].ProjectName = projectName
	h.reqs.byID[testReq].ShortKey = shortKey
}

// requestPushPayload 只留推送渠道，入队一条请求类通知并分发，返回载荷。
func requestPushPayload(t *testing.T, h *harness) map[string]any {
	t.Helper()
	h.clk.Advance(1 * time.Second)
	requireNoErr(t, h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()))
	h.clk.Advance(20 * time.Second)
	res, err := h.svc.DispatchOnce(context.Background())
	requireNoErr(t, err)
	if res.Sent != 1 || len(h.push.sent) != 1 {
		t.Fatalf("期望一次推送: %+v", res)
	}
	var payload map[string]any
	if err := json.Unmarshal(h.push.sent[0].payload, &payload); err != nil {
		t.Fatalf("载荷不是合法 JSON: %v", err)
	}
	return payload
}

// noticePushPayload 同 requestPushPayload，提醒类。
func noticePushPayload(t *testing.T, h *harness) map[string]any {
	t.Helper()
	h.clk.Advance(1 * time.Second)
	requireNoErr(t, h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice))
	res, err := h.svc.DispatchOnce(context.Background())
	requireNoErr(t, err)
	if res.Sent != 1 || len(h.push.sent) != 1 {
		t.Fatalf("期望一次推送: %+v", res)
	}
	var payload map[string]any
	if err := json.Unmarshal(h.push.sent[0].payload, &payload); err != nil {
		t.Fatalf("载荷不是合法 JSON: %v", err)
	}
	return payload
}

// TestDispatch_RequestPushBodyCarriesSessionSource 请求类推送（spec 4.6
// 拍板 4）：标题仍是工具名、深链仍是 /requests/{id}，正文变成
// “接入 · 项目 · 短标识”；摘要照旧不得出现。
func TestDispatch_RequestPushBodyCarriesSessionSource(t *testing.T) {
	h := newHarness(t)
	pushOnly(h)
	withSource(h, "hermes", "a1b2")
	payload := requestPushPayload(t, h)

	if len(payload) != 3 || payload["title"] == nil || payload["body"] == nil || payload["url"] == nil {
		t.Fatalf("载荷键不是封闭的三键集合: %v", payload)
	}
	if payload["title"] != "Bash" {
		t.Fatalf("标题仍是工具名: %v", payload["title"])
	}
	if payload["body"] != "工作笔记本 · hermes · a1b2" {
		t.Fatalf("正文应是“接入 · 项目 · 短标识”: %v", payload["body"])
	}
	if payload["url"] != "/requests/"+testReq {
		t.Fatalf("深链不变: %v", payload["url"])
	}
	if strings.Contains(string(h.push.sent[0].payload), "npm install left-pad") {
		t.Fatalf("推送载荷含摘要文本: %s", h.push.sent[0].payload)
	}
}

// TestDispatch_RequestPushBodyOmitsMissingSourceParts 缺项省略段（spec
// 4.6）：只有非空段参与连接，分隔符不打头不打尾。
func TestDispatch_RequestPushBodyOmitsMissingSourceParts(t *testing.T) {
	cases := []struct {
		name              string
		project, shortKey string
		wantBody          string
	}{
		{"全缺：只剩接入名", "", "", "工作笔记本"},
		{"缺短标识", "hermes", "", "工作笔记本 · hermes"},
		{"缺项目名", "", "a1b2", "工作笔记本 · a1b2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			pushOnly(h)
			withSource(h, tc.project, tc.shortKey)
			payload := requestPushPayload(t, h)
			if payload["body"] != tc.wantBody {
				t.Fatalf("正文应为 %q: %v", tc.wantBody, payload["body"])
			}
		})
	}
}

// TestDispatch_NoticePushTitleByKind 提醒类推送（票 07）：标题按类型取
// 固定文案（不再用项目名标题），正文是与请求类统一的“接入 · 项目 · 短标识”
// 三段式（spec 4.6 拍板 4），深链一律改为提醒详情 /notices/{id}（不再依赖
// 会话行拼 /sessions/{id}）。
func TestDispatch_NoticePushTitleByKind(t *testing.T) {
	cases := []struct {
		kind      string
		wantTitle string
	}{
		{model.NoticeKindTurnFinished, "一轮工作结束"},
		{model.NoticeKindTurnFailed, "一轮工作异常结束"},
		{model.NoticeKindPermissionPromptSeen, "本机有确认在等"},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			h := newHarness(t)
			pushOnly(h)
			h.ntcs.byID[testNotice] = &model.NoticeNotificationMeta{
				Title: "hermes", Kind: tc.kind, SessionID: testSession,
				TokenName: "工作笔记本", ProjectName: "hermes", ShortKey: "a1b2",
			}
			payload := noticePushPayload(t, h)
			if payload["title"] != tc.wantTitle {
				t.Fatalf("标题应是类型文案 %q（不是提醒标题 %q）: %v",
					tc.wantTitle, "hermes", payload["title"])
			}
			if payload["body"] != "工作笔记本 · hermes · a1b2" {
				t.Fatalf("正文应是“接入 · 项目 · 短标识”: %v", payload["body"])
			}
			if payload["url"] != "/notices/"+testNotice {
				t.Fatalf("深链应改为提醒详情: %v", payload["url"])
			}
		})
	}
}

// TestDispatch_NoticePushBodyEmptyWhenSessionGone 会话行已被到期清理
// （票 07 的 LEFT JOIN 落定）：项目名与短标识留空，正文退化为接入名。
// 注：本断言按已拍板决定修正（spec 8.4：正文统一“接入 · 项目 · 短标识”，
// 用户明确保留接入名）——原稿期望空串，但载荷组装的口径是缺项省略、
// 只剩接入名，不是整条空正文；深链仍是提醒详情——它不再依赖会话行。
func TestDispatch_NoticePushBodyEmptyWhenSessionGone(t *testing.T) {
	h := newHarness(t)
	pushOnly(h)
	h.ntcs.byID[testNotice] = &model.NoticeNotificationMeta{
		Title: "hermes", Kind: model.NoticeKindTurnFinished, TokenName: "工作笔记本",
	}
	payload := noticePushPayload(t, h)
	if payload["body"] != "工作笔记本" {
		t.Fatalf("会话行不在时正文应退化为接入名: %v", payload["body"])
	}
	if payload["url"] != "/notices/"+testNotice {
		t.Fatalf("会话行不在时深链仍是提醒详情: %v", payload["url"])
	}
}

// dispatchEmails 入队并分发一轮，返回第一封邮件。
func dispatchFirstEmail(t *testing.T, h *harness, enqueue func() error) mail.Message {
	t.Helper()
	h.clk.Advance(1 * time.Second)
	requireNoErr(t, enqueue())
	h.clk.Advance(20 * time.Second)
	res, err := h.svc.DispatchOnce(context.Background())
	requireNoErr(t, err)
	if len(h.mail.messages) != 1 {
		t.Fatalf("期望一封邮件: %+v", res)
	}
	return h.mail.messages[0]
}

// TestDispatch_RequestEmailCarriesSourceLine 请求类邮件（票 07）：加
// “来源：项目 · 短标识”一行；链接、主题、摘要都不变；来源缺项时整行
// 不渲染。
func TestDispatch_RequestEmailCarriesSourceLine(t *testing.T) {
	t.Run("有项目与短标识：加来源行，链接不变", func(t *testing.T) {
		h := newHarness(t) // 默认邮件开
		withSource(h, "hermes", "a1b2")
		msg := dispatchFirstEmail(t, h, func() error {
			return h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now())
		})
		if msg.Subject != mail.SubjectRequestPending {
			t.Fatalf("主题不变: %q", msg.Subject)
		}
		for _, want := range []string{
			"来源：hermes · a1b2",
			"工作笔记本", "Bash", "npm install left-pad",
			"https://hermes.test/requests/" + testReq,
		} {
			if !strings.Contains(msg.Body, want) {
				t.Fatalf("请求邮件缺 %q\n%s", want, msg.Body)
			}
		}
	})

	t.Run("来源缺项：整行不渲染", func(t *testing.T) {
		h := newHarness(t) // 默认 meta 无项目名与短标识
		msg := dispatchFirstEmail(t, h, func() error {
			return h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now())
		})
		if strings.Contains(msg.Body, "来源：") {
			t.Fatalf("缺项时不得渲染来源行\n%s", msg.Body)
		}
	})
}

// TestDispatch_NoticeEmailSourceLineAndDetailLink 提醒类邮件（票 07）：
// 主题仍按类型分派；正文加“来源：项目 · 短标识”一行；链接改为提醒
// 详情 /notices/{id}（收件箱根路径的 inboxLink 随之删除）；来源缺项时
// 整行不渲染。
func TestDispatch_NoticeEmailSourceLineAndDetailLink(t *testing.T) {
	t.Run("有来源：来源行与提醒详情链接", func(t *testing.T) {
		h := newHarness(t)
		h.ntcs.byID[testNotice] = &model.NoticeNotificationMeta{
			Title: "hermes", Kind: model.NoticeKindTurnFailed, SessionID: testSession,
			ProjectName: "hermes", ShortKey: "a1b2",
		}
		msg := dispatchFirstEmail(t, h, func() error {
			return h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice)
		})
		if msg.Subject != mail.SubjectNoticeTurnFailed {
			t.Fatalf("主题仍按类型分派: %q", msg.Subject)
		}
		for _, want := range []string{
			"hermes", // 标题在正文里
			"来源：hermes · a1b2",
			"https://hermes.test/notices/" + testNotice,
		} {
			if !strings.Contains(msg.Body, want) {
				t.Fatalf("提醒邮件缺 %q\n%s", want, msg.Body)
			}
		}
	})

	t.Run("来源缺项：整行不渲染，链接仍是提醒详情", func(t *testing.T) {
		h := newHarness(t)
		// 默认 meta：会话行不在，项目名与短标识留空。
		msg := dispatchFirstEmail(t, h, func() error {
			return h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice)
		})
		if strings.Contains(msg.Body, "来源：") {
			t.Fatalf("缺项时不得渲染来源行\n%s", msg.Body)
		}
		if !strings.Contains(msg.Body, "https://hermes.test/notices/"+testNotice) {
			t.Fatalf("提醒邮件应链接到提醒详情\n%s", msg.Body)
		}
	})
}
