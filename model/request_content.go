package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 请求正文的长度上限（system-design 第 6 节）。
const (
	// RequestSummaryMaxRunes 是摘要上限：不超过 200 字符的纯文本。
	RequestSummaryMaxRunes = 200
	// DecisionMessageMaxRunes 是附言上限（api.md 第 7 节）。
	DecisionMessageMaxRunes = 2000
)

// RequestKindFromToolName 把 PermissionRequest 的 tool_name 翻译成请求类型：
// AskUserQuestion 是提问，ExitPlanMode 是计划审批，其余都是权限确认
// （api.md 第 4 节：三者同在 PermissionRequest 上处理）。
func RequestKindFromToolName(toolName string) string {
	switch toolName {
	case "AskUserQuestion":
		return RequestKindQuestion
	case "ExitPlanMode":
		return RequestKindPlan
	default:
		return RequestKindPermission
	}
}

// BuildRequestContent 构造请求正文视图（api.md 第 7 节）：permission 保留
// 原始 tool_input；question 收敛成 {questions:[...]}；plan 收敛成 {plan:"…"}。
// 提问与计划的回应构造（updatedInput）也从这份正文重建，见 hook_response。
// tool_input 不是 JSON 对象时按“载荷无法处理”返回错误。
func BuildRequestContent(kind string, toolInput []byte) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(toolInput, &obj); err != nil {
		return nil, fmt.Errorf("%w: tool_input 不是 JSON 对象: %v", ErrHookPayload, err)
	}
	switch kind {
	case RequestKindQuestion:
		questions, ok := obj["questions"]
		if !ok {
			return nil, fmt.Errorf("%w: 提问载荷缺少 questions", ErrHookPayload)
		}
		return json.Marshal(map[string]json.RawMessage{"questions": questions})
	case RequestKindPlan:
		plan, ok := obj["plan"]
		if !ok {
			return nil, fmt.Errorf("%w: 计划载荷缺少 plan", ErrHookPayload)
		}
		return json.Marshal(map[string]json.RawMessage{"plan": plan})
	default:
		return append([]byte(nil), toolInput...), nil
	}
}

// Question 是提问正文里的一道题：原文与选项标签（api.md 第 7 节：
// answers 的键必须是问题原文，值必须是选项标签）。
type Question struct {
	Question    string
	Options     []string
	MultiSelect bool
}

