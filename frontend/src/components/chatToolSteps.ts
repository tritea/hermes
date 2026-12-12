// 工具步骤行识别（remote-agent 票 11，spec 决策 16）：代理侧把工具调用与
// 结果折叠成一行摘要消息（文本契约见 agent/upload.go：“调用工具 ” /
// “工具结果：” / “工具出错：”前缀，只增不改）。前端按前缀识别为“过程
// 步骤”而不是正文——渲染成更小的等宽淡色行，工具结果默认折叠、点击展开
// （展开仍经 renderMarkdown 消毒，XSS 面不变）。纯函数：单测钉住识别规则
// （组件层用例在 SessionChatPanelToolSteps.spec.ts）。
import type { AgentMessage } from '@/api/schema'

// 三个前缀是代理侧 upload.go 的文本契约（只增不改）：识别以这些开头的消息。
export const TOOL_CALL_PREFIX = '调用工具 '
export const TOOL_RESULT_PREFIX = '工具结果：'
export const TOOL_ERROR_PREFIX = '工具出错：'

// ToolStep 是一条识别出的步骤（判别联合）：
// - call：工具调用——toolName 是代理侧剥过 MCP 前缀的短名，rest 是参数摘要；
// - result：工具结果——isError 区分成功/失败，rest 是折叠态展示的一行摘要
//   （展开态渲染完整消息文本）。
export type ToolStep =
  | { kind: 'call'; toolName: string; rest: string }
  | { kind: 'result'; isError: boolean; rest: string }

// toolStepOf 识别一条消息文本：不匹配任何前缀（普通正文/回显/system 行）
// 返回 null——降噪只对过程消息生效，正文气泡不受影响。
export function toolStepOf(text: string): ToolStep | null {
  if (text.startsWith(TOOL_CALL_PREFIX)) {
    const body = text.slice(TOOL_CALL_PREFIX.length)
    const at = body.indexOf('：')
    if (at <= 0) {
      return { kind: 'call', toolName: body, rest: '' }
    }
    return { kind: 'call', toolName: body.slice(0, at), rest: body.slice(at + 1) }
  }
  if (text.startsWith(TOOL_RESULT_PREFIX)) {
    return { kind: 'result', isError: false, rest: text.slice(TOOL_RESULT_PREFIX.length) }
  }
  if (text.startsWith(TOOL_ERROR_PREFIX)) {
    return { kind: 'result', isError: true, rest: text.slice(TOOL_ERROR_PREFIX.length) }
  }
  return null
}

// toolStepOfMessage 按消息角色收紧识别：调用行是 assistant、结果行是 user
// （代理侧的固定角色），其他角色的同前缀文本不当步骤渲染；非 text 内容
// 类型（未知类型走占位卡分支）不识别。
export function toolStepOfMessage(msg: AgentMessage): ToolStep | null {
  if (msg.content_type !== 'text') {
    return null
  }
  const step = toolStepOf(msg.text)
  if (step === null) {
    return null
  }
  if (step.kind === 'call' && msg.role !== 'assistant') {
    return null
  }
  if (step.kind === 'result' && msg.role !== 'user') {
    return null
  }
  return step
}
