// 实时事件 store 的单元用例：保序追加、去重、未知类型忽略、
// 容量上界与登出清空。
import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useRealtimeStore } from '@/stores/realtime'
import type { StreamEvent } from '@/api/schema'

function event(seq: number, type = 'request.created'): StreamEvent {
  return { seq, type, ref_id: 'ref-1', payload: { k: 'v' }, created_at: '2026-01-01T00:00:00Z' }
}

describe('realtime store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('appends events in order and tracks lastSeq', () => {
    const store = useRealtimeStore()
    store.apply(event(1))
    store.apply(event(2, 'session.updated'))
    expect(store.events.map((ev) => ev.seq)).toEqual([1, 2])
    expect(store.lastSeq).toBe(2)
  })

  it('ignores events at or below lastSeq', () => {
    const store = useRealtimeStore()
    store.apply(event(2))
    store.apply(event(2))
    store.apply(event(1))
    expect(store.events).toHaveLength(1)
    expect(store.lastSeq).toBe(2)
  })

  it('keeps unknown types out of the way but stores them', () => {
    const store = useRealtimeStore()
    store.apply(event(1, 'mood.updated'))
    expect(store.events).toHaveLength(1)
  })

  it('caps the kept events', () => {
    const store = useRealtimeStore()
    for (let seq = 1; seq <= 205; seq += 1) store.apply(event(seq))
    expect(store.events).toHaveLength(200)
    expect(store.events[0]?.seq).toBe(6)
    expect(store.lastSeq).toBe(205)
  })

  it('applyMany dispatches a page in order and reset clears state', () => {
    const store = useRealtimeStore()
    store.applyMany([event(1), event(2)])
    expect(store.events.map((ev) => ev.seq)).toEqual([1, 2])
    store.reset()
    expect(store.events).toEqual([])
    expect(store.lastSeq).toBe(0)
  })

  it('marks replay events so callers can tell historical catch-up from live events', () => {
    const store = useRealtimeStore()
    store.apply(event(1), true)
    store.apply(event(2))
    expect(store.lastReplaySeq).toBe(1)
    expect(store.isReplay(store.events[0]!)).toBe(true)
    expect(store.isReplay(store.events[1]!)).toBe(false)
    // 补数据越过 2 后，同一 seq 也不会再当新事件提示。
    store.apply(event(2), true)
    expect(store.lastReplaySeq).toBe(2)
    expect(store.isReplay(store.events[1]!)).toBe(true)
    store.reset()
    expect(store.lastReplaySeq).toBe(0)
  })
})
