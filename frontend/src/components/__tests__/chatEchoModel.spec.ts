// 回显对账纯逻辑（remote-agent 票 10，spec 决策 14）：发送即本地回显，
// 服务端回放到达后按 role=user + 文本相同 + seq > 发送时刻水位 对账。
// 全部用例直接钉纯函数行为，不挂组件（组件层集成在 SessionChatPanel.spec）。
import { describe, expect, it } from 'vitest'
import { failPendingEcho, makeEcho, reconcileEchoes } from '@/components/chatEchoModel'
import type { AgentMessage } from '@/api/schema'

function row(seq: number, text: string, role = 'user'): AgentMessage {
  return { seq, role, content_type: 'text', text, created_at: '2026-01-02T00:00:00Z' }
}

describe('makeEcho', () => {
  it('记录发送时刻的 seq 水位、会话结束与轮次标记，初始状态 sending', () => {
    const echo = makeEcho('e-1', '跑测试', 7, true, true)
    expect(echo).toEqual({
      id: 'e-1',
      text: '跑测试',
      status: 'sending',
      sentAfterSeq: 7,
      matchedSeq: null,
      wasEnded: true,
      wasRunning: true,
    })
  })
})

describe('reconcileEchoes', () => {
  it('回放行（role=user、文本相同、seq 更大）到达：副本转 sent 并记 matchedSeq', () => {
    const echo = makeEcho('e-1', '跑测试', 7, false, false)
    const next = reconcileEchoes([echo], [row(5, '旧消息'), row(8, '跑测试')])
    expect(next[0]).toMatchObject({ id: 'e-1', status: 'sent', matchedSeq: 8 })
  })

  it('票 32：wasRunning 随对账保留——生成中发送的副本转 sent 仍带轮次标记', () => {
    const echo = makeEcho('e-1', '跑测试', 7, false, true)
    const next = reconcileEchoes([echo], [row(8, '跑测试')])
    expect(next[0]).toMatchObject({ status: 'sent', matchedSeq: 8, wasRunning: true })
  })

  it('seq 不大于发送时刻水位的同文本行是历史旧消息：不对账（副本保持 sending）', () => {
    const echo = makeEcho('e-1', '跑测试', 7, false, false)
    const next = reconcileEchoes([echo], [row(7, '跑测试')])
    expect(next[0]).toMatchObject({ status: 'sending', matchedSeq: null })
  })

  it('assistant 行与文本不同的行不参与对账', () => {
    const echo = makeEcho('e-1', '跑测试', 7, false, false)
    const next = reconcileEchoes([echo], [row(8, '跑测试', 'assistant'), row(9, '别的消息')])
    expect(next[0]).toMatchObject({ status: 'sending', matchedSeq: null })
  })

  it('同文本连发两条：按 seq 升序一一配对，不重复消费同一行', () => {
    const a = makeEcho('e-1', '跑测试', 7, false, false)
    const b = makeEcho('e-2', '跑测试', 7, false, false)
    const next = reconcileEchoes([a, b], [row(8, '跑测试'), row(9, '跑测试')])
    expect(next[0]).toMatchObject({ id: 'e-1', matchedSeq: 8 })
    expect(next[1]).toMatchObject({ id: 'e-2', matchedSeq: 9 })
  })

  it('已对账（sent/failed）的副本不再参与：幂等，翻页与事件交叠不重复', () => {
    const sent = { ...makeEcho('e-1', '跑测试', 7, false, false), status: 'sent' as const, matchedSeq: 8 }
    const next = reconcileEchoes([sent], [row(8, '跑测试'), row(9, '跑测试')])
    expect(next[0]).toMatchObject({ id: 'e-1', matchedSeq: 8 })
  })

  it('不对账时元素保持原引用且不被改动；对账产出新对象，输入消息数组不被改动', () => {
    const echo = makeEcho('e-1', '跑测试', 7, false, false)
    const messages = [row(8, '不相关')]
    const untouched = reconcileEchoes([echo], messages)
    expect(untouched[0]).toBe(echo)
    const hit = [echo]
    const matched = reconcileEchoes(hit, [row(8, '跑测试')])
    expect(matched[0]).not.toBe(echo)
    expect(echo.status).toBe('sending')
    expect(messages).toHaveLength(1)
  })
})

describe('failPendingEcho（票 27：远程助手拒绝 message.send）', () => {
  it('最早一条等待回执的副本转 failed 并带原因码', () => {
    const a = makeEcho('e-1', '第一条', 0, false, false)
    const b = makeEcho('e-2', '第二条', 0, false, false)
    const next = failPendingEcho([a, b], 'agent_paused')
    expect(next[0]).toMatchObject({ id: 'e-1', status: 'failed', rejectCode: 'agent_paused' })
    expect(next[1]).toBe(b)
    expect(a.status).toBe('sending')
  })

  it('没有在途副本时原样返回（幂等/迟到事件无害）', () => {
    const sent = { ...makeEcho('e-1', '已送达', 0, false, false), status: 'sent' as const, matchedSeq: 1 }
    const echoes = [sent]
    expect(failPendingEcho(echoes, 'rate_limited')).toBe(echoes)
  })
})
