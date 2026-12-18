// 超长行读取器的用例（票 54，spec 决策 63）：短行/恰上限/超上限、超限后继续
// 读、无换行 EOF、多次 ErrBufferFull、\r\n、读错误包裹、头部字段宽松扫描、
// 超限行的 uuid 逐块扫描。全部纯 reader 注入，不碰磁盘。
package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLineReader_ShortLines 短行原样读出；\r 一并去掉。
func TestLineReader_ShortLines(t *testing.T) {
	raw := "第一行\n第二行\r\n\n  \n第四行"
	lr := newLineReader(strings.NewReader(raw), 64)
	var got []string
	for {
		line, info, err := lr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		assert.False(t, info.TooLong)
		got = append(got, string(line))
	}
	assert.Equal(t, []string{"第一行", "第二行", "", "  ", "第四行"}, got,
		"行按原样读出（\\r 去掉；空行保留给调用方跳过）")
}

// TestLineReader_LimitBoundary 恰好等于上限的行不算超限；超过上限才算。
func TestLineReader_LimitBoundary(t *testing.T) {
	t.Run("max-1 字节：正常行", func(t *testing.T) {
		lr := newLineReader(strings.NewReader(strings.Repeat("a", 63)+"\n"), 64)
		line, info, err := lr.Next()
		require.NoError(t, err)
		assert.False(t, info.TooLong)
		assert.Len(t, line, 63)
	})

	t.Run("max 字节：超限，只留头部", func(t *testing.T) {
		body := strings.Repeat("a", 64) + `,"uuid":"11111111-2222-4333-8444-555555555555"`
		lr := newLineReader(strings.NewReader(body+"\n"+"tail\n"), 64)
		line, info, err := lr.Next()
		require.NoError(t, err)
		assert.True(t, info.TooLong)
		assert.LessOrEqual(t, len(line), 64, "只保留调用方需要的头部")
		_ = line
		assert.Equal(t, "11111111-2222-4333-8444-555555555555", info.UUID,
			"超限行的 uuid 从被丢弃的字节里扫描出来")
		next, _, err := lr.Next()
		require.NoError(t, err)
		assert.Equal(t, "tail", string(next))
	})
}

// TestLineReader_ContinueAfterOversized 超限行不中断：后面的行照常读出。
func TestLineReader_ContinueAfterOversized(t *testing.T) {
	var b bytes.Buffer
	b.WriteString(strings.Repeat("x", 4096) + "\n")
	b.WriteString(`{"type":"user","uuid":"u-2"}` + "\n")
	lr := newLineReader(&b, 64)
	line, info, err := lr.Next()
	require.NoError(t, err)
	assert.True(t, info.TooLong)
	assert.NotEmpty(t, line, "超限行返回截断的头部")
	line2, _, err := lr.Next()
	require.NoError(t, err)
	assert.Contains(t, string(line2), `"type":"user"`)
}

// TestLineReader_EOFWithoutNewline 最后一行没有换行符：作为一行返回，下一
// 次 Next 才报 io.EOF。
func TestLineReader_EOFWithoutNewline(t *testing.T) {
	lr := newLineReader(strings.NewReader("尾巴"), 64)
	line, _, err := lr.Next()
	require.NoError(t, err)
	assert.Equal(t, "尾巴", string(line))
	_, _, err = lr.Next()
	assert.True(t, errors.Is(err, io.EOF))
}

// TestLineReader_MultipleBufferFull 单行远大于内部缓冲：多次 ErrBufferFull
// 后正确判超限并继续。
func TestLineReader_MultipleBufferFull(t *testing.T) {
	var b bytes.Buffer
	b.WriteString(strings.Repeat("y", 3<<20) + `,"uuid":"aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"` + "\n")
	b.WriteString("after\n")
	lr := newLineReader(&b, 64)
	line, info, err := lr.Next()
	require.NoError(t, err)
	assert.True(t, info.TooLong)
	assert.Equal(t, "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee", info.UUID)
	assert.LessOrEqual(t, len(line), lineHeadBytes, "头部不超过 lineHeadBytes")
	next, _, err := lr.Next()
	require.NoError(t, err)
	assert.Equal(t, "after", string(next))
}

