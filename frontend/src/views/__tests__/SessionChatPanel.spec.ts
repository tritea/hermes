// 会话对话面板用例（remote-agent 票 04 起，spec 3.5/5）：消息流按 seq
// 升序渲染（user 右对齐气泡 / assistant 左对齐 / system 居中灰字）、text
// 正文走 markdown 消毒渲染、未知内容类型渲染占位卡、steering 标注、发送
// 清空输入框、agent.message 事件按 seq 增量拉、空态。端点全部 mock（POST
// /messages 与 WS 下发是票 02 的服务端范围，客户端函数照契约就位），
// schema 断言用真实解析钉住容错语义。
// 票 10 的回显/生成指示/暂停/只读用例拆在 SessionChatPanelEcho.spec.ts；
// 票 09 的审批卡与决策痕迹拆在 SessionChatPanelApproval.spec.ts（共享造数
// 在 test-utils/chatPanelHarness）。
// 票 15：详情页“对话”页签移除（spec 决策 22）——面板成为工作台独占，
// 视图层断言只剩“详情页不挂面板、不拉消息流”。
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import SessionDetailView from '@/views/SessionDetailView.vue'
import { interjectionEchoText } from '@/components/chatInterjectDelivery'
import { mountWithApp } from '@/test-utils/mount'
import {
  agentMessageEvent,
  detailRow,
  flush,
  messageRow,
  mountPanel,
  mountPanelFull,
  pageOf,
  stubScrollMetrics,
} from '@/test-utils/chatPanelHarness'
import { agentMessageSchema, messagesPageSchema, sessionSummarySchema, StreamEventType } from '@/api/schema'
import type { AgentMessage, Instruction, MessagesPage, SessionDetail, SessionSummary, StreamEvent } from '@/api/schema'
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

const RouterLinkStub = { template: '<a><slot /></a>' }

// scrollToMock 替身：jsdom 的元素滚动 API 不完整（多数环境没有
// Element.scrollTo），组件对缺失做了退化处理；这里统一装上可断言的替身，
// 既覆盖“有 scrollTo”的分支，也避免真实实现缺失时报错。
const scrollToMock = vi.fn()

