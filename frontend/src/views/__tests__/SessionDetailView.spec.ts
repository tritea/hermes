// 会话详情用例（票 14：详情摘要、事件时间线；票 05：收件箱页签设为默认；
// 票 15：对话页签移除，头部给“打开对话”跳工作台）：页签变为 收件箱
// （默认）/指令队列/时间线；收件箱 tab 的数据来自全局 requests、notices
// store 按会话 ID 过滤（不新拉接口），随长轮询实时更新；时间线 tab 仍只
// 含元数据（事件名、处理结果、HTTP 状态、延迟）。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionDetailView from '@/views/SessionDetailView.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { NoticeItem, NoticeSession, RequestSummary, SessionDetail, SessionEvent, StreamEvent, UserSettings } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { dispatchEvent } from '@/realtime/wiring'
import { ApiError } from '@/api/client'
import { useRealtimeStore } from '@/stores/realtime'
import { conversationSchema } from '@/api/conversationSchema'

// 工厂里列出测试树会碰到的全部端点：收件箱组件（RequestCard /
// StopPendingCard / NoticeRow）与 requests、notices store 各取所需，
// 票 05 实现落地后缺一个都会在导入期报“没有这个导出”。
vi.mock('@/api/endpoints', () => ({
  getClaudeSession: vi.fn(),
  getSettings: vi.fn(),
  listInstructions: vi.fn(),
  cancelInstruction: vi.fn(),
  listAgentProxies: vi.fn(),
  listSessionEvents: vi.fn(),
  listRequests: vi.fn(),
  submitDecision: vi.fn(),
  listNotices: vi.fn(),
  markNoticeRead: vi.fn(),
  endNoticeHold: vi.fn(),
}))

const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const getSettings = vi.mocked(endpoints.getSettings)
const listInstructions = vi.mocked(endpoints.listInstructions)
const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const listSessionEvents = vi.mocked(endpoints.listSessionEvents)
const listRequests = vi.mocked(endpoints.listRequests)
const listNotices = vi.mocked(endpoints.listNotices)
const markNoticeRead = vi.mocked(endpoints.markNoticeRead)

// 留话走共用发话函数（票 70）：桩住 sendInterjection，断言行 ID/助手/正文，
// 也用来钉住禁用态不发出请求。
const sendInterjectionMock = vi.hoisted(() => vi.fn())
vi.mock('@/api/agentInterject', () => ({ interject: vi.fn() }))
vi.mock('@/components/interjectSend', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/interjectSend')>()
  return { ...actual, sendInterjection: sendInterjectionMock }
})

const { pushMock, replaceMock, routeQuery } = vi.hoisted(() => ({
  pushMock: vi.fn(),
  // replaceMock：票 08 起 ?tab=chat 深链重定向到对话工作台走 replace。
  replaceMock: vi.fn(),
  // routeQuery 用可换的壳：详情页按查询参数落页签（票 05 的 ?tab=chat），
  // 用例里先改 query 再挂载。
  routeQuery: { value: {} as Record<string, unknown> },
}))

// vue-router 的 useRoute/useRouter：详情页从路由取会话 ID；返回、请求卡
// 与提醒行的跳转都走 push（票 05 的点击跳转断言要拿到同一个 mock）。
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: 'sess-1' }, query: routeQuery.value }),
  useRouter: () => ({ push: pushMock, replace: replaceMock }),
}))

function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'sess-1',
    state: 'running',
    project_name: 'hermes',
    cwd: '/x/hermes',
    token_name: '工作机',
    // 短标识三元组（票 02）：display_name 后端恒带，其余缺省按空值。
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    queued_instructions: 2,
    last_event_at: '2026-01-02T00:00:00Z',
    created_at: '2026-01-01T00:00:00Z',
    first_seen_at: '2026-01-01T00:00:00Z',
    ended_at: null,
    interject: {
      enabled: true,
      local_session_id: 'sess-1',
      state: 'running',
      hold_until: null,
      hold_notice_id: null,
    },
    ...overrides,
  }
}

