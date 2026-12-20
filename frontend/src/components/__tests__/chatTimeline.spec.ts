// 时间线纯函数用例（remote-agent 票 34 收敛 + 票 39 停止轮次，spec 决策
// 42/47）：turnEndOf 对成功/停止/带错误附言的系统行的判定；旧数据英文打断
// 标记的识别。票 67：插话气泡的落位与不进过程组。组件层集成在
// SessionChatPanel.spec。
import { describe, expect, it } from 'vitest'
import { buildTimelineItems, isStoppedMarker, turnEndOf } from '@/components/chatTimeline'
import type { TimelineItem } from '@/components/chatTimeline'
import { groupToolSteps } from '@/components/chatToolGroups'
import { interjectionItemsOf } from '@/components/chatInterjectModel'
import type { InterjectionItem } from '@/components/chatInterjectModel'
import type { ChatEcho } from '@/components/chatEchoModel'
import type { ChatPermCard, ChatPermTrace } from '@/components/chatPermissions'
import type { AgentMessage, Instruction } from '@/api/schema'

function messageRow(seq: number, createdAt: string, text = `消息-${seq}`): AgentMessage {
  return { seq, role: 'user', content_type: 'text', text, created_at: createdAt }
}

function instructionRow(overrides: Partial<Instruction> = {}): Instruction {
  return {
    id: 'ins-1',
    body: '记得跑一遍测试',
    status: 'queued',
    created_via: 'web',
    on_stop: true,
    on_prompt: false,
    created_at: '2026-01-02T00:05:00Z',
    delivered_at: null,
    delivered_via: '',
    ...overrides,
  }
}

// 无审批数据的时间线合成（插话用例的共享底座：cards/traces/echoes 全空）。
function itemsOf(messages: AgentMessage[], interjections: InterjectionItem[]): TimelineItem[] {
  return buildTimelineItems(messages, [] as ChatEcho[], [] as ChatPermCard[], [] as ChatPermTrace[], interjections)
}

describe('turnEndOf（票 34 收敛，票 39 停止轮次）', () => {
  it('成功行：收敛出耗时，stopped 为 false', () => {
    expect(turnEndOf('本轮结束（success，2 轮，耗时 12.7s）')).toEqual({
      duration: '12.7s',
      stopped: false,
    })
  })

  it('停止行：subtype 已停止 → stopped 为 true，耗时照常解析', () => {
    expect(turnEndOf('本轮结束（已停止，2 轮，耗时 12.7s）')).toEqual({
      duration: '12.7s',
      stopped: true,
    })
  })

  it('带错误附言的行不命中：错误信息保持完整可读（票 34 规则不变）', () => {
    expect(
      turnEndOf('本轮结束（error_during_execution，2 轮，耗时 12.7s）：[ ede_diagnostic] result_type=user'),
    ).toBeNull()
    expect(turnEndOf('本轮结束（error_max_turns，3 轮，耗时 12.0s）：跑到一半被截断')).toBeNull()
  })

  it('非轮末系统行返回 null', () => {
    expect(turnEndOf('本机安全策略已拒绝：Bash（deny 规则）')).toBeNull()
    expect(turnEndOf('会话已开始')).toBeNull()
    expect(turnEndOf('')).toBeNull()
  })
})

describe('isStoppedMarker（票 39 旧数据兼容）', () => {
  it('user 行正文恰为 CLI 英文标记 → 是', () => {
    expect(isStoppedMarker({ role: 'user', text: '[Request interrupted by user]' })).toBe(true)
  })

  it('其余一律不是：system 行、正文不同、真实用户输入', () => {
    expect(isStoppedMarker({ role: 'system', text: '[Request interrupted by user]' })).toBe(false)
    expect(isStoppedMarker({ role: 'user', text: '[Request interrupted by user] ' })).toBe(false)
    expect(isStoppedMarker({ role: 'user', text: '帮我看看这个报错' })).toBe(false)
  })
})

// —— 票 67：插话气泡的落位与不进过程组 ——

describe('buildTimelineItems 的插话落位（票 67）', () => {
  it('插话落在“最后一条 created_at 不晚于它的消息”之后', () => {
    const messages = [messageRow(1, '2026-01-02T00:01:00Z'), messageRow(2, '2026-01-02T00:04:00Z')]
    const remarks = interjectionItemsOf([
      instructionRow({ id: 'ins-early', created_at: '2026-01-02T00:02:00Z' }),
      instructionRow({ id: 'ins-late', created_at: '2026-01-02T00:09:00Z', body: '后一句' }),
    ])
    const items = itemsOf(messages, remarks)
    expect(items.map((it) => it.kind)).toEqual(['message', 'interject', 'message', 'interject'])
    expect(items[1]!.kind === 'interject' && items[1]!.item.id).toBe('ins-early')
    expect(items[3]!.kind === 'interject' && items[3]!.item.id).toBe('ins-late')
  })

  it('排队中的插话晚于全部消息：自然落在最末', () => {
    const messages = [messageRow(1, '2026-01-02T00:01:00Z')]
    const remarks = interjectionItemsOf([instructionRow({ id: 'ins-q', created_at: '2026-01-02T00:30:00Z' })])
    const items = itemsOf(messages, remarks)
    expect(items).toHaveLength(2)
    expect(items[1]!.kind).toBe('interject')
  })

  it('同一时刻消息在前（插话是那一刻之后的旁观说明）', () => {
    const at = '2026-01-02T00:05:00Z'
    const items = itemsOf([messageRow(1, at)], interjectionItemsOf([instructionRow({ id: 'ins-tie', created_at: at })]))
    expect(items.map((it) => it.kind)).toEqual(['message', 'interject'])
  })

  it('不带插话参数时与既有行为一致（缺省空数组）', () => {
    const messages = [messageRow(1, '2026-01-02T00:01:00Z')]
    const plain = buildTimelineItems(messages, [], [], [])
    expect(plain.map((it) => it.kind)).toEqual(['message'])
  })
})

describe('groupToolSteps 不收插话（票 67）', () => {
  it('插话隔断过程组并按原位通过（它不是过程叙述）', () => {
    const narration: AgentMessage = { seq: 1, role: 'assistant', content_type: 'text', text: '先看看目录', created_at: '2026-01-02T00:01:00Z' }
    const call: AgentMessage = { seq: 2, role: 'assistant', content_type: 'text', text: '调用工具 Bash：command=ls', created_at: '2026-01-02T00:02:00Z' }
    const messages = [narration, call]
    const remarks = interjectionItemsOf([instructionRow({ id: 'ins-mid', created_at: '2026-01-02T00:02:30Z' })])
    const grouped = groupToolSteps(itemsOf(messages, remarks))
    // 组条在插话之前（过程起点），插话隔断其后可能的新组。
    expect(grouped.map((it) => it.kind)).toEqual(['group', 'interject'])
    const group = grouped[0]!
    expect(group.kind === 'group' && group.count).toBe(1)
  })
})
