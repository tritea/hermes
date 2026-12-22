// 会话对话面板的发送回显/生成指示/暂停/只读用例（票 10/27/32/48/51；票 55 起
// 从 SessionChatPanel.spec 拆出——覆盖不变，共享造数在 test-utils/chatPanelHarness）。
// 红灯记录（BDD，票 10）：实现前本节用例全部红灯——chat-echo /
// chat-echo-status / chat-echo-resend / chat-generating 的 data-testid
// 节点不存在；旧“发送后消息流仍为空（不插值）”用例按票 10 契约改写为
// “发送即回显”。

import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import { StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { dispatchEvent } from '@/realtime/wiring'
import {
  agentMessageEvent,
  flush,
  messageRow,
  mountPanel,
  pageOf,
  summaryRow,
} from '@/test-utils/chatPanelHarness'
vi.mock('@/api/endpoints', () => ({
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
  getClaudeSession: vi.fn(),
  getSettings: vi.fn(),
  listInstructions: vi.fn(),
  cancelInstruction: vi.fn(),
  listSessionEvents: vi.fn(),
  listRequests: vi.fn(),
  listRequestsHistory: vi.fn(),
  getRequestDetail: vi.fn(),
  submitDecision: vi.fn(),
  listNotices: vi.fn(),
  markNoticeRead: vi.fn(),
  endNoticeHold: vi.fn(),
}))

const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const sendSessionMessage = vi.mocked(endpoints.sendSessionMessage)
const getSettings = vi.mocked(endpoints.getSettings)
const listRequestsHistory = vi.mocked(endpoints.listRequestsHistory)
const getRequestDetail = vi.mocked(endpoints.getRequestDetail)
const submitDecision = vi.mocked(endpoints.submitDecision)

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: 'sess-1' }, query: {} }),
  useRouter: () => ({ push: pushMock, replace: vi.fn() }),
}))

beforeEach(() => {
  setActivePinia(createPinia())
  listSessionMessages.mockReset()
  sendSessionMessage.mockReset()
  getSettings.mockReset()
  listRequestsHistory.mockReset()
  getRequestDetail.mockReset()
  submitDecision.mockReset()
  pushMock.mockReset()
  // 挂载路径的缺省回包：拉取默认空（用例按需覆盖）、设置默认开超时兜底、
  // pending/痕迹默认空、请求详情默认无。
  listSessionMessages.mockResolvedValue(pageOf([]))
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
  getRequestDetail.mockRejectedValue(new Error('no detail in this test'))
  submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
  sendSessionMessage.mockResolvedValue(undefined)
})

