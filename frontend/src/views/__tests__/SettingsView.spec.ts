// 设置页通知渠道用例（票 13）：读取设置渲染开关、邮件开关走 PATCH、
// 推送开启走登记链、服务端未配置推送（unavailable）与浏览器不支持
// （unsupported）时优雅降级（开关回弹 + 提示，不报错）、接口失败回滚。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SettingsView from '@/views/SettingsView.vue'
import { mountWithApp } from '@/test-utils/mount'
import { useAuthStore } from '@/stores/auth'
import * as endpoints from '@/api/endpoints'
import {
  enablePush as realEnablePush,
  disablePush as realDisablePush,
  devicePushRegistered as realDevicePushRegistered,
  pushErrorHint as realPushErrorHint,
} from '@/push/enroll'
import type { UserSettings } from '@/api/schema'

vi.mock('@/api/endpoints', () => ({
  getSettings: vi.fn(),
  patchSettings: vi.fn(),
  // 设置页现在会加载接入列表（静音来源多选）。
  listTokens: vi.fn().mockResolvedValue([]),
}))

vi.mock('@/push/enroll', () => ({
  enablePush: vi.fn(),
  disablePush: vi.fn(),
  devicePushRegistered: vi.fn(),
  pushErrorHint: vi.fn(),
}))

const getSettings = vi.mocked(endpoints.getSettings)
const patchSettings = vi.mocked(endpoints.patchSettings)
const enablePush = vi.mocked(realEnablePush)
const disablePush = vi.mocked(realDisablePush)
const devicePushRegistered = vi.mocked(realDevicePushRegistered)
const pushErrorHint = vi.mocked(realPushErrorHint)

function settingsRow(overrides: Partial<UserSettings> = {}): UserSettings {
  return {
    notify_email: false,
    notify_push: false,
    grace_seconds: 15,
    wait_seconds: 300,
    notify_hourly_cap: 30,
    followup_seconds: 60,
    deny_on_timeout: false,
    deny_message: '',
    instruction_ttl_hours: 72,
    locale: 'zh-CN',
    quiet_start: '',
    quiet_end: '',
    quiet_tz: 'Asia/Shanghai',
    muted_token_ids: [],
    near_timeout_reminder: true,
    reject_templates: [],
    instruction_templates: [],
    turn_notice_idle_minutes: 10,
    ...overrides,
  }
}

function toggle(wrapper: VueWrapper, testId: string) {
  return wrapper.find(`[data-testid="${testId}"]`)
}

