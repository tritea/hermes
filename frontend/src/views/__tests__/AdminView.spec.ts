// 管理员页用例（票 14）：用户列表渲染、停用确认框列后果、重置邮件、
// 额度弹层的校验与提交、注册开关与审计的元数据列。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import AdminView from '@/views/AdminView.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { AdminUser } from '@/api/schema'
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
const sendResetEmail = vi.mocked(endpoints.sendResetEmail)
const patchAdminUserQuota = vi.mocked(endpoints.patchAdminUserQuota)
const getAdminSettings = vi.mocked(endpoints.getAdminSettings)
const listAdminAudit = vi.mocked(endpoints.listAdminAudit)
const getAdminStats = vi.mocked(endpoints.getAdminStats)
const patchAdminSettings = vi.mocked(endpoints.patchAdminSettings)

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

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function find(wrapper: ReturnType<typeof mountWithApp>, testId: string) {
  return wrapper.find(`[data-testid="${testId}"]`)
}

beforeEach(() => {
  setActivePinia(createPinia())
  listAdminUsers.mockReset()
  setAdminUserStatus.mockReset()
  sendResetEmail.mockReset()
  patchAdminUserQuota.mockReset()
  getAdminSettings.mockReset()
  patchAdminSettings.mockReset()
  getAdminSettings.mockResolvedValue({ registration_mode: 'open' })
})

describe('AdminView 用户列表', () => {
  it('渲染用户行：邮箱、状态与三个操作按钮', async () => {
    listAdminUsers.mockResolvedValue({ items: [userRow()], total: 1 })
    const wrapper = mountWithApp(AdminView)
    await flush()

    expect(find(wrapper, 'admin-users-list').exists()).toBe(true)
    expect(wrapper.text()).toContain('u@example.com')
    expect(wrapper.findAll('[data-testid="admin-toggle-status"]').length).toBe(1)
    expect(wrapper.findAll('[data-testid="admin-reset-email"]').length).toBe(1)
    expect(wrapper.findAll('[data-testid="admin-quota"]').length).toBe(1)
  })

  it('没有用户时空态', async () => {
    listAdminUsers.mockResolvedValue({ items: [], total: 0 })
    const wrapper = mountWithApp(AdminView)
    await flush()

    expect(find(wrapper, 'admin-users-empty').exists()).toBe(true)
  })

  it('停用走确认框并调用 setStatus disabled', async () => {
    listAdminUsers.mockResolvedValue({ items: [userRow()], total: 1 })
    setAdminUserStatus.mockResolvedValue(userRow({ status: 'disabled' }))
    const wrapper = mountWithApp(AdminView)
    await flush()

    await find(wrapper, 'admin-toggle-status').trigger('click')
    await flush(6)
    // Vant 的对话框挂在 document.body：确认框里要列出停用的后果。
    expect(document.body.textContent).toContain('登录与 API Token 立即失效')
    const confirmBtn = [...document.body.querySelectorAll('.van-dialog__confirm')].at(-1) as HTMLButtonElement
    confirmBtn?.click()
    await flush(6)

    expect(setAdminUserStatus).toHaveBeenCalledWith('u-1', 'disabled')
  })

  it('重置邮件按钮调用接口并提示发给本人', async () => {
    listAdminUsers.mockResolvedValue({ items: [userRow()], total: 1 })
    sendResetEmail.mockResolvedValue(undefined)
    const wrapper = mountWithApp(AdminView)
    await flush()

    await find(wrapper, 'admin-reset-email').trigger('click')
    await vi.waitFor(
      () => {
        expect(sendResetEmail).toHaveBeenCalledWith('u-1')
        expect(document.body.textContent).toContain('重置邮件已发给 u@example.com 本人')
      },
      { timeout: 3000 },
    )
  })

  it('额度弹层：合法值提交；超范围被拦下', async () => {
    listAdminUsers.mockResolvedValue({ items: [userRow()], total: 1 })
    patchAdminUserQuota.mockResolvedValue(userRow({ max_tokens: 5 }))
    const wrapper = mountWithApp(AdminView)
    await flush()

    await find(wrapper, 'admin-quota').trigger('click')
    await flush()
    const tokensField = find(wrapper, 'admin-quota-tokens')
    expect(tokensField.exists()).toBe(true)
    const tokensInput = tokensField.find('input')
    expect(tokensInput.exists()).toBe(true)

    // 超范围：21 被拦，不提交。
    await tokensInput.setValue('21')
    await wrapper.find('form').trigger('submit')
    await flush(6)
    expect(patchAdminUserQuota).not.toHaveBeenCalled()

    // 合法值：提交 5。
    await tokensInput.setValue('5')
    await wrapper.find('form').trigger('submit')
    await flush(6)
    expect(patchAdminUserQuota).toHaveBeenCalledWith('u-1', { max_tokens: 5 })
  })
})

describe('AdminView 系统与审计', () => {
  it('系统 tab 渲染注册开关并接受切换', async () => {
    listAdminUsers.mockResolvedValue({ items: [], total: 0 })
    patchAdminSettings.mockResolvedValue({ registration_mode: 'closed' })
    const wrapper = mountWithApp(AdminView)
    await flush()

    await wrapper.findAll('.van-tab').at(1)!.trigger('click')
    await flush()
    const sw = find(wrapper, 'admin-registration-switch')
    expect(sw.exists()).toBe(true)
    await sw.trigger('click')
    await flush(6)
    // 确认框确认（Vant 对话框 teleport 到 body）。
    const confirmBtn = [...document.body.querySelectorAll('.van-dialog__confirm')].at(-1) as HTMLButtonElement
    expect(confirmBtn).not.toBeUndefined()
    confirmBtn?.click()
    await flush(6)
    expect(patchAdminSettings).toHaveBeenCalledWith('closed')
  })

  it('审计 tab 只渲染元数据列（动作、目标、IP、时间）', async () => {
    listAdminUsers.mockResolvedValue({ items: [], total: 0 })
    listAdminAudit.mockResolvedValue({
      items: [{ action: 'user.disabled', target_type: 'user', target_id: 'u-9', ip: '10.0.0.1', created_at: '2026-01-01T00:00:00Z' }],
      total: 1,
    })
    const wrapper = mountWithApp(AdminView)
    await flush()

    await wrapper.findAll('.van-tab').at(2)!.trigger('click')
    await flush(6)

    expect(find(wrapper, 'admin-audit-list').exists()).toBe(true)
    const html = find(wrapper, 'admin-audit-list').html()
    expect(html).toContain('user.disabled')
    expect(html).toContain('u-9')
    expect(html).not.toContain('"meta"')
  })

  it('统计 tab 渲染三个汇总数字', async () => {
    listAdminUsers.mockResolvedValue({ items: [], total: 0 })
    getAdminStats.mockResolvedValue({ users: 3, requests: 12, pending_holds: 2 })
    const wrapper = mountWithApp(AdminView)
    await flush()

    await wrapper.findAll('.van-tab').at(3)!.trigger('click')
    await flush(6)

    const stats = find(wrapper, 'admin-stats')
    expect(stats.exists()).toBe(true)
    expect(stats.text()).toContain('3')
    expect(stats.text()).toContain('12')
    expect(stats.text()).toContain('2')
  })
})