function eventRow(overrides: Partial<SessionEvent> = {}): SessionEvent {
  return {
    id: 'ev-1',
    event: 'PermissionRequest',
    outcome: 'held',
    http_status: 200,
    latency_ms: 320,
    request_id: 'req-9',
    created_at: '2026-01-02T00:00:00Z',
    ...overrides,
  }
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function settingsRow(overrides: Partial<UserSettings> = {}): UserSettings {
  return {
    notify_email: false,
    notify_push: false,
    notify_hourly_cap: 30,
    grace_seconds: 15,
    wait_seconds: 300,
    followup_seconds: 60,
    deny_on_timeout: false,
    deny_message: '',
    instruction_ttl_hours: 72,
    locale: 'zh-CN',
    quiet_start: '',
    quiet_end: '',
    quiet_tz: 'Asia/Shanghai',
    muted_token_ids: [],
    near_timeout_reminder: true,
    reject_templates: [],
    instruction_templates: [],
    turn_notice_idle_minutes: 10,
    ...overrides,
  }
}

// —— 票 05 的 fixture（与 InboxView.spec 同构）：收件箱 tab 的数据经全局
// requests、notices store 灌入（mock 端点，视图挂载时触发 store 加载），
// 本会话 ID 固定为路由参数 sess-1，其它会话用 other-sess。 ——

// sessionBlock 造请求摘要里的 session 块；缺省是“无标题主会话”。
function sessionBlock(id: string, overrides: Partial<RequestSummary['session']> = {}): RequestSummary['session'] {
  return {
    id,
    project_name: 'hermes',
    cwd: `/home/${id}`,
    state: 'waiting',
    title: '',
    short_key: '',
    sub_agent: false,
    ...overrides,
  }
}

// requestRow 造一条待处理请求（requests store 的条目形态，参照 requests.spec.ts）。
function requestRow(id: string, sessionId: string, createdAt: string, overrides: Partial<RequestSummary> = {}): RequestSummary {
  return {
    id,
    kind: 'permission',
    status: 'pending',
    tool_name: 'Bash',
    summary: `摘要-${id}`,
    created_at: createdAt,
    session: sessionBlock(sessionId),
    token: { id: 't1', name: '工作笔记本' },
    wait_until: null,
    seconds_left: 120,
    ...overrides,
  }
}

// noticeSession 造提醒携带的会话摘要块（票 03）。
function noticeSession(id: string, overrides: Partial<NoticeSession> = {}): NoticeSession {
  return {
    id,
    display_name: '重构收件箱',
    short_key: 'c3d4',
    sub_agent: false,
    exists: true,
    ...overrides,
  }
}

// noticeRow 造一条提醒（notices store 的 REST 行形态）：默认未读、
// turn_finished、属于本会话。
function noticeRow(id: string, sessionId: string, overrides: Partial<NoticeItem> = {}): NoticeItem {
  return {
    id,
    kind: 'turn_finished',
    title: 'hermes',
    body: '第一轮的输出',
    read_at: null,
    created_at: '2026-01-01T00:00:00Z',
    session_id: sessionId,
    hold_ended_at: null,
    ...overrides,
  }
}

// holdNotice 造一条值守等待中的提醒（刚创建、等待未结束），用于收件箱
// tab 的“值守等待”卡片；overrides 里给 hold_ended_at 或旧 created_at
// 即可造出“等待已结束/已过窗口”的反例。
function holdNotice(id: string, sessionId: string, overrides: Partial<NoticeItem> = {}): NoticeItem {
  return { ...noticeRow(id, sessionId, { kind: 'turn_finished' }), created_at: new Date().toISOString(), ...overrides }
}

// requestCreatedEvent 造一条长轮询会派发的 request.created 实时事件
// （session.id 与事件载荷同形，票 05 用它验证收件箱随事件实时更新）。
function requestCreatedEvent(id: string, sessionId: string, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.RequestCreated,
    ref_id: id,
    payload: requestRow(id, sessionId, '2026-01-02T00:10:00Z'),
    created_at: '2026-01-02T00:10:00Z',
  }
}

const RouterLinkStub = { template: '<a><slot /></a>' }

