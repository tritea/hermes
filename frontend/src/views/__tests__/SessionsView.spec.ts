// 会话列表用例（票 06，spec 4.4）：每行分得清、看得出哪里在等——
// 展示名、短标识、子代理标记、状态徽标（读视图校正后的 state）、
// “N 条待处理”徽标（大于 0 才显示）与相对时间（悬停标题保留绝对时间，
// 超过 24 小时回退绝对时间）；ended 行置灰。
//
// 契约（给实现者的 testid 清单）：
//   [data-testid="sessions-row"]      每行根元素；state === 'ended' 时根上
//                                     另带含 “ended” 的修饰类（置灰）
//   [data-testid="sessions-state"]    状态徽标，文案走 sessions.state*
//   [data-testid="sessions-pending"]  待处理徽标，pending_requests > 0 才
//                                     渲染，文案走 sessions.pendingCount
//                                     （zh: “{n} 条待处理”，警示色）
//   [data-testid="sessions-subagent"] 子代理标记，sub_agent 为 true 才渲染
//                                     （文案同 inbox.subAgent）
//   [data-testid="sessions-time"]     相对时间；title 属性保留 formatDate
//                                     的绝对时间
// 列表排序是后端职责（最近活动的在前），前端不测排序。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import SessionsView from '@/views/SessionsView.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { DOMWrapper } from '@vue/test-utils'
import type { SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { formatDate } from '@/utils/format'

vi.mock('@/api/endpoints', () => ({
  listClaudeSessions: vi.fn(),
}))

const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)

// vue-router：行内 van-cell 的 to 跳转由 vant 内部取 router，给个壳。
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: {} }),
  useRouter: () => ({ push: vi.fn() }),
}))

// minutesAgo 造“几分钟前”的活动时间：相对时间按当前时刻计算，fixture
// 必须用相对时间才稳定；一次计算多次复用，避免跨分钟漂移。
function minutesAgo(n: number): string {
  return new Date(Date.now() - n * 60_000).toISOString()
}

// sessionRow 造一条列表条目：字段形态对齐 sessionSummarySchema（票 02 的
// 短标识三元组已有）；pending_requests 是票 06 的新字段。
function sessionRow(overrides: Partial<SessionSummary> = {}): SessionSummary {
  return {
    id: 'sess-a',
    state: 'running',
    project_name: 'hermes',
    cwd: '/x/hermes',
    token_name: '工作机',
    title: '',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    pending_requests: 0,
    last_event_at: minutesAgo(3),
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

// rowOf 按 marker 文本找对应行：断言必须落在具体一行上。
function rowOf(wrapper: ReturnType<typeof mountWithApp>, marker: string): DOMWrapper<Element> {
  const row = wrapper.findAll('[data-testid="sessions-row"]').find((node) => node.text().includes(marker))
  expect(row, `找不到 ${marker} 的会话行（行数 ${wrapper.findAll('[data-testid="sessions-row"]').length}）`).toBeDefined()
  return row!
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  listClaudeSessions.mockReset()
  listClaudeSessions.mockResolvedValue([])
})

describe('SessionsView（票 06）', () => {
  it('行内徽标齐全：展示名、短标识、状态徽标、待处理数与相对时间', async () => {
    const recentIso = minutesAgo(3)
    listClaudeSessions.mockResolvedValue([
      sessionRow({
        id: 'sess-a',
        title: '修复登录页',
        display_name: '修复登录页',
        short_key: 'c3d4',
        state: 'waiting',
        pending_requests: 3,
        last_event_at: recentIso,
      }),
    ])
    const wrapper = mountWithApp(SessionsView)
    await flush()

    const row = rowOf(wrapper, '修复登录页')
    expect(row.text()).toContain('c3d4', '行内要有短标识')
    expect(row.find('[data-testid="sessions-state"]').text()).toBe('等待决策')
    const pending = row.find('[data-testid="sessions-pending"]')
    expect(pending.exists(), 'pending_requests > 0 必须有“N 条待处理”徽标').toBe(true)
    expect(pending.text()).toContain('3 条待处理')
    const time = row.find('[data-testid="sessions-time"]')
    expect(time.exists(), '行内要有相对时间').toBe(true)
    expect(time.text()).toContain('3 分钟前')
    expect(time.attributes('title')).toContain(formatDate(recentIso), '悬停标题保留绝对时间')
    expect(row.find('[data-testid="sessions-subagent"]').exists(), '主会话行没有子代理标记').toBe(false)
  })

  it('子代理标记独立展示；pending_requests 为 0 不渲染待处理徽标', async () => {
    listClaudeSessions.mockResolvedValue([
      sessionRow({
        id: 'sess-b',
        title: '',
        display_name: 'hermes',
        short_key: 'x2y3',
        sub_agent: true,
        state: 'running',
        pending_requests: 0,
        last_event_at: minutesAgo(65),
      }),
    ])
    const wrapper = mountWithApp(SessionsView)
    await flush()

    const row = rowOf(wrapper, 'x2y3')
    const sub = row.find('[data-testid="sessions-subagent"]')
    expect(sub.exists(), 'sub_agent 为 true 的行要有子代理标记').toBe(true)
    expect(sub.text()).toContain('子代理')
    expect(row.find('[data-testid="sessions-pending"]').exists(), '0 条不渲染待处理徽标').toBe(false)
    expect(row.find('[data-testid="sessions-state"]').text()).toBe('进行中')
    expect(row.find('[data-testid="sessions-time"]').text()).toContain('1 小时前')
  })

  it('ended 行置灰，超过 24 小时的时间回退绝对时间，悬停标题保留绝对时间', async () => {
    const oldIso = new Date(Date.now() - 30 * 24 * 60 * 60_000).toISOString()
    listClaudeSessions.mockResolvedValue([
      sessionRow({
        id: 'sess-c',
        display_name: '旧任务',
        short_key: 'k9z8',
        state: 'ended',
        pending_requests: 0,
        last_event_at: oldIso,
      }),
    ])
    const wrapper = mountWithApp(SessionsView)
    await flush()

    const row = rowOf(wrapper, '旧任务')
    expect(row.find('[data-testid="sessions-state"]').text()).toBe('已结束')
    expect(row.classes().some((c) => c.includes('ended')), 'state 为 ended 的行根元素要带置灰修饰类（含 “ended”）').toBe(true)
    const time = row.find('[data-testid="sessions-time"]')
    expect(time.text()).toContain(formatDate(oldIso), '超过 24 小时回退 formatDate')
    expect(time.attributes('title')).toContain(formatDate(oldIso), '悬停标题保留绝对时间')
  })

  it('空列表：沿用 sessions-empty 空态', async () => {
    listClaudeSessions.mockResolvedValue([])
    const wrapper = mountWithApp(SessionsView)
    await flush()
    expect(wrapper.find('[data-testid="sessions-empty"]').exists()).toBe(true)
  })

  it('加载失败：错误空态与重试入口保留', async () => {
    listClaudeSessions.mockRejectedValue(new ApiError(500, 'internal', '服务开小差'))
    const wrapper = mountWithApp(SessionsView)
    await flush(8)
    expect(wrapper.text()).toContain('加载失败')
    expect(wrapper.text()).toContain('重试')
  })
})
