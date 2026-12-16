// 内存小缓存（remote-agent 票 45）：侧栏拉到的文件夹索引与各目录的对话
// 分页缓存一小段时间——TTL 60 秒、最多 200 条、超限淘汰最旧的。用注入的
// 时钟驱动过期，不依赖墙钟。
import { describe, expect, it } from 'vitest'
import { createMemoryCache } from '@/utils/memoryCache'

// clock 是可拨的假时钟：now() 的返回值由用例推进。
function clock(start = 1_000_000): { now: () => number; advance: (ms: number) => void } {
  let at = start
  return { now: () => at, advance: (ms) => (at += ms) }
}

describe('createMemoryCache（票 45）', () => {
  it('TTL 内命中，过期后未命中（值不可恢复）', () => {
    const time = clock()
    const cache = createMemoryCache<string, string>({ ttlMs: 60_000, maxEntries: 200, now: time.now })
    cache.set('k', 'v')
    expect(cache.get('k')).toBe('v')
    time.advance(59_999)
    expect(cache.get('k'), 'TTL 内仍命中').toBe('v')
    time.advance(1)
    expect(cache.get('k'), 'TTL 到点即过期').toBeUndefined()
  })

  it('超过条数上限淘汰最旧的条目（新写入不受影响）', () => {
    const time = clock()
    const cache = createMemoryCache<string, number>({ ttlMs: 60_000, maxEntries: 3, now: time.now })
    cache.set('a', 1)
    cache.set('b', 2)
    cache.set('c', 3)
    cache.set('d', 4)
    expect(cache.size()).toBe(3)
    expect(cache.get('a'), '最旧的被淘汰').toBeUndefined()
    expect(cache.get('b')).toBe(2)
    expect(cache.get('d')).toBe(4)
  })

  it('重复写入同一键只占一个位置，并刷新新旧次序', () => {
    const time = clock()
    const cache = createMemoryCache<string, number>({ ttlMs: 60_000, maxEntries: 2, now: time.now })
    cache.set('a', 1)
    cache.set('b', 2)
    cache.set('a', 10)
    cache.set('c', 3)
    expect(cache.get('a'), '刷新过新旧的键不该被淘汰').toBe(10)
    expect(cache.get('b'), '最旧的是 b').toBeUndefined()
  })

  it('clear 清空全部；get 未命中返回 undefined', () => {
    const cache = createMemoryCache<string, string>({ ttlMs: 60_000, maxEntries: 200 })
    expect(cache.get('nope')).toBeUndefined()
    cache.set('k', 'v')
    cache.clear()
    expect(cache.get('k')).toBeUndefined()
    expect(cache.size()).toBe(0)
  })

  it('默认参数是票 45 的规格：TTL 60 秒、上限 200 条', () => {
    const cache = createMemoryCache<string, number>()
    for (let i = 0; i < 250; i += 1) cache.set(`k${i}`, i)
    expect(cache.size()).toBe(200)
    expect(cache.get('k49'), '最早 50 条被淘汰').toBeUndefined()
    expect(cache.get('k50')).toBe(50)
  })
})