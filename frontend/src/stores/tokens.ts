// Token 列表 store（api.md 第 6 节）：列表、值守开关与事件策略的共享
// 视图。Token 列表页与收件箱“值守中的 Token”提示条都从这里读；PATCH
// 立即生效，成功后用服务端回应替换行。
import { defineStore } from 'pinia'
import { listTokens, patchToken } from '@/api/endpoints'
import type { TokenItem, TokenPolicyPatch } from '@/api/schema'

interface TokensState {
  items: TokenItem[]
  loading: boolean
  loaded: boolean
}

export const useTokensStore = defineStore('tokens', {
  state: (): TokensState => ({ items: [], loading: false, loaded: false }),

  getters: {
    // watchTokens 是正在值守的有效 Token：吊销的即使残留开关也不再提示。
    watchTokens: (state): TokenItem[] => state.items.filter((it) => it.watch_mode && it.revoked_at === null),
  },

  actions: {
    // load 拉取 Token 列表；已加载过时跳过，force 用于回到列表页刷新。
    async load(force = false): Promise<void> {
      if (this.loading || (this.loaded && !force)) return
      this.loading = true
      try {
        this.items = await listTokens()
        this.loaded = true
      } finally {
        this.loading = false
      }
    },

    // replace 用服务端回应替换一行（不可变更新）。
    replace(item: TokenItem): void {
      this.items = this.items.map((it) => (it.id === item.id ? item : it))
    },

    // setWatchMode 切换值守开关：本地先行让界面立即反馈，失败回滚并
    // 把错误抛给调用方提示。
    async setWatchMode(id: string, on: boolean): Promise<void> {
      const previous = this.items.find((it) => it.id === id)
      if (previous === undefined) return
      this.replace({ ...previous, watch_mode: on })
      try {
        const updated = await patchToken(id, { watch_mode: on })
        this.replace(updated)
      } catch (err) {
        this.replace(previous)
        throw err
      }
    },

    // patchPolicy 保存整张策略（事件接入、挂起时长、值守开关），成功后
    // 立即用服务端回应更新列表。
    async patchPolicy(id: string, patch: TokenPolicyPatch): Promise<TokenItem> {
      const updated = await patchToken(id, patch)
      this.replace(updated)
      return updated
    },

    // disableAllWatch 把当前值守中的 Token 全部关闭（逐个 PATCH）；有
    // 失败时已经成功的保持关闭、失败的由 setWatchMode 回滚，再抛出首个
    // 错误供调用方提示。
    async disableAllWatch(): Promise<void> {
      const targets = [...this.watchTokens]
      const results = await Promise.allSettled(targets.map((it) => this.setWatchMode(it.id, false)))
      const failed = results.find((r) => r.status === 'rejected')
      if (failed !== undefined && failed.status === 'rejected') throw failed.reason
    },

    reset(): void {
      this.items = []
      this.loading = false
      this.loaded = false
    },
  },
})