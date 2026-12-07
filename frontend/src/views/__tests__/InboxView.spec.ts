// 收件箱值守提示条用例（票 03）：存在值守中的 Token 时显示名称与
// “全部关闭”，没有则隐藏；全部关闭逐个 PATCH。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import InboxView from '@/views/InboxView.vue'
import { mountWithApp } from '@/test-utils/mount'
import * as endpoints from '@/api/endpoints'
import type { NoticeItem, TokenItem, TokenPolicy } from '@/api/schema'

vi.mock('@/api/endpoints', () => ({
  listRequests: vi.fn(),
  listNotices: vi.fn(),
  listTokens: vi.fn(),
  patchToken: vi.fn(),
  markNoticeRead: vi.fn(),
  submitDecision: vi.fn(),
  createInstruction: vi.fn(),
  endNoticeHold: vi.fn(),
}))

const listRequests = vi.mocked(endpoints.listRequests)
const listNotices = vi.mocked(endpoints.listNotices)
const listTokens = vi.mocked(endpoints.listTokens)
const patchToken = vi.mocked(endpoints.patchToken)
const markNoticeRead = vi.mocked(endpoints.markNoticeRead)
const createInstruction = vi.mocked(endpoints.createInstruction)
const endNoticeHold = vi.mocked(endpoints.endNoticeHold)

const { pushMock } = vi.hoisted(() => ({ pushMock: vi.fn() }))

// vue-router 的 useRouter（票 01）：点提醒卡片跳详情页 /notices/{id}。
vi.mock('vue-router', () => ({
  useRouter: () => ({ push: pushMock, replace: pushMock }),
}))

const RouterLinkStub = { template: '<a><slot /></a>' }

function policy(overrides: Partial<TokenPolicy> = {}): TokenPolicy {
  return {
    watch_mode: false,
    event_policy: {
      'permission-request': true,
      stop: true,
      'user-prompt-submit': true,
      'session-end': true,
    },
    stop_hold_seconds: 60,
    ...overrides,
  }
}

function tokenRow(id: string, name: string, overrides: Partial<TokenItem> = {}): TokenItem {
  return {
    id,
    name,
    public_id: `pub-${id}`,
    created_at: '2026-01-01T00:00:00Z',
    last_used_at: null,
    revoked_at: null,
    ...policy(),
    ...overrides,
  }
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) await vi.dynamicImportSettled?.()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function noticeRow(id: string, holdEndedAt: string | null, kind = 'turn_finished'): NoticeItem {
  return {
    id,
    kind,
    title: '一轮结束',
    body: '第一轮的输出',
    read_at: null,
    created_at: '2026-01-01T00:00:00Z',
    session_id: 's-1',
    hold_ended_at: holdEndedAt,
  }
}

function mountInbox(): VueWrapper {
  return mountWithApp(InboxView, { global: { stubs: { RouterLink: RouterLinkStub } } }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  listRequests.mockReset()
  listNotices.mockReset()
  listTokens.mockReset()
  patchToken.mockReset()
  markNoticeRead.mockReset()
  createInstruction.mockReset()
  endNoticeHold.mockReset()
  pushMock.mockReset()
  listRequests.mockResolvedValue([])
  listNotices.mockResolvedValue([])
  listTokens.mockResolvedValue([])
})

describe('InboxView 提醒“等待已结束”', () => {
  it('hold_ended_at 非空的提醒带“等待已结束”标签，其余不带', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n1', '2026-01-01T00:01:00Z'),
      noticeRow('n2', null),
    ])
    const wrapper = mountInbox()
    await flush()

    const rows = wrapper.findAll('[data-testid="inbox-notice"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.find('[data-testid="inbox-notice-hold-ended"]').text()).toBe('等待已结束')
    expect(rows[1]?.find('[data-testid="inbox-notice-hold-ended"]').exists()).toBe(false)
  })
})

describe('InboxView 提醒点击进详情（票 01）', () => {
  it('点击提醒卡片：标已读并跳到 /notices/{id}', async () => {
    listNotices.mockResolvedValue([noticeRow('n1', null)])
    const wrapper = mountInbox()
    await flush()

    await wrapper.findAll('[data-testid="inbox-notice"]')[0]!.trigger('click')
    await flush()

    expect(markNoticeRead).toHaveBeenCalledWith('n1')
    expect(pushMock).toHaveBeenCalledWith('/notices/n1')
  })

  it('已读的提醒点击仍跳详情，不再重复标已读', async () => {
    listNotices.mockResolvedValue([{ ...noticeRow('n1', '2026-01-01T00:01:00Z'), read_at: '2026-01-01T00:02:00Z' }])
    const wrapper = mountInbox()
    await flush()

    await wrapper.findAll('[data-testid="inbox-notice"]')[0]!.trigger('click')
    await flush()

    expect(pushMock).toHaveBeenCalledWith('/notices/n1')
    expect(markNoticeRead).not.toHaveBeenCalled()
  })
})

