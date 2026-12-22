// last_prompt_test.go：票 72 对话名来源（最近一条用户提问）的规范化
// 纯函数表驱动用例：空白折叠、插话固定说明前缀剥离、按 rune 截断 120。
package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeLastPrompt(t *testing.T) {
	head := instructionDeliveryHead
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"空串", "", ""},
		{"只有空白", " \n\t\r ", ""},
		{"去首尾空白", "  你好  ", "你好"},
		{"连续空白收成单空格", "你好    世界", "你好 世界"},
		{"换行与制表符折叠为单空格", "第一行\n\n第二行\t结束\r\n第三行", "第一行 第二行 结束 第三行"},
		{"插话前缀与紧随换行剥掉", head + "\n继续检查日志", "继续检查日志"},
		{"插话前缀 CRLF 换行", head + "\r\n顺便 跑测试", "顺便 跑测试"},
		{"插话前缀无换行直接接正文", head + "直接继续", "直接继续"},
		{"插话前缀前有空白", " \n" + head + "\n继续", "继续"},
		{"插话前缀后正文多行折叠", head + "\n第一句\n第二句", "第一句 第二句"},
		{"插话前缀后只有空白", head + "\n   ", ""},
		{"插话前缀不完整不剥离", head[:10] + "继续", head[:10] + "继续"},
		{"普通文本含前缀字样不误剥", "用户说：" + head, "用户说：" + head},
		{"恰好 120 个字符不截断", strings.Repeat("字", 120), strings.Repeat("字", 120)},
		{"121 个字符截断加省略号", strings.Repeat("字", 121), strings.Repeat("字", 120) + "…"},
		{"插话前缀后超长按 rune 截断", head + "\n" + strings.Repeat("a", 130), strings.Repeat("a", 120) + "…"},
		{"折叠后超长按 rune 截断", strings.Repeat("字", 119) + " \n 结尾", strings.Repeat("字", 119) + " …"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, NormalizeLastPrompt(tc.raw))
		})
	}
}
