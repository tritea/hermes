// lastPendingReport 是票 09 用例的 pendingChange 上报接收器（beforeEach 复位）。
let lastPendingReport = -1

// 会话对话面板的审批卡与决策痕迹用例（remote-agent 票 09/28/39；票 55 起
// 从 SessionChatPanel.spec 拆出——覆盖不变，共享造数在 test-utils/chatPanelHarness）。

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
  requestEvent,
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
  lastPendingReport = -1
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
    // 上限 5：按创建时间全局倒序取最新 5 条（Tool6..Tool2），Tool1 被截掉；
    // 时间线再按创建时间正序渲染。
    expect(rows).toHaveLength(5)
    expect(rows[0]!.text()).toContain('Tool2')
    expect(rows[0]!.text()).toContain('已自动拒绝（超时）')
    expect(rows[4]!.text()).toContain('Tool6')
    expect(wrapper.text()).not.toContain('Tool1')
    // 痕迹按 created_at 插在消息流里（消息 seq1 在 00:00:30，最早的选中
    // 痕迹 00:02:00 在其后）。
    const stream = wrapper.find('[data-testid="chat-stream"]')
    const items = stream.findAll('[data-testid="chat-message"], [data-testid="chat-request-trace"]')
    expect(items[0]!.attributes('data-testid')).toBe('chat-message')
    expect(items[1]!.attributes('data-testid')).toBe('chat-request-trace')
  })

  it('审批痕迹跨成员行：先合并去重再按创建时间全局倒序取最新 5 条', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const webTraces = [1, 2, 3].map((n) =>
      summaryRow({ id: `web-old-${n}`, status: 'approved', tool_name: `WebOld${n}`, created_at: `2026-01-02T00:0${n}:00Z` }),
    )
    const localTraces = [4, 5, 6].map((n) =>
      summaryRow({ id: `local-new-${n}`, status: 'approved', tool_name: `LocalNew${n}`, created_at: `2026-01-02T00:0${n}:00Z` }),
    )
    listRequestsHistory.mockImplementation(async (query) => {
      if (query.status !== 'done') return { items: [], total: 0 }
      if (query.session_id === 'web-row') return { items: webTraces as never, total: 3 }
      if (query.session_id === 'local-row') return { items: localTraces as never, total: 3 }
      return { items: [], total: 0 }
    })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'web-row', permSessionIDs: ['web-row', 'local-row'], running: false },
    }) as VueWrapper
    await flush()

    const rows = wrapper.findAll('[data-testid="chat-request-trace"]')
    expect(rows).toHaveLength(5)
    // 较早行的旧痕迹被截掉，另一行的新记录保留（全局最新 5 条）。
    expect(wrapper.text()).not.toContain('WebOld1')
    expect(wrapper.text()).toContain('LocalNew6')
    expect(wrapper.text()).toContain('WebOld3')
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

  // 票 68：电脑上跑时审批落在本机行，网页跑时落在网页行；页面按成员行
  // 集合取卡与收事件，同一请求跨行返回只渲染一份（两行都返回同一个请求
  // ID 才算验证了去重）。
  it('审批卡在本机行、页面在网页行：成员行集合取卡、事件匹配与按请求 ID 去重', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    const shared = summaryRow({
      id: 'req-shared',
      session: { id: 'local-row', project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
    })
    listRequestsHistory.mockImplementation(async (query) => {
      if (query.status !== 'pending') return { items: [], total: 0 }
      if (query.session_id === 'web-row' || query.session_id === 'local-row') {
        return { items: [shared] as never, total: 1 }
      }
      return { items: [], total: 0 }
    })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'web-row', permSessionIDs: ['web-row', 'local-row'], running: false },
    }) as VueWrapper
    await flush()

    expect(listRequestsHistory).toHaveBeenCalledWith(expect.objectContaining({ status: 'pending', session_id: 'web-row' }))
    expect(listRequestsHistory).toHaveBeenCalledWith(expect.objectContaining({ status: 'pending', session_id: 'local-row' }))
    expect(wrapper.findAll('[data-testid="chat-permission-card"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="chat-permission-card"]').attributes('data-status')).toBe('pending')
    expect(getRequestDetail).toHaveBeenCalledTimes(1)

    // 事件载荷里的 session.id 是本机行 ID：仍算本对话，卡出现。
    dispatchEvent(requestEvent(StreamEventType.RequestCreated, 3, { requestID: 'req-local-2', sessionID: 'local-row' }))
    await flush()
    expect(wrapper.findAll('[data-testid="chat-permission-card"]')).toHaveLength(2)

    // 其它会话的请求事件仍被忽略。
    dispatchEvent(requestEvent(StreamEventType.RequestCreated, 4, { requestID: 'req-other', sessionID: 'other-sess' }))
    await flush()
    expect(wrapper.findAll('[data-testid="chat-permission-card"]')).toHaveLength(2)
  })

  it('初始 pending 卡跨成员行：先合并去重再按等待截止时间全局排序', async () => {
    listSessionMessages.mockResolvedValue(pageOf([]))
    listRequestsHistory.mockImplementation(async (query) => {
      if (query.status !== 'pending') return { items: [], total: 0 }
      if (query.session_id === 'web-row') {
        return {
          items: [summaryRow({
            id: 'req-late', tool_name: 'LateTool', summary: 'late', wait_until: '2026-01-02T00:20:00Z',
            session: { id: 'web-row', project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
          })] as never,
          total: 1,
        }
      }
      if (query.session_id === 'local-row') {
        return {
          items: [summaryRow({
            id: 'req-soon', tool_name: 'SoonTool', summary: 'soon', wait_until: '2026-01-02T00:12:00Z',
            session: { id: 'local-row', project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
          })] as never,
          total: 1,
        }
      }
      return { items: [], total: 0 }
    })
    const wrapper = mountWithApp(SessionChatPanel, {
      props: { sessionID: 'web-row', permSessionIDs: ['web-row', 'local-row'], running: false },
    }) as VueWrapper
    await flush()

    const cards = wrapper.findAll('[data-testid="chat-permission-card"]')
    expect(cards).toHaveLength(2)
    expect(cards[0]!.find('[data-testid="chat-perm-tool"]').text()).toBe('SoonTool')
    expect(cards[1]!.find('[data-testid="chat-perm-tool"]').text()).toBe('LateTool')
  })
})
