// 收件箱用例（票 03 值守提示条；票 04 起待处理按会话分组与提醒行会话标签）：
// 票 03：存在值守中的 Token 时显示名称与“全部关闭”，没有则隐藏；全部关闭逐个 PATCH。
// 票 04：待处理按会话分组、组头会话标签、J/K 跟显示顺序、提醒行会话标签。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import InboxView from '@/views/InboxView.vue'
import { mountWithApp } from '@/test-utils/mount'
import * as endpoints from '@/api/endpoints'
import { StreamEventType } from '@/api/schema'
import type { NoticeItem, NoticeSession, RequestSummary, TokenItem, TokenPolicy } from '@/api/schema'
import { useNoticesStore } from '@/stores/notices'

vi.mock('@/api/endpoints', () => ({
  listRequests: vi.fn(),
  listNotices: vi.fn(),
  listTokens: vi.fn(),
  patchToken: vi.fn(),
  markNoticeRead: vi.fn(),
  submitDecision: vi.fn(),
  endNoticeHold: vi.fn(),
}))

// 值守挂起卡片的留话组合式函数（票 70）：发送走插话，不再直调老的下指令
// 接口；用例只断言卡片把正文交给了它。
const holdSend = vi.hoisted(() => vi.fn(async (_text: string) => true))
vi.mock('@/notices/useHoldInterject', async () => {
  const { ref } = await import('vue')
  return {
    useHoldInterject: () => ({
      noteKey: ref(''),
      disabled: ref(false),
      sending: ref(false),
      available: ref(true),
      send: holdSend,
    }),
  }
})

const listRequests = vi.mocked(endpoints.listRequests)
const listNotices = vi.mocked(endpoints.listNotices)
const listTokens = vi.mocked(endpoints.listTokens)
const patchToken = vi.mocked(endpoints.patchToken)
const markNoticeRead = vi.mocked(endpoints.markNoticeRead)
const endNoticeHold = vi.mocked(endpoints.endNoticeHold)

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

// vue-router 的 useRouter（票 01）：点提醒卡片跳详情页 /notices/{id}。
vi.mock('vue-router', () => ({
  useRouter: () => ({ push: pushMock, replace: pushMock }),
}))

const RouterLinkStub = { template: '<a><slot /></a>' }

function policy(overrides: Partial<TokenPolicy> = {}): TokenPolicy {
  return {
    watch_mode: false,
    event_policy: {
      'permission-request': true,
      stop: true,
      'user-prompt-submit': true,
      'session-end': true,
    },
    stop_hold_seconds: 60,
    ...overrides,
  }
}

function tokenRow(id: string, name: string, overrides: Partial<TokenItem> = {}): TokenItem {
  return {
    id,
    name,
    public_id: `pub-${id}`,
    purpose: 'hooks',
    created_at: '2026-01-01T00:00:00Z',
    last_used_at: null,
    revoked_at: null,
    ...policy(),
    ...overrides,
  }
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) await vi.dynamicImportSettled?.()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function noticeRow(id: string, holdEndedAt: string | null, kind = 'turn_finished', session?: NoticeSession): NoticeItem {
  return {
    id,
    kind,
    title: '一轮结束',
    body: '第一轮的输出',
    read_at: null,
    created_at: '2026-01-01T00:00:00Z',
    session_id: 's-1',
    hold_ended_at: holdEndedAt,
    ...(session === undefined ? {} : { session }),
  }
}

// —— 票 04 的 fixture（spec 4.2）：requestSummary 带 session 块（票 02）、
// noticeItem 带 session 块（票 03），字段均已落地。 ——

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

// requestRow 造一条待处理请求（requests store 的 fixture，参照 requests.spec.ts）。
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

// noticeSession 造提醒携带的会话摘要块；exists=false 表示会话行已被到期
// 清理（spec 9：块里只带 id）。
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

// holdNotice 造一条值守等待中的提醒（turn_finished、刚创建、等待未结束），
// 用于“值守 Stop 卡片”出现在待处理里。
function holdNotice(id: string, sessionId: string, session?: NoticeSession): NoticeItem {
  return {
    ...noticeRow(id, null, 'turn_finished', session),
    session_id: sessionId,
    created_at: new Date().toISOString(),
  }
}

