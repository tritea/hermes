// 时间线行的插话气泡四态用例（票 67）：排队中（带撤销）、已送达（两条
// 途径）、已撤销、已过期。其余行种的渲染契约由 SessionChatPanel 系列与
// ChatImageBubble.spec 覆盖。
import { describe, expect, it } from 'vitest'
import ChatTimelineRow from '@/components/ChatTimelineRow.vue'
import { mountWithApp } from '@/test-utils/mount'
import { interjectionItemsOf } from '@/components/chatInterjectModel'
import type { InterjectionItem } from '@/components/chatInterjectModel'
import { makeEcho } from '@/components/chatEchoModel'
import type { ChatEcho } from '@/components/chatEchoModel'
import type { Instruction } from '@/api/schema'
import type { TimelineItem } from '@/components/chatTimeline'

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

function interjectItem(overrides: Partial<Instruction> = {}): { item: TimelineItem } {
  const items: InterjectionItem[] = interjectionItemsOf([instructionRow(overrides)])
  return { item: { kind: 'interject', key: `interject-${items[0]!.id}`, item: items[0]! } }
}

function mountRow(item: TimelineItem): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatTimelineRow, { props: { item, denyOnTimeout: false } })
}

describe('ChatTimelineRow 的插话气泡四态（票 67）', () => {
  it('排队中：用户气泡 + “留给电脑上的对话，一轮结束时送达” + 撤销，点击发出 revoke(id)', async () => {
    const wrapper = mountRow(interjectItem().item)
    const row = wrapper.find('[data-testid="chat-interject"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('记得跑一遍测试')
    expect(row.find('[data-testid="chat-interject-status"]').text()).toBe('留给电脑上的对话，一轮结束时送达')
    const revoke = row.find('[data-testid="chat-interject-revoke"]')
    expect(revoke.exists()).toBe(true)
    expect(revoke.text()).toBe('撤销')
    await revoke.trigger('click')
    expect(wrapper.emitted('revoke')).toEqual([['ins-1']])
  })

  it('已送达按途径分句：inbox（票 69）/turn_end/followup；终态没有撤销', () => {
    const turnEnd = mountRow(interjectItem({ status: 'delivered', delivered_via: 'turn_end', delivered_at: '2026-12-20T10:05:00Z' }).item)
    expect(turnEnd.find('[data-testid="chat-interject-status"]').text()).toBe('已送达：电脑上的对话接着做了')
    expect(turnEnd.find('[data-testid="chat-interject-revoke"]').exists()).toBe(false)

    const followup = mountRow(interjectItem({ status: 'delivered', delivered_via: 'followup', delivered_at: '2026-12-20T10:05:00Z' }).item)
    expect(followup.find('[data-testid="chat-interject-status"]').text()).toBe('已送达：电脑上的对话按这句话继续了')
    expect(followup.find('[data-testid="chat-interject-revoke"]').exists()).toBe(false)

    const inbox = mountRow(interjectItem({ status: 'delivered', delivered_via: 'inbox', delivered_at: '2026-12-20T10:05:00Z' }).item)
    expect(inbox.find('[data-testid="chat-interject-status"]').text()).toBe('已立即送达：电脑上的对话马上就会看到')
    expect(inbox.find('[data-testid="chat-interject-revoke"]').exists()).toBe(false)
  })

  it('已撤销与已过期各自成键；未知状态回退“排队中”文案但不给撤销', () => {
    const cancelled = mountRow(interjectItem({ status: 'cancelled' }).item)
    expect(cancelled.find('[data-testid="chat-interject-status"]').text()).toBe('已撤销')
    const expired = mountRow(interjectItem({ status: 'expired' }).item)
    expect(expired.find('[data-testid="chat-interject-status"]').text()).toBe('没等到电脑上的对话，已过期')
    const unknown = mountRow(interjectItem({ status: '某个新词' }).item)
    expect(unknown.find('[data-testid="chat-interject-status"]').text()).toBe('留给电脑上的对话，一轮结束时送达')
    expect(unknown.find('[data-testid="chat-interject-revoke"]').exists()).toBe(false)
  })
})

describe('ChatTimelineRow 的路线标注（票 73）', () => {
  function echoItem(overrides: Partial<ChatEcho> = {}): TimelineItem {
    const echo: ChatEcho = { ...makeEcho('e-1', '路线消息', 1, false, false), ...overrides }
    return { kind: 'echo', key: `echo-${echo.id}`, echo }
  }

  it('网页路径 route 显示在消息气泡下面的一行小字（单行带 title），属于这条消息自身', () => {
    const direct = mountRow(echoItem({ route: 'web_direct' }))
    const row = direct.find('[data-testid="chat-echo"]')
    const status = row.find('[data-testid="chat-echo-status"]')
    expect(status.text()).toBe('网页这边正在跑，已发过去')
    expect(status.attributes('title')).toBe('网页这边正在跑，已发过去')
    // 标注在气泡外下方（echo-meta 是 row 的子元素，不在气泡里）。
    expect(row.find('.session-chat__bubble [data-testid="chat-echo-status"]').exists()).toBe(false)
    expect(row.find('.session-chat__echo-meta [data-testid="chat-echo-status"]').exists()).toBe(true)

    const resume = mountRow(echoItem({ route: 'web_resume' }))
    expect(resume.find('[data-testid="chat-echo-status"]').text()).toBe('网页这边接着跑了')
  })

  it('route 为空串（回应未到/旧服务端）：沿用既有发送中/已送达/已并入当前轮', () => {
    expect(mountRow(echoItem({ route: '', status: 'sending' })).find('[data-testid="chat-echo-status"]').text()).toBe('发送中')
    expect(mountRow(echoItem({ route: '', status: 'sent', matchedSeq: 2 })).find('[data-testid="chat-echo-status"]').text()).toBe('已送达')
    expect(
      mountRow(echoItem({ route: '', status: 'sent', matchedSeq: 2, wasRunning: true })).find('[data-testid="chat-echo-status"]').text(),
    ).toBe('已并入当前轮')
  })

  it('失败：未送达原因/发送失败优先于 route；带重发与 ×', () => {
    const rejected = mountRow(echoItem({ route: 'web_direct', status: 'failed', rejectCode: 'session_active_locally' }))
    expect(rejected.find('[data-testid="chat-echo-status"]').text()).toContain('未送达：电脑上的窗口可能还在写')
    expect(rejected.find('[data-testid="chat-echo-resend"]').exists()).toBe(true)
    expect(rejected.find('[data-testid="chat-echo-dismiss"]').exists()).toBe(true)

    const failed = mountRow(echoItem({ route: 'web_resume', status: 'failed' }))
    expect(failed.find('[data-testid="chat-echo-status"]').text()).toBe('发送失败')
  })
})
