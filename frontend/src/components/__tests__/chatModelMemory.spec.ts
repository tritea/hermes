// 每台助手上次选择的本地记忆（票 58，计划 §4.3）：单键一张表、带版本前缀；
// 解析失败按空处理；读写都是纯函数 + 注入 Storage——测试不碰真 localStorage。
import { describe, expect, it } from 'vitest'
import {
  CHAT_MODEL_MEMORY_KEY,
  readChatModelMemory,
  writeChatModelMemory,
} from '@/components/chatModelMemory'

// memoryStorage 是最小的 Storage 替身：够用的 getItem/setItem/removeItem。
function memoryStorage(seed: Record<string, string> = {}): Storage {
  const table = new Map(Object.entries(seed))
  return {
    get length() {
      return table.size
    },
    clear: () => table.clear(),
    getItem: (key: string) => table.get(key) ?? null,
    key: (index: number) => [...table.keys()][index] ?? null,
    removeItem: (key: string) => {
      table.delete(key)
    },
    setItem: (key: string, value: string) => {
      table.set(key, value)
    },
  }
}

describe('chatModelMemory（票 58）', () => {
  it('写一台助手的选择，读回来；键是带版本前缀的单键表', () => {
    const storage = memoryStorage()
    writeChatModelMemory(storage, 'ag-1', { model: 'sonnet', effort: 'high' })

    expect(readChatModelMemory(storage, 'ag-1')).toEqual({ model: 'sonnet', effort: 'high' })
    const raw = storage.getItem(CHAT_MODEL_MEMORY_KEY)
    expect(raw).not.toBeNull()
    expect(JSON.parse(raw as string)).toEqual({ 'ag-1': { model: 'sonnet', effort: 'high' } })
  })

  it('写第二台助手不丢第一台（不可变合并）', () => {
    const storage = memoryStorage()
    writeChatModelMemory(storage, 'ag-1', { model: 'sonnet', effort: '' })
    writeChatModelMemory(storage, 'ag-2', { model: 'opus', effort: 'max' })

    expect(readChatModelMemory(storage, 'ag-1')).toEqual({ model: 'sonnet', effort: '' })
    expect(readChatModelMemory(storage, 'ag-2')).toEqual({ model: 'opus', effort: 'max' })
  })

  it('没有记录、损坏 JSON、条目形状不对都按空处理', () => {
    expect(readChatModelMemory(memoryStorage(), 'ag-1')).toBeUndefined()
    expect(readChatModelMemory(memoryStorage({ [CHAT_MODEL_MEMORY_KEY]: '{oops' }), 'ag-1')).toBeUndefined()
    expect(
      readChatModelMemory(memoryStorage({ [CHAT_MODEL_MEMORY_KEY]: '{"ag-1":{"model":3}}' }), 'ag-1'),
    ).toBeUndefined()
    expect(
      readChatModelMemory(memoryStorage({ [CHAT_MODEL_MEMORY_KEY]: '["nope"]' }), 'ag-1'),
    ).toBeUndefined()
  })

  it('没有 Storage（隐私模式等）时不抛错，读写都是空操作', () => {
    expect(readChatModelMemory(undefined, 'ag-1')).toBeUndefined()
    expect(() => writeChatModelMemory(undefined, 'ag-1', { model: 'x', effort: '' })).not.toThrow()
  })

  it('写入空取值也保留（“默认”是一次有效选择）', () => {
    const storage = memoryStorage()
    writeChatModelMemory(storage, 'ag-1', { model: 'default', effort: '' })
    expect(readChatModelMemory(storage, 'ag-1')).toEqual({ model: 'default', effort: '' })
  })
})