function mountInbox(): VueWrapper {
  return mountWithApp(InboxView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
}

// —— 票 04 的 DOM 契约查询（实现须严格对齐；会话 ID 用会话行 ID，
// 不是 short_key；sessionId 为“inbox-group-{id}”等中的 {id} 部分） ——
//   组容器     [data-testid="inbox-group-{sessionId}"]        每个会话一个，包住组头与组内全部卡片
//   组头       [data-testid="inbox-group-header-{sessionId}"] 组容器内，可点击，跳 /sessions/{sessionId}
//   状态徽标   [data-testid="inbox-group-state"]              组头内，文案沿用 sessions.state*（waiting → 等待决策）
//   条数 chip  [data-testid="inbox-group-count"]              组头内，文案 inbox.groupCount（“{count} 条”）
//   子代理标记 [data-testid="inbox-group-subagent"]           组头内，文案 inbox.subAgent（“子代理”）
//   提醒行会话标签 [data-testid="inbox-notice-session"]       提醒行内，文案 display_name + short_key；
//                                                             exists=false 或缺块时为 inbox.sessionGone（“会话已清理”）

// cardSummaries 按组容器内的 DOM 顺序取请求卡片摘要文本。
function cardSummaries(group: DOMWrapper<Element>): string[] {
  return group.findAll('[data-testid="request-card"]').map((card) => card.find('.request-card__summary').text())
}

// cardKinds 按组容器内的 DOM 顺序标注卡片种类（request / stop），
// 用于断言“组内先请求卡片、后值守 Stop 卡片”。
function cardKinds(group: DOMWrapper<Element>): string[] {
  return group
    .findAll('[data-testid="request-card"], [data-testid="stop-pending"]')
    .map((card) => (card.attributes('data-testid') === 'stop-pending' ? 'stop' : 'request'))
}

// groupHeaderIds 按 DOM 顺序取全部组头的 testid：组顺序即组头顺序
//（组头在组容器内，组内成员归属由组容器断言另行覆盖）。
function groupHeaderIds(wrapper: VueWrapper): string[] {
  return wrapper.findAll('[data-testid^="inbox-group-header-"]').map((header) => header.attributes('data-testid') ?? '')
}

// selectedSummary 读当前 J/K 选中卡片的摘要（选中样式仍落在 RequestCard）。
function selectedSummary(wrapper: VueWrapper): string {
  const card = wrapper.find('[data-testid="request-card"][data-selected="true"]')
  return card.exists() ? card.find('.request-card__summary').text() : '（无选中）'
}

// press 模拟一次窗口级按键（useKeyboardShortcuts 监听 window 的 keydown）。
async function press(key: string): Promise<void> {
  window.dispatchEvent(new KeyboardEvent('keydown', { key }))
  await nextTick()
}

beforeEach(() => {
  setActivePinia(createPinia())
  listRequests.mockReset()
  listNotices.mockReset()
  listTokens.mockReset()
  patchToken.mockReset()
  markNoticeRead.mockReset()
  holdSend.mockReset()
  holdSend.mockResolvedValue(true)
  endNoticeHold.mockReset()
  pushMock.mockReset()
  listRequests.mockResolvedValue([])
  listNotices.mockResolvedValue([])
  listTokens.mockResolvedValue([])
})

describe('InboxView 提醒“等待已结束”', () => {
  it('hold_ended_at 非空的提醒带“等待已结束”标签，其余不带', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n1', '2026-01-01T00:01:00Z'),
      noticeRow('n2', null),
    ])
    const wrapper = mountInbox()
    await flush()

    const rows = wrapper.findAll('[data-testid="inbox-notice"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.find('[data-testid="inbox-notice-hold-ended"]').text()).toBe('等待已结束')
    expect(rows[1]?.find('[data-testid="inbox-notice-hold-ended"]').exists()).toBe(false)
  })
})

describe('InboxView 提醒点击进详情（票 01）', () => {
  it('点击提醒卡片：标已读并跳到 /notices/{id}', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', null)])
    const wrapper = mountInbox()
    await flush()

    await wrapper.findAll('[data-testid="inbox-notice"]')[0]!.trigger('click')
    await flush()

    expect(markNoticeRead).toHaveBeenCalledWith('n1')
    expect(pushMock).toHaveBeenCalledWith('/notices/n1')
  })

  it('已读的提醒点击仍跳详情，不再重复标已读', async () => {
    listNotices.mockResolvedValue([{ ...noticeRow('n1', '2026-01-01T00:01:00Z'), read_at: '2026-01-01T00:02:00Z' }])
    const wrapper = mountInbox()
    await flush()

    await wrapper.findAll('[data-testid="inbox-notice"]')[0]!.trigger('click')
    await flush()

    expect(pushMock).toHaveBeenCalledWith('/notices/n1')
    expect(markNoticeRead).not.toHaveBeenCalled()
  })
})