// ParseQuestionContent 解析提问类请求的正文：questions 数组里每题的
// question、options[].label 与 multiSelect。畸形正文返回错误，调用方
// 以校验失败拒绝决策而不是编出回应。
func ParseQuestionContent(content []byte) ([]Question, error) {
	var wire struct {
		Questions []struct {
			Question string `json:"question"`
			Options  []struct {
				Label string `json:"label"`
			} `json:"options"`
			MultiSelect bool `json:"multiSelect"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(content, &wire); err != nil {
		return nil, fmt.Errorf("提问正文无法解析: %w", err)
	}
	questions := make([]Question, 0, len(wire.Questions))
	for _, q := range wire.Questions {
		parsed := Question{Question: q.Question, MultiSelect: q.MultiSelect}
		for _, opt := range q.Options {
			if opt.Label != "" {
				parsed.Options = append(parsed.Options, opt.Label)
			}
		}
		questions = append(questions, parsed)
	}
	return questions, nil
}

// BuildRequestSummary 构造不超过 200 字符的纯文本摘要（system-design 1.2）。
// Bash 取命令文本；编辑类取路径；提问取第一道题；计划取计划首行；
// 其余退回工具名。换行压成空格，超长截断。
func BuildRequestSummary(kind, toolName string, toolInput []byte) string {
	text := summaryText(kind, toolName, toolInput)
	text = strings.Join(strings.Fields(text), " ") // 各类空白压成单个空格
	return truncateRunes(text, RequestSummaryMaxRunes)
}

// summaryText 按类型挑摘要来源。解析失败退回工具名：摘要是给人看的
// 提示，不能因为载荷形态出乎意料而让请求创建失败。
func summaryText(kind, toolName string, toolInput []byte) string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(toolInput, &obj); err != nil {
		return toolName
	}
	switch kind {
	case RequestKindQuestion:
		if raw, ok := obj["questions"]; ok {
			var qs []struct {
				Question string `json:"question"`
			}
			if json.Unmarshal(raw, &qs) == nil && len(qs) > 0 && qs[0].Question != "" {
				return qs[0].Question
			}
		}
	case RequestKindPlan:
		if raw, ok := obj["plan"]; ok {
			var plan string
			if json.Unmarshal(raw, &plan) == nil {
				return firstLine(plan)
			}
		}
	default:
		if raw, ok := obj["command"]; ok && toolName == "Bash" {
			var cmd string
			if json.Unmarshal(raw, &cmd) == nil {
				return cmd
			}
		}
		for _, key := range []string{"file_path", "path", "notebook_path"} {
			if raw, ok := obj[key]; ok {
				var p string
				if json.Unmarshal(raw, &p) == nil && p != "" {
					return p
				}
			}
		}
	}
	return toolName
}

// firstLine 取第一段非空行。
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

// truncateRunes 按 rune 截断，超长补省略号。
func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

// 高风险写法的稳定标记（system-design 第 4 节）：命中与否只用于界面
// 提示，不改变处理流程。初始清单：递归删除、强制推送、跳过钩子提交、
// 把下载内容直接交给 shell、写入 .ssh、.gnupg、.claude/settings.json、
// .env，以及使用 sudo。
const (
	RiskFlagRecursiveDelete     = "recursive_delete"
	RiskFlagForcePush           = "force_push"
	RiskFlagCommitSkipHooks     = "commit_skip_hooks"
	RiskFlagPipeToShell         = "pipe_to_shell"
	RiskFlagWriteSSH            = "write_ssh"
	RiskFlagWriteGnuPG          = "write_gnupg"
	RiskFlagWriteClaudeSettings = "write_claude_settings"
	RiskFlagWriteEnvFile        = "write_env_file"
	RiskFlagUseSudo             = "use_sudo"
	// 票 27（只增不改）：代理本机风险分级给出的原因并入现有 risk_flags，
	// 现有界面提示自动覆盖。文本标签在 i18n 的 risk.* 下。
	RiskFlagOutOfWhitelist = "out_of_whitelist"
	RiskFlagDisallowedMCP  = "disallowed_mcp"
)

// fileToolNames 是携带路径参数的编辑类工具：高风险路径匹配也看它们
// （system-design 第 4 节“编辑类请求的路径”）。
var fileToolNames = map[string]bool{
	"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true,
}

// RequestRiskFlags 对一条请求做高风险写法匹配：Bash 类看命令文本，
// 编辑类看路径。返回命中的标记列表；没有命中返回空列表。
func RequestRiskFlags(toolName string, toolInput []byte) []string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(toolInput, &obj); err != nil {
		return nil
	}
	var flags []string
	if toolName == "Bash" {
		if raw, ok := obj["command"]; ok {
			var cmd string
			if json.Unmarshal(raw, &cmd) == nil {
				flags = commandRiskFlags(cmd)
			}
		}
	}
	if fileToolNames[toolName] {
		flags = append(flags, pathRiskFlags(toolInput)...)
	}
	return flags
}

// commandRiskFlags 匹配 Bash 命令文本里的高风险写法。
func commandRiskFlags(cmd string) []string {
	var flags []string
	match := func(flag string, needles ...string) {
		if flagsHas(flags, flag) {
			return
		}
		for _, n := range needles {
			if strings.Contains(cmd, n) {
				flags = append(flags, flag)
				return
			}
		}
	}
	match(RiskFlagRecursiveDelete, "rm -rf", "rm -fr", "rm -r -f", "rm -f -r")
	match(RiskFlagForcePush, "--force", "-f origin")
	match(RiskFlagCommitSkipHooks, "--no-verify")
	match(RiskFlagPipeToShell, "| sh", "| bash", "|sh", "|bash")
	match(RiskFlagUseSudo, "sudo ")
	return flags
}

// pathRiskFlags 匹配编辑类工具的路径字段里的高风险写法。
func pathRiskFlags(toolInput []byte) []string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(toolInput, &obj); err != nil {
		return nil
	}
	flags := make([]string, 0, 2)
	match := func(flag string, needle string) {
		for _, key := range []string{"file_path", "path", "notebook_path"} {
			raw, ok := obj[key]
			if !ok {
				continue
			}
			var p string
			if json.Unmarshal(raw, &p) == nil && strings.Contains(p, needle) {
				flags = append(flags, flag)
				return
			}
		}
	}
	match(RiskFlagWriteSSH, ".ssh")
	match(RiskFlagWriteGnuPG, ".gnupg")
	match(RiskFlagWriteClaudeSettings, ".claude/settings.json")
	match(RiskFlagWriteEnvFile, ".env")
	return flags
}

// flagsHas 报告列表里是否已有该标记（保持无重复）。
func flagsHas(flags []string, flag string) bool {
	for _, f := range flags {
		if f == flag {
			return true
		}
	}
	return false
}

// mergeAnswers 把 answers 字段加进一个 JSON 对象的副本，返回
// updatedInput 的字节：提问类回应是原始 tool_input 另加 answers 字段
// （api.md 第 4 节）。base 不是 JSON 对象时从空对象起（防御性，正文
// 由 BuildRequestContent 保证是对象）。
func mergeAnswers(base []byte, answers []byte) []byte {
	obj := map[string]json.RawMessage{}
	_ = json.Unmarshal(base, &obj) // 畸形时保持空对象
	if answers != nil {
		obj["answers"] = json.RawMessage(answers)
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return []byte("{}")
	}
	return out
}