async function flush(times = 3): Promise<void> {
  for (let i = 0; i < times; i++) await vi.dynamicImportSettled?.()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

beforeEach(() => {
  enablePush.mockReset()
  disablePush.mockReset()
  devicePushRegistered.mockReset()
  pushErrorHint.mockReset()
  pushErrorHint.mockReturnValue(null)
  setActivePinia(createPinia())
  getSettings.mockReset()
  patchSettings.mockReset()
  enablePush.mockReset()
  disablePush.mockReset()
})

describe('SettingsView 通知渠道', () => {
  it('读取设置后渲染两个开关的初始状态', async () => {
    getSettings.mockResolvedValue(settingsRow({ notify_email: true }))
    const wrapper = mountWithApp(SettingsView)
    await flush()

    expect(toggle(wrapper, 'settings-email-toggle').attributes('aria-checked')).toBe('true')
    expect(toggle(wrapper, 'settings-push-toggle').attributes('aria-checked')).toBe('false')
  })

  it('邮箱渲染在 value 槽：与标题同行，单行标记', async () => {
    getSettings.mockResolvedValue(settingsRow())
    const auth = useAuthStore()
    auth.user = {
      id: 'u1',
      email: 'a-very-long-local-part@example.com',
      role: 'user',
      status: 'active',
      email_verified: true,
      created_at: '2026-01-01T00:00:00Z',
      settings: settingsRow(),
    }
    const wrapper = mountWithApp(SettingsView)
    await flush()

    const cell = wrapper.find('[data-testid="settings-email"]')
    const value = cell.find('.van-cell__value')
    expect(value.exists()).toBe(true)
    expect(value.text()).toBe('a-very-long-local-part@example.com')
    expect(cell.find('.van-cell__label').exists()).toBe(false)
    expect(cell.classes()).toContain('settings-page__email-cell')
  })

  it('打开邮件开关走 PATCH notify_email', async () => {
    getSettings.mockResolvedValue(settingsRow())
    patchSettings.mockImplementation((update) => Promise.resolve(settingsRow(update)))
    const wrapper = mountWithApp(SettingsView)
    await flush()

    await toggle(wrapper, 'settings-email-toggle').trigger('click')
    await flush()
    expect(patchSettings).toHaveBeenCalledWith({ notify_email: true })
  })

  it('推送开关反映本设备登记状态：账号级 notify_push 不再左右开关', async () => {
    getSettings.mockResolvedValue(settingsRow({ notify_push: true }))
    devicePushRegistered.mockResolvedValue(false)
    const wrapper = mountWithApp(SettingsView)
    await flush()
    expect(toggle(wrapper, 'settings-push-toggle').attributes('aria-checked')).toBe('false')
  })

  it('打开推送开关只登记本设备，不 PATCH notify_push', async () => {
    getSettings.mockResolvedValue(settingsRow({ notify_push: false }))
    devicePushRegistered.mockResolvedValue(false)
    patchSettings.mockImplementation((update) => Promise.resolve(settingsRow(update)))
    const wrapper = mountWithApp(SettingsView)
    await flush()

    enablePush.mockResolvedValue('enabled')
    await toggle(wrapper, 'settings-push-toggle').trigger('click')
    await flush()
    expect(enablePush).toHaveBeenCalledTimes(1)
    expect(patchSettings).not.toHaveBeenCalled()
    expect(toggle(wrapper, 'settings-push-toggle').attributes('aria-checked')).toBe('true')
  })

  it('服务端未配置推送（unavailable）：开关回弹、不 PATCH、有提示', async () => {
    getSettings.mockResolvedValue(settingsRow())
    const wrapper = mountWithApp(SettingsView)
    await flush()

    enablePush.mockResolvedValueOnce('unavailable')
    await toggle(wrapper, 'settings-push-toggle').trigger('click')
    await flush()
    expect(patchSettings).not.toHaveBeenCalled()
    // Vant 的 toast 渲染在 document.body：整页文本断言。
    expect(document.body.textContent).toContain('服务端未启用浏览器推送')
    expect(toggle(wrapper, 'settings-push-toggle').attributes('aria-checked')).toBe('false')
  })

  it('浏览器不支持推送（unsupported）：开关回弹并有提示', async () => {
    getSettings.mockResolvedValue(settingsRow())
    const wrapper = mountWithApp(SettingsView)
    await flush()

    enablePush.mockResolvedValueOnce('unsupported')
    await toggle(wrapper, 'settings-push-toggle').trigger('click')
    await flush()
    expect(patchSettings).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('当前浏览器不支持推送')
  })

  it('PATCH 失败时开关回滚', async () => {
    getSettings.mockResolvedValue(settingsRow())
    patchSettings.mockRejectedValueOnce(new Error('network down'))
    const wrapper = mountWithApp(SettingsView)
    await flush()

    await toggle(wrapper, 'settings-email-toggle').trigger('click')
    await flush()
    expect(toggle(wrapper, 'settings-email-toggle').attributes('aria-checked')).toBe('false')
  })

  it('移除“在电脑前判定”，新增通知节流上限（10–200）', async () => {
    getSettings.mockResolvedValue(settingsRow())
    const wrapper = mountWithApp(SettingsView)
    await flush()

    expect(wrapper.find('[data-testid="settings-presence_seconds"]').exists()).toBe(false)
    const cap = wrapper.find('[data-testid="settings-notify_hourly_cap"]')
    expect(cap.exists()).toBe(true)
    expect((cap.find('input').element as HTMLInputElement).value).toBe('30')
  })

  it('通知节流上限失焦即 PATCH notify_hourly_cap', async () => {
    getSettings.mockResolvedValue(settingsRow())
    patchSettings.mockImplementation((update) => Promise.resolve(settingsRow(update)))
    const wrapper = mountWithApp(SettingsView)
    await flush()

    const input = wrapper.find('[data-testid="settings-notify_hourly_cap"] input')
    await input.setValue('45')
    await input.trigger('blur')
    await flush()
    expect(patchSettings).toHaveBeenCalledWith({ notify_hourly_cap: 45 })
  })

  it('通知节流上限越界不提交并提示范围', async () => {
    getSettings.mockResolvedValue(settingsRow())
    const wrapper = mountWithApp(SettingsView)
    await flush()

    const input = wrapper.find('[data-testid="settings-notify_hourly_cap"] input')
    await input.setValue('5')
    await input.trigger('blur')
    await flush()
    expect(patchSettings).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('请输入 10 到 200 之间的整数')
  })

  it('数字输入各带一句后果说明（票 18，spec 决策 29）', async () => {
    getSettings.mockResolvedValue(settingsRow())
    const wrapper = mountWithApp(SettingsView)
    await flush()

    const hints = wrapper.findAll('[data-testid="settings-field-hint"]')
    expect(hints.length, '每个数字字段下方都有后果说明').toBeGreaterThanOrEqual(6)
    expect(wrapper.text()).toContain('0 表示每轮都提醒')
  })

  it('关闭推送开关只撤销本设备，不 PATCH', async () => {
    getSettings.mockResolvedValue(settingsRow({ notify_push: true }))
    devicePushRegistered.mockResolvedValue(true)
    patchSettings.mockImplementation((update) => Promise.resolve(settingsRow(update)))
    const wrapper = mountWithApp(SettingsView)
    await flush()

    disablePush.mockResolvedValue(undefined)
    await toggle(wrapper, 'settings-push-toggle').trigger('click')
    await flush()
    expect(disablePush).toHaveBeenCalledTimes(1)
    expect(patchSettings).not.toHaveBeenCalled()
    expect(toggle(wrapper, 'settings-push-toggle').attributes('aria-checked')).toBe('false')
  })

})

describe('SettingsView 快捷文案模板（票 P2-04）', () => {
  it('渲染已有模板；添加一条并失焦后整组 PATCH', async () => {
    getSettings.mockResolvedValue(settingsRow({ reject_templates: ['旧模板'] }))
    patchSettings.mockImplementation((update) => Promise.resolve(settingsRow(update)))
    const wrapper = mountWithApp(SettingsView)
    await flush()

    const rows = () => wrapper.findAll('[data-testid="reject_templates-row"]')
    expect(rows()).toHaveLength(1)
    expect((rows()[0]!.find('input').element as HTMLInputElement).value).toBe('旧模板')

    await wrapper.find('[data-testid="reject_templates-add"]').trigger('click')
    expect(rows()).toHaveLength(2)
    // 空行不提交。
    expect(patchSettings).not.toHaveBeenCalled()

    const input = rows()[1]!.find('input')
    await input.setValue('先不要，改完样式再跑')
    await input.trigger('blur')
    await flush()
    expect(patchSettings).toHaveBeenCalledWith({
      reject_templates: ['旧模板', '先不要，改完样式再跑'],
    })
  })

  it('删除一条立即保存；指令模板同样可编辑', async () => {
    getSettings.mockResolvedValue(
      settingsRow({ reject_templates: ['一', '二'], instruction_templates: ['旧指令'] }),
    )
    // PATCH 回应带上指令模板，后续编辑仍从服务端状态出发。
    patchSettings.mockImplementation((update) =>
      Promise.resolve(settingsRow({ reject_templates: ['二'], instruction_templates: ['旧指令'], ...update })),
    )
    const wrapper = mountWithApp(SettingsView)
    await flush()

    await wrapper.findAll('[data-testid="reject_templates-remove"]')[0]!.trigger('click')
    await flush()
    expect(patchSettings).toHaveBeenCalledWith({ reject_templates: ['二'] })

    const instructionInput = wrapper.find('[data-testid="instruction_templates-editor"] input')
    await instructionInput.setValue('跑一遍测试')
    await instructionInput.trigger('blur')
    await flush()
    expect(patchSettings).toHaveBeenCalledWith({ instruction_templates: ['跑一遍测试'] })
  })

  it('满 10 条后“添加”禁用', async () => {
    const ten = Array.from({ length: 10 }, (_, i) => `模板 ${i}`)
    getSettings.mockResolvedValue(settingsRow({ reject_templates: ten }))
    const wrapper = mountWithApp(SettingsView)
    await flush()

    const add = wrapper.find('[data-testid="reject_templates-add"]')
    expect(add.attributes('disabled')).toBeDefined()
  })
})