// mountDetail 挂会话详情视图（票 15：详情页不承载对话的断言在视图层钉住）。
function mountDetail(): VueWrapper {
  return mountWithApp(SessionDetailView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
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

  it('运行中不再显示“将并入当前轮/正在生成”说明行（票 73 统一输入）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const running = mountPanel(true)
    await flush()
    expect(running.find('[data-testid="chat-steering"]').exists()).toBe(false)
    expect(running.find('[data-testid="chat-generating"]').exists()).toBe(false)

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

  it('messagesSessionID：消息拉取、实时事件与会话行跟跟随行走，发送仍用本机行（票 65）', async () => {
    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1, { text: '电脑上的内容' })]))
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'local-1', messagesSessionID: 'follow-1', running: false, ended: false },
    }) as VueWrapper
    await flush()
    expect(listSessionMessages).toHaveBeenCalledWith('follow-1', 0, 100)
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)

    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(2)]))
    dispatchEvent(agentMessageEvent('follow-1', 2, 1))
    await flush()
    expect(listSessionMessages).toHaveBeenLastCalledWith('follow-1', 1, 100)
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(2)

    const callsBefore = listSessionMessages.mock.calls.length
    dispatchEvent(agentMessageEvent('local-1', 9, 2))
    await flush()
    expect(listSessionMessages.mock.calls.length, '本机行 ID 的事件不再触发拉取').toBe(callsBefore)

    // 发送与回显仍落本机行（审批卡同理不随消息区换行）。
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('补一句')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sendSessionMessage).toHaveBeenCalledWith('local-1', '补一句')
  })

  it('messagesSessionID 切换：清空旧消息并从新会话重拉（票 65 点“看进展”后）', async () => {
    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1, { text: '本机记录' })]))
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'local-1', messagesSessionID: 'local-1', running: false, ended: false },
    }) as VueWrapper
    await flush()
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)

    listSessionMessages.mockResolvedValueOnce(pageOf([messageRow(1, { text: '跟随行内容' })]))
    await wrapper.setProps({ messagesSessionID: 'follow-1' })
    await flush()

    expect(listSessionMessages).toHaveBeenLastCalledWith('follow-1', 0, 100)
    const rows = wrapper.findAll('[data-testid="chat-message"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.text()).toContain('跟随行内容')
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

  it('会话已结束：输入框与发送按钮禁用（票 73 不再渲染“会话已结束”说明行）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel(false, true)
    await flush()

    expect(wrapper.find('[data-testid="chat-ended"]').exists()).toBe(false)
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

  it('fullHeight 加载中：容器恒存在（骨架屏，票 55 不再转圈），输入区不悬浮', async () => {
    listSessionMessages.mockReturnValue(new Promise<never>(() => {}))
    const wrapper = mountPanelFull()

    expect(wrapper.find('[data-testid="chat-loading"]').exists()).toBe(true)
    expect(wrapper.find('.van-loading').exists()).toBe(false)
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

  it('样式契约（票 55）：助手回复无底色块（页面底色上的普通文本）、用户浅色气泡配深色字且状态在气泡外；markdown 块级元素全宽', () => {
    // 票 55（spec 决策 65）：行/气泡版式迁到 ChatTimelineRow，契约跟着挪
    // 读源位置；MarkdownBody 的块级全宽规则不变。
    const rowSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'components', 'ChatTimelineRow.vue'),
      'utf8',
    )
    // 助手回复：不加底色块（transparent）、放宽行高。
    const assistantBlock = rowSrc.match(/\.session-chat__bubble--assistant\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(assistantBlock).toContain('background: transparent')
    expect(assistantBlock).toContain('line-height: 1.75')
    // 用户消息：浅色气泡（--bubble-user-bg）配深色字（--ink-1）。
    expect(rowSrc).toContain('background: var(--bubble-user-bg)')
    expect(rowSrc).toContain('color: var(--ink-1)')
    // 送达状态在气泡外：echo 的状态小字不是气泡子元素（模板层级断言在
    // 上面的行为用例，这里钉样式来源）。
    expect(rowSrc).toMatch(/bubble--echo[\s\S]*?__echo-text/)

    const markdownSrc = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'components', 'MarkdownBody.vue'),
      'utf8',
    )
    // ol/ul/pre/blockquote/table 全宽渲染：列表不再把正文收成窄列。
    expect(markdownSrc).toMatch(/:deep\(ol\),\s*:deep\(ul\),\s*:deep\(pre\),\s*:deep\(blockquote\),\s*:deep\(table\)\s*\{\s*width: 100%;/)
  })

  // 票 55（spec 决策 65）：送达状态移到气泡外下方。
  it('回显的送达状态在气泡外：状态小字不是气泡的子元素', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('状态在气泡外')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.exists()).toBe(true)
    const status = echo.find('[data-testid="chat-echo-status"]')
    expect(status.exists()).toBe(true)
    expect(echo.find('.session-chat__bubble').find('[data-testid="chat-echo-status"]').exists()).toBe(false)
    expect(echo.find('.session-chat__bubble').text()).not.toContain('发送中')
  })
})

// —— 票 67：插话气泡进时间线（落位）、回显去重、挂起横幅槽 ——

