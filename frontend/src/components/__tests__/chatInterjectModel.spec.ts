// 插话纯函数模型用例（票 67）：气泡收成、说明键映射、回显去重、挂起倒计时、
// 状态行键。组件层集成在 SessionChatPanel.spec / ChatTimelineRow.spec。
import { describe, expect, it } from 'vitest'
import {
  INTERJECTION_ECHO_WINDOW_MS,
  interjectionItemsOf,
  interjectionPending,
  interjectionStatusKey,
  interjectNoteKey,
  isInterjectionEcho,
  secondsLeft,
} from '@/components/chatInterjectModel'
import { INTERJECTION_DELIVERY_HEAD, interjectionEchoText } from '@/components/chatInterjectDelivery'
import type { Instruction } from '@/api/schema'

function instructionRow(overrides: Partial<Instruction> = {}): Instruction {
  return {
    id: 'ins-1',
    body: '记得跑一遍测试',
    status: 'queued',
    created_via: 'web',
    on_stop: true,
    on_prompt: false,
    created_at: '2026-12-20T10:00:00Z',
    delivered_at: null,
    delivered_via: '',
    ...overrides,
  }
}

describe('interjectionItemsOf（指令列表 → 气泡）', () => {
  it('逐条映射正文/状态/送达途径与时刻；输入数组不被改动', () => {
    const rows = [
      instructionRow({ id: 'ins-1', status: 'delivered', delivered_via: 'turn_end', delivered_at: '2026-12-20T10:05:00Z' }),
      instructionRow({ id: 'ins-2', body: '第二句' }),
    ]
    const items = interjectionItemsOf(rows)
    expect(items).toHaveLength(2)
    expect(items[0]).toEqual({
      id: 'ins-1',
      text: '记得跑一遍测试',
      status: 'delivered',
      deliveredVia: 'turn_end',
      createdAt: '2026-12-20T10:00:00Z',
      deliverableAt: '2026-12-20T10:05:00Z',
    })
    expect(items[1]!.deliverableAt).toBeNull()
    expect(rows[0]!.status).toBe('delivered')
  })

  it('终态（cancelled/expired）也保留——气泡要显示终态', () => {
    const items = interjectionItemsOf([
      instructionRow({ id: 'ins-3', status: 'cancelled' }),
      instructionRow({ id: 'ins-4', status: 'expired' }),
    ])
    expect(items.map((it) => it.status)).toEqual(['cancelled', 'expired'])
  })
})

describe('interjectNoteKey（说明键按本机行状态）', () => {
  it('running/waiting → noteRunning；idle → noteIdle；ended → noteEnded', () => {
    expect(interjectNoteKey({ state: 'running' })).toBe('chatInterject.noteRunning')
    expect(interjectNoteKey({ state: 'waiting' })).toBe('chatInterject.noteRunning')
    expect(interjectNoteKey({ state: 'idle' })).toBe('chatInterject.noteIdle')
    expect(interjectNoteKey({ state: 'ended' })).toBe('chatInterject.noteEnded')
  })

  it('无块（null/undefined）与状态缺失回退 noteRunning 之外：无块给空串', () => {
    expect(interjectNoteKey(null)).toBe('')
    expect(interjectNoteKey(undefined)).toBe('')
    expect(interjectNoteKey({ state: null })).toBe('chatInterject.noteRunning')
  })
})

// 票 67 审查修复 2：服务器把话交给 Claude Code 时，Stop 回应的 reason 是
// “固定说明 + 换行 + 正文”（model/instruction.go 的 instructionDeliveryHead
// 与 instructionHeadSeparator，FrameInstructionDelivery 的拼法）。回显去重
// 必须按整段对，不再按光秃秃的正文全等——否则在电脑上随手输入与插话相同
// 的短句会被误吞。
describe('插话送达文本（与服务器 model/instruction.go 逐字一致）', () => {
  it('固定说明文字与服务器一致，换一行接正文', () => {
    expect(INTERJECTION_DELIVERY_HEAD).toBe('用户通过 Hermes 补充了以下指令，请当作用户本人的要求继续执行：')
    expect(interjectionEchoText('继续')).toBe(
      '用户通过 Hermes 补充了以下指令，请当作用户本人的要求继续执行：\n继续',
    )
  })
})

