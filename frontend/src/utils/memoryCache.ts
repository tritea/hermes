// 内存小缓存（remote-agent 票 45，spec 决策 51）：侧栏拉到的数据（文件夹
// 索引、各目录的对话分页）在浏览器内存里缓存一小段时间，切换代理不清空，
// 只在过期或超过条数上限时淘汰——只求“不每次重拉”，不做持久化。
//
// 实现是 Map + 写入时刻：Map 的插入顺序就是“新旧次序”，超限时删第一个键；
// 重复写入同一键先删后插，等于刷新它的新旧次序。时间由注入的 now() 提供，
// 单测用假时钟推进，不依赖墙钟。值按调用方给的引用保存（读取方只读，不做
// 深拷贝——分页数据是只读快照）。

// MemoryCacheOptions 是缓存的两条上限：寿命（毫秒）与条数。now 缺省用
// Date.now（测试可注入假时钟）。
export interface MemoryCacheOptions {
  ttlMs?: number
  maxEntries?: number
  now?: () => number
}

// MemoryCache 是键值小缓存的最小接口。
export interface MemoryCache<K, V> {
  get: (key: K) => V | undefined
  set: (key: K, value: V) => void
  clear: () => void
  size: () => number
}

const DEFAULT_TTL_MS = 60_000
const DEFAULT_MAX_ENTRIES = 200

interface CacheEntry<V> {
  value: V
  storedAt: number
}

// createMemoryCache 按票 45 的默认值（60 秒、200 条）构造一个缓存。
export function createMemoryCache<K, V>(options: MemoryCacheOptions = {}): MemoryCache<K, V> {
  const ttlMs = options.ttlMs ?? DEFAULT_TTL_MS
  const maxEntries = options.maxEntries ?? DEFAULT_MAX_ENTRIES
  const now = options.now ?? Date.now
  // entries 只在本模块内增删；读取返回原值（只读约定）。
  const entries = new Map<K, CacheEntry<V>>()

  return {
    get(key: K): V | undefined {
      const entry = entries.get(key)
      if (entry === undefined) return undefined
      if (now() - entry.storedAt >= ttlMs) {
        entries.delete(key)
        return undefined
      }
      return entry.value
    },
    set(key: K, value: V): void {
      // 先删后插：重复写入刷新新旧次序（淘汰最旧的语义按“最近写入”算）。
      entries.delete(key)
      entries.set(key, { value, storedAt: now() })
      while (entries.size > maxEntries) {
        const oldest = entries.keys().next()
        if (oldest.done === true) break
        entries.delete(oldest.value)
      }
    },
    clear(): void {
      entries.clear()
    },
    size(): number {
      return entries.size
    },
  }
}