describe('SessionChatPanel 的插话（票 67）', () => {
  // interjectRow 造一条本机行指令（时间线气泡的数据来源）。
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

  it('插话按 created_at 落在两条消息之间；排队中的（晚于全部消息）在最末', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { created_at: '2026-01-02T00:01:00Z', text: '第一条' }),
        messageRow(2, { created_at: '2026-01-02T00:09:00Z', text: '第二条' }),
      ]),
    )
    const wrapper = mountWithApp(SessionChatPanel, {
      props: {
        sessionID: 'sess-1',
        running: false,
        ended: false,
        interjections: [
          { id: 'ins-1', text: '记得跑一遍测试', status: 'queued', deliveredVia: '', createdAt: '2026-01-02T00:05:00Z', deliverableAt: null },
        ],
      },
    }) as VueWrapper
    await flush()

    // 消息流的行序：第一条消息 → 插话气泡 → 第二条消息。
    const col = wrapper.find('.session-chat__col')
    const order = [...col.element.children].map((node) => node.getAttribute('data-testid'))
    expect(order.filter((id) => id === 'chat-message' || id === 'chat-interject')).toEqual([
      'chat-message',
      'chat-interject',
      'chat-message',
    ])
    expect(wrapper.find('[data-testid="chat-interject"]').text()).toContain('记得跑一遍测试')
    expect(wrapper.find('[data-testid="chat-interject-status"]').text()).toBe('留给电脑上的对话，一轮结束时送达')
  })

  it('去重：user 行恰为 固定说明+换行+已送达插话正文 且相差 2 分钟内 → 只渲染气泡，不再渲染消息行', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([
        messageRow(1, { created_at: '2026-01-02T00:06:00Z', text: interjectionEchoText('记得跑一遍测试') }),
        messageRow(2, { created_at: '2026-01-02T00:07:00Z', text: '另一条消息' }),
      ]),
    )
    const wrapper = mountWithApp(SessionChatPanel, {
      props: {
        sessionID: 'sess-1',
        running: false,
        ended: false,
        interjections: [
          {
            id: 'ins-1',
            text: '记得跑一遍测试',
            status: 'delivered',
            deliveredVia: 'turn_end',
            createdAt: '2026-01-02T00:05:00Z',
            deliverableAt: '2026-01-02T00:05:30Z',
          },
        ],
      },
    }) as VueWrapper
    await flush()

    // 回显重复被滤掉：消息只剩一条，插话气泡还在（状态行换成已送达）。
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="chat-message"]')[0]!.text()).toContain('另一条消息')
    expect(wrapper.find('[data-testid="chat-interject-status"]').text()).toBe('已送达：电脑上的对话接着做了')
  })

  it('误吞保护：user 行正文与插话相同但没有固定说明 → 照常显示为消息', async () => {
    listSessionMessages.mockResolvedValue(
      pageOf([messageRow(1, { created_at: '2026-01-02T00:06:00Z', text: '继续' })]),
    )
    const wrapper = mountWithApp(SessionChatPanel, {
      props: {
        sessionID: 'sess-1',
        running: false,
        ended: false,
        interjections: [
          {
            id: 'ins-short',
            text: '继续',
            status: 'delivered',
            deliveredVia: 'turn_end',
            createdAt: '2026-01-02T00:05:00Z',
            deliverableAt: '2026-01-02T00:05:30Z',
          },
        ],
      },
    }) as VueWrapper
    await flush()

    // 气泡与消息行都在：随手输入的同文短句不是回显，不能藏。
    expect(wrapper.find('[data-testid="chat-interject"]').exists()).toBe(true)
    const rows = wrapper.findAll('[data-testid="chat-message"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.text()).toContain('继续')
  })

  it('消息区顶部不插横幅/状态条；消息列表第一个子元素仍是第一条消息（票 73）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([messageRow(1, { text: '第一条' }), messageRow(2, { text: '第二条' })]))
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'sess-1', running: false, ended: false },
      slots: { banner: '<div data-testid="hold-banner-slot">电脑上的对话在等你回话</div>' },
    }) as VueWrapper
    await flush()

    // 面板不再渲染顶部横幅槽；消息流是消息区第一个子元素。
    expect(wrapper.find('[data-testid="hold-banner-slot"]').exists()).toBe(false)
    const body = wrapper.find('[data-testid="chat-body"]')
    expect(body.element.firstElementChild?.getAttribute('data-testid')).toBe('chat-stream')
    const col = wrapper.find('.session-chat__col')
    expect(col.element.firstElementChild?.getAttribute('data-testid')).toBe('chat-message')
    expect(wrapper.findAll('[data-testid="chat-message"]')).toHaveLength(2)
  })

  it('输入区容器最后一个子元素是输入框，后面没有动作区/提示行（票 73）', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const wrapper = mountPanel()
    await flush()

    const composer = wrapper.find('.session-chat__composer')
    const children = [...composer.element.children]
    expect(children.length).toBeGreaterThan(0)
    expect(children[children.length - 1]!.classList.contains('chat-composer')).toBe(true)
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
  })
})

