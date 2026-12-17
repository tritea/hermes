// 会话对话面板用例（remote-agent 票 04 起，spec 3.5/5）：消息流按 seq
// 升序渲染（user 右对齐气泡 / assistant 左对齐 / system 居中灰字）、text
// 正文走 markdown 消毒渲染、未知内容类型渲染占位卡、steering 标注、发送
// 清空输入框、agent.message 事件按 seq 增量拉、空态。端点全部 mock（POST
// /messages 与 WS 下发是票 02 的服务端范围，客户端函数照契约就位），
// schema 断言用真实解析钉住容错语义。
// 票 10：发送即回显（发送中→已送达/发送失败可重发）与“正在生成”指示。
// 票 09：对话内权限审批卡（挂载 pending、事件驱动、就地决策、已决策态）
// 与已决策痕迹（场景 A）。红灯记录见各节注释。
// 票 15：详情页“对话”页签移除（spec 决策 22）——面板成为工作台独占，
// 视图层断言只剩“详情页不挂面板、不拉消息流”。
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import SessionDetailView from '@/views/SessionDetailView.vue'
import { mountWithApp } from '@/test-utils/mount'
import { agentMessageSchema, messagesPageSchema, sessionSummarySchema, StreamEventType } from '@/api/schema'
import type { AgentMessage, MessagesPage, SessionDetail, SessionSummary, StreamEvent } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { dispatchEvent } from '@/realtime/wiring'

// 工厂里列出测试树会碰到的全部端点（与 SessionDetailView.spec 同一张清单
// 加上票 04 的两个新函数与票 09 的三个）：对话面板用到 listSessionMessages /
// sendSessionMessage / listRequestsHistory / getRequestDetail / getSettings /
// submitDecision，视图级用例的收件箱/时间线/store 各取所需。
vi.mock('@/api/endpoints', () => ({
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
  getClaudeSession: vi.fn(),
  getSettings: vi.fn(),
  listInstructions: vi.fn(),
  createInstruction: vi.fn(),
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
const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const getSettings = vi.mocked(endpoints.getSettings)
const listInstructions = vi.mocked(endpoints.listInstructions)
const listSessionEvents = vi.mocked(endpoints.listSessionEvents)
const listRequests = vi.mocked(endpoints.listRequests)
const listRequestsHistory = vi.mocked(endpoints.listRequestsHistory)
const getRequestDetail = vi.mocked(endpoints.getRequestDetail)
const submitDecision = vi.mocked(endpoints.submitDecision)
const listNotices = vi.mocked(endpoints.listNotices)

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

// vue-router 的 useRoute/useRouter：详情页从路由取会话 ID（面板级用例不
// 走路由，但组件树里的 AppHeader 等需要 router mock 兜底）；票 08 起详情
// 页对 ?tab=chat 深链会 replace 到工作台，mock 里补上 replace 兜底。
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: 'sess-1' }, query: {} }),
  useRouter: () => ({ push: pushMock, replace: vi.fn() }),
}))

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

// messageRow 造一条 agent_messages 行（契约：seq/role/content_type/text/
// created_at）；缺省是普通 user 文本消息。
function messageRow(seq: number, overrides: Partial<AgentMessage> = {}): AgentMessage {
  return {
    seq,
    role: 'user',
    content_type: 'text',
    text: `消息-${seq}`,
    created_at: '2026-01-02T00:00:00Z',
    ...overrides,
  }
}

function pageOf(messages: AgentMessage[], hasMore = false): MessagesPage {
  return { messages, has_more: hasMore }
}

// agentMessageEvent 造一条长轮询会派发的 agent.message 轻量信号（载荷只
// 有 claude_session_id + max_seq，正文一律按 seq 回拉，spec 3.5）。
function agentMessageEvent(claudeSessionID: string, maxSeq: number, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.AgentMessage,
    ref_id: claudeSessionID,
    payload: { claude_session_id: claudeSessionID, max_seq: maxSeq },
    created_at: '2026-01-02T00:10:00Z',
  }
}

const RouterLinkStub = { template: '<a><slot /></a>' }

// lastPendingReport 是票 09 用例的 pendingChange 上报接收器（用例间共享，
// beforeEach 复位）。
let lastPendingReport = -1

// scrollToMock 替身：jsdom 的元素滚动 API 不完整（多数环境没有
// Element.scrollTo），组件对缺失做了退化处理；这里统一装上可断言的替身，
// 既覆盖“有 scrollTo”的分支，也避免真实实现缺失时报错。
const scrollToMock = vi.fn()

function mountPanel(running = false, ended = false): VueWrapper {
  return mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running, ended } }) as VueWrapper
}

// mountPanelFull 挂工作台形态（fullHeight）：布局契约与页签形态分开验证。
function mountPanelFull(running = false, ended = false): VueWrapper {
  return mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running, ended, fullHeight: true } }) as VueWrapper
}

// stubScrollMetrics 让 jsdom 元素具备可断言的滚动几何：默认 scrollTop 为 0。
function stubScrollMetrics(
  stream: DOMWrapper<Element>,
  metrics: { scrollHeight: number; clientHeight: number; scrollTop?: number },
): HTMLElement {
  const el = stream.element as HTMLElement
  Object.defineProperty(el, 'scrollHeight', { value: metrics.scrollHeight, configurable: true })
  Object.defineProperty(el, 'clientHeight', { value: metrics.clientHeight, configurable: true })
  el.scrollTop = metrics.scrollTop ?? 0
  return el
}

