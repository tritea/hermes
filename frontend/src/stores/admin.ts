// 管理员 store（api.md 第 11 节，票 14）：用户列表（搜索/状态过滤/
// 分页）、注册开关、审计与汇总统计。启停、重置邮件与额度调整走一次性
// 调用后刷新列表——管理端的数据以服务端为准，本地只做乐观展示。
import { defineStore } from 'pinia'
import {
  getAdminSettings,
  getAdminStats,
  listAdminAudit,
  listAdminUsers,
  patchAdminSettings,
  patchAdminUserQuota,
  sendResetEmail,
  setAdminUserStatus,
} from '@/api/endpoints'
import type { AdminQuotaPatch } from '@/api/endpoints'
import type { AdminSettings, AdminStats, AdminUser, AuditItem } from '@/api/schema'

interface AdminState {
  users: AdminUser[]
  usersTotal: number
  usersQuery: { q: string; status: string; page: number; limit: number }
  settings: AdminSettings | null
  audit: AuditItem[]
  auditTotal: number
  stats: AdminStats | null
  loading: boolean
}

export const useAdminStore = defineStore('admin', {
  state: (): AdminState => ({
    users: [],
    usersTotal: 0,
    usersQuery: { q: '', status: '', page: 1, limit: 20 },
    settings: null,
    audit: [],
    auditTotal: 0,
    stats: null,
    loading: false,
  }),
  actions: {
    // fetchUsers 按当前查询（可覆盖）拉用户列表。
    async fetchUsers(query?: Partial<AdminState['usersQuery']>): Promise<void> {
      this.usersQuery = { ...this.usersQuery, ...query }
      this.loading = true
      try {
        const { items, total } = await listAdminUsers({
          q: this.usersQuery.q === '' ? undefined : this.usersQuery.q,
          status: this.usersQuery.status === '' ? undefined : this.usersQuery.status,
          page: this.usersQuery.page,
          limit: this.usersQuery.limit,
        })
        this.users = items
        this.usersTotal = total ?? items.length
      } finally {
        this.loading = false
      }
    },
    // setStatus 启停用户（api.md 第 11 节）：成功后以服务端视图就地替换。
    async setStatus(id: string, status: 'active' | 'disabled'): Promise<AdminUser> {
      const updated = await setAdminUserStatus(id, status)
      this.users = this.users.map((u) => (u.id === updated.id ? updated : u))
      return updated
    },
    // resetEmail 触发重置邮件（202；邮件发给用户本人）。
    async resetEmail(id: string): Promise<void> {
      await sendResetEmail(id)
    },
    // patchQuota 调整额度：null 显式清空（跟全局默认）。
    async patchQuota(id: string, patch: AdminQuotaPatch): Promise<AdminUser> {
      const updated = await patchAdminUserQuota(id, patch)
      this.users = this.users.map((u) => (u.id === updated.id ? updated : u))
      return updated
    },
    // fetchSettings 拉注册开关。
    async fetchSettings(): Promise<void> {
      this.settings = await getAdminSettings()
    },
    // setRegistrationMode 更新注册开关并就地入账。
    async setRegistrationMode(mode: 'open' | 'closed'): Promise<AdminSettings> {
      const updated = await patchAdminSettings(mode)
      this.settings = updated
      return updated
    },
    // fetchAudit 拉审计元数据列表（可按动作过滤）。
    async fetchAudit(page = 1, action = ''): Promise<void> {
      const { items, total } = await listAdminAudit(page, 20, action)
      this.audit = items
      this.auditTotal = total ?? items.length
    },
    // fetchStats 拉汇总统计。
    async fetchStats(): Promise<void> {
      this.stats = await getAdminStats()
    },
  },
})