describe('InboxView 值守挂起中的 Stop 待处理', () => {
  it('挂起未结束时在待处理里给出继续输入框，发送交给留话组合式函数', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n1', null, 'turn_finished'),
    ])
    // 刚结束的一轮（11 分钟窗口内）才算待处理。
    listNotices.mockResolvedValue([{ ...noticeRow('n1', null, 'turn_finished'), created_at: new Date().toISOString() }])
    const wrapper = mountInbox()
    await flush()

    const card = wrapper.find('[data-testid="stop-pending"]')
    expect(card.exists()).toBe(true)
    await card.find('textarea').setValue('把剩下的测试跑完')
    await card.find('[data-testid="stop-pending-send"]').trigger('click')
    await flush()

    expect(holdSend).toHaveBeenCalledWith('把剩下的测试跑完')
  })

  it('结束等待按钮调用结束接口', async () => {
    listNotices.mockResolvedValue([
      { ...noticeRow('n1', null, 'turn_finished'), created_at: new Date().toISOString() },
    ])
    const wrapper = mountInbox()
    await flush()

    await wrapper.find('[data-testid="stop-pending-end"]').trigger('click')
    await flush()

    expect(endNoticeHold).toHaveBeenCalledWith('n1')
  })

  it('等待已结束的提醒不进入待处理', async () => {
    listNotices.mockResolvedValue([
      { ...noticeRow('n1', '2026-01-01T00:01:00Z', 'turn_finished'), created_at: new Date().toISOString() },
    ])
    const wrapper = mountInbox()
    await flush()

    expect(wrapper.find('[data-testid="stop-pending"]').exists()).toBe(false)
  })
})

describe('InboxView 提醒按 kind 分派（票 P2-02）', () => {
  it('turn_failed 显示红色图标与异常结束文案', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n1', null, 'turn_failed'),
    ])
    const wrapper = mountInbox()
    await flush()

    const row = wrapper.findAll('[data-testid="inbox-notice"]')[0]!
    const icon = row.find('.inbox-notice__icon--failed')
    expect(icon.exists()).toBe(true)
    expect(row.find('.inbox-notice__title--failed').text()).toBe('一轮工作异常结束')
  })

  it('permission_prompt_seen 显示琥珀色图标与“本机有确认在等”文案', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n2', null, 'permission_prompt_seen'),
    ])
    const wrapper = mountInbox()
    await flush()

    const row = wrapper.findAll('[data-testid="inbox-notice"]')[0]!
    expect(row.find('.inbox-notice__icon--prompt').exists()).toBe(true)
    expect(row.find('.inbox-notice__title').text()).toBe('本机有确认在等')
    expect(row.find('.inbox-notice__body').text()).toBe('Hermes 无法代答，请在电脑前处理')
  })

  it('turn_finished 保持现状：项目名标题与正文原样', async () => {
    listNotices.mockResolvedValue([noticeRow('n3', null)])
    const wrapper = mountInbox()
    await flush()

    const row = wrapper.findAll('[data-testid="inbox-notice"]')[0]!
    expect(row.find('.inbox-notice__icon').exists()).toBe(false)
    expect(row.find('.inbox-notice__title').text()).toBe('一轮结束')
    expect(row.find('.inbox-notice__body').text()).toBe('第一轮的输出')
  })
})