// mountDetail 挂会话详情视图（票 15：详情页不承载对话的断言在视图层钉住）。
function mountDetail(): VueWrapper {
  return mountWithApp(SessionDetailView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
}

// detailRow 造会话详情（缺省不带 source：旧服务端形态，按 hook 收）。
function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'sess-1',
    state: 'running',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    queued_instructions: 0,
    created_at: '2026-01-01T00:00:00Z',
    first_seen_at: '2026-01-01T00:00:00Z',
    ended_at: null,
    ...overrides,
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  scrollToMock.mockReset()
  Object.defineProperty(HTMLElement.prototype, 'scrollTo', {
    value: scrollToMock,
    writable: true,
    configurable: true,
  })
  listSessionMessages.mockReset()
  sendSessionMessage.mockReset()
  getClaudeSession.mockReset()
  getSettings.mockReset()
  listInstructions.mockReset()
  listSessionEvents.mockReset()
  listRequests.mockReset()
  listRequestsHistory.mockReset()
  getRequestDetail.mockReset()
  submitDecision.mockReset()
  listNotices.mockReset()
  pushMock.mockReset()
  lastPendingReport = -1
  // 视图级用例的挂载会拉详情、加载全局 stores：默认全给空，关心的用例
  // 再各自覆盖。票 09 起面板还拉本会话 pending 权限与已决策痕迹（默认
  // 空）、用户设置（超时兜底开关）。
  getClaudeSession.mockResolvedValue(detailRow())
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listInstructions.mockResolvedValue([])
  listSessionEvents.mockResolvedValue([])
  listRequests.mockResolvedValue([])
  listNotices.mockResolvedValue([])
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
  getRequestDetail.mockRejectedValue(new Error('no detail in this test'))
  submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
  sendSessionMessage.mockResolvedValue(undefined)
})

