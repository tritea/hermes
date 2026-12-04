// 管理员 store 用例（票 14）：用户列表的查询参数、启停就地替换、
// 额度调整、注册开关与审计的元数据列表。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAdminStore } from '@/stores/admin'
import type { AdminUser, AuditItem } from '@/api/schema'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  listAdminUsers: vi.fn(),
  setAdminUserStatus: vi.fn(),
  sendResetEmail: vi.fn(),
  patchAdminUserQuota: vi.fn(),
  getAdminSettings: vi.fn(),
  patchAdminSettings: vi.fn(),
  listAdminAudit: vi.fn(),
  getAdminStats: vi.fn(),
}))

const listAdminUsers = vi.mocked(endpoints.listAdminUsers)
const setAdminUserStatus = vi.mocked(endpoints.setAdminUserStatus)
const patchAdminUserQuota = vi.mocked(endpoints.patchAdminUserQuota)
const patchAdminSettings = vi.mocked(endpoints.patchAdminSettings)
const listAdminAudit = vi.mocked(endpoints.listAdminAudit)
const getAdminStats = vi.mocked(endpoints.getAdminStats)
const getAdminSettings = vi.mocked(endpoints.getAdminSettings)

function userRow(overrides: Partial<AdminUser> = {}): AdminUser {
  return {
    id: 'u-1',
    email: 'u@example.com',
    role: 'user',
    status: 'active',
    created_at: '2026-01-01T00:00:00Z',
    last_login_at: null,
    max_tokens: null,
    max_holds: null,
    ...overrides,
  }
}

function auditRow(action: string): AuditItem {
  return { action, target_type: 'user', target_id: 'u-1', ip: '127.0.0.1', created_at: '2026-01-01T00:00:00Z' }
}

beforeEach(() => {
  setActivePinia(createPinia())
  listAdminUsers.mockReset()
  setAdminUserStatus.mockReset()
  patchAdminUserQuota.mockReset()
  patchAdminSettings.mockReset()
  listAdminAudit.mockReset()
  getAdminStats.mockReset()
  getAdminSettings.mockReset()
})

describe('admin store', () => {
  it('fetchUsers 拉列表并记总数；查询参数生效', async () => {
    listAdminUsers.mockResolvedValue({ items: [userRow()], total: 7 })
    const store = useAdminStore()
    await store.fetchUsers({ q: 'seek', status: 'active', page: 2 })

    expect(listAdminUsers).toHaveBeenCalledWith({ q: 'seek', status: 'active', page: 2, limit: 20 })
    expect(store.users).toHaveLength(1)
    expect(store.usersTotal).toBe(7)
  })

  it('fetchUsers 空查询不带过滤参数', async () => {
    listAdminUsers.mockResolvedValue({ items: [], total: 0 })
    const store = useAdminStore()
    await store.fetchUsers()

    expect(listAdminUsers).toHaveBeenCalledWith({ q: undefined, status: undefined, page: 1, limit: 20 })
  })

  it('setStatus 成功后就地替换用户视图', async () => {
    const updated = userRow({ status: 'disabled' })
    setAdminUserStatus.mockResolvedValue(updated)
    const store = useAdminStore()
    store.users = [userRow()]

    await store.setStatus('u-1', 'disabled')

    expect(setAdminUserStatus).toHaveBeenCalledWith('u-1', 'disabled')
    expect(store.users[0]?.status).toBe('disabled')
  })

  it('patchQuota 成功后就地替换；null 表示清空跟全局默认', async () => {
    const updated = userRow({ max_tokens: 5, max_holds: null })
    patchAdminUserQuota.mockResolvedValue(updated)
    const store = useAdminStore()
    store.users = [userRow()]

    await store.patchQuota('u-1', { max_tokens: 5, max_holds: null })

    expect(patchAdminUserQuota).toHaveBeenCalledWith('u-1', { max_tokens: 5, max_holds: null })
    expect(store.users[0]?.max_tokens).toBe(5)
    expect(store.users[0]?.max_holds).toBeNull()
  })

  it('setRegistrationMode 更新就地入账', async () => {
    patchAdminSettings.mockResolvedValue({ registration_mode: 'closed' })
    const store = useAdminStore()
    store.settings = { registration_mode: 'open' }

    const result = await store.setRegistrationMode('closed')

    expect(result.registration_mode).toBe('closed')
    expect(store.settings?.registration_mode).toBe('closed')
  })

  it('fetchAudit 拉审计条目与总数', async () => {
    listAdminAudit.mockResolvedValue({ items: [auditRow('admin.quota_changed')], total: 1 })
    const store = useAdminStore()

    await store.fetchAudit(1, 'admin.quota_changed')

    expect(listAdminAudit).toHaveBeenCalledWith(1, 20, 'admin.quota_changed')
    expect(store.audit[0]?.action).toBe('admin.quota_changed')
    expect(store.audit[0]).not.toHaveProperty('meta')
    expect(store.auditTotal).toBe(1)
  })

  it('fetchStats 拉汇总统计', async () => {
    getAdminStats.mockResolvedValue({ users: 3, requests: 12, pending_holds: 1 })
    const store = useAdminStore()

    await store.fetchStats()

    expect(store.stats).toEqual({ users: 3, requests: 12, pending_holds: 1 })
  })

  it('fetchSettings 拉注册开关', async () => {
    getAdminSettings.mockResolvedValue({ registration_mode: 'open' })
    const store = useAdminStore()

    await store.fetchSettings()

    expect(store.settings?.registration_mode).toBe('open')
  })
})
