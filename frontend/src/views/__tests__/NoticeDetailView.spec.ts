// 提醒详情用例（票 01）：turn_finished 用项目名标题与正文全文、创建
// 时间；挂起标签与动作区（isHoldActive 与收件箱同一判定）；两个动作的
// 接口调用与成功提示；打开时已读只标一次；404 空态；会话行跳会话详情。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import NoticeDetailView from '@/views/NoticeDetailView.vue'
import { isHoldActive } from '@/notices/hold'
import { mountWithApp } from '@/test-utils/mount'
import type { NoticeItem, SessionDetail } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { formatDate } from '@/utils/format'

vi.mock('@/api/endpoints', () => ({
  getNotice: vi.fn(),
  getClaudeSession: vi.fn(),
  markNoticeRead: vi.fn(),
  createInstruction: vi.fn(),
  endNoticeHold: vi.fn(),
}))

const getNotice = vi.mocked(endpoints.getNotice)
const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const markNoticeRead = vi.mocked(endpoints.markNoticeRead)
const createInstruction = vi.mocked(endpoints.createInstruction)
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
  createInstruction.mockReset()
  endNoticeHold.mockReset()
  pushMock.mockReset()
  getNotice.mockResolvedValue(noticeRow())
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

  it('发送并继续：调用下指令接口并提示成功', async () => {
    const wrapper = mountNotice()
    await flush()

    await wrapper.find('[data-testid="notice-hold-input"] textarea').setValue('把剩下的测试跑完')
    await wrapper.find('[data-testid="notice-hold-send"]').trigger('click')
    await flush()

    expect(createInstruction).toHaveBeenCalledTimes(1)
    expect(createInstruction).toHaveBeenCalledWith('s-1', '把剩下的测试跑完', true, false)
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

  it('会话行渲染会话信息，点击进入会话详情', async () => {
    const wrapper = mountNotice()
    await flush()

    expect(getClaudeSession).toHaveBeenCalledWith('s-1')
    const row = wrapper.find('[data-testid="notice-session"]')
    expect(row.exists()).toBe(true)
    expect(row.text()).toContain('hermes')
    expect(row.text()).toContain('/x/hermes')
    await row.trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/sessions/s-1')
  })
})
