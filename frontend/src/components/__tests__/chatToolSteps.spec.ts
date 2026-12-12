// 工具步骤行识别（remote-agent 票 11，spec 决策 16）：代理侧把工具调用与
// 结果折叠成一行摘要消息（文本契约见 agent/upload.go：“调用工具 ” /
// “工具结果：” / “工具出错：”前缀）。前端按前缀把它们识别为“过程步骤”
// 而不是正文——渲染成弱化步骤行，工具结果默认折叠、点击展开。纯函数，
// 单测钉住识别规则（组件层用例在 SessionChatPanelToolSteps.spec.ts）。
import { describe, expect, it } from 'vitest'
import { toolStepOf, toolStepOfMessage } from '@/components/chatToolSteps'
import type { AgentMessage } from '@/api/schema'

function row(seq: number, text: string, role = 'assistant'): AgentMessage {
  return { seq, role, content_type: 'text', text, created_at: '2026-01-02T00:00:00Z' }
}

describe('toolStepOf（文本前缀识别）', () => {
  it('“调用工具 ”前缀识别为调用步骤，拆出短工具名与参数摘要', () => {
    const step = toolStepOf('调用工具 web_search_prime：search_query=今日新闻')
    expect(step).toEqual({ kind: 'call', toolName: 'web_search_prime', rest: 'search_query=今日新闻' })
  })

  it('无参数摘要（冒号后为空）时 rest 为空串', () => {
    expect(toolStepOf('调用工具 Bash：')).toEqual({ kind: 'call', toolName: 'Bash', rest: '' })
    expect(toolStepOf('调用工具 mcp__x__y')).toEqual({ kind: 'call', toolName: 'mcp__x__y', rest: '' })
  })

  it('“工具结果：”识别为结果步骤；“工具出错：”识别为出错结果', () => {
    expect(toolStepOf('工具结果：4 条结果，首条：标题')).toEqual({ kind: 'result', isError: false, rest: '4 条结果，首条：标题' })
    expect(toolStepOf('工具出错：boom')).toEqual({ kind: 'result', isError: true, rest: 'boom' })
  })

  it('普通正文不识别：返回 null（降噪不碰正文气泡）', () => {
    expect(toolStepOf('收到，这就去看')).toBeNull()
    expect(toolStepOf('')).toBeNull()
    expect(toolStepOf('调用工具：缺前缀空格')).toBeNull()
  })
})

describe('toolStepOfMessage（按角色收紧）', () => {
  it('调用行必须是 assistant、结果行必须是 user（代理侧固定角色），其余角色不识别', () => {
    expect(toolStepOfMessage(row(1, '调用工具 Bash：ls', 'assistant'))).toEqual({ kind: 'call', toolName: 'Bash', rest: 'ls' })
    expect(toolStepOfMessage(row(2, '工具结果：ok', 'user'))).toEqual({ kind: 'result', isError: false, rest: 'ok' })
    expect(toolStepOfMessage(row(3, '工具出错：x', 'user'))).toEqual({ kind: 'result', isError: true, rest: 'x' })
    expect(toolStepOfMessage(row(4, '调用工具 Bash：ls', 'user'))).toBeNull()
    expect(toolStepOfMessage(row(5, '工具结果：ok', 'assistant'))).toBeNull()
    expect(toolStepOfMessage(row(6, '工具结果：x', 'system'))).toBeNull()
  })

  it('非 text 内容类型不识别（未知类型走占位卡分支）', () => {
    expect(toolStepOfMessage({ seq: 7, role: 'assistant', content_type: 'tool_use', text: '调用工具 Bash：ls', created_at: '2026-01-02T00:00:00Z' })).toBeNull()
  })
})