describe('InboxView 值守提示条', () => {
  it('有值守中的 Token 时显示名称', async () => {
    listTokens.mockResolvedValue([tokenRow('t1', '工作笔记本', { watch_mode: true }), tokenRow('t2', '家里')])
    const wrapper = mountInbox()
    await flush()

    const banner = wrapper.find('[data-testid="inbox-watch-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('值守中：工作笔记本')
    expect(banner.text()).not.toContain('家里')
  })

  it('没有值守中的 Token 时不显示', async () => {
    listTokens.mockResolvedValue([tokenRow('t1', '工作笔记本')])
    const wrapper = mountInbox()
    await flush()

    expect(wrapper.find('[data-testid="inbox-watch-banner"]').exists()).toBe(false)
  })

  it('“全部关闭”逐个 PATCH 关闭并隐藏提示条', async () => {
    listTokens.mockResolvedValue([
      tokenRow('t1', '工作笔记本', { watch_mode: true }),
      tokenRow('t2', '家里', { watch_mode: true }),
    ])
    patchToken.mockImplementation((id) => Promise.resolve(tokenRow(id, id, { watch_mode: false })))
    const wrapper = mountInbox()
    await flush()

    await wrapper.find('[data-testid="inbox-watch-disable-all"]').trigger('click')
    await flush()

    expect(patchToken).toHaveBeenCalledTimes(2)
    expect(patchToken).toHaveBeenCalledWith('t1', { watch_mode: false })
    expect(patchToken).toHaveBeenCalledWith('t2', { watch_mode: false })
    expect(wrapper.find('[data-testid="inbox-watch-banner"]').exists()).toBe(false)
  })
})

describe('InboxView 待处理按会话分组（票 04）', () => {
  it('两个会话各成一组：组按组内最新时间倒序，组内请求按创建时间倒序', async () => {
    // 列表返回顺序故意交错（r-b2、r-a1、r-b1）：分组必须重排，不能依赖接口顺序。
    // 期望：s-a 组（最新 00:12）在前，s-b 组（最新 00:10）在后；
    // s-b 组内 r-b1（00:10）在 r-b2（00:05）之前。
    listRequests.mockResolvedValue([
      requestRow('r-b2', 's-b', '2026-01-01T00:05:00Z', { session: sessionBlock('s-b', { project_name: 'web', short_key: 'e5f6' }) }),
      requestRow('r-a1', 's-a', '2026-01-01T00:12:00Z', { session: sessionBlock('s-a', { title: '重构收件箱', short_key: 'a1b2' }) }),
      requestRow('r-b1', 's-b', '2026-01-01T00:10:00Z', { session: sessionBlock('s-b', { project_name: 'web', short_key: 'e5f6' }) }),
    ])
    const wrapper = mountInbox()
    await flush()

    const groupA = wrapper.find('[data-testid="inbox-group-s-a"]')
    const groupB = wrapper.find('[data-testid="inbox-group-s-b"]')
    expect(groupA.exists()).toBe(true)
    expect(groupB.exists()).toBe(true)
    expect(groupHeaderIds(wrapper)).toEqual(['inbox-group-header-s-a', 'inbox-group-header-s-b'])
    expect(cardSummaries(groupA)).toEqual(['摘要-r-a1'])
    expect(cardSummaries(groupB)).toEqual(['摘要-r-b1', '摘要-r-b2'])
  })

  it('组头展示会话标签：展示名（title 优先）、短标识、状态徽标与条数 chip', async () => {
    listRequests.mockResolvedValue([
      requestRow('r-1', 's-1', '2026-01-01T00:12:00Z', { session: sessionBlock('s-1', { title: '重构收件箱', project_name: 'hermes', short_key: 'c3d4' }) }),
      requestRow('r-2', 's-1', '2026-01-01T00:05:00Z', { session: sessionBlock('s-1', { title: '重构收件箱', project_name: 'hermes', short_key: 'c3d4' }) }),
    ])
    const wrapper = mountInbox()
    await flush()

    const header = wrapper.find('[data-testid="inbox-group-header-s-1"]')
    expect(header.exists()).toBe(true)
    expect(header.text()).toContain('重构收件箱') // 展示名：title 非空时优先于项目名
    expect(header.text()).not.toContain('hermes')
    expect(header.text()).toContain('c3d4') // 短标识（spec 4.1：恒带末 4 位）
    expect(header.find('[data-testid="inbox-group-state"]').text()).toBe('等你确认') // sessions.stateWaiting
    expect(header.find('[data-testid="inbox-group-count"]').text()).toBe('2 条') // inbox.groupCount
  })

  it('子代理会话的组头带子代理标记，主会话没有（spec 8.2：独立分组）', async () => {
    listRequests.mockResolvedValue([
      requestRow('r-main', 's-main', '2026-01-01T00:12:00Z', { session: sessionBlock('s-main', { short_key: 'c3d4' }) }),
      requestRow('r-sub', 's-sub', '2026-01-01T00:10:00Z', { session: sessionBlock('s-sub', { short_key: '9z8y', sub_agent: true }) }),
    ])
    const wrapper = mountInbox()
    await flush()

    const subHeader = wrapper.find('[data-testid="inbox-group-header-s-sub"]')
    expect(subHeader.exists()).toBe(true)
    expect(subHeader.find('[data-testid="inbox-group-subagent"]').text()).toBe('子任务') // inbox.subAgent
    expect(wrapper.find('[data-testid="inbox-group-header-s-main"]').find('[data-testid="inbox-group-subagent"]').exists()).toBe(false)
  })

  it('点组头跳到该会话详情 /sessions/{id}（页签路由属票 05，这里只断言落点）', async () => {
    listRequests.mockResolvedValue([requestRow('r-1', 's-1', '2026-01-01T00:12:00Z')])
    const wrapper = mountInbox()
    await flush()

    const header = wrapper.find('[data-testid="inbox-group-header-s-1"]')
    expect(header.exists()).toBe(true)
    await header.trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/sessions/s-1')
  })

  it('值守等待卡片归入其会话组，排在组内请求卡片之后', async () => {
    listRequests.mockResolvedValue([
      requestRow('r-a1', 's-a', '2026-01-01T00:12:00Z'),
      requestRow('r-b1', 's-b', '2026-01-01T00:10:00Z'),
    ])
    // 会话 A 值守等待中（turn_finished、刚创建、等待未结束）；会话 B 无值守。
    listNotices.mockResolvedValue([holdNotice('n-a', 's-a', noticeSession('s-a'))])
    const wrapper = mountInbox()
    await flush()

    const groupA = wrapper.find('[data-testid="inbox-group-s-a"]')
    const groupB = wrapper.find('[data-testid="inbox-group-s-b"]')
    expect(groupA.exists()).toBe(true)
    expect(groupB.exists()).toBe(true)
    expect(groupA.find('[data-testid="stop-pending"]').exists()).toBe(true)
    expect(groupB.find('[data-testid="stop-pending"]').exists()).toBe(false)
    expect(cardKinds(groupA)).toEqual(['request', 'stop'])
  })

  it('只有一个会话时也渲染唯一组头，条数 chip 为 1 条', async () => {
    listRequests.mockResolvedValue([requestRow('r-1', 's-1', '2026-01-01T00:12:00Z')])
    const wrapper = mountInbox()
    await flush()

    expect(groupHeaderIds(wrapper)).toEqual(['inbox-group-header-s-1'])
    expect(wrapper.find('[data-testid="inbox-group-count"]').text()).toBe('1 条')
  })

  it('J/K 按显示顺序跨组移动选中（组顺序 × 组内请求顺序）', async () => {
    // 接口顺序故意打乱：显示顺序应为 s-a 组（r-a1）→ s-b 组（r-b1 → r-b2），
    // 与平铺的 store 顺序（r-b2、r-a1、r-b1）不同。
    listRequests.mockResolvedValue([
      requestRow('r-b2', 's-b', '2026-01-01T00:05:00Z'),
      requestRow('r-a1', 's-a', '2026-01-01T00:12:00Z'),
      requestRow('r-b1', 's-b', '2026-01-01T00:10:00Z'),
    ])
    const wrapper = mountInbox()
    await flush()

    expect(selectedSummary(wrapper)).toBe('摘要-r-a1') // 初始选中显示顺序第一张
    await press('j')
    expect(selectedSummary(wrapper)).toBe('摘要-r-b1')
    await press('j')
    expect(selectedSummary(wrapper)).toBe('摘要-r-b2')
    await press('k')
    expect(selectedSummary(wrapper)).toBe('摘要-r-b1')
  })
})

describe('InboxView 提醒行的会话标签（票 04）', () => {
  it('提醒行带会话标签：展示名与短标识', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n-1', null, 'turn_finished', noticeSession('s-1', { display_name: '重构收件箱', short_key: 'c3d4' })),
    ])
    const wrapper = mountInbox()
    await flush()

    const tag = wrapper.findAll('[data-testid="inbox-notice"]')[0]!.find('[data-testid="inbox-notice-session"]')
    expect(tag.exists()).toBe(true)
    expect(tag.text()).toContain('重构收件箱')
    expect(tag.text()).toContain('c3d4')
  })

  it('会话行已被清理（exists=false）时标签降级为“会话已清理”', async () => {
    // spec 9：会话行被到期清理后块里只带 id，界面显示“会话已清理”。
    listNotices.mockResolvedValue([
      noticeRow('n-1', null, 'turn_finished', noticeSession('s-1', { display_name: '', short_key: '', exists: false })),
    ])
    const wrapper = mountInbox()
    await flush()

    const tag = wrapper.findAll('[data-testid="inbox-notice"]')[0]!.find('[data-testid="inbox-notice-session"]')
    expect(tag.exists()).toBe(true)
    expect(tag.text()).toBe('会话已清理') // inbox.sessionGone
  })

  it('提醒缺 session 块（旧服务端载荷）时标签同样降级', async () => {
    listNotices.mockResolvedValue([noticeRow('n-1', null)]) // 无 session 块
    const wrapper = mountInbox()
    await flush()

    const tag = wrapper.findAll('[data-testid="inbox-notice"]')[0]!.find('[data-testid="inbox-notice-session"]')
    expect(tag.exists()).toBe(true)
    expect(tag.text()).toBe('会话已清理')
  })
})

