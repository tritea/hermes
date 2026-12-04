package model

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestStopPayloadBackgroundBusy 后台任务未完的判定（system-design 3.3，
// spike FINDINGS：Stop 载荷带 session_crons）：background_tasks 与
// session_crons 任一非空都算忙；缺失、null、空数组都算闲。
func TestStopPayloadBackgroundBusy(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"两者都缺失", `{"session_id":"s"}`, false},
		{"空数组", `{"session_id":"s","background_tasks":[],"session_crons":[]}`, false},
		{"null", `{"session_id":"s","background_tasks":null,"session_crons":null}`, false},
		{"后台任务非空", `{"session_id":"s","background_tasks":[{"id":"b1"}]}`, true},
		{"定时任务非空", `{"session_id":"s","session_crons":[{"id":"c1"}]}`, true},
		{"两者非空", `{"session_id":"s","background_tasks":[{}],"session_crons":[{}]}`, true},
		{"一个空一个非空", `{"session_id":"s","background_tasks":[],"session_crons":[{}]}`, true},
		{"空对象也算闲", `{"session_id":"s","background_tasks":{}}`, false},
		{"未知形态按忙", `{"session_id":"s","background_tasks":"busy"}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := DecodeStop([]byte(tc.raw))
			require.NoError(t, err)
			assert.Equal(t, tc.want, payload.BackgroundBusy())
		})
	}
}

// TestDecodeStopSessionCrons session_crons 原样保留（元素形态不信任，
// 只判空非空）。
func TestDecodeStopSessionCrons(t *testing.T) {
	payload, err := DecodeStop([]byte(`{"session_id":"s","session_crons":[{"id":"c1","schedule":"* * * * *"}]}`))
	require.NoError(t, err)
	var crons []map[string]any
	require.NoError(t, json.Unmarshal(payload.SessionCrons, &crons))
	assert.Len(t, crons, 1)
	assert.Equal(t, "c1", crons[0]["id"])
}
