// 会话列表页用例（票 06 → 票 16，spec 决策 23）：/sessions 页与工作台
// 用同一分组列表组件（ChatSessionList），行语义随迁不弱化——展示名、
// 短编号、子代理标记、状态点+词、待处理数点（大于 0 才显示）、相对时间
// （悬停标题保留绝对时间，超过 24 小时回退绝对时间）、ended 行置灰；点行
// 进会话详情（既有导航语义不变）。票 34（spec 决策 42）：行改两行安静
// 结构，待处理数收成名称旁小数字点，悬停 title 保留完整文案。
//
// 契约（给实现者的 testid 清单）：
//   [data-testid="sessions-list"]            页面列表容器（分组列表挂这里）
//   [data-testid="sessions-empty"]           空态
//   [data-testid="chat-session-item"]        分组列表的行（组件契约，见
//                                            ChatSessionList.spec.ts）
//   [data-testid="chat-session-state"]       状态点+状态词，文案走 sessions.state*
//   [data-testid="chat-session-pending"]     待处理数点，pending_requests > 0
//                                            才渲染（点内数字，title=完整文案）
//   [data-testid="chat-session-subagent"]    子代理标记，sub_agent 才渲染
//   [data-testid="chat-session-time"]        相对时间；title 属性保留
//                                            formatDate 的绝对时间
// 列表排序是后端职责（最近活动的在前），前端不测排序。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import SessionsView from '@/views/SessionsView.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'
import type { SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { formatDate } from '@/utils/format'

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

vi.mock('@/api/endpoints', () => ({
  listClaudeSessions: vi.fn(),
  listAgentProxies: vi.fn(),
  createAgentSession: vi.fn(),
  listResumableSessions: vi.fn(),
  listAgentDirs: vi.fn(),
  resumeAgentSession: vi.fn(),
  interruptSession: vi.fn(),
}))

const listClaudeSessions = vi.mocked(endpoints.listClaudeSessions)
const listAgentProxies = vi.mocked(endpoints.listAgentProxies)

// vue-router：分组列表是纯展示组件，点行由页面 router.push 进详情。
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: {}, query: {} }),
  useRouter: () => ({ push: pushMock }),
}))

// minutesAgo 造“几分钟前”的活动时间：相对时间按当前时刻计算，fixture
// 必须用相对时间才稳定；一次计算多次复用，避免跨分钟漂移。
function minutesAgo(n: number): string {
  return new Date(Date.now() - n * 60_000).toISOString()
}

// sessionRow 造一条列表条目：字段形态对齐 sessionSummarySchema。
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
function rowOf(wrapper: VueWrapper, marker: string): DOMWrapper<Element> {
  const row = wrapper.findAll('[data-testid="chat-session-item"]').find((node) => node.text().includes(marker))
  expect(row, `找不到 ${marker} 的会话行（行数 ${wrapper.findAll('[data-testid="chat-session-item"]').length}）`).toBeDefined()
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
  pushMock.mockReset()
  listClaudeSessions.mockReset()
  listClaudeSessions.mockResolvedValue([])
  // 票 17：代理接口不可用（null）时钻取区整体隐藏，页面回落到纯会话列表
  // 形态——本文件的用例都钉在这条降级路径上（钻取层级见
  // SessionsAgentPanel.spec.ts）。
  listAgentProxies.mockReset()
  listAgentProxies.mockResolvedValue(null)
})

describe('SessionsView 分组列表（票 16，spec 决策 23）', () => {
  it('会话列表用工作台分组组件：组头按 cwd 分组，行内要素随迁', async () => {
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

    // 分组形态：同工作台（组头 = 路径末段 + 会话数）。
    const group = wrapper.find('[data-testid="chat-session-group"]')
    expect(group.exists(), '/sessions 页要用分组列表组件').toBe(true)
    expect(wrapper.find('[data-testid="chat-session-group-label"]').text()).toBe('hermes')
    expect(wrapper.find('[data-testid="chat-session-group-count"]').text()).toBe('1')

    const row = rowOf(wrapper, '修复登录页')
    expect(row.text()).toContain('c3d4', '行内要有短标识')
    expect(row.find('[data-testid="chat-session-state"]').text()).toBe('等你确认')
    const pending = row.find('[data-testid="chat-session-pending"]')
    expect(pending.exists(), 'pending_requests > 0 必须有待处理数点').toBe(true)
    // 点内是数字本身；完整“N 条待处理”文案在悬停 title（票 34）。
    expect(pending.text()).toBe('3')
    expect(pending.attributes('title')).toContain('3 条待处理')
    const time = row.find('[data-testid="chat-session-time"]')
    expect(time.exists(), '行内要有相对时间').toBe(true)
    expect(time.text()).toContain('3 分钟前')
    // 悬停时刻在相对时间元素上（票 34：时间收进行首右侧），与工作台组件契约一致。
    expect(time.attributes('title')).toContain(formatDate(recentIso), '悬停标题保留绝对时间')
    expect(row.find('[data-testid="chat-session-subagent"]').exists(), '主会话行没有子代理标记').toBe(false)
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
    const sub = row.find('[data-testid="chat-session-subagent"]')
    expect(sub.exists(), 'sub_agent 为 true 的行要有子代理标记').toBe(true)
    expect(sub.text()).toContain('子任务')
    expect(row.find('[data-testid="chat-session-pending"]').exists(), '0 条不渲染待处理徽标').toBe(false)
    expect(row.find('[data-testid="chat-session-state"]').text()).toBe('正在工作')
    expect(row.find('[data-testid="chat-session-time"]').text()).toContain('1 小时前')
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
    expect(row.find('[data-testid="chat-session-state"]').text()).toBe('已结束')
    expect(row.classes().some((c) => c.includes('ended')), 'state 为 ended 的行根元素要带置灰修饰类（含 “ended”）').toBe(true)
    const time = row.find('[data-testid="chat-session-time"]')
    expect(time.text()).toContain(formatDate(oldIso), '超过 24 小时回退 formatDate')
    // 悬停时刻在相对时间元素上（票 34：时间收进行首右侧），与工作台组件契约一致。
    expect(time.attributes('title')).toContain(formatDate(oldIso), '悬停标题保留绝对时间')
  })

  it('点行进会话详情（既有导航语义）：push /sessions/{id}', async () => {
    listClaudeSessions.mockResolvedValue([sessionRow({ id: 'sess-a' })])
    const wrapper = mountWithApp(SessionsView)
    await flush()

    await rowOf(wrapper, 'hermes').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/sessions/sess-a')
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
