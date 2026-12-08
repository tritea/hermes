// 提醒 store 用例（票 13）：REST 拉取（load）、notice.created 事件增量
// （新的在前、按 id 去重）、标记已读（本地先行、失败回滚）、reset。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useNoticesStore } from '@/stores/notices'
import { StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import type { NoticeItem } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  listNotices: vi.fn(),
  markNoticeRead: vi.fn(),
}))

const listNotices = vi.mocked(endpoints.listNotices)
const markNoticeRead = vi.mocked(endpoints.markNoticeRead)

function noticeRow(id: string, title: string, read: boolean, holdEndedAt: string | null = null): NoticeItem {
  return {
    id,
    kind: 'turn_finished',
    title,
    body: '第一轮的输出',
    read_at: read ? '2026-01-01T00:00:00Z' : null,
    created_at: '2026-01-01T00:00:00Z',
    session_id: 's-1',
    hold_ended_at: holdEndedAt,
  }
}

function noticeEvent(seq: number, refId: string, payload: unknown): StreamEvent {
  return { seq, type: StreamEventType.NoticeCreated, ref_id: refId, payload, created_at: '2026-01-02T00:00:00Z' }
}

beforeEach(() => {
  setActivePinia(createPinia())
  listNotices.mockReset()
  markNoticeRead.mockReset()
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('notices store', () => {
  it('load 拉取 REST 列表并归一成条目', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', 'hermes', false), noticeRow('n2', '另一会话', true)])
    const store = useNoticesStore()
    await store.load()

    expect(store.items).toHaveLength(2)
    expect(store.items[0]).toMatchObject({ id: 'n1', title: 'hermes', readAt: null, seq: -1 })
    expect(store.items[1]?.readAt).not.toBeNull()
    expect(store.unreadCount).toBe(1)
  })

  it('已加载过再 load 不重复请求；force 才重新拉', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', 'hermes', false)])
    const store = useNoticesStore()
    await store.load()
    await store.load()
    expect(listNotices).toHaveBeenCalledTimes(1)
    await store.load(true)
    expect(listNotices).toHaveBeenCalledTimes(2)
  })

  it('hold_ended_at 归一成 holdEndedAt：REST 行与事件载荷都认', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n1', '到点结束', true, '2026-01-01T00:01:00Z'),
      noticeRow('n2', '仍有指令', true),
    ])
    const store = useNoticesStore()
    await store.load()

    expect(store.items[0]?.holdEndedAt).toBe('2026-01-01T00:01:00Z')
    expect(store.items[1]?.holdEndedAt).toBeNull()

    store.applyEvent(noticeEvent(3, 'n3', { title: '事件到点', hold_ended_at: '2026-01-02T00:01:00Z' }))
    store.applyEvent(noticeEvent(4, 'n4', { title: '事件缺键' }))
    expect(store.items[0]?.holdEndedAt).toBeNull()
    expect(store.items[1]?.holdEndedAt).toBe('2026-01-02T00:01:00Z')
  })

  it('notice.created 事件插到最前，与 REST 行按 id 去重', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', '旧提醒', true)])
    const store = useNoticesStore()
    await store.load()
    store.applyEvent(noticeEvent(7, 'n2', { title: '新提醒' }))
    store.applyEvent(noticeEvent(8, 'n2', { title: '重复事件' }))

    expect(store.items.map((it) => it.id)).toEqual(['n2', 'n1'])
    expect(store.items[0]?.title).toBe('新提醒')
    expect(store.items[0]?.readAt).toBeNull()
    expect(store.items[0]?.seq).toBe(7)
  })

  it('载荷畸形退回空标题条目，不丢事件流', () => {
    const store = useNoticesStore()
    store.applyEvent(noticeEvent(1, 'n1', { title: 42 }))
    expect(store.items).toHaveLength(1)
    expect(store.items[0]?.title).toBe('')
  })

  it('kind 随 REST 行与事件载荷归一（票 P2-02）', () => {
    listNotices.mockResolvedValue([noticeRow('n1', '旧提醒', true)])
    const store = useNoticesStore()
    void store.load().then(() => {
      expect(store.items[0]?.kind).toBe('turn_finished')
    })

    store.applyEvent(noticeEvent(3, 'n2', { kind: 'turn_failed', title: '一轮工作异常结束' }))
    store.applyEvent(noticeEvent(4, 'n3', { kind: 'permission_prompt_seen' }))
    expect(store.items[0]?.kind).toBe('permission_prompt_seen')
    expect(store.items[1]?.kind).toBe('turn_failed')
    // 载荷缺 kind 键时按空串收（未知类型按普通卡片渲染）。
    store.applyEvent(noticeEvent(5, 'n4', { title: '缺 kind' }))
    expect(store.items[0]?.kind).toBe('')
  })

  it('markRead 本地先行并调接口；失败回滚', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', 'hermes', false)])
    const store = useNoticesStore()
    await store.load()

    markNoticeRead.mockResolvedValueOnce(undefined)
    await store.markRead('n1')
    expect(store.items[0]?.readAt).not.toBeNull()
    expect(store.unreadCount).toBe(0)
    expect(markNoticeRead).toHaveBeenCalledWith('n1')

    // 再标一次是幂等空操作（已读不重复请求）。
    await store.markRead('n1')
    expect(markNoticeRead).toHaveBeenCalledTimes(1)
  })

  it('markRead 接口失败时回滚已读状态', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', 'hermes', false)])
    const store = useNoticesStore()
    await store.load()

    markNoticeRead.mockRejectedValueOnce(new Error('network down'))
    await store.markRead('n1')
    expect(store.items[0]?.readAt).toBeNull()
    expect(store.unreadCount).toBe(1)
  })

  it('非 notice.created 事件忽略；reset 清空', () => {
    const store = useNoticesStore()
    store.applyEvent({ seq: 1, type: StreamEventType.SessionUpdated, ref_id: 's1', payload: {}, created_at: '2026-01-01T00:00:00Z' })
    expect(store.items).toHaveLength(0)

    store.applyEvent(noticeEvent(2, 'n2', { title: 'x' }))
    store.reset()
    expect(store.items).toHaveLength(0)
  })
})