describe('SessionChatPanel 消息流（票 04）', () => {
  it('拉取循环：has_more 翻页直到拉完，消息按 seq 升序渲染', async () => {
    listSessionMessages
      .mockResolvedValueOnce(pageOf([messageRow(1), messageRow(2)], true))
      .mockResolvedValueOnce(pageOf([messageRow(3)]))
    const wrapper = mountPanel()
    await flush()

    expect(listSessionMessages).toHaveBeenCalledTimes(2)
    expect(listSessionMessages).toHaveBeenNthCalledWith(1, 'sess-1', 0, 100)
    expect(listSessionMessages).toHaveBeenNthCalledWith(2, 'sess-1', 2, 100)
    const seqs = wrapper.findAll('[data-testid="chat-message"]').map((row) => row.attributes('data-seq'))
    expect(seqs).toEqual(['1', '2', '3'])
  })

  it('三种角色：user 右对齐气泡、assistant 左对齐气泡、system 居中灰字', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { role: 'user', text: '**要点**' }),
        messageRow(2, { role: 'assistant', text: '收到，这就去看' }),
        messageRow(3, { role: 'system', text: '会话已开始' }),
      ]),
    )
    const wrapper = mountPanel()
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-message"]')
    expect(rows).toHaveLength(3)
    expect(rows[0]!.classes()).toContain('session-chat__row--user')
    expect(rows[1]!.classes()).toContain('session-chat__row--assistant')
    expect(rows[2]!.classes()).toContain('session-chat__row--system')
    // text 正文渲染 markdown（复用 notices/markdown 的消毒管道）：user 气泡
    // 里出现 strong，而不是原始 ** 标记。
    const bubble = rows[0]!.find('.session-chat__bubble')
    expect(bubble.html()).toContain('<strong>要点</strong>')
    expect(bubble.html()).not.toContain('**')
    // 系统行落在 chat-system 契约节点上（票 34 起 testid 明确化）。
    expect(rows[2]!.find('[data-testid="chat-system"]').exists()).toBe(true)
  })

  // 票 34（spec 决策 42）：服务端 result 事件落库的“本轮结束”系统行原文是
  // “本轮结束（success，1 轮，耗时 2.6s）”——success 与轮数是实现细节，不
  // 是用户语言；网页收敛成“本轮结束 · 2.6s”，原文进悬浮 title。
  it('“本轮结束”系统行收敛为一句话：本轮结束 · 耗时，原文进悬浮 title', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([messageRow(1, { role: 'system', text: '本轮结束（success，1 轮，耗时 2.6s）' })]),
    )
    const wrapper = mountPanel()
    await flush()

    const row = wrapper.find('[data-testid="chat-message"]')
    const system = row.find('[data-testid="chat-system"]')
    expect(system.exists()).toBe(true)
    expect(system.text()).toBe('本轮结束 · 2.6s')
    // 原文（含 success 与轮数）在悬浮 title 里，不丢信息。
    expect(system.attributes('title')).toContain('success')
    expect(system.attributes('title')).toContain('1 轮')
  })

  it('带错误附言的“本轮结束”行不收敛：错误信息完整可读，不藏进 title', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([messageRow(1, { role: 'system', text: '本轮结束（error_max_turns，3 轮，耗时 12.0s）：跑到一半被截断' })]),
    )
    const wrapper = mountPanel()
    await flush()

    const system = wrapper.find('[data-testid="chat-message"] [data-testid="chat-system"]')
    expect(system.exists()).toBe(true)
    expect(system.text()).toContain('error_max_turns')
    expect(system.text()).toContain('跑到一半被截断')
  })

  it('非“本轮结束”的系统行维持原文渲染（markdown 通道不变）', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([messageRow(1, { role: 'system', text: '会话已开始' })]),
    )
    const wrapper = mountPanel()
    await flush()

    const system = wrapper.find('[data-testid="chat-message"] [data-testid="chat-system"]')
    expect(system.exists()).toBe(true)
    expect(system.text()).toBe('会话已开始')
  })

  // 票 39（spec 决策 47）：用户主动停止的轮次，代理写的轮末系统行 subtype
  // 是“已停止”——收敛文案换专门的键，原文照常进悬浮 title。
  it('停止轮次：轮末系统行收敛为“本轮结束 · 已停止 · 耗时”', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([messageRow(1, { role: 'system', text: '本轮结束（已停止，2 轮，耗时 12.7s）' })]),
    )
    const wrapper = mountPanel()
    await flush()

    const system = wrapper.find('[data-testid="chat-message"] [data-testid="chat-system"]')
    expect(system.exists()).toBe(true)
    expect(system.text()).toBe('本轮结束 · 已停止 · 12.7s')
    // 原文（subtype 与轮数）在悬浮 title 里，不丢信息。
    expect(system.attributes('title')).toContain('已停止')
    expect(system.attributes('title')).toContain('2 轮')
  })

  // 票 39：旧代理把 CLI 的英文打断标记原样作为 user 行上传的历史数据——
  // 不再渲染成英文用户气泡，收敛成安静的“已停止”系统提示。
  it('旧数据的英文打断标记：渲染为“已停止”系统提示，不是用户气泡', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([messageRow(1, { role: 'user', text: '[Request interrupted by user]' })]),
    )
    const wrapper = mountPanel()
    await flush()

    const row = wrapper.find('[data-testid="chat-message"]')
    const system = row.find('[data-testid="chat-system"]')
    expect(system.exists()).toBe(true)
    expect(system.text()).toBe('已停止')
    // 行按系统行版式居中（--system）：不能沿用 user 行的右对齐（flex-end），
    // 否则“已停止”被钉在右缘，与票 34 轮末行等系统行不一致；真实身份留在
    // data-role（过滤/统计口径不变，testid 契约不动）。
    expect(row.classes()).toContain('session-chat__row--system')
    expect(row.classes()).not.toContain('session-chat__row--user')
    expect(row.attributes('data-role')).toBe('user')
    // 没有用户气泡，英文原文不上屏（正文与任意属性——含 title——都不漏）。
    expect(row.find('.session-chat__bubble').exists()).toBe(false)
    expect(row.text()).not.toContain('[Request interrupted by user]')
    expect(row.html()).not.toContain('[Request interrupted by user]')
  })

  // 票 39：标记按全文精确匹配——真实用户输入照常渲染用户气泡。
  it('普通用户消息不受影响：照常渲染用户气泡', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1)]))
    const wrapper = mountPanel()
    await flush()

    const row = wrapper.find('[data-testid="chat-message"]')
    expect(row.find('[data-testid="chat-system"]').exists()).toBe(false)
    expect(row.find('.session-chat__bubble').exists()).toBe(true)
  })

  it('未知 content_type（含预留的 image）渲染占位卡，不渲染原文', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { content_type: 'image', text: 'a.png' }),
        messageRow(2, { role: 'assistant', content_type: 'tool_use', text: '{}' }),
      ]),
    )
    const wrapper = mountPanel()
    await flush()

    const cards = wrapper.findAll('[data-testid="chat-unsupported"]')
    expect(cards).toHaveLength(2)
    expect(cards[0]!.text()).toBe('暂不支持的内容类型')
    expect(wrapper.text()).not.toContain('a.png')
    // 占位卡不是消息气泡：不出现对应的 chat-message 行。
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(0)
  })

  it('steering 标注：会话 running 时输入框旁标注“将并入当前轮”，否则不显示', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const running = mountPanel(true)
    await flush()
    expect(running.find('[data-testid="chat-steering"]').text()).toBe('将并入当前轮')

    const idle = mountPanel(false)
    await flush()
    expect(idle.find('[data-testid="chat-steering"]').exists()).toBe(false)
  })

  it('发送：调 POST 契约端点、清空输入框；回显副本立即上屏（票 10，替代旧“不插值”契约）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    const textarea = wrapper.find('[data-testid="chat-input"] textarea')
    await textarea.setValue('帮我把测试跑一遍')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    expect(sendSessionMessage).toHaveBeenCalledTimes(1)
    expect(sendSessionMessage).toHaveBeenCalledWith('sess-1', '帮我把测试跑一遍')
    expect((wrapper.find('[data-testid="chat-input"] textarea').element as HTMLTextAreaElement).value).toBe('')
    // 发送即回显：副本在消息流里（发送中），空态让位。
    expect(wrapper.find('[data-testid="chat-empty"]').exists()).toBe(false)
    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.exists()).toBe(true)
    expect(echo.attributes('data-status')).toBe('sending')
    expect(echo.find('[data-testid="chat-echo-status"]').text()).toBe('发送中')
    expect(echo.text()).toContain('帮我把测试跑一遍')
  })

  it('agent.message 事件（本会话）触发按 seq 增量拉', async () => {
    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1)]))
    const wrapper = mountPanel()
    await flush()
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)

    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(2), messageRow(3)]))
    dispatchEvent(agentMessageEvent('sess-1', 3, 1))
    await flush()

    expect(listSessionMessages).toHaveBeenLastCalledWith('sess-1', 1, 100)
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(3)
  })

  it('agent.message 事件（其它会话）不触发本面板拉取', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1)]))
    const wrapper = mountPanel()
    await flush()
    const callsBefore = listSessionMessages.mock.calls.length

    dispatchEvent(agentMessageEvent('other-sess', 9, 1))
    await flush()

    expect(listSessionMessages.mock.calls.length).toBe(callsBefore)
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)
  })

  it('空态：还没有消息，发送第一条开始对话', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    const empty = wrapper.find('[data-testid="chat-empty"]')
    expect(empty.exists()).toBe(true)
    expect(empty.text()).toContain('还没有消息')
    // 空态也可以直接发：输入框与发送按钮在空态下可用。
    expect(wrapper.find('[data-testid="chat-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
  })

  it('首拉失败进入可重试错误态，不再无限 loading；重试后渲染消息', async () => {
    listSessionMessages.mockRejectedValueOnce(new Error('network down'))
    const wrapper = mountPanel()
    await flush()

    // 失败首拉不能一直转圈：loading 让位给错误态与重试按钮。
    expect(wrapper.find('.van-loading').exists()).toBe(false)
    const error = wrapper.find('[data-testid="chat-load-error"]')
    expect(error.exists()).toBe(true)
    expect(error.text()).toContain('消息加载失败')

    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1)]))
    await error.find('[data-testid="chat-retry"]').trigger('click')
    await flush()

    expect(wrapper.find('[data-testid="chat-load-error"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)
    expect(listSessionMessages).toHaveBeenLastCalledWith('sess-1', 0, 100)
  })

  it('增量拉取失败保留已渲染消息，不进入首拉错误态', async () => {
    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1)]))
    const wrapper = mountPanel()
    await flush()

    listSessionMessages.mockRejectedValueOnce(new Error('boom'))
    dispatchEvent(agentMessageEvent('sess-1', 2, 1))
    await flush()

    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-load-error"]').exists()).toBe(false)
  })

  it('自动滚动：首拉完成后默认贴底滚动', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1)]))
    mountPanel()
    await flush()

    // 初始没有滚动历史，视为贴底（默认 stickToBottom=true）。
    expect(scrollToMock).toHaveBeenCalledWith({ top: 0, behavior: 'smooth' })
  })

  it('自动滚动：贴底时增量消息到达后滚到底', async () => {
    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1)]))
    const wrapper = mountPanel()
    await flush()

    const stream = wrapper.find('[data-testid="chat-stream"]')
    const el = stubScrollMetrics(stream, { scrollHeight: 1000, clientHeight: 400, scrollTop: 600 })
    const elScrollTo = vi.fn()
    el.scrollTo = elScrollTo
    // 用户停在同一位置（距底 0px），视为贴底。
    await stream.trigger('scroll')

    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(2)]))
    dispatchEvent(agentMessageEvent('sess-1', 2, 1))
    await flush()

    expect(elScrollTo).toHaveBeenCalledWith({ top: 1000, behavior: 'smooth' })
  })

  it('自动滚动：上翻查看历史时新消息不抢滚动位置', async () => {
    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1)]))
    const wrapper = mountPanel()
    await flush()

    const stream = wrapper.find('[data-testid="chat-stream"]')
    // 距底 600px（> 80px 阈值）：用户正在上翻查看历史。
    const el = stubScrollMetrics(stream, { scrollHeight: 1000, clientHeight: 400, scrollTop: 0 })
    const elScrollTo = vi.fn()
    el.scrollTo = elScrollTo
    await stream.trigger('scroll')

    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(2)]))
    dispatchEvent(agentMessageEvent('sess-1', 2, 1))
    await flush()

    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(2)
    expect(elScrollTo).not.toHaveBeenCalled()
  })

  it('会话已结束：输入框与发送按钮禁用，并给出提示', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel(false, true)
    await flush()

    expect(wrapper.find('[data-testid="chat-ended"]').text()).toBe('会话已结束')
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeDefined()
  })
})

