// Token 明文的临时保管（api.md 第 6 节：明文只在创建回应里出现一次）：
// 只存内存，不进 localStorage；创建成功页渲染后立即清除。刷新页面即失。
import { defineStore } from 'pinia'
import type { TokenCreated } from '@/api/schema'

interface TokenDraftState {
  drafts: Record<string, TokenCreated>
}

export const useTokenDraftStore = defineStore('tokenDraft', {
  state: (): TokenDraftState => ({ drafts: {} }),
  actions: {
    set(created: TokenCreated): void {
      this.drafts = { ...this.drafts, [created.id]: created }
    },
    // take 取出并立即清除：明文只消费一次。
    take(id: string): TokenCreated | null {
      const draft = this.drafts[id] ?? null
      if (draft !== null) {
        const next = { ...this.drafts }
        delete next[id]
        this.drafts = next
      }
      return draft
    },
    reset(): void {
      this.drafts = {}
    },
  },
})