describe('notices store 处理 notice.updated（票 08，spec 4.7）', () => {
  // noticeUpdatedEvent 造一条 notice.updated 事件（ref_id 指向既有条目，
  // payload 与 notice.created 同形的摘要视图）。
  function noticeUpdatedEvent(seq: number, refId: string, payload: unknown): StreamEvent {
    return { seq, type: StreamEventType.NoticeUpdated, ref_id: refId, payload, created_at: '2026-01-02T00:00:00Z' }
  }

  it('StreamEventType 封闭词汇含 notice.updated（字面量）', () => {
    expect(StreamEventType.NoticeUpdated).toBe('notice.updated')
  })

  it('按 ref_id 原地更新 readAt/holdEndedAt/session，不重拉列表', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', 'hermes', false)])
    const store = useNoticesStore()
    await store.load()
    expect(listNotices).toHaveBeenCalledTimes(1)

    store.applyEvent(
      noticeUpdatedEvent(9, 'n1', {
        read_at: '2026-01-02T08:00:00Z',
        hold_ended_at: '2026-01-02T07:59:00Z',
        session: { id: 's-1', display_name: '重构收件箱', short_key: 'c3d4', sub_agent: false, exists: true },
      }),
    )
    expect(store.items).toHaveLength(1)
    expect(store.items[0]?.readAt).toBe('2026-01-02T08:00:00Z')
    expect(store.items[0]?.holdEndedAt).toBe('2026-01-02T07:59:00Z')
    expect(store.items[0]?.session?.short_key).toBe('c3d4')
    expect(store.unreadCount).toBe(0)
    expect(listNotices).toHaveBeenCalledTimes(1)
  })

  it('未知 id 忽略', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', 'hermes', false)])
    const store = useNoticesStore()
    await store.load()

    store.applyEvent(noticeUpdatedEvent(3, 'n-unknown', { read_at: '2026-01-02T08:00:00Z' }))
    expect(store.items).toHaveLength(1)
    expect(store.items[0]?.id).toBe('n1')
    expect(store.items[0]?.readAt).toBeNull()
    expect(store.unreadCount).toBe(1)
  })

  it('created 之后紧随 updated：同一事件流里先插入再置已读', () => {
    const store = useNoticesStore()
    store.applyEvent(noticeEvent(1, 'n2', { title: '新提醒' }))
    store.applyEvent(noticeUpdatedEvent(2, 'n2', { read_at: '2026-01-02T08:00:00Z', hold_ended_at: null }))

    expect(store.items.map((it) => it.id)).toEqual(['n2'])
    expect(store.items[0]?.title).toBe('新提醒')
    expect(store.items[0]?.readAt).toBe('2026-01-02T08:00:00Z')
  })
})
