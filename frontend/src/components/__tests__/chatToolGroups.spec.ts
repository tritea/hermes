// 工具步骤分组纯逻辑（票 55，spec 决策 65）：相邻的工具步骤消息收成一条
// 默认收起的紧凑条（“已执行 3 步 · Glob、Bash”），点开看每一步。识别仍然
// 走 chatToolSteps 的前缀契约（只增不改）；分组只认相邻——中间隔了正文/
// 回显/审批卡就另起一条。纯函数：输入数组不被改动（不可变约定）。
import { describe, expect, it } from 'vitest'
import type { AgentMessage } from '@/api/schema'
import { buildTimelineItems, type TimelineItem } from '@/components/chatTimeline'
import { groupToolSteps, toolToolsOf } from '@/components/chatToolGroups'

function msg(seq: number, text: string, role: 'user' | 'assistant' = 'assistant'): AgentMessage {
  return { seq, role, content_type: 'text', text, created_at: '2026-01-02T00:00:00Z' }
}

function timelineOf(messages: AgentMessage[]): TimelineItem[] {
  return buildTimelineItems(messages, [], [], [])
}

describe('groupToolSteps（票 55 工具步骤折叠条）', () => {
  it('相邻的工具调用与结果收成一条，摘要给步数与去重后的工具名', () => {
    const items = timelineOf([
      msg(1, '查一下今天的新闻', 'user'),
      msg(2, '调用工具 web_search：query=今日新闻'),
      msg(3, '工具结果：4 条结果', 'user'),
      msg(4, '调用工具 Bash：ls'),
      msg(5, '今天的头条是……'),
    ])
    const grouped = groupToolSteps(items)
    // 正文—正文之间的一串步骤 = 一条组。
    const groups = grouped.filter((item) => item.kind === 'group') as Array<{ count: number; tools: string[]; kind: string }>
    expect(groups).toHaveLength(1)
    // 票 55 审查 ⑤：步数只数“调用”（调用+结果是一步，不是两步）。
    expect(groups[0]!.count).toBe(2)
    expect(groups[0]!.tools, '工具名去重、按出现顺序').toEqual(['web_search', 'Bash'])
    // 组内保留原消息（展开态逐条渲染）。
    const group = grouped.find((item) => item.kind === 'group') as unknown as { items: TimelineItem[] }
    expect(group.items).toHaveLength(3)
  })

  it('被正文/回显隔开的步骤分成两条组；普通消息原样通过', () => {
    const items = timelineOf([
      msg(1, '调用工具 Glob：*.ts'),
      msg(2, '先说结论：没问题'),
      msg(3, '调用工具 Bash：ls'),
    ])
    const grouped = groupToolSteps(items)
    expect(grouped).toHaveLength(3)
    const kinds = grouped.map((item) => item.kind)
    expect(kinds).toEqual(['group', 'message', 'group'])
    expect((grouped[0] as unknown as { count: number }).count).toBe(1)
  })

  it('空时间线进空组列表；输入数组不被改动', () => {
    expect(groupToolSteps([])).toEqual([])
    const items = timelineOf([msg(1, '调用工具 Glob：x')])
    const snapshot = [...items]
    groupToolSteps(items)
    expect(items).toEqual(snapshot)
  })

  it('toolToolsOf 给摘要条的工具名片段（去重、保序）', () => {
    const items = timelineOf([
      msg(1, '调用工具 Glob：*.ts'),
      msg(2, '工具结果：3 个文件', 'user'),
      msg(3, '调用工具 Glob：*.vue'),
    ])
    expect(toolToolsOf(items)).toEqual(['Glob'])
    expect(toolToolsOf([])).toEqual([])
  })
})
