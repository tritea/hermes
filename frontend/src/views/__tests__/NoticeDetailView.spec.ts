// 提醒详情用例（票 01）：turn_finished 用项目名标题与正文全文、创建
// 时间；挂起标签与动作区（isHoldActive 与收件箱同一判定）；两个动作的
// 接口调用与成功提示；打开时已读只标一次；404 空态。会话行（票 01 收尾，
// 并入票 05）：不再调 getClaudeSession，直接用条目自带的 session 块
// （display_name/short_key）；块缺失或 exists=false 降级为“会话已清理”
// 且不可点击。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import NoticeDetailView from '@/views/NoticeDetailView.vue'
import { isHoldActive } from '@/notices/hold'
import { mountWithApp } from '@/test-utils/mount'
import { StreamEventType } from '@/api/schema'
import type { NoticeItem, NoticeSession, SessionDetail } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { formatDate } from '@/utils/format'
import { useNoticesStore } from '@/stores/notices'

vi.mock('@/api/endpoints', () => ({
  getNotice: vi.fn(),
  getClaudeSession: vi.fn(),
  markNoticeRead: vi.fn(),
  endNoticeHold: vi.fn(),
}))

// 留话走插话（票 70）：页面把正文交给共用的组合式函数，成功提示与重拉由
// 页面自己做；这里桩住组合式函数，断言传参。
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

const getNotice = vi.mocked(endpoints.getNotice)
const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const markNoticeRead = vi.mocked(endpoints.markNoticeRead)
const endNoticeHold = vi.mocked(endpoints.endNoticeHold)

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

// vue-router 的 useRoute/useRouter：详情页从路由取提醒 ID，会话行与
// 返回都经 push。
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: 'n-1' } }),
  useRouter: () => ({ push: pushMock }),
}))

function noticeRow(overrides: Partial<NoticeItem> = {}): NoticeItem {
  return {
    id: 'n-1',
    kind: 'turn_finished',
    title: 'hermes',
    body: '第一轮的完整输出：测试已补齐，构建通过。',
    read_at: null,
    created_at: new Date().toISOString(),
    session_id: 's-1',
    hold_ended_at: null,
    ...overrides,
  }
}

// noticeSession 造提醒条目自带的会话摘要块（票 03，spec 4.5）。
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

function sessionRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 's-1',
    state: 'waiting',
    project_name: 'hermes',
    cwd: '/x/hermes',
    token_name: '工作机',
    // 短标识三元组（票 02）：display_name 后端恒带，其余缺省按空值。
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    queued_instructions: 0,
    last_event_at: '2026-01-02T00:00:00Z',
    created_at: '2026-01-01T00:00:00Z',
    first_seen_at: '2026-01-01T00:00:00Z',
    ended_at: null,
    ...overrides,
  }
}

// holdEntry 把 REST 行转成 isHoldActive 吃的条目形态（与收件箱的
// NoticesEntry 同一 camelCase 视图：kind、createdAt、holdEndedAt）。
function holdEntry(row: NoticeItem): { kind: string; createdAt: string; holdEndedAt: string | null } {
  return { kind: row.kind, createdAt: row.created_at, holdEndedAt: row.hold_ended_at ?? null }
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function mountNotice(): VueWrapper {
  return mountWithApp(NoticeDetailView) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  getNotice.mockReset()
  getClaudeSession.mockReset()
  markNoticeRead.mockReset()
  holdSend.mockReset()
  holdSend.mockResolvedValue(true)
  endNoticeHold.mockReset()
  pushMock.mockReset()
  getNotice.mockResolvedValue(noticeRow())
  // 票 05 收尾后会话行不再拉会话接口：这里的桩只为了让旧实现下的其余
  // 用例（动作、已读）保持稳定，落地后自然不再被触达。
  getClaudeSession.mockResolvedValue(sessionRow())
})

