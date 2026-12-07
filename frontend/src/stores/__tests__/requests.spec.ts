// 收件箱 store 用例：全量拉取、request.created/updated 增量、决策成功与
// 409 request_not_pending 的收卡路径、畸形事件载荷被忽略。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { ApiError } from '@/api/client'
import { useRequestsStore } from '@/stores/requests'
import { StreamEventType } from '@/api/schema'
import type { RequestSummary, StreamEvent } from '@/api/schema'

vi.mock('@/api/endpoints', () => ({
  listRequests: vi.fn(),
  submitDecision: vi.fn(),
}))

import { listRequests, submitDecision } from '@/api/endpoints'

const mocked = {
  listRequests: vi.mocked(listRequests),
  submitDecision: vi.mocked(submitDecision),
}

function summary(id: string, status = 'pending'): RequestSummary {
  return {
    id,
    kind: 'permission',
    status,
    tool_name: 'Bash',
    summary: 'npm test',
    created_at: '2026-01-01T00:00:00Z',
    session: { id: 's1', project_name: 'hermes', cwd: '/x/hermes', state: 'waiting', title: '', short_key: 'c3d4', sub_agent: false },
    token: { id: 'u1', name: '工作笔记本' },
    wait_until: null,
    seconds_left: 100,
  }
}

function event(type: string, payload: unknown, seq = 1): StreamEvent {
  return { seq, type, ref_id: 'r1', payload, created_at: '2026-01-01T00:00:00Z' }
}

describe('requests store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('refreshPending 拉取 pending 列表并落状态', async () => {
    mocked.listRequests.mockResolvedValue([summary('r1'), summary('r2')])
    const store = useRequestsStore()

    await store.refreshPending()

    expect(mocked.listRequests).toHaveBeenCalledWith('pending', 1, 50)
    expect(store.items.map((it) => it.id)).toEqual(['r1', 'r2'])
    expect(store.loadedOnce).toBe(true)
    expect(store.loading).toBe(false)
  })

  it('request.created 前插新卡片；重复 id 不重复插入', () => {
    const store = useRequestsStore()
    store.items = [summary('r1')]

    store.applyEvent(event(StreamEventType.RequestCreated, summary('r2')))
    expect(store.items.map((it) => it.id)).toEqual(['r2', 'r1'])

    store.applyEvent(event(StreamEventType.RequestCreated, summary('r1'), 2))
    expect(store.items.map((it) => it.id)).toEqual(['r2', 'r1'])
  })

  it('request.updated 状态离开 pending 就收走卡片；还在 pending 就原位更新', () => {
    const store = useRequestsStore()
    store.items = [summary('r1'), summary('r2')]

    store.applyEvent(event(StreamEventType.RequestUpdated, summary('r1', 'denied')))
    expect(store.items.map((it) => it.id)).toEqual(['r2'])

    const bumped = { ...summary('r2'), seconds_left: 5 }
    store.applyEvent(event(StreamEventType.RequestUpdated, bumped, 3))
    expect(store.items).toHaveLength(1)
    expect(store.items[0]?.seconds_left).toBe(5)
  })

  it('载荷不合摘要 schema 的事件被忽略（向前兼容）', () => {
    const store = useRequestsStore()
    store.applyEvent(event(StreamEventType.RequestCreated, { unexpected: true }))
    store.applyEvent(event(StreamEventType.RequestUpdated, null))
    expect(store.items).toHaveLength(0)
  })

  it('其它类型事件不进入收件箱', () => {
    const store = useRequestsStore()
    store.applyEvent(event(StreamEventType.NoticeCreated, { title: 'x' }))
    expect(store.items).toHaveLength(0)
  })

  it('decide 成功提交并收走卡片', async () => {
    mocked.submitDecision.mockResolvedValue({ status: 'approved', response_status: 'sent' })
    const store = useRequestsStore()
    store.items = [summary('r1')]

    const outcome = await store.decide('r1', { type: 'allow' })

    expect(outcome).toBe('ok')
    expect(mocked.submitDecision).toHaveBeenCalledWith('r1', { type: 'allow' })
    expect(store.items).toHaveLength(0)
  })

  it('decide 收到 409 request_not_pending 返回 conflict 并收卡', async () => {
    mocked.submitDecision.mockRejectedValue(new ApiError(409, 'request_not_pending', '请求已经结束，不再接受决策'))
    const store = useRequestsStore()
    store.items = [summary('r1')]

    const outcome = await store.decide('r1', { type: 'deny', message: '先不要' })

    expect(outcome).toBe('conflict')
    expect(store.items).toHaveLength(0)
  })

  it('decide 其它错误原样抛出，卡片保留', async () => {
    mocked.submitDecision.mockRejectedValue(new ApiError(429, 'rate_limited', '太快了'))
    const store = useRequestsStore()
    store.items = [summary('r1')]

    await expect(store.decide('r1', { type: 'allow' })).rejects.toMatchObject({ code: 'rate_limited' })
    expect(store.items).toHaveLength(1)
  })
})
