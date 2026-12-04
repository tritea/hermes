// 会话详情用例（票 14）：详情摘要（状态、来源 Token、排队数）与事件
// 时间线 tab（只含元数据：事件名、处理结果、HTTP 状态、延迟）。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import SessionDetailView from '@/views/SessionDetailView.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { SessionDetail, SessionEvent } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'

vi.mock('@/api/endpoints', () => ({
  getClaudeSession: vi.fn(),
  listInstructions: vi.fn(),
  createInstruction: vi.fn(),
  cancelInstruction: vi.fn(),
  listSessionEvents: vi.fn(),
}))

const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const listInstructions = vi.mocked(endpoints.listInstructions)
const listSessionEvents = vi.mocked(endpoints.listSessionEvents)

// vue-router 的 useRoute/useRouter：详情页从路由取会话 ID 并提供返回。
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: 'sess-1' } }),
  useRouter: () => ({ push: vi.fn() }),
}))

function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'sess-1',
    state: 'running',
    project_name: 'hermes',
    cwd: '/x/hermes',
    token_name: '工作机',
    queued_instructions: 2,
    last_event_at: '2026-01-02T00:00:00Z',
    created_at: '2026-01-01T00:00:00Z',
    first_seen_at: '2026-01-01T00:00:00Z',
    ended_at: null,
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

beforeEach(() => {
  setActivePinia(createPinia())
  getClaudeSession.mockReset()
  listInstructions.mockReset()
  listSessionEvents.mockReset()
  getClaudeSession.mockResolvedValue(detailRow())
  listInstructions.mockResolvedValue([])
})

describe('SessionDetailView', () => {
  it('渲染会话摘要：状态、来源 Token 与排队指令数', async () => {
    const wrapper = mountWithApp(SessionDetailView)
    await flush()

    expect(wrapper.find('[data-testid="session-state"]').text()).toContain('进行中')
    expect(wrapper.text()).toContain('工作机')
    expect(wrapper.find('[data-testid="session-queued"]').text()).toContain('2')
  })

  it('时间线 tab 只渲染元数据，不含载荷内容', async () => {
    listSessionEvents.mockResolvedValue([eventRow()])
    const wrapper = mountWithApp(SessionDetailView)
    await flush()

    // 时间线随 tab 首次进入拉取。
    const tabs = wrapper.findAll('.van-tab')
    await tabs.at(1)!.trigger('click')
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

  it('没有事件时空态', async () => {
    listSessionEvents.mockResolvedValue([])
    const wrapper = mountWithApp(SessionDetailView)
    await flush()

    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush(6)

    expect(wrapper.find('[data-testid="timeline-empty"]').exists()).toBe(true)
  })

  it('会话 404 时空态', async () => {
    getClaudeSession.mockRejectedValue(new ApiError(404, 'not_found', '会话不存在，或不属于当前用户'))
    const wrapper = mountWithApp(SessionDetailView)
    await flush(8)

    expect(wrapper.text()).toContain('会话不存在')
  })
})
