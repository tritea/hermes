// 会话详情“对话”页签用例（remote-agent 票 04，spec 3.5/5）：消息流按 seq
// 升序渲染（user 右对齐气泡 / assistant 左对齐 / system 居中灰字）、text
// 正文走 markdown 消毒渲染、未知内容类型渲染占位卡、steering 标注、发送
// 清空输入框（不本地插值）、agent.message 事件按 seq 增量拉、非远程会话
// 不出现页签、空态。端点全部 mock（POST /messages 与 WS 下发是票 02 的
// 服务端范围，客户端函数照契约就位），schema 断言用真实解析钉住容错语义。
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
// 加上票 04 的两个新函数）：对话面板只用到 listSessionMessages /
// sendSessionMessage，视图级用例的收件箱/时间线/store 各取所需。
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

// mountDetail 挂会话详情视图（对话页签的显隐与页签序在视图层钉住）。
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

function chatTab(wrapper: VueWrapper): DOMWrapper<Element> {
  return wrapper.find('[data-testid="session-chat-tab"]')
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
  listNotices.mockReset()
  pushMock.mockReset()
  // 视图级用例的挂载会拉详情、加载全局 stores：默认全给空，关心的用例
  // 再各自覆盖。
  getClaudeSession.mockResolvedValue(detailRow())
  getSettings.mockResolvedValue({ instruction_templates: [] } as never)
  listInstructions.mockResolvedValue([])
  listSessionEvents.mockResolvedValue([])
  listRequests.mockResolvedValue([])
  listNotices.mockResolvedValue([])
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

  it('发送：调 POST 契约端点、清空输入框、不本地插值', async () => {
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
    // 新消息经事件回流：发送后消息流仍为空（不插值），空态还在。
    expect(wrapper.find('[data-testid="chat-empty"]').exists()).toBe(true)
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

describe('SessionDetailView 的对话页签（票 04）', () => {
  it('远程会话页签序：收件箱/对话/指令队列/时间线，打开页签才拉消息', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ source: 'agent' }))
    const wrapper = mountDetail()
    await flush()

    expect(wrapper.findAll('.van-tab').map((tab) => tab.text())).toEqual(['收件箱', '对话', '指令队列', '时间线'])
    // 契约“打开页签拉”：停在收件箱时不为对话流打接口。
    expect(listSessionMessages).not.toHaveBeenCalled()

    listSessionMessages.mockResolvedValue(pageOf([messageRow(1)]))
    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()

    expect(listSessionMessages).toHaveBeenCalledWith('sess-1', 0, 100)
    expect(chatTab(wrapper).exists()).toBe(true)
    expect(chatTab(wrapper).findAll('[data-testid="chat-message"]')).toHaveLength(1)
  })

  it('非远程会话（hook 来源）隐藏对话页签', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ source: 'hook' }))
    const wrapper = mountDetail()
    await flush()

    expect(wrapper.findAll('.van-tab').map((tab) => tab.text())).toEqual(['收件箱', '指令队列', '时间线'])
    expect(listSessionMessages).not.toHaveBeenCalled()
  })

  it('会话已结束：视图把 ended 传给对话面板并禁用输入', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ source: 'agent', state: 'ended' }))
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountDetail()
    await flush()

    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()

    expect(chatTab(wrapper).find('[data-testid="chat-ended"]').text()).toBe('会话已结束')
    expect(chatTab(wrapper).find('[data-testid="chat-send"]').attributes('disabled')).toBeDefined()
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

  it('样式契约：assistant 气泡 min-width 地板 + 底色可辨；markdown 块级元素全宽', () => {
    const panelSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'components', 'SessionChatPanel.vue'),
      'utf8',
    )
    // 地板取“面板宽 30% 与 220px 的较小者”（评审建议），挂在 assistant
    // 修饰类上；user 气泡保持 min-width: 0。
    const assistantBlock = panelSrc.match(/&__bubble--assistant\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(assistantBlock).toContain('min-width: min(220px, 30%)')
    // 底色从 --surface-2（与面板底色几乎不可辨）换成 --surface 白底，
    // 加描边让边界可辨。
    expect(assistantBlock).toContain('background: var(--surface)')
    expect(assistantBlock).toContain('border: 1px solid var(--border)')

    const markdownSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'components', 'MarkdownBody.vue'),
      'utf8',
    )
    // ol/ul/pre/blockquote/table 全宽渲染：列表不再把气泡收成窄列。
    expect(markdownSrc).toMatch(/:deep\(ol\),\s*:deep\(ul\),\s*:deep\(pre\),\s*:deep\(blockquote\),\s*:deep\(table\)\s*\{\s*width: 100%;/)
  })
})