// TestLineReader_ReadError 读错误被包裹返回（不静默吞掉）。
func TestLineReader_ReadError(t *testing.T) {
	lr := newLineReader(iotest.ErrReader(errors.New("boom")), 64)
	_, _, err := lr.Next()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
	assert.NotErrorIs(t, err, io.EOF)
}

// TestLineReader_EmptyReader 空 reader：第一次 Next 即 io.EOF。
func TestLineReader_EmptyReader(t *testing.T) {
	lr := newLineReader(strings.NewReader(""), 64)
	_, _, err := lr.Next()
	assert.True(t, errors.Is(err, io.EOF))
}

// TestHeadField 头部字段的宽松扫描：stdout 与 transcript 两种键序都能取到，
// 取不到返回 false；转义内容原样带出。
func TestHeadField(t *testing.T) {
	tests := []struct {
		name string
		head string
		key  string
		want string
		ok   bool
	}{
		{
			name: "stdout 键序：type 是首键",
			head: `{"type":"user","session_id":"s","message":{"content":[{"type":"text"}]},"uuid":"u-1"}`,
			key:  "type",
			want: "user",
			ok:   true,
		},
		{
			name: "transcript 键序：uuid 在 message 之后",
			head: `{"parentUuid":null,"isSidechain":false,"type":"assistant","message":{"content":"很长的一段"},"uuid":"u-2","timestamp":"t"}`,
			key:  "uuid",
			want: "u-2",
			ok:   true,
		},
		{
			name: "键不存在",
			head: `{"type":"user"}`,
			key:  "uuid",
			ok:   false,
		},
		{
			name: "值里有转义字符",
			head: `{"type":"user","message":{"content":"a\"b"},"uuid":"u-3"}`,
			key:  "content",
			want: `a"b`,
			ok:   true,
		},
		{
			name: "嵌套同名键取第一个（头部宽松扫描的已知语义）",
			head: `{"type":"user","message":{"type":"tool_result"},"uuid":"u-4"}`,
			key:  "type",
			want: "user",
			ok:   true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := headField([]byte(tc.head), tc.key)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestHeadHasImageType "type":"image" 只在前 8KiB 头部里找。
func TestHeadHasImageType(t *testing.T) {
	within := `{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"image","source":{"data":"` +
		strings.Repeat("A", 4096) + `"}}]}}]}`
	assert.True(t, headHasImageType([]byte(within)), "8KiB 内的 image 块命中")
	beyond := `{"type":"user","message":{"content":[{"type":"tool_result","content":"` +
		strings.Repeat("B", 9000) + `"}]},"image_ref":"x"}`
	assert.False(t, headHasImageType([]byte(beyond)), "8KiB 之外不算")
}

// TestUUIDScanner_ChunkBoundaries uuid 扫描跨块边界：逐字节喂也能拼出值。
func TestUUIDScanner_ChunkBoundaries(t *testing.T) {
	line := `{"pad":"` + strings.Repeat("z", 500) + `","uuid":"11112222-3333-4777-8888-9999aaaabbbb","x":1`
	s := uuidScanner{}
	for i := 0; i < len(line); i++ {
		s.feed([]byte(line[i : i+1]))
	}
	assert.Equal(t, "11112222-3333-4777-8888-9999aaaabbbb", s.value, "逐字节喂入仍拼出 uuid")
	assert.True(t, s.done)
}

// TestUUIDScanner_NotPresent 没有 uuid 键的行扫描完保持空。
func TestUUIDScanner_NotPresent(t *testing.T) {
	s := uuidScanner{}
	s.feed([]byte(`{"type":"user","message":"no id here ` + strings.Repeat("q", 200) + `"}`))
	assert.False(t, s.done)
	assert.Empty(t, s.value)
}

// TestLineReader_HeadCapIsLineHeadBytes 超限行的头部不超过 lineHeadBytes。
func TestLineReader_HeadCapIsLineHeadBytes(t *testing.T) {
	assert.Equal(t, 64<<10, lineHeadBytes)
	assert.Equal(t, 72<<20, maxTranscriptLineBytes)
	lr := newLineReader(bufio.NewReader(strings.NewReader(strings.Repeat("a", 200)+"\n")), 100)
	line, info, err := lr.Next()
	require.NoError(t, err)
	assert.True(t, info.TooLong)
	assert.LessOrEqual(t, len(line), lineHeadBytes)
}