// —— 票 08（spec 4.7）：收件箱去掉 5 秒轮询，改由 notice.updated 事件
// 驱动——挂起到点后待处理卡片随事件立即消失，不再有定时器。 ——
describe('InboxView 事件驱动（票 08）：轮询删除', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('不再设置 5 秒轮询定时器', async () => {
    vi.useFakeTimers()
    const setSpy = vi.spyOn(window, 'setInterval')
    listRequests.mockResolvedValue([requestRow('r-1', 's-1', '2026-01-01T00:12:00Z')])
    listNotices.mockResolvedValue([holdNotice('n1', 's-1', noticeSession('s-1'))])
    const wrapper = mountInbox()
    for (let i = 0; i < 6; i++) await nextTick()
    // 有限推进而不是 runAllTimersAsync：请求卡片里的 WaitTimer 秒表
    // （utils/ticker，1 秒一格，与轮询无关）会让假时钟下的“跑完所有
    // 定时器”永不收敛。推进 6 秒足以让 5 秒轮询（若还在）注册并触发。
    await vi.advanceTimersByTimeAsync(6000)

    const polled = setSpy.mock.calls.filter(([, delay]) => delay === 5000)
    expect(polled, 'InboxView 不得再设 5 秒轮询（notice.updated 事件取代）').toEqual([])
    wrapper.unmount()
  })

  it('notice.updated 事件注入后待处理值守卡片立即消失', async () => {
    listRequests.mockResolvedValue([requestRow('r-1', 's-1', '2026-01-01T00:12:00Z')])
    listNotices.mockResolvedValue([holdNotice('n1', 's-1', noticeSession('s-1'))])
    const wrapper = mountInbox()
    await flush()
    expect(wrapper.find('[data-testid="stop-pending"]').exists()).toBe(true)

    const notices = useNoticesStore()
    notices.applyEvent({
      seq: 9,
      type: StreamEventType.NoticeUpdated,
      ref_id: 'n1',
      payload: { hold_ended_at: new Date().toISOString() },
      created_at: '2026-01-02T00:00:00Z',
    })
    await flush()
    expect(wrapper.find('[data-testid="stop-pending"]').exists()).toBe(false)
  })
})

// —— 票 61：收件箱不走 AppHeader，头部自放一个全屏按钮。旧 van-icon 的
//    fullscreen 字形在 Vant 4.10.2 里不存在、渲染成透明空白——所以用例
//    必须断言 SVG 真的渲染出来，不能只看 testid。 ——
describe('InboxView 全屏入口（票 61）', () => {
  it('收件箱头部有全屏按钮，图标是渲染出来的 SVG；环境不支持也照常在场', async () => {
    // jsdom 缺 fullscreenEnabled：即不支持环境（票 61 起按钮不再隐藏）。
    const wrapper = mountInbox()
    await flush()
    const button = wrapper.find('[data-testid="inbox-fullscreen"]')
    expect(button.exists()).toBe(true)
    expect(button.element.querySelector('svg'), '图标真的画出来').not.toBeNull()
    expect(button.attributes('aria-pressed')).toBe('false')
    expect(button.attributes('aria-label')).toBe('全屏')
  })
})