// —— 票 15 迁移（spec 决策 22）：详情页不再承载对话——页签移除、面板
// 不在详情页挂载（原票 04 的“对话页签”用例随页签一起退役：面板行为由
// 上面的面板级用例覆盖，ended/输入禁用断言在那里仍然成立）。详情页的对
// 话入口只剩“打开对话”跳工作台（跳转断言在 SessionDetailView.spec）。 ——
describe('SessionDetailView 不再承载对话（票 15，spec 决策 22）', () => {
  it('远程会话：页签只有 收件箱/指令队列/时间线，详情页不拉消息流也不挂面板', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ source: 'agent' }))
    const wrapper = mountDetail()
    await flush()

    expect(wrapper.findAll('.van-tab').map((tab) => tab.text())).toEqual(['待处理', '指令队列', '时间线'])
    expect(listSessionMessages).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(false)
  })

  it('hook 会话同样不挂对话面板（工作台是唯一对话界面）', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ source: 'hook' }))
    const wrapper = mountDetail()
    await flush()

    expect(wrapper.findAll('.van-tab').map((tab) => tab.text())).toEqual(['待处理', '指令队列', '时间线'])
    expect(listSessionMessages).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="session-chat-tab"]').exists()).toBe(false)
  })
})

// deltaEvent 造一条 agent.delta 流式片段（票 08 契约：text 是增量片段，
// 事件不落库；终稿仍走 agent.message 回拉，气泡只是过渡形态）。
// delta 条目不带 seq（票 07 契约：bus-only 透传，游标不推进），面板按
// delta 专列计数消费。
function deltaEvent(claudeSessionID: string, streamID: string, blockIndex: number, text: string): StreamEvent {
  return {
    type: StreamEventType.AgentDelta,
    ref_id: claudeSessionID,
    payload: { claude_session_id: claudeSessionID, stream_id: streamID, block_index: blockIndex, text },
    created_at: '2026-01-02T00:10:00Z',
  }
}

