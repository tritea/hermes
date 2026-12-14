// Token 明文的临时保管（api.md 第 6 节：明文只在创建回应里出现一次）：
// 只存内存，不进 localStorage；创建成功页渲染后立即清除。刷新页面即失。
import { defineStore } from 'pinia'
import type { TokenCreated, TokenPurpose } from '@/api/schema'

// TokenDraft 是创建回应的草稿；purpose 是创建页选择的用途（票 31）——
// 服务端创建回应不含 purpose，完成页区分提示语只能靠前端自带。可选：
// 旧调用（不含用途）按 hooks 提示展示。
export interface TokenDraft extends TokenCreated {
  purpose?: TokenPurpose
}

interface TokenDraftState {
  drafts: Record<string, TokenDraft>
}

export const useTokenDraftStore = defineStore('tokenDraft', {
  state: (): TokenDraftState => ({ drafts: {} }),
  actions: {
    set(created: TokenCreated, purpose?: TokenPurpose): void {
      this.drafts = { ...this.drafts, [created.id]: purpose === undefined ? { ...created } : { ...created, purpose } }
    },
    // take 取出并立即清除：明文只消费一次。
    take(id: string): TokenDraft | null {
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