describe('发送回显对账（票 10）', () => {
  it('服务端回放到达：副本转“已送达”，持久化行被顶替，消息流不重复', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('帮我把测试跑一遍')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-echo"]')).toHaveLength(1)

    // 回放：user 行 seq=1、文本相同——agent.message 触发增量拉取。
    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1, { text: '帮我把测试跑一遍' })]))
    dispatchEvent(agentMessageEvent('sess-1', 1, 1))
    await flush()

    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(0) // 持久化行被副本顶替
    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.attributes('data-status')).toBe('sent')
    expect(echo.find('[data-testid="chat-echo-status"]').text()).toBe('已送达')
    // 只有一行用户消息（副本），没有重复。
    expect(wrapper.findAll('[data-testid="chat-echo"]')).toHaveLength(1)
  })

  it('回放后的助手回复排在回显行之后（顶替不改变消息顺序）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('问题')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    listSessionMessages.mockResolvedValueOnce(
      pageOf([messageRow(1, { text: '问题' }), messageRow(2, { role: 'assistant', text: '答案' })]),
    )
    dispatchEvent(agentMessageEvent('sess-1', 2, 1))
    await flush()

    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.attributes('data-status')).toBe('sent')
    // 时间线顺序：回显行（顶替 seq1）在前，助手回复在后。
    const stream = wrapper.find('[data-testid="chat-stream"]')
    const children = stream.findAll('[data-testid="chat-echo"], [data-testid="chat-message"]')
    expect(children).toHaveLength(2)
    expect(children[0]!.attributes('data-testid')).toBe('chat-echo')
    expect(children[1]!.attributes('data-role')).toBe('assistant')
  })

  it('翻页与事件交叠：同一 seq 只消费一次，重复拉取不产生第二条', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('交叠')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    listSessionMessages.mockResolvedValue(pageOf([messageRow(1, { text: '交叠' })]))
    dispatchEvent(agentMessageEvent('sess-1', 1, 1))
    await flush()
    // 再来一条 agent.message（seq 水位推进但无新消息）与一次翻页拉取。
    dispatchEvent(agentMessageEvent('sess-1', 2, 2))
    await flush()

    expect(wrapper.findAll('[data-testid="chat-echo"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sent')
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(0)
  })

  it('历史同文本旧消息不误伤：seq 不大于发送时刻水位的行不对账', async () => {
    // 挂载时已有历史行 seq=1（同文本）。
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1, { text: '重试一次' })]))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('重试一次')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    // 回放行 seq=2（> 水位 1）到达：对账的是新行，不是历史行。
    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(2, { text: '重试一次' })]))
    dispatchEvent(agentMessageEvent('sess-1', 2, 1))
    await flush()

    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sent')
    // 历史行 seq=1 仍然渲染（没有被顶替）。
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-message"]').attributes('data-seq')).toBe('1')
  })

  it('发送失败：副本标“发送失败”，就地重发重新走 POST，再失败仍可重试', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    sendSessionMessage.mockRejectedValueOnce(new Error('network down'))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('会失败的消息')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.attributes('data-status')).toBe('failed')
    expect(echo.find('[data-testid="chat-echo-status"]').text()).toBe('发送失败')
    expect(echo.find('[data-testid="chat-echo-resend"]').exists()).toBe(true)

    // 第一次重发仍失败：副本回到 failed，重发按钮仍在（可继续重试）。
    sendSessionMessage.mockRejectedValueOnce(new Error('still down'))
    await echo.find('[data-testid="chat-echo-resend"]').trigger('click')
    await flush()
    expect(sendSessionMessage).toHaveBeenCalledTimes(2)
    expect(sendSessionMessage).toHaveBeenLastCalledWith('sess-1', '会失败的消息')
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('failed')

    // 重发成功：副本回到 sending，等服务端回放对账（重发按钮随之消失）。
    sendSessionMessage.mockResolvedValueOnce(undefined)
    await wrapper.find('[data-testid="chat-echo-resend"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sending')
    expect(wrapper.find('[data-testid="chat-echo-resend"]').exists()).toBe(false)
  })

  it('失败副本可撤下；撤下后不再渲染', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    sendSessionMessage.mockRejectedValueOnce(new Error('network down'))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('撤下我')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-echo"]')).toHaveLength(1)

    await wrapper.find('[data-testid="chat-echo-dismiss"]').trigger('click')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-echo"]')).toHaveLength(0)
  })

  it('远程助手拒绝 message.send：等待回执的回显转“未送达：<原因>”，可撤下（票 27）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('发不出去的消息')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sending')

    dispatchEvent({
      seq: 1,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'sess-1',
      payload: { claude_session_id: 'sess-1', code: 'agent_paused' },
      created_at: '2026-01-02T00:00:00Z',
    })
    await flush()

    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.attributes('data-status')).toBe('failed')
    expect(echo.find('[data-testid="chat-echo-status"]').text()).toBe('未送达：远程助手已在电脑上暂停')
    expect(echo.find('[data-testid="chat-echo-dismiss"]').exists()).toBe(true)

    await echo.find('[data-testid="chat-echo-dismiss"]').trigger('click')
    await flush()
    expect(wrapper.findAll('[data-testid="chat-echo"]')).toHaveLength(0)
  })

  it('其他会话的拒绝事件不影响本会话回显（票 27）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('等回执')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    dispatchEvent({
      seq: 1,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'other-sess',
      payload: { claude_session_id: 'other-sess', code: 'agent_paused' },
      created_at: '2026-01-02T00:00:00Z',
    })
    await flush()
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sending')
  })

  it('所在远程助手暂停：提示条 + 输入禁用，运行态仍可停止（票 27）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: true, paused: true },
    }) as VueWrapper
    await flush()

    expect(wrapper.find('[data-testid="chat-paused"]').text()).toContain('远程助手已在电脑上暂停')
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
    // 停止不受限：运行态仍是停止键。
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(true)
  })

  it('暂停且非运行态：发送键禁用（票 27）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: false, paused: true },
    }) as VueWrapper
    await flush()
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeDefined()
  })

  it('发送到已结束会话：面板禁用发送（自动续开由 Go 侧用例与实测覆盖）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel(false, true) // ended
    await flush()
    // 已结束的会话输入被禁用：自动续开路径从工作台的“ended 快照刷新”
    // 走，面板层面钉住“ended 不经面板发送”的边界。
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-echo"]').exists()).toBe(false)
  })

  it('运行中：输入区上方不再显示“正在生成/并入当前轮”说明行（票 73 统一输入）；停止钮仍在', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const running = mountPanel(true)
    await flush()
    expect(running.find('[data-testid="chat-generating"]').exists()).toBe(false)
    expect(running.find('[data-testid="chat-steering"]').exists()).toBe(false)
    expect(running.find('[data-testid="chat-stop"]').exists(), '运行中仍保留停止钮').toBe(true)

    const idle = mountPanel(false)
    await flush()
    expect(idle.find('[data-testid="chat-generating"]').exists()).toBe(false)
  })

  // 票 48 A：hook 来源的对话在网页里只读——消息区照常，输入、发送、停止
  // 不出现。
  it('只读模式：不渲染输入/发送/停止，历史照常渲染', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1, { role: 'assistant', text: '历史正文' })]))
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: true, readOnly: true },
    }) as VueWrapper
    await flush()

    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-message"]').text()).toContain('历史正文')
  })

  // 票 51：只读只去掉“输入/发送/停止”这类远程操控；审批必须保留——
  // hook 路径的 Claude Code 阻塞在 PreToolUse 等 Hermes 的答复。
  it('只读模式仍可审批：pending 卡渲染，允许按无签名提交', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()] as never, total: 1 })
    submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: true, readOnly: true },
    }) as VueWrapper
    await flush()

    const card = wrapper.find('[data-testid="chat-permission-card"]')
    expect(card.exists(), 'hook 的 PreToolUse 在等网页的答复，卡必须渲染').toBe(true)
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)

    await wrapper.find('[data-testid="chat-perm-allow"]').trigger('click')
    await flush()

    // 票 51 ④：本机记录的请求没有代理挑战——决策体不带 approval（无签名）。
    const body = submitDecision.mock.calls[0]![1]
    expect(body).toEqual({ type: 'allow' })
    expect(body).not.toHaveProperty('approval')
    expect(wrapper.find('[data-testid="chat-permission-card"]').attributes('data-status')).toBe('approved')
  })

  // 票 73：外部发送通道返回 SayOutcome——指令路径撤掉乐观回显（由指令
  // 气泡渲染），网页路径把 route 写到回显上作为路线标注。
  it('外部发送返回路线：inbox 撤掉回显；web_direct 写到回显状态行', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const externalSend = vi.fn()
      .mockResolvedValueOnce({ ok: true, route: 'inbox', instruction: null })
      .mockResolvedValueOnce({ ok: true, route: 'web_direct', instruction: null })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: true, externalSend },
    }) as VueWrapper
    await flush()
    const vm = wrapper.vm as unknown as { sendExternal: (text: string) => Promise<{ ok: boolean; route: string }> }

    const inbox = await vm.sendExternal('留给电脑上')
    await flush()
    expect(inbox).toEqual({ ok: true, route: 'inbox', instruction: null })
    expect(wrapper.findAll('[data-testid="chat-echo"]'), '指令路径撤掉乐观回显').toHaveLength(0)

    const direct = await vm.sendExternal('网页直接发')
    await flush()
    expect(direct.route).toBe('web_direct')
    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.exists()).toBe(true)
    expect(echo.find('[data-testid="chat-echo-status"]').text()).toBe('网页这边正在跑，已发过去')
  })

  it('外部发送失败：回显转发送失败；重发按新回应的 route 标注', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const externalSend = vi.fn()
      .mockResolvedValueOnce({ ok: false, route: '' })
      .mockResolvedValueOnce({ ok: true, route: 'web_resume', instruction: null })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: false, externalSend },
    }) as VueWrapper
    await flush()
    const vm = wrapper.vm as unknown as { sendExternal: (text: string) => Promise<{ ok: boolean; route: string }> }
    await vm.sendExternal('再试一次')
    await flush()

    const failed = wrapper.find('[data-testid="chat-echo"]')
    expect(failed.attributes('data-status')).toBe('failed')
    expect(failed.find('[data-testid="chat-echo-status"]').text()).toBe('发送失败')

    await failed.find('[data-testid="chat-echo-resend"]').trigger('click')
    await flush()
    const resent = wrapper.find('[data-testid="chat-echo"]')
    expect(resent.attributes('data-status')).toBe('sending')
    expect(resent.find('[data-testid="chat-echo-status"]').text()).toBe('网页这边接着跑了')
  })

  it('重发清掉旧 rejectCode 与旧 route：成功且无新 route 时不残留旧“未送达”或旧路线文案', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const externalSend = vi.fn()
      .mockResolvedValueOnce({ ok: true, route: 'web_direct', instruction: null })
      .mockResolvedValueOnce({ ok: true, route: '', instruction: null })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: true, externalSend },
    }) as VueWrapper
    await flush()
    const vm = wrapper.vm as unknown as { sendExternal: (text: string) => Promise<{ ok: boolean; route: string }> }
    await vm.sendExternal('先发一条')
    await flush()
    expect(wrapper.find('[data-testid="chat-echo-status"]').text()).toBe('网页这边正在跑，已发过去')

    dispatchEvent({
      seq: 1,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'sess-1',
      payload: { claude_session_id: 'sess-1', code: 'agent_paused' },
      created_at: '2026-01-02T00:00:00Z',
    })
    await flush()
    expect(wrapper.find('[data-testid="chat-echo-status"]').text()).toContain('未送达：远程助手已在电脑上暂停')

    await wrapper.find('[data-testid="chat-echo-resend"]').trigger('click')
    await flush()
    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.attributes('data-status')).toBe('sending')
    expect(echo.find('[data-testid="chat-echo-status"]').text(), '旧 route 已清，回退“发送中”').toBe('发送中')
    expect(echo.find('[data-testid="chat-echo-status"]').text()).not.toContain('未送达')
  })

  it('重发同步失败清掉旧 rejectCode：显示“发送失败”而不是旧“未送达”原因', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const externalSend = vi.fn()
      .mockResolvedValueOnce({ ok: true, route: 'web_direct', instruction: null })
      .mockResolvedValueOnce({ ok: false, route: '' })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: true, externalSend },
    }) as VueWrapper
    await flush()
    const vm = wrapper.vm as unknown as { sendExternal: (text: string) => Promise<{ ok: boolean; route: string }> }
    await vm.sendExternal('再发一条')
    await flush()
    dispatchEvent({
      seq: 2,
      type: StreamEventType.AgentMessageRejected,
      ref_id: 'sess-1',
      payload: { claude_session_id: 'sess-1', code: 'agent_paused' },
      created_at: '2026-01-02T00:00:01Z',
    })
    await flush()
    expect(wrapper.find('[data-testid="chat-echo-status"]').text()).toContain('未送达：远程助手已在电脑上暂停')

    await wrapper.find('[data-testid="chat-echo-resend"]').trigger('click')
    await flush()
    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.attributes('data-status')).toBe('failed')
    expect(echo.find('[data-testid="chat-echo-status"]').text()).toBe('发送失败')
  })

  // 票 51 ③：远程会话的审批与输入不受影响（回归：只读闸门不能扩大）。
  it('非只读（远程会话）：审批卡与输入都在', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()] as never, total: 1 })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: true, remote: true },
    }) as VueWrapper
    await flush()

    expect(wrapper.find('[data-testid="chat-permission-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
  })
})