describe('流式气泡（票 08，agent.delta 契约）', () => {
  it('agent.delta 增量按 stream_id+block_index 累积成一条流式气泡，暂替空态', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()
    expect(wrapper.find('[data-testid="chat-empty"]').exists()).toBe(true)

    dispatchEvent(deltaEvent('sess-1', 's1', 0, '你好'))
    dispatchEvent(deltaEvent('sess-1', 's1', 0, '，世界'))
    await flush()

    const bubbles = wrapper.findAll('[data-testid="chat-streaming"]')
    expect(bubbles).toHaveLength(1)
    expect(bubbles[0]!.text()).toContain('你好，世界')
    // 流式气泡是 assistant 侧的临时气泡（左对齐 + 打字光标视觉）。
    expect(bubbles[0]!.classes()).toContain('session-chat__row--assistant')
    expect(bubbles[0]!.attributes('data-stream-key')).toBe('s1:0')
    // 首条回答正在到达：空态让位给流式气泡。
    expect(wrapper.find('[data-testid="chat-empty"]').exists()).toBe(false)
  })

  it('不同 block_index 各成一条气泡；stream_id 缺省归入 noid 桶', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    dispatchEvent(deltaEvent('sess-1', 's1', 0, 'A'))
    dispatchEvent(deltaEvent('sess-1', 's1', 1, 'B'))
    dispatchEvent({
      seq: 3,
      type: StreamEventType.AgentDelta,
      ref_id: 'sess-1',
      payload: { claude_session_id: 'sess-1', block_index: 0, text: 'C' },
      created_at: '2026-01-02T00:10:00Z',
    })
    await flush()

    const bubbles = wrapper.findAll('[data-testid="chat-streaming"]')
    expect(bubbles).toHaveLength(3)
    expect(bubbles[0]!.attributes('data-stream-key')).toBe('s1:0')
    expect(bubbles[1]!.attributes('data-stream-key')).toBe('s1:1')
    expect(bubbles[2]!.attributes('data-stream-key')).toBe('noid:0')
    expect(bubbles[2]!.text()).toContain('C')
  })

  it('载荷缺键/类型不对/其它会话的 delta 一律忽略', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    const bad: StreamEvent[] = [
      { type: StreamEventType.AgentDelta, ref_id: 'sess-1', payload: 'not-an-object', created_at: '2026-01-02T00:10:00Z' },
      { type: StreamEventType.AgentDelta, ref_id: 'sess-1', payload: { claude_session_id: 'sess-1', block_index: 0 }, created_at: '2026-01-02T00:10:00Z' },
      { type: StreamEventType.AgentDelta, ref_id: 'sess-1', payload: { claude_session_id: 'sess-1', block_index: 0, text: 42 }, created_at: '2026-01-02T00:10:00Z' },
      { type: StreamEventType.AgentDelta, ref_id: 'sess-1', payload: { claude_session_id: 'sess-1', text: 'x' }, created_at: '2026-01-02T00:10:00Z' },
      { type: StreamEventType.AgentDelta, ref_id: 'sess-1', payload: { claude_session_id: 'sess-1', block_index: '0', text: 'x' }, created_at: '2026-01-02T00:10:00Z' },
      { type: StreamEventType.AgentDelta, ref_id: 'sess-1', payload: { claude_session_id: 'other-sess', block_index: 0, text: 'x' }, created_at: '2026-01-02T00:10:00Z' },
    ]
    for (const ev of bad) dispatchEvent(ev)
    await flush()

    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(0)
  })

  it('agent.message 回拉完成后清空流式气泡，终稿以持久化消息为准', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    dispatchEvent(deltaEvent('sess-1', 's1', 0, '部分回答'))
    await flush()
    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(1)

    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1, { role: 'assistant', text: '完整回答' })]))
    dispatchEvent(agentMessageEvent('sess-1', 1, 2))
    await flush()

    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(0)
    const rows = wrapper.findAll('[data-testid="chat-message"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.text()).toContain('完整回答')
  })

  it('增量拉取失败时流式气泡保留，不进入首拉错误态', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    dispatchEvent(deltaEvent('sess-1', 's1', 0, '还没落库的流'))
    await flush()
    listSessionMessages.mockRejectedValueOnce(new Error('boom'))
    dispatchEvent(agentMessageEvent('sess-1', 5, 2))
    await flush()

    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-load-error"]').exists()).toBe(false)
  })

  it('流式期间输入框与发送仍可用（steering 语义不变），发送不清流式气泡', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    dispatchEvent(deltaEvent('sess-1', 's1', 0, '正在回答'))
    await flush()

    const textarea = wrapper.find('[data-testid="chat-input"] textarea')
    await textarea.setValue('换个方向')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    expect(sendSessionMessage).toHaveBeenCalledWith('sess-1', '换个方向')
    expect((wrapper.find('[data-testid="chat-input"] textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(1)
  })

  it('schema：StreamEventType.AgentDelta 就是 agent.delta', () => {
    expect(StreamEventType.AgentDelta).toBe('agent.delta')
  })
})

describe('票 04 schema 契约（真实解析）', () => {
  it('messagesPageSchema 解析一页消息', () => {
    const parsed = messagesPageSchema.parse({
      messages: [{ seq: 1, role: 'user', content_type: 'text', text: 'hi', created_at: '2026-01-02T00:00:00Z' }],
      has_more: false,
    })
    expect(parsed.has_more).toBe(false)
    expect(parsed.messages[0]!.seq).toBe(1)
    expect(parsed.messages[0]!.text).toBe('hi')
  })

  it('agentMessageSchema 单条解析；未知 role/content_type 不让解析失败（降级占位而不是整页报错）', () => {
    const parsed = agentMessageSchema.parse({
      seq: 2,
      role: 'tool',
      content_type: 'tool_use',
      text: '{}',
      created_at: '2026-01-02T00:00:00Z',
    })
    expect(parsed.role).toBe('tool')
    expect(parsed.content_type).toBe('tool_use')
  })

  it('sessionSummary 缺 source 按 hook 收（页签隐藏的默认），agent 直通', () => {
    function summary(overrides: Partial<SessionSummary> = {}): SessionSummary {
      return { id: 'sess-1', display_name: 'hermes', short_key: '', sub_agent: false, ...overrides }
    }
    expect(sessionSummarySchema.parse(summary()).source).toBe('hook')
    expect(sessionSummarySchema.parse(summary({ source: 'agent' })).source).toBe('agent')
  })
})

// —— ui 评审修复（对话工作台）——

