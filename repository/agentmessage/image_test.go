// GetOwnedImageMessage 的用例（票 54）：属主命中并解密、他人会话/跨会话/
// 非 image 内容一律 ErrNotFound（不泄露存在性）。
package agentmessage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// ctxOf 取用例的裸 context（仓储用例不碰超时）。
func ctxOf(h *harness) context.Context { return context.Background() }

// appendImageMsg 经 AppendMessages 播种一条 image 占位消息，返回带 ID 的行。
func appendImageMsg(h *harness, userID, sessionID string) model.AgentMessage {
	h.T.Helper()
	placeholder := `{"v":1,"sid":"sid-x","line":"9b2f0c1e-5d4a-4b8c-8e7f-1a2b3c4d5e6f","n":0,"w":390,"h":844,"bytes":23813,"type":"image/png","sha256":"` +
		"91265dbf1a7f2299c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4" + `"}`
	rows, err := h.Store.AppendMessages(context.Background(), userID, sessionID, []model.AgentMessage{{
		Role:        model.AgentMessageRoleUser,
		ContentType: model.AgentMessageContentTypeImage,
		Text:        []byte(placeholder),
	}})
	require.NoError(h.T, err)
	require.Len(h.T, rows, 1)
	return rows[0]
}

// TestGetOwnedImageMessage_OwnedAndDecrypted 属主命中：解密回明文占位、
// content_type=image。
func TestGetOwnedImageMessage_OwnedAndDecrypted(t *testing.T) {
	h := start(t)
	placeholder := `{"v":1,"sid":"sid-x","line":"9b2f0c1e-5d4a-4b8c-8e7f-1a2b3c4d5e6f","n":0,"w":390,"h":844,"bytes":23813,"type":"image/png","sha256":"` +
		"91265dbf1a7f2299c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4" + `"}`

	seeded := appendImageMsg(h, h.UserA, "sess-a")
	require.Equal(t, model.AgentMessageContentTypeImage, seeded.ContentType)
	require.Equal(t, placeholder, string(seeded.Text), "appendImageMsg 应写入这份占位")

	row, err := h.Store.GetOwnedImageMessage(ctxOf(h), h.UserA, "sess-a", seeded.ID)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, model.AgentMessageContentTypeImage, row.ContentType)
	assert.Equal(t, placeholder, string(row.Text), "读回应已解密")
}

// TestGetOwnedImageMessage_RejectsOthers 他人会话、同属主跨会话、text 内容
// 类型都不给：一律 ErrNotFound，不泄露存在性。
func TestGetOwnedImageMessage_RejectsOthers(t *testing.T) {
	h := start(t)
	seeded := appendImageMsg(h, h.UserA, "sess-a")

	// 他人会话行（UserB 用自己的 sess-b 查 sess-a 的消息）。
	_, err := h.Store.GetOwnedImageMessage(ctxOf(h), h.UserB, "sess-b", seeded.ID)
	assert.ErrorIs(t, err, model.ErrNotFound)

	// 同属主但消息不在该会话行下。
	_, err = h.Store.GetOwnedImageMessage(ctxOf(h), h.UserA, "sess-a2", seeded.ID)
	assert.ErrorIs(t, err, model.ErrNotFound)

	// text 消息不是 image 占位：按 404 处理。
	textMsg := appendMsg(model.AgentMessageRoleUser, "普通文本")
	rows, err := h.Store.AppendMessages(ctxOf(h), h.UserA, "sess-a", []model.AgentMessage{textMsg})
	require.NoError(t, err)
	_, err = h.Store.GetOwnedImageMessage(ctxOf(h), h.UserA, "sess-a", rows[0].ID)
	assert.ErrorIs(t, err, model.ErrNotFound)
}
