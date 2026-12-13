// 本机审计文件的用例（票 23，BDD）：仅追加 JSONL、0600、旧条目在重开后
// 仍然保留（append-only 语义），条目带来源 IP（服务器透传）。
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAuditLog_AppendOnlyPersistence 追加持久化：两次打开写三条，先前的
// 条目不被覆盖；每行都是合法 JSON；client_ip 进条目；权限 0600。
func TestAuditLog_AppendOnlyPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")

	first, err := OpenAuditLog(path)
	require.NoError(t, err)
	first.Record(AuditEntry{Action: "session.start", SessionRowID: "row-1", ClientIP: "203.0.113.9"})
	first.Record(AuditEntry{Action: "message.send", SessionRowID: "row-1", ClientIP: "203.0.113.9"})
	require.NoError(t, first.Close())

	// 重新打开：旧条目必须还在（仅追加，不截断）。
	second, err := OpenAuditLog(path)
	require.NoError(t, err)
	second.Record(AuditEntry{
		Action: "permission.decision", SessionRowID: "row-1",
		ClientIP: "198.51.100.7", Tool: "Bash", Decision: "deny", Reason: "user",
	})
	require.NoError(t, second.Close())

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	require.Len(t, lines, 3, "三条动作三行 JSONL")

	var entries []AuditEntry
	for i, line := range lines {
		var e AuditEntry
		require.NoError(t, json.Unmarshal([]byte(line), &e), "第 %d 行必须是合法 JSON", i+1)
		_, err := time.Parse(time.RFC3339Nano, e.TS)
		require.NoError(t, err, "ts 必须是 RFC3339")
		entries = append(entries, e)
	}
	assert.Equal(t, "session.start", entries[0].Action)
	assert.Equal(t, "203.0.113.9", entries[0].ClientIP, "来源 IP 由服务器透传进审计")
	assert.Equal(t, "message.send", entries[1].Action)
	assert.Equal(t, "permission.decision", entries[2].Action)
	assert.Equal(t, "deny", entries[2].Decision)
	assert.Equal(t, "Bash", entries[2].Tool)

	info, err := os.Stat(path)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		// Windows 的 NTFS 没有 unix 权限位（Go 回 0666），0600 断言只在
		// POSIX 上钉住。
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "审计文件只属主可读写")
	}
}

// TestAuditLog_NilSafe 审计未配置（单测缺省）时 Record 是空操作，不炸。
func TestAuditLog_NilSafe(t *testing.T) {
	var audit *AuditLog
	assert.NotPanics(t, func() { audit.Record(AuditEntry{Action: "session.start"}) })
	assert.NoError(t, audit.Close())
}

// readAuditActions 读审计文件里的 action 序列（测试辅助）。
func readAuditActions(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		var e AuditEntry
		require.NoError(t, json.Unmarshal([]byte(line), &e), "审计文件必须一直是合法 JSONL")
		out = append(out, e.Action)
	}
	return out
}

// TestAuditLog_AppendOrder 并发写不交错：互斥锁下每行完整。
func TestAuditLog_AppendOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAuditLog(path)
	require.NoError(t, err)
	done := make(chan struct{})
	for i := 0; i < 4; i++ {
		go func(n int) {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 25; j++ {
				audit.Record(AuditEntry{Action: "message.send", SessionRowID: "row-x"})
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		<-done
	}
	require.NoError(t, audit.Close())

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	require.Len(t, lines, 100)
	for _, line := range lines {
		var e AuditEntry
		require.NoError(t, json.Unmarshal([]byte(line), &e), "并发写不能产生残行")
	}
}