// 评审 1【高】：fullHeight 形态下 loading/错误/空态分支时 composer 悬浮
// 半空。修复=消息区容器恒存在（full 形态 flex:1 撑开），输入区排在其后
// （贴底）。jsdom 没有布局，钉底用“结构契约”钉住：容器恒在 + 输入区是
// 它的下一个兄弟；视觉效果由 Playwright 截图留证。
describe('工作台钉底布局（ui 评审修复 1）', () => {
  // expectComposerPinned 断言输入区紧跟消息区容器之后（文档流恒在底部）。
  function expectComposerPinned(wrapper: VueWrapper): void {
    const body = wrapper.find('[data-testid="chat-body"]')
    expect(body.exists()).toBe(true)
    expect(body.element.nextElementSibling?.classList.contains('session-chat__composer')).toBe(true)
  }

  it('fullHeight 空态：消息区容器撑场，输入区钉在其后', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanelFull()
    await flush()

    expect(wrapper.find('[data-testid="chat-empty"]').exists()).toBe(true)
    expectComposerPinned(wrapper)
  })

  it('fullHeight 加载中：容器恒存在，输入区不悬浮', async () => {
    listSessionMessages.mockReturnValue(new Promise<never>(() => {}))
    const wrapper = mountPanelFull()

    expect(wrapper.find('.van-loading').exists()).toBe(true)
    expectComposerPinned(wrapper)
  })

  it('fullHeight 首拉失败：错误态渲染在容器内，输入区仍钉底', async () => {
    listSessionMessages.mockRejectedValue(new Error('network down'))
    const wrapper = mountPanelFull()
    await flush()

    expect(wrapper.find('[data-testid="chat-load-error"]').exists()).toBe(true)
    expectComposerPinned(wrapper)
  })

  it('fullHeight 有消息：消息流在容器内 flex:1，结构不变', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1)]))
    const wrapper = mountPanelFull()
    await flush()

    const body = wrapper.find('[data-testid="chat-body"]')
    expect(body.find('[data-testid="chat-stream"]').exists()).toBe(true)
    expectComposerPinned(wrapper)
  })

  it('页签形态（非 fullHeight）保持现状：容器引入不改变根类名', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    expect(wrapper.find('[data-testid="session-chat-tab"]').classes()).not.toContain('session-chat--full')
    expectComposerPinned(wrapper)
  })
})

// 评审 2【高】：markdown 有序列表/短行时 assistant 气泡塌成窄列。jsdom
// 无布局：类名挂钩用行为断言，CSS 契约（min-width 地板、全宽块级元素、
// 气泡底色可辨）读组件源码钉住——仓库已有 sourceScan 的读源先例。
describe('assistant 气泡防塌缩（ui 评审修复 2）', () => {
  it('assistant 气泡带防塌缩修饰类，user 气泡不带', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { role: 'user', text: '帮我看看' }),
        messageRow(2, { role: 'assistant', text: '1. 第一步\n2. 第二步' }),
      ]),
    )
    const wrapper = mountPanel()
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-message"]')
    const userBubble = rows[0]!.find('.session-chat__bubble')
    const assistantBubble = rows[1]!.find('.session-chat__bubble')
    expect(assistantBubble.classes()).toContain('session-chat__bubble--assistant')
    expect(userBubble.classes()).not.toContain('session-chat__bubble--assistant')
    // 流式气泡同属 assistant 侧：同样的防塌缩挂钩。
    dispatchEvent(deltaEvent('sess-1', 's1', 0, '部分回答'))
    await flush()
    const streamingBubble = wrapper.find('[data-testid="chat-streaming"] .session-chat__bubble')
    expect(streamingBubble.classes()).toContain('session-chat__bubble--assistant')
  })

  it('样式契约：assistant 气泡 min-width 地板 + 软底色块与输入框可辨（票 34）；markdown 块级元素全宽', () => {
    // 样式抽到同名 SCSS（组件文件超 800 行的拆分），契约照旧只挪了读源位置。
    const panelSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'components', 'SessionChatPanel.scss'),
      'utf8',
    )
    // 地板取“面板宽 30% 与 220px 的较小者”（评审建议），挂在 assistant
    // 修饰类上；user 气泡保持 min-width: 0。
    const assistantBlock = panelSrc.match(/&__bubble--assistant\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(assistantBlock).toContain('min-width: min(220px, 30%)')
    // 票 34：助手侧是软底色块（accent-tint），与全高形态的输入区白卡
    // （--surface + 描边）visibly 不同款——不再像另一个输入框。
    expect(assistantBlock).toContain('background: var(--accent-tint)')
    expect(assistantBlock).not.toContain('border:')

    const markdownSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'components', 'MarkdownBody.vue'),
      'utf8',
    )
    // ol/ul/pre/blockquote/table 全宽渲染：列表不再把气泡收成窄列。
    expect(markdownSrc).toMatch(/:deep\(ol\),\s*:deep\(ul\),\s*:deep\(pre\),\s*:deep\(blockquote\),\s*:deep\(table\)\s*\{\s*width: 100%;/)
  })
})

// —— remote-agent 票 10：发送回显、对账、失败重发与“正在生成”指示 ——
//
// 红灯记录（BDD）：实现前本节用例全部红灯——
//   * chat-echo / chat-echo-status / chat-echo-resend / chat-generating
//     的 data-testid 节点不存在（找不到元素）；
//   * 旧“发送后消息流仍为空（不插值）”用例按票 10 契约改写为“发送即
//     回显”（行为变更，见上方改写用例的注释）。