describe('NoticeDetailView', () => {
  it('渲染 turn_finished 详情：项目名标题、正文全文与创建时间', async () => {
    const row = noticeRow()
    getNotice.mockResolvedValue(row)
    const wrapper = mountNotice()
    await flush()

    expect(getNotice).toHaveBeenCalledWith('n-1')
    expect(wrapper.text()).toContain('hermes', 'turn_finished 的标题取项目名')
    expect(wrapper.text()).toContain('第一轮的完整输出：测试已补齐，构建通过。', '正文全文，不截断')
    expect(wrapper.find('[data-testid="notice-created"]').text()).toContain(formatDate(row.created_at))
  })

  it('等待已结束：hold_ended_at 非空只给标签，动作区收起', async () => {
    const row = noticeRow({ hold_ended_at: '2026-01-01T00:05:00Z', created_at: '2026-01-01T00:00:00Z' })
    getNotice.mockResolvedValue(row)
    // 与收件箱同一判定：等待已结束的条目 isHoldActive 为 false。
    expect(isHoldActive(holdEntry(row), new Date('2026-01-01T00:06:00Z'))).toBe(false)
    const wrapper = mountNotice()
    await flush()

    expect(wrapper.find('[data-testid="notice-hold-ended"]').text()).toBe('等待已结束')
    expect(wrapper.find('[data-testid="notice-hold-actions"]').exists()).toBe(false)
  })

  it('挂起中：11 分钟内且未结束，出输入框与两个动作按钮', async () => {
    const row = noticeRow()
    // 与收件箱同一判定：挂起窗口内的条目 isHoldActive 为 true。
    expect(isHoldActive(holdEntry(row), new Date())).toBe(true)
    const wrapper = mountNotice()
    await flush()

    expect(wrapper.find('[data-testid="notice-hold-actions"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="notice-hold-input"] textarea').exists()).toBe(true)
    expect(wrapper.find('[data-testid="notice-hold-send"]').text()).toBe('发送并继续')
    expect(wrapper.find('[data-testid="notice-hold-end"]').text()).toBe('结束等待')
    expect(wrapper.find('[data-testid="notice-hold-ended"]').exists()).toBe(false)
  })

  it('发送并继续：交给留话组合式函数（走插话）并提示成功', async () => {
    const wrapper = mountNotice()
    await flush()

    await wrapper.find('[data-testid="notice-hold-input"] textarea').setValue('把剩下的测试跑完')
    await wrapper.find('[data-testid="notice-hold-send"]').trigger('click')
    await flush()

    expect(holdSend).toHaveBeenCalledTimes(1)
    expect(holdSend).toHaveBeenCalledWith('把剩下的测试跑完')
    const toast = document.querySelector('.van-toast')
    expect(toast?.textContent).toContain('已发送，Claude 会继续')
  })

  it('结束等待：调用结束等待接口', async () => {
    const wrapper = mountNotice()
    await flush()

    await wrapper.find('[data-testid="notice-hold-end"]').trigger('click')
    await flush()

    expect(endNoticeHold).toHaveBeenCalledTimes(1)
    expect(endNoticeHold).toHaveBeenCalledWith('n-1')
  })

  it('打开未读提醒标一次已读，重渲染不重复标', async () => {
    const wrapper = mountNotice()
    await flush()

    expect(markNoticeRead).toHaveBeenCalledTimes(1)
    expect(markNoticeRead).toHaveBeenCalledWith('n-1')
    wrapper.vm.$forceUpdate()
    await flush()
    expect(markNoticeRead).toHaveBeenCalledTimes(1)
  })

  it('已读的提醒打开时不再标已读', async () => {
    getNotice.mockResolvedValue(noticeRow({ read_at: '2026-01-02T00:00:00Z' }))
    const wrapper = mountNotice()
    await flush()

    expect(markNoticeRead).not.toHaveBeenCalled()
  })

  it('404 显示空态“提醒不存在，或不属于当前用户”', async () => {
    getNotice.mockRejectedValue(new ApiError(404, 'not_found', '提醒不存在，或不属于当前用户'))
    const wrapper = mountNotice()
    await flush(8)

    expect(wrapper.find('[data-testid="notice-missing"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('提醒不存在，或不属于当前用户')
  })

  it('会话行用条目自带的 session 块渲染，点击进入会话详情（票 01 收尾）', async () => {
    getNotice.mockResolvedValue(noticeRow({ session: noticeSession('s-1', { display_name: '重构收件箱', short_key: 'c3d4' }) }))
    const wrapper = mountNotice()
    await flush()

    // 数据来自条目本身：不再调 getClaudeSession。
    expect(getClaudeSession).not.toHaveBeenCalled()
    const row = wrapper.find('[data-testid="notice-session"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('重构收件箱')
    expect(row.text()).toContain('c3d4')
    await row.trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/sessions/s-1')
  })
})

describe('NoticeDetailView 会话行降级（票 01 收尾：块缺失 / exists=false）', () => {
  it('条目缺 session 块（旧服务端载荷）时显示“会话已清理”且不可点击', async () => {
    getNotice.mockResolvedValue(noticeRow()) // 无 session 块
    const wrapper = mountNotice()
    await flush()

    expect(getClaudeSession).not.toHaveBeenCalled()
    const row = wrapper.find('[data-testid="notice-session"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toBe('会话已清理')
    await row.trigger('click')
    expect(pushMock).not.toHaveBeenCalled()
  })

  it('session 块 exists=false（会话行已被到期清理）时同样降级', async () => {
    // spec 9：会话行被清理后块里只带 id，两个名字都为空。
    getNotice.mockResolvedValue(noticeRow({ session: noticeSession('s-1', { display_name: '', short_key: '', exists: false }) }))
    const wrapper = mountNotice()
    await flush()

    expect(getClaudeSession).not.toHaveBeenCalled()
    const row = wrapper.find('[data-testid="notice-session"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toBe('会话已清理')
    await row.trigger('click')
    expect(pushMock).not.toHaveBeenCalled()
  })
})

// —— 正文 markdown 渲染（消毒）：body 是 hook/机器产出的不可信内容，
// 详情页必须按 markdown 解析、经 DOMPurify 白名单消毒后再 v-html；
// 单行预览（NoticeRow）保持纯文本截断不变，由 InboxView.spec 既有用例
// 钉死，不受本组用例影响。 ——
describe('NoticeDetailView 正文 markdown 渲染（消毒）', () => {
  it('markdown 语法渲染为 h2/strong/code/li/a 元素，链接带 target=_blank 与 rel=noopener noreferrer', async () => {
    const body = [
      '## 标题',
      '',
      '这是 **加粗** 与 `代码` 片段。',
      '',
      '- 列表一',
      '- 列表二',
      '',
      '[链接](https://example.com)',
    ].join('\n')
    getNotice.mockResolvedValue(noticeRow({ body }))
    const wrapper = mountNotice()
    await flush()

    const text = wrapper.find('.notice-detail__body-text')
    expect(text.exists()).toBe(true)
    expect(text.find('h2').text()).toBe('标题')
    expect(text.find('strong').text()).toBe('加粗')
    expect(text.find('code').text()).toBe('代码')
    expect(text.findAll('li')).toHaveLength(2)
    const link = text.find('a')
    expect(link.exists()).toBe(true)
    expect(link.attributes('href')).toBe('https://example.com')
    expect(link.attributes('target')).toBe('_blank')
    expect(link.attributes('rel')).toBe('noopener noreferrer')
    // 原始 markdown 标记不再以文本形式出现
    expect(text.text()).not.toContain('## 标题')
    expect(text.text()).not.toContain('**加粗**')
  })

  it('XSS 消毒：script 标签、img 事件属性与 javascript: 链接一律不落进 DOM', async () => {
    const body = '<script>alert(1)</script>\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))'
    getNotice.mockResolvedValue(noticeRow({ body }))
    const wrapper = mountNotice()
    await flush()

    const html = wrapper.find('.notice-detail__body-text').element.innerHTML
    expect(wrapper.find('script').exists()).toBe(false)
    expect(wrapper.find('img').exists()).toBe(false)
    expect(html).not.toContain('<script')
    expect(html).not.toContain('onerror')
    expect(html).not.toContain('javascript:')
    // 链接文本保留，但危险 href 被剥掉
    const anchors = wrapper.findAll('.notice-detail__body-text a')
    expect(anchors.length).toBeGreaterThan(0)
    anchors.forEach((anchor) => {
      const href = anchor.attributes('href') ?? ''
      expect(href.toLowerCase()).not.toContain('javascript:')
    })
  })

  it('纯文本回退：无 markdown 语法的 body 原样展示，不引入多余结构标签', async () => {
    const body = '这一轮只是普通说明文字，没有 markdown 标记。'
    getNotice.mockResolvedValue(noticeRow({ body }))
    const wrapper = mountNotice()
    await flush()

    const text = wrapper.find('.notice-detail__body-text')
    expect(text.exists()).toBe(true)
    expect(text.text()).toContain(body)
    expect(text.element.querySelectorAll('h1,h2,h3,h4,h5,h6,ul,ol,pre,a,img,blockquote').length).toBe(0)
  })
})

// —— 票 08（spec 4.7）：详情页去掉 5 秒补拉，随本条 id 的 notice.updated
// 事件刷新挂起状态。 ——
describe('NoticeDetailView 事件驱动（票 08）：轮询删除', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('挂起中不再设置 5 秒补拉定时器', async () => {
    vi.useFakeTimers()
    const setSpy = vi.spyOn(window, 'setInterval')
    const wrapper = mountNotice()
    for (let i = 0; i < 6; i++) await nextTick()
    await vi.runAllTimersAsync()

    const polled = setSpy.mock.calls.filter(([, delay]) => delay === 5000)
    expect(polled, '详情页不得再设 5 秒补拉（notice.updated 事件取代）').toEqual([])
    wrapper.unmount()
  })

  it('notice.updated 事件（本条 id）刷新挂起状态：动作区收起、显示等待已结束', async () => {
    const wrapper = mountNotice()
    await flush()
    expect(wrapper.find('[data-testid="notice-hold-actions"]').exists()).toBe(true)

    const notices = useNoticesStore()
    notices.applyEvent({
      seq: 3,
      type: StreamEventType.NoticeUpdated,
      ref_id: 'n-1',
      payload: { hold_ended_at: new Date().toISOString() },
      created_at: '2026-01-02T00:00:00Z',
    })
    await flush()
    expect(wrapper.find('[data-testid="notice-hold-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="notice-hold-ended"]').text()).toBe('等待已结束')
  })
})