describe('InboxView 值守挂起中的 Stop 待处理', () => {
  it('挂起未结束时在待处理里给出继续输入框，发送调用下指令接口', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n1', null, 'turn_finished'),
    ])
    // 刚结束的一轮（11 分钟窗口内）才算待处理。
    listNotices.mockResolvedValue([{ ...noticeRow('n1', null, 'turn_finished'), created_at: new Date().toISOString() }])
    const wrapper = mountInbox()
    await flush()

    const card = wrapper.find('[data-testid="stop-pending"]')
    expect(card.exists()).toBe(true)
    await card.find('textarea').setValue('把剩下的测试跑完')
    await card.find('[data-testid="stop-pending-send"]').trigger('click')
    await flush()

    expect(createInstruction).toHaveBeenCalledWith('s-1', '把剩下的测试跑完', true, false)
  })

  it('结束等待按钮调用结束接口', async () => {
    listNotices.mockResolvedValue([
      { ...noticeRow('n1', null, 'turn_finished'), created_at: new Date().toISOString() },
    ])
    const wrapper = mountInbox()
    await flush()

    await wrapper.find('[data-testid="stop-pending-end"]').trigger('click')
    await flush()

    expect(endNoticeHold).toHaveBeenCalledWith('n1')
  })

  it('等待已结束的提醒不进入待处理', async () => {
    listNotices.mockResolvedValue([
      { ...noticeRow('n1', '2026-01-01T00:01:00Z', 'turn_finished'), created_at: new Date().toISOString() },
    ])
    const wrapper = mountInbox()
    await flush()

    expect(wrapper.find('[data-testid="stop-pending"]').exists()).toBe(false)
  })
})

describe('InboxView 提醒按 kind 分派（票 P2-02）', () => {
  it('turn_failed 显示红色图标与异常结束文案', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n1', null, 'turn_failed'),
    ])
    const wrapper = mountInbox()
    await flush()

    const row = wrapper.findAll('[data-testid="inbox-notice"]')[0]!
    const icon = row.find('.inbox-notice__icon--failed')
    expect(icon.exists()).toBe(true)
    expect(row.find('.inbox-notice__title--failed').text()).toBe('一轮工作异常结束')
  })

  it('permission_prompt_seen 显示琥珀色图标与“本机有确认在等”文案', async () => {
    listNotices.mockResolvedValue([
      noticeRow('n2', null, 'permission_prompt_seen'),
    ])
    const wrapper = mountInbox()
    await flush()

    const row = wrapper.findAll('[data-testid="inbox-notice"]')[0]!
    expect(row.find('.inbox-notice__icon--prompt').exists()).toBe(true)
    expect(row.find('.inbox-notice__title').text()).toBe('本机有确认在等')
    expect(row.find('.inbox-notice__body').text()).toBe('Hermes 无法代答，请在电脑前处理')
  })

  it('turn_finished 保持现状：项目名标题与正文原样', async () => {
    listNotices.mockResolvedValue([noticeRow('n3', null)])
    const wrapper = mountInbox()
    await flush()

    const row = wrapper.findAll('[data-testid="inbox-notice"]')[0]!
    expect(row.find('.inbox-notice__icon').exists()).toBe(false)
    expect(row.find('.inbox-notice__title').text()).toBe('一轮结束')
    expect(row.find('.inbox-notice__body').text()).toBe('第一轮的输出')
  })
})

describe('InboxView 值守提示条', () => {
  it('有值守中的 Token 时显示名称', async () => {
    listTokens.mockResolvedValue([tokenRow('t1', '工作笔记本', { watch_mode: true }), tokenRow('t2', '家里')])
    const wrapper = mountInbox()
    await flush()

    const banner = wrapper.find('[data-testid="inbox-watch-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('值守中：工作笔记本')
    expect(banner.text()).not.toContain('家里')
  })

  it('没有值守中的 Token 时不显示', async () => {
    listTokens.mockResolvedValue([tokenRow('t1', '工作笔记本')])
    const wrapper = mountInbox()
    await flush()

    expect(wrapper.find('[data-testid="inbox-watch-banner"]').exists()).toBe(false)
  })

  it('“全部关闭”逐个 PATCH 关闭并隐藏提示条', async () => {
    listTokens.mockResolvedValue([
      tokenRow('t1', '工作笔记本', { watch_mode: true }),
      tokenRow('t2', '家里', { watch_mode: true }),
    ])
    patchToken.mockImplementation((id) => Promise.resolve(tokenRow(id, id, { watch_mode: false })))
    const wrapper = mountInbox()
    await flush()

    await wrapper.find('[data-testid="inbox-watch-disable-all"]').trigger('click')
    await flush()

    expect(patchToken).toHaveBeenCalledTimes(2)
    expect(patchToken).toHaveBeenCalledWith('t1', { watch_mode: false })
    expect(patchToken).toHaveBeenCalledWith('t2', { watch_mode: false })
    expect(wrapper.find('[data-testid="inbox-watch-banner"]').exists()).toBe(false)
  })
})