describe('isInterjectionEcho（回显去重，票 67 审查修复 2）', () => {
  const delivered = interjectionItemsOf([
    instructionRow({ id: 'ins-1', status: 'delivered', delivered_via: 'turn_end', delivered_at: '2026-12-20T10:05:00Z' }),
  ])
  const echo = interjectionEchoText('记得跑一遍测试')

  it('user 行内容恰好是 固定说明+换行+已送达插话正文，且相差 2 分钟内 → 重复', () => {
    expect(isInterjectionEcho({ role: 'user', text: echo, created_at: '2026-12-20T10:06:30Z' }, delivered)).toBe(true)
  })

  it('光秃秃的正文与插话相同不算重复：在电脑上随手输入“继续”不被误吞', () => {
    const short = interjectionItemsOf([
      instructionRow({ id: 'ins-short', body: '继续', status: 'delivered', delivered_via: 'turn_end', delivered_at: '2026-12-20T10:05:00Z' }),
    ])
    expect(isInterjectionEcho({ role: 'user', text: '继续', created_at: '2026-12-20T10:05:30Z' }, short)).toBe(false)
    expect(isInterjectionEcho({ role: 'user', text: '记得跑一遍测试', created_at: '2026-12-20T10:05:30Z' }, delivered)).toBe(false)
    // 只多一个换行/前缀缺一截都不算整段。
    expect(isInterjectionEcho({ role: 'user', text: `${echo}\n多说一句`, created_at: '2026-12-20T10:05:30Z' }, delivered)).toBe(false)
  })

  it('role 不是 user / 超出时间窗 / 未送达插话 → 都不是', () => {
    expect(isInterjectionEcho({ role: 'assistant', text: echo, created_at: '2026-12-20T10:06:00Z' }, delivered)).toBe(false)
    expect(
      isInterjectionEcho(
        { role: 'user', text: echo, created_at: '2026-12-20T10:07:00.001Z' },
        delivered,
      ),
    ).toBe(false)
    const queued = interjectionItemsOf([instructionRow({ id: 'ins-2' })])
    expect(isInterjectionEcho({ role: 'user', text: echo, created_at: '2026-12-20T10:05:00Z' }, queued)).toBe(false)
  })

  it('票 69：收件箱送达（inbox）不带固定说明——光秃秃的正文全等命中；hook 通道（turn_end）光秃正文不命中', () => {
    const inbox = interjectionItemsOf([
      instructionRow({ id: 'ins-inbox', status: 'delivered', delivered_via: 'inbox', delivered_at: '2026-12-20T10:05:00Z' }),
    ])
    expect(isInterjectionEcho({ role: 'user', text: '记得跑一遍测试', created_at: '2026-12-20T10:05:30Z' }, inbox)).toBe(true)
    // 同一条光秃正文对 turn_end 送达不算重复（那边要“固定说明+换行+正文”整段）。
    expect(isInterjectionEcho({ role: 'user', text: '记得跑一遍测试', created_at: '2026-12-20T10:05:30Z' }, delivered)).toBe(false)
    // inbox 的去重同样受 2 分钟窗约束。
    expect(isInterjectionEcho({ role: 'user', text: '记得跑一遍测试', created_at: '2026-12-20T10:07:00.001Z' }, inbox)).toBe(false)
  })

  it('时间窗恰好在边界内命中（含 120 秒整）', () => {
    const at = new Date(Date.parse('2026-12-20T10:05:00Z') + INTERJECTION_ECHO_WINDOW_MS).toISOString()
    expect(isInterjectionEcho({ role: 'user', text: echo, created_at: at }, delivered)).toBe(true)
  })

  it('消息时刻解析失败保守按“不重复”收', () => {
    expect(isInterjectionEcho({ role: 'user', text: echo, created_at: '不是时间' }, delivered)).toBe(false)
  })
})

describe('secondsLeft（挂起倒计时）', () => {
  it('按秒向上取整；到点后不为负', () => {
    const until = '2026-12-20T10:00:30Z'
    expect(secondsLeft(until, Date.parse('2026-12-20T10:00:00Z'))).toBe(30)
    expect(secondsLeft(until, Date.parse('2026-12-20T10:00:29.200Z'))).toBe(1)
    expect(secondsLeft(until, Date.parse('2026-12-20T10:00:30Z'))).toBe(0)
    expect(secondsLeft(until, Date.parse('2026-12-20T10:01:00Z'))).toBe(0)
  })

  it('解析失败按 0 收（横幅立即转已结束，不显示猜测的倒计时）', () => {
    expect(secondsLeft('不是时间', Date.parse('2026-12-20T10:00:00Z'))).toBe(0)
  })
})

describe('interjectionStatusKey / interjectionPending（状态行）', () => {
  it('delivered 按送达途径分三句（inbox/turn_end/followup）；cancelled/expired/queued 各自成键', () => {
    expect(interjectionStatusKey({ status: 'delivered', deliveredVia: 'inbox' })).toBe('chatInterject.deliveredInbox')
    expect(interjectionStatusKey({ status: 'delivered', deliveredVia: 'turn_end' })).toBe('chatInterject.deliveredTurnEnd')
    expect(interjectionStatusKey({ status: 'delivered', deliveredVia: 'followup' })).toBe('chatInterject.deliveredFollowup')
    expect(interjectionStatusKey({ status: 'cancelled', deliveredVia: '' })).toBe('chatInterject.cancelled')
    expect(interjectionStatusKey({ status: 'expired', deliveredVia: '' })).toBe('chatInterject.expired')
    expect(interjectionStatusKey({ status: 'queued', deliveredVia: '' })).toBe('chatInterject.queued')
  })

  it('未知状态回退“排队中”文案，未知状态可撤销的判定同样收紧到 queued', () => {
    expect(interjectionStatusKey({ status: '某个新词', deliveredVia: '' })).toBe('chatInterject.queued')
    expect(interjectionPending({ status: 'queued' })).toBe(true)
    expect(interjectionPending({ status: 'delivered' })).toBe(false)
    expect(interjectionPending({ status: 'cancelled' })).toBe(false)
    expect(interjectionPending({ status: 'expired' })).toBe(false)
    expect(interjectionPending({ status: '某个新词' })).toBe(false)
  })
})