function mountDetail(): VueWrapper {
  return mountWithApp(SessionDetailView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
}

// inboxTab 取收件箱页签的容器（票 05 的 DOM 契约：testid 挂在收件箱
// tab 的面板容器上），卡片断言都 scope 在它之内。
function inboxTab(wrapper: VueWrapper): DOMWrapper<Element> {
  return wrapper.find('[data-testid="session-inbox-tab"]')
}

beforeEach(() => {
  setActivePinia(createPinia())
  getClaudeSession.mockReset()
  getSettings.mockReset()
  listInstructions.mockReset()
  listSessionEvents.mockReset()
  listRequests.mockReset()
  listNotices.mockReset()
  listAgentProxies.mockReset()
  sendInterjectionMock.mockReset()
  sendInterjectionMock.mockResolvedValue({})
  markNoticeRead.mockReset()
  pushMock.mockReset()
  replaceMock.mockReset()
  routeQuery.value = {}
  getClaudeSession.mockResolvedValue(detailRow())
  getSettings.mockResolvedValue(settingsRow())
  listInstructions.mockResolvedValue([])
  listAgentProxies.mockResolvedValue([
    { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x'], running_sessions: 0 },
  ])
  // 票 05 后挂载会加载全局 stores、实时事件会触发时间线重拉：默认给空
  // 列表，让不关心它们的用例不被 undefined 炸掉。
  listSessionEvents.mockResolvedValue([])
  listRequests.mockResolvedValue([])
  listNotices.mockResolvedValue([])
  markNoticeRead.mockResolvedValue(undefined)
})

describe('SessionDetailView', () => {
  it('渲染会话摘要：状态、来源 Token 与排队指令数', async () => {
    const wrapper = mountDetail()
    await flush()

    expect(wrapper.find('[data-testid="session-state"]').text()).toContain('正在工作')
    expect(wrapper.text()).toContain('工作机')
    expect(wrapper.find('[data-testid="session-queued"]').text()).toContain('2')
  })

  it('带 ?tab=chat 进入：重定向到对话工作台（票 08；票 15 起对所有来源生效）', async () => {
    routeQuery.value = { tab: 'chat' }
    getClaudeSession.mockResolvedValue(detailRow({ source: 'agent' }))
    mountDetail()
    await flush(8)

    // 对话入口统一落对话工作台（/chat/:id，独立视图 + 左侧列表可切换），
    // replace 掉带参中间态，返回键不会落回 detail?tab=chat 再弹一次。
    expect(replaceMock).toHaveBeenCalledWith('/chat/sess-1')
  })

  it('带 ?tab=chat 进入 hook 会话：同样重定向到工作台（票 15）', async () => {
    routeQuery.value = { tab: 'chat' }
    getClaudeSession.mockResolvedValue(detailRow({ source: 'hook' }))
    mountDetail()
    await flush(8)

    expect(replaceMock).toHaveBeenCalledWith('/chat/sess-1')
  })

  it('票 68：?tab=chat 与“打开对话”落到 conversation.id（规范行 ID），缺省回退行 ID', async () => {
    routeQuery.value = { tab: 'chat' }
    getClaudeSession.mockResolvedValue(detailRow({
      conversation: conversationSchema.parse({
        id: 'web-canon',
        agent_id: 'ag-1',
        web_session_id: 'web-canon',
        local_session_id: 'sess-1',
        row_ids: ['web-canon', 'sess-1'],
        driver: { state: 'none', agent_online: true, updated_at: '2026-01-02T00:00:00Z' },
      }),
    }))
    mountDetail()
    await flush(8)
    expect(replaceMock).toHaveBeenLastCalledWith('/chat/web-canon')

    routeQuery.value = {}
    replaceMock.mockClear()
    pushMock.mockClear()
    const wrapper = mountDetail()
    await flush()
    await wrapper.find('[data-testid="session-open-chat"]').trigger('click')
    expect(pushMock).toHaveBeenLastCalledWith('/chat/web-canon')
  })

  it('时间线 tab 只渲染元数据，不含载荷内容', async () => {
    listSessionEvents.mockResolvedValue([eventRow()])
    const wrapper = mountDetail()
    await flush()

    // 时间线随 tab 首次进入拉取（票 05 后时间线是第三个页签）。
    const tabs = wrapper.findAll('.van-tab')
    await tabs.at(2)!.trigger('click')
    await flush(6)

    expect(listSessionEvents).toHaveBeenCalledWith('sess-1', 1, 20)
    const list = wrapper.find('[data-testid="timeline-list"]')
    expect(list.exists()).toBe(true)
    expect(list.text()).toContain('PermissionRequest')
    expect(list.text()).toContain('等待远程决策')
    expect(list.text()).toContain('req-9')
    // 时间线的任何形态里都没有 payload/正文。
    expect(list.text()).not.toContain('tool_input')
    expect(list.text()).not.toContain('content')
  })

  it('会话相关的实时事件到达时重拉时间线', async () => {
    listSessionEvents.mockResolvedValue([eventRow()])
    const wrapper = mountDetail()
    await flush()

    await wrapper.findAll('.van-tab').at(2)!.trigger('click')
    await flush(6)
    expect(listSessionEvents).toHaveBeenCalledTimes(1)

    useRealtimeStore().apply({
      seq: 1,
      type: 'notice.created',
      ref_id: 'n-1',
      payload: { session_id: 'sess-1' },
      created_at: '2026-01-02T00:00:00Z',
    })
    await flush(6)
    expect(listSessionEvents).toHaveBeenCalledTimes(2)
  })

  it('没有事件时空态', async () => {
    listSessionEvents.mockResolvedValue([])
    const wrapper = mountDetail()
    await flush()

    await wrapper.findAll('.van-tab').at(2)!.trigger('click')
    await flush(6)

    expect(wrapper.find('[data-testid="timeline-empty"]').exists()).toBe(true)
  })

  it('会话 404 时空态', async () => {
    getClaudeSession.mockRejectedValue(new ApiError(404, 'not_found', '会话不存在，或不属于当前用户'))
    const wrapper = mountDetail()
    await flush(8)

    expect(wrapper.text()).toContain('会话不存在')
  })

  it('点指令模板填入输入框，仍可继续编辑（票 P2-04）', async () => {
    getSettings.mockResolvedValue(settingsRow({ instruction_templates: ['把测试跑一遍'] }))
    const wrapper = mountDetail()
    await flush(6)

    // 票 05 后指令队列不再是默认页签：先切进去再断言。
    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()

    const chip = wrapper.find('[data-testid="instruction-template"]')
    expect(chip.text()).toBe('把测试跑一遍')
    await chip.trigger('click')

    const textarea = wrapper.find('[data-testid="instruction-body"] textarea')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('把测试跑一遍')
    await textarea.setValue('把测试跑一遍并修复失败')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('把测试跑一遍并修复失败')
  })

  it('指令队列：可留话时出表单，没有送达时机复选框（票 70）', async () => {
    const wrapper = mountDetail()
    await flush(6)

    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()

    expect(wrapper.find('[data-testid="instruction-body"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="deliver-prompt"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="deliver-stop"]').exists()).toBe(false)
  })

  it('指令队列：代理行不可留话时不出表单，出一行去对话页的说明（票 70）', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ source: 'agent', interject: null }))
    const wrapper = mountDetail()
    await flush(6)

    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()

    expect(wrapper.find('[data-testid="instruction-body"]').exists()).toBe(false)
    const note = wrapper.find('[data-testid="instruction-remote-row"]')
    expect(note.exists()).toBe(true)
    expect(note.text()).toBe('这条对话由网页这边在跑，去对话页直接发消息即可')
  })

  it('指令队列发送：走共用留话（本机行 ID + 选中的助手），列表按本机行重拉，不重复请求详情', async () => {
    getClaudeSession.mockResolvedValue(
      detailRow({
        interject: {
          enabled: true,
          local_session_id: 'row-local-9',
          state: 'running',
          hold_until: null,
          hold_notice_id: null,
        },
      }),
    )
    const wrapper = mountDetail()
    await flush(6)
    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()
    expect(listInstructions).toHaveBeenCalledWith('row-local-9')

    sendInterjectionMock.mockClear()
    listInstructions.mockClear()
    await wrapper.find('[data-testid="instruction-body"] textarea').setValue('  把测试跑完  ')
    await wrapper.find('form').trigger('submit')
    await flush(6)

    expect(sendInterjectionMock).toHaveBeenCalledWith({
      localSessionID: 'row-local-9',
      agentID: 'ag-1',
      proxies: [expect.objectContaining({ agent_id: 'ag-1' })],
      text: '把测试跑完',
    })
    expect(listInstructions).toHaveBeenCalledWith('row-local-9')
    expect(listInstructions).not.toHaveBeenCalledWith('sess-1')
    expect(getClaudeSession).toHaveBeenCalledTimes(1)
    expect((wrapper.find('[data-testid="instruction-body"] textarea').element as HTMLTextAreaElement).value).toBe('')
  })

  it('指令队列：离线时按钮禁用、说明为离线文案；提交给出同一条提示、不发请求', async () => {
    listAgentProxies.mockResolvedValue([
      { agent_id: 'ag-1', name: '工作机', online: false, folders: ['/x'], running_sessions: 0 },
    ])
    const wrapper = mountDetail()
    await flush(6)
    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()

    const note = wrapper.find('[data-testid="instruction-note"]')
    expect(note.exists()).toBe(true)
    expect(note.text()).toBe('电脑上的远程助手不在线，恢复后才能留话')
    await wrapper.find('[data-testid="instruction-body"] textarea').setValue('一句话')
    expect(wrapper.find('[data-testid="instruction-send"]').attributes('disabled')).toBeDefined()

    await wrapper.find('form').trigger('submit')
    await flush(6)
    expect(sendInterjectionMock).not.toHaveBeenCalled()
    expect(document.querySelector('.van-toast')?.textContent).toContain('电脑上的远程助手不在线，恢复后才能留话')
  })

  it('本机行没装 hook / 跟随行没有 hook 行：不出表单，说明为 noHook 而不是“网页这边在跑”', async () => {
    const disabledGate = {
      enabled: false,
      local_session_id: null,
      state: null,
      hold_until: null,
      hold_notice_id: null,
    }
    for (const detail of [
      detailRow({ source: 'hook', interject: disabledGate }),
      detailRow({ source: 'agent', view_only: true, interject: disabledGate }),
    ]) {
      getClaudeSession.mockResolvedValue(detail)
      const wrapper = mountDetail()
      await flush(6)
      await wrapper.findAll('.van-tab').at(1)!.trigger('click')
      await flush()

      expect(wrapper.find('[data-testid="instruction-body"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="instruction-remote-row"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="instruction-note"]').text()).toBe(
        '这台电脑还没装 Hermes 的 hook，留的话送不到电脑上的对话；装好以后这里会有输入框',
      )
      wrapper.unmount()
    }
  })

  it('助手列表没拿到：说明为加载失败，提交时重拉一次后能发出去', async () => {
    listAgentProxies
      .mockRejectedValueOnce(new Error('down'))
      .mockResolvedValue([{ agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x'], running_sessions: 0 }])
    const wrapper = mountDetail()
    await flush(6)
    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()

    expect(wrapper.find('[data-testid="instruction-note"]').text()).toBe('还没拿到这条对话的最新情况，请稍后再试')
    await wrapper.find('[data-testid="instruction-body"] textarea').setValue('一句话')
    await wrapper.find('form').trigger('submit')
    await flush(6)

    expect(listAgentProxies).toHaveBeenCalledTimes(2)
    expect(getClaudeSession).toHaveBeenCalledTimes(1)
    expect(sendInterjectionMock).toHaveBeenCalledWith(
      expect.objectContaining({ localSessionID: 'sess-1', agentID: 'ag-1', text: '一句话' }),
    )
  })

  it('页头返回回聊天页 /chat（票 45：/sessions 只剩重定向）', async () => {
    const wrapper = mountDetail()
    await flush()

    await wrapper.find('[data-testid="header-back"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/chat')
  })
})

describe('SessionDetailView 收件箱页签（票 05）', () => {
  it('页签变为 待处理（默认）/指令队列/时间线，挂载即停在待处理（票 16 改名）', async () => {
    const wrapper = mountDetail()
    await flush()

    expect(wrapper.findAll('.van-tab').map((tab) => tab.text())).toEqual(['待处理', '指令队列', '时间线'])
    // 默认选中待处理页签：激活页签只有一个，且面板不用点就已可见。
    expect(wrapper.findAll('.van-tab--active').map((tab) => tab.text())).toEqual(['待处理'])
    expect(inboxTab(wrapper).exists()).toBe(true)
    expect(inboxTab(wrapper).isVisible()).toBe(true)
  })

  it('远程会话也没有对话页签（票 15）：页签清单与来源无关', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ source: 'agent' }))
    const wrapper = mountDetail()
    await flush()

    expect(wrapper.findAll('.van-tab').map((tab) => tab.text())).toEqual(['待处理', '指令队列', '时间线'])
  })

  it('头部“打开对话”跳工作台（票 15）：所有会话都有入口', async () => {
    const wrapper = mountDetail()
    await flush()

    const open = wrapper.find('[data-testid="session-open-chat"]')
    expect(open.exists()).toBe(true)
    expect(open.text()).toContain('打开对话')
    await open.trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/chat/sess-1')
  })

  it('hook 会话同样有“打开对话”入口（票 15）', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ source: 'hook' }))
    const wrapper = mountDetail()
    await flush()

    await wrapper.find('[data-testid="session-open-chat"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/chat/sess-1')
  })

  it('挂载时经全局 stores 加载数据：pending 列表与提醒列表各拉一次', async () => {
    mountDetail()
    await flush()

    // 不新拉会话维度的接口：走 store 的标准加载（requests.refreshPending
    // 与 notices.load 的既有端点签名）。
    expect(listRequests).toHaveBeenCalledWith('pending', 1, 50)
    expect(listNotices).toHaveBeenCalledWith(1, 50)
  })

  it('收件箱列出本会话的待处理请求（创建时间倒序），其它会话的不出现', async () => {
    listRequests.mockResolvedValue([
      requestRow('r-old', 'sess-1', '2026-01-01T00:05:00Z'),
      requestRow('r-new', 'sess-1', '2026-01-01T00:12:00Z'),
      requestRow('r-other', 'other-sess', '2026-01-01T00:20:00Z'),
    ])
    const wrapper = mountDetail()
    await flush()

    const tab = inboxTab(wrapper)
    const summaries = tab.findAll('[data-testid="request-card"]').map((card) => card.find('.request-card__summary').text())
    expect(summaries).toEqual(['摘要-r-new', '摘要-r-old'])
    expect(tab.text()).not.toContain('摘要-r-other')
  })

  it('点击请求卡片跳请求详情', async () => {
    listRequests.mockResolvedValue([requestRow('r-new', 'sess-1', '2026-01-01T00:12:00Z')])
    const wrapper = mountDetail()
    await flush()

    await inboxTab(wrapper).find('[data-testid="request-card"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/requests/r-new')
  })

  it('值守等待卡片：仅本会话且 isHoldActive 的提醒出 Stop 卡', async () => {
    listNotices.mockResolvedValue([
      holdNotice('n-hold', 'sess-1'),
      // 等待已结束（hold_ended_at 非空）与已过窗口（超过 11 分钟）都不算等待中。
      holdNotice('n-done', 'sess-1', { hold_ended_at: new Date().toISOString() }),
      holdNotice('n-stale', 'sess-1', { created_at: '2026-01-01T00:00:00Z' }),
    ])
    const wrapper = mountDetail()
    await flush()

    const stops = inboxTab(wrapper).findAll('[data-testid="stop-pending"]')
    expect(stops).toHaveLength(1)
  })

  it('本会话最近的提醒以提醒行展示，点击标已读并跳提醒详情', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n-1', 'sess-1', { title: 'hermes', body: '第一轮的输出' }),
      noticeRow('n-other', 'other-sess'),
    ])
    const wrapper = mountDetail()
    await flush()

    const tab = inboxTab(wrapper)
    const rows = tab.findAll('[data-testid="inbox-notice"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.text()).toContain('第一轮的输出')

    // 点击行为与收件箱一致：未读标已读 + 跳 /notices/{id}。
    await rows[0]!.trigger('click')
    await flush()
    expect(markNoticeRead).toHaveBeenCalledWith('n-1')
    expect(pushMock).toHaveBeenCalledWith('/notices/n-1')
  })

  it('其它会话的数据不出现在收件箱：请求、值守 Stop 卡与提醒都不出现', async () => {
    listRequests.mockResolvedValue([requestRow('r-other', 'other-sess', '2026-01-01T00:20:00Z')])
    listNotices.mockResolvedValue([
      holdNotice('n-hold-other', 'other-sess'),
      noticeRow('n-other', 'other-sess'),
    ])
    const wrapper = mountDetail()
    await flush()

    const tab = inboxTab(wrapper)
    expect(tab.findAll('[data-testid="request-card"]')).toHaveLength(0)
    expect(tab.findAll('[data-testid="stop-pending"]')).toHaveLength(0)
    expect(tab.findAll('[data-testid="inbox-notice"]')).toHaveLength(0)
  })

  it('request.created（本会话）实时出现在收件箱', async () => {
    const wrapper = mountDetail()
    await flush()
    expect(inboxTab(wrapper).findAll('[data-testid="request-card"]')).toHaveLength(0)

    // 长轮询派发一条本会话的 request.created：新卡片即时出现，不用手动刷新。
    dispatchEvent(requestCreatedEvent('r-live', 'sess-1', 1))
    await flush()

    const summaries = inboxTab(wrapper).findAll('[data-testid="request-card"]').map((card) => card.find('.request-card__summary').text())
    expect(summaries).toEqual(['摘要-r-live'])
  })

  it('request.created（其它会话）不进入本会话的收件箱', async () => {
    const wrapper = mountDetail()
    await flush()

    dispatchEvent(requestCreatedEvent('r-live-other', 'other-sess', 1))
    await flush()

    expect(inboxTab(wrapper).findAll('[data-testid="request-card"]')).toHaveLength(0)
  })

  it('request.updated 把请求收走后列表实时更新', async () => {
    listRequests.mockResolvedValue([requestRow('r-1', 'sess-1', '2026-01-01T00:12:00Z')])
    const wrapper = mountDetail()
    await flush()
    expect(inboxTab(wrapper).findAll('[data-testid="request-card"]')).toHaveLength(1)

    dispatchEvent({
      seq: 1,
      type: StreamEventType.RequestUpdated,
      ref_id: 'r-1',
      payload: requestRow('r-1', 'sess-1', '2026-01-01T00:12:00Z', { status: 'denied' }),
      created_at: '2026-01-02T00:10:00Z',
    })
    await flush()

    expect(inboxTab(wrapper).findAll('[data-testid="request-card"]')).toHaveLength(0)
  })

  it('三者皆空时显示收件箱空态', async () => {
    const wrapper = mountDetail()
    await flush()

    const empty = wrapper.find('[data-testid="session-inbox-empty"]')
    expect(empty.exists()).toBe(true)
    expect(empty.text()).toContain('这个会话暂时没有待处理的事')
  })

  it('有待处理请求而提醒为空：提醒分区显示空态', async () => {
    listRequests.mockResolvedValue([requestRow('r-1', 'sess-1', '2026-01-01T00:12:00Z')])
    const wrapper = mountDetail()
    await flush()

    const tab = inboxTab(wrapper)
    expect(tab.findAll('[data-testid="request-card"]')).toHaveLength(1)
    const noticesEmpty = tab.find('[data-testid="session-inbox-notices-empty"]')
    expect(noticesEmpty.exists()).toBe(true)
    expect(noticesEmpty.text()).toContain('没有提醒')
    // 有内容在就不算“整个会话没事”。
    expect(tab.find('[data-testid="session-inbox-empty"]').exists()).toBe(false)
  })

  it('请求为空而提醒非空：请求分区显示空态，值守等待不显示空态', async () => {
    // 旧已读提醒：提醒分区有内容，但既不是待处理请求也不是值守等待。
    listNotices.mockResolvedValue([noticeRow('n-old', 'sess-1', { read_at: '2026-01-01T00:05:00Z' })])
    const wrapper = mountDetail()
    await flush()

    const tab = inboxTab(wrapper)
    const requestsEmpty = tab.find('[data-testid="session-inbox-requests-empty"]')
    expect(requestsEmpty.exists()).toBe(true)
    expect(requestsEmpty.text()).toContain('没有待处理的请求')
    expect(tab.find('[data-testid="session-inbox-notices-empty"]').exists()).toBe(false)
    expect(tab.findAll('[data-testid="stop-pending"]')).toHaveLength(0)
    expect(tab.find('[data-testid="session-inbox-empty"]').exists()).toBe(false)
  })

  it('指令队列与时间线的原有空态不变', async () => {
    const wrapper = mountDetail()
    await flush()

    // 指令队列（第二个页签）：原有空态照旧。
    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="instructions-empty"]').exists()).toBe(true)

    // 时间线（第三个页签）：原有空态照旧。
    await wrapper.findAll('.van-tab').at(2)!.trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="timeline-empty"]').exists()).toBe(true)
  })

  it('摘要卡显示短标识与子代理标记', async () => {
    getClaudeSession.mockResolvedValue(detailRow({ short_key: 'c3d4', sub_agent: true }))
    const wrapper = mountDetail()
    await flush()

    const aside = wrapper.find('.session-detail__aside')
    expect(aside.exists()).toBe(true)
    expect(aside.text()).toContain('c3d4')
    expect(aside.text()).toContain('子任务')
  })

  it('主会话的摘要卡不显示子代理标记', async () => {
    const wrapper = mountDetail()
    await flush()

    expect(wrapper.find('.session-detail__aside').text()).not.toContain('子任务')
  })
})