// requestEvent 造一条请求事件（票 09 契约：载荷是请求摘要视图，带
// session 块——与 GET /requests 的列表条目同形）。
function requestEvent(
  type: (typeof StreamEventType)[keyof typeof StreamEventType],
  seq: number,
  overrides: {
    requestID?: string
    sessionID?: string
    status?: string
    toolName?: string
    summary?: string
    secondsLeft?: number
    kind?: string
  } = {},
): StreamEvent {
  const sessionID = overrides.sessionID ?? 'sess-1'
  return {
    seq,
    type,
    ref_id: overrides.requestID ?? 'req-1',
    payload: {
      id: overrides.requestID ?? 'req-1',
      kind: overrides.kind ?? 'permission',
      status: overrides.status ?? 'pending',
      tool_name: overrides.toolName ?? 'Bash',
      summary: overrides.summary ?? 'command=npm test',
      created_at: '2026-01-02T00:10:00Z',
      session: { id: sessionID, project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
      token: { id: 'tok-1', name: 'proxy' },
      wait_until: '2026-01-02T00:12:00Z',
      seconds_left: overrides.secondsLeft ?? 120,
    },
    created_at: '2026-01-02T00:10:00Z',
  }
}

// summaryRow 造一条请求摘要（listRequestsHistory 的列表条目）。
function summaryRow(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    id: 'req-1',
    kind: 'permission',
    status: 'pending',
    tool_name: 'Bash',
    summary: 'command=npm test',
    created_at: '2026-01-02T00:10:00Z',
    session: { id: 'sess-1', project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
    token: { id: 'tok-1', name: 'proxy' },
    wait_until: '2026-01-02T00:12:00Z',
    seconds_left: 120,
    ...overrides,
  }
}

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

  it('运行中：输入区上方出现“正在生成…”指示；空闲时不出现', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const running = mountPanel(true)
    await flush()
    expect(running.find('[data-testid="chat-generating"]').exists()).toBe(true)
    expect(running.find('[data-testid="chat-generating"]').text()).toContain('正在生成')

    const idle = mountPanel(false)
    await flush()
    expect(idle.find('[data-testid="chat-generating"]').exists()).toBe(false)
  })

  it('运行中“正在生成…”不依赖第一个 delta（不等流式片段就出现）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel(true)
    await flush()
    // 未派发任何 delta：指示已在。
    expect(wrapper.findAll('[data-testid="chat-streaming"]')).toHaveLength(0)
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(true)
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

// —— remote-agent 票 09：对话内权限审批卡与决策痕迹 ——

describe('对话内权限审批卡（票 09）', () => {
  it('挂载拉本会话 pending 权限：卡片出现，带工具名与摘要', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()] as never, total: 1 })
    const wrapper = mountPanel()
    await flush()

    expect(listRequestsHistory).toHaveBeenCalledWith(expect.objectContaining({ status: 'pending', session_id: 'sess-1', kind: 'permission' }))
    const card = wrapper.find('[data-testid="chat-permission-card"]')
    expect(card.exists()).toBe(true)
    expect(card.attributes('data-status')).toBe('pending')
    expect(card.find('[data-testid="chat-perm-tool"]').text()).toBe('Bash')
    expect(card.text()).toContain('command=npm test')
  })

  it('request.created 事件（本会话）到达：卡片一个事件拍内出现，并拉详情取工具输入', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()
    expect(wrapper.find('[data-testid="chat-permission-card"]').exists()).toBe(false)

    getRequestDetail.mockResolvedValueOnce({
      id: 'req-1',
      kind: 'permission',
      status: 'pending',
      tool_name: 'Bash',
      summary: 'command=npm test',
      created_at: '2026-01-02T00:10:00Z',
      risk_flags: [],
      content: { command: 'npm test', description: '跑测试' },
      session: { id: 'sess-1', project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
      token: { id: 'tok-1', name: 'proxy' },
      wait_until: null,
      seconds_left: 0,
      decision: null,
    } as never)
    dispatchEvent(requestEvent(StreamEventType.RequestCreated, 1))
    await flush()

    const card = wrapper.find('[data-testid="chat-permission-card"]')
    expect(card.exists()).toBe(true)
    expect(getRequestDetail).toHaveBeenCalledWith('req-1')
    // 工具输入是代码块（Bash 的 command 单独成块）。
    expect(card.find('[data-testid="chat-perm-content"]').text()).toContain('npm test')
  })

  it('非本会话的 request 事件被忽略：卡片不出现', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    dispatchEvent(requestEvent(StreamEventType.RequestCreated, 1, { sessionID: 'other-sess' }))
    dispatchEvent(requestEvent(StreamEventType.RequestUpdated, 2, { sessionID: 'other-sess' }))
    await flush()

    expect(wrapper.find('[data-testid="chat-permission-card"]').exists()).toBe(false)
    expect(getRequestDetail).not.toHaveBeenCalled()
  })

  it('就地批准：调决策 REST（allow），卡片转已批准态', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()] as never, total: 1 })
    submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
    const wrapper = mountPanel()
    await flush()

    await wrapper.find('[data-testid="chat-perm-allow"]').trigger('click')
    await flush()

    expect(submitDecision).toHaveBeenCalledWith('req-1', { type: 'allow' })
    const card = wrapper.find('[data-testid="chat-permission-card"]')
    expect(card.attributes('data-status')).toBe('approved')
    expect(card.find('[data-testid="chat-perm-decided"]').text()).toBe('已批准')
    // 已决策态不再有操作按钮。
    expect(card.find('[data-testid="chat-perm-allow"]').exists()).toBe(false)
  })

  it('附言拒绝 + 打断：决策体带 message 与 interrupt', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()] as never, total: 1 })
    submitDecision.mockResolvedValue({ status: 'denied', response_status: 'sent' })
    const wrapper = mountPanel()
    await flush()

    await wrapper.find('[data-testid="chat-perm-deny-with-message"]').trigger('click')
    await wrapper.find('[data-testid="chat-perm-message"] textarea').setValue('这个命令不要跑')
    await wrapper.find('[data-testid="chat-perm-interrupt"]').setValue(true)
    await wrapper.find('[data-testid="chat-perm-deny-submit"]').trigger('click')
    await flush()

    expect(submitDecision).toHaveBeenCalledWith('req-1', { type: 'deny', interrupt: true, message: '这个命令不要跑' })
    expect(wrapper.find('[data-testid="chat-permission-card"]').attributes('data-status')).toBe('denied')
    expect(wrapper.find('[data-testid="chat-perm-decided"]').text()).toBe('已拒绝')
  })

  it('request.updated 对账：离开 pending 时卡转对应已决策态（超时→已自动拒绝）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()] as never, total: 1 })
    const wrapper = mountPanel()
    await flush()
    expect(wrapper.find('[data-testid="chat-permission-card"]').attributes('data-status')).toBe('pending')

    dispatchEvent(requestEvent(StreamEventType.RequestUpdated, 1, { status: 'denied_timeout' }))
    await flush()

    const card = wrapper.find('[data-testid="chat-permission-card"]')
    expect(card.attributes('data-status')).toBe('timeout')
    expect(card.find('[data-testid="chat-perm-decided"]').text()).toBe('已自动拒绝（超时）')
  })

  it('request.updated 还在 pending：刷新剩余窗口，卡片不转态', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow({ seconds_left: 120 })] as never, total: 1 })
    const wrapper = mountPanel()
    await flush()

    dispatchEvent(requestEvent(StreamEventType.RequestUpdated, 1, { secondsLeft: 60 }))
    await flush()

    expect(wrapper.find('[data-testid="chat-permission-card"]').attributes('data-status')).toBe('pending')
    expect(submitDecision).not.toHaveBeenCalled()
  })

  it('deny_on_timeout 开启时给“约 N 秒后自动拒绝”提示；关闭时不给', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow({ wait_until: '2999-01-02T00:12:00Z', seconds_left: 120 })] as never, total: 1 })
    const wrapper = mountPanel()
    await flush()
    expect(wrapper.find('[data-testid="chat-perm-hint"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-perm-hint"]').text()).toContain('自动拒绝')

    getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: false } as never)
    const off = mountPanel()
    await flush()
    expect(off.find('[data-testid="chat-perm-hint"]').exists()).toBe(false)
  })

  it('已决策痕迹（场景 A）：挂载拉近期终态权限，以 system 行插回消息流（上限 5）', async () => {
    const traces = [1, 2, 3, 4, 5, 6].map((n) =>
      summaryRow({
        id: `req-old-${n}`,
        status: n % 2 === 0 ? 'denied_timeout' : 'approved',
        tool_name: `Tool${n}`,
        created_at: `2026-01-02T00:0${n}:00Z`,
      }),
    )
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1, { role: 'user', text: '第一条', created_at: '2026-01-02T00:00:30Z' })]))
    listRequestsHistory.mockImplementation(async (query) => {
      if (query.status === 'done') return { items: traces as never, total: traces.length }
      return { items: [], total: 0 }
    })
    const wrapper = mountPanel()
    await flush()

    expect(listRequestsHistory).toHaveBeenCalledWith(expect.objectContaining({ status: 'done', session_id: 'sess-1', kind: 'permission', limit: 5 }))
    const rows = wrapper.findAll('[data-testid="chat-request-trace"]')
    // 上限 5：第 6 条不渲染。
    expect(rows).toHaveLength(5)
    // 超时的痕迹用超时词。
    expect(rows[1]!.text()).toContain('已自动拒绝（超时）')
    expect(rows[1]!.text()).toContain('Tool2')
    // 痕迹按 created_at 插在消息流里（消息 seq1 在 00:00:30，第一条痕迹
    // 00:01:00 在其后）。
    const stream = wrapper.find('[data-testid="chat-stream"]')
    const items = stream.findAll('[data-testid="chat-message"], [data-testid="chat-request-trace"]')
    expect(items[0]!.attributes('data-testid')).toBe('chat-message')
    expect(items[1]!.attributes('data-testid')).toBe('chat-request-trace')
  })

  it('痕迹拉取失败：静默留空，不影响消息流', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1)]))
    listRequestsHistory.mockRejectedValue(new Error('boom'))
    const wrapper = mountPanel()
    await flush()

    expect(wrapper.findAll('[data-testid="chat-request-trace"]')).toHaveLength(0)
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-load-error"]').exists()).toBe(false)
  })

  it('决策后卡片随流上滚：转入时间线按请求时刻排列，后续消息排在其后', async () => {
    // 挂载即有 pending 卡（请求发生在历史消息之后）。
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1, { role: 'user', text: '第一条', created_at: '2026-01-02T00:00:30Z' })]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()] as never, total: 1 })
    submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
    const wrapper = mountPanel()
    await flush()

    // 决策前：卡在底部卡区（时间线之外）。
    expect(wrapper.find('[data-testid="chat-permission-card"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="chat-permission-card"]')).toHaveLength(1)

    await wrapper.find('[data-testid="chat-perm-allow"]').trigger('click')
    await flush()

    // 决策后：卡转已决策态，仍在渲染（时间线内），且位于其请求时刻的
    // 位置——后续没有新消息时它在末尾，但新终稿到达后会排到它之后。
    const card = wrapper.find('[data-testid="chat-permission-card"]')
    expect(card.attributes('data-status')).toBe('approved')
    expect(card.find('[data-testid="chat-perm-decided"]').text()).toBe('已批准')

    // 新终稿（消息 seq2，时间在请求之后）到达：排在已决策卡之后。
    listSessionMessages.mockResolvedValueOnce(
      pageOf([
        messageRow(1, { role: 'user', text: '第一条', created_at: '2026-01-02T00:00:30Z' }),
        messageRow(2, { role: 'assistant', text: '写完了', created_at: '2026-01-02T00:10:05Z' }),
      ]),
    )
    dispatchEvent(agentMessageEvent('sess-1', 2, 5))
    await flush()

    const items = wrapper.findAll('[data-testid="chat-permission-card"], [data-testid="chat-message"]')
    expect(items).toHaveLength(3)
    expect(items[1]!.attributes('data-testid')).toBe('chat-permission-card')
    expect(items[2]!.attributes('data-role')).toBe('assistant')
  })

  it('痕迹与已决策卡按 id 去重：同一请求只渲染一份', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockImplementation(async (query) => {
      if (query.status === 'done') {
        return { items: [summaryRow({ id: 'req-1', status: 'approved', created_at: '2026-01-02T00:09:00Z' })] as never, total: 1 }
      }
      return { items: [], total: 0 }
    })
    const wrapper = mountPanel()
    await flush()

    // 会话内又收到同 id 的决策事件（updated）——不新增第二份。
    dispatchEvent(requestEvent(StreamEventType.RequestUpdated, 9, { status: 'approved' }))
    await flush()

    expect(wrapper.findAll('[data-testid="chat-request-trace"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="chat-permission-card"]')).toHaveLength(0)
  })

  it('pending 数量经 pendingChange 上报父层（等待审批徽标的数据源）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockResolvedValue({ items: [summaryRow()] as never, total: 1 })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: true, 'onPendingChange': (n: number) => { lastPendingReport = n } },
    }) as VueWrapper
    await flush()
    expect(lastPendingReport).toBe(1)

    dispatchEvent(requestEvent(StreamEventType.RequestUpdated, 1, { status: 'approved' }))
    await flush()
    expect(lastPendingReport).toBe(0)
  })
})
