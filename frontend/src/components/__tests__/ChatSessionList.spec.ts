// 工作台左栏会话列表的组件级用例（remote-agent 票 08 + ui 评审修复 3）：
// 行内要素（标题、远程 chip、状态徽标）、副行“短标识 · 相对时间”及其取值
// 链（last_event_at 优先、created_at 兜底、都缺不渲染）、点行上报选择。
// 纯展示组件：数据与导航都由工作台视图负责，端点无涉。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import ChatSessionList from '@/components/ChatSessionList.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { SessionSummary } from '@/api/schema'

function row(overrides: Partial<SessionSummary> = {}): SessionSummary {
  return {
    id: 'sess-a',
    state: 'running',
    project_name: 'hermes',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    source: 'agent',
    last_event_at: '2026-01-02T00:10:00Z',
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

// now 固定基准：last_event_at 在 3 分钟前（相对时间落“分钟前”档）。组件
// 的 relativeLabel 用调用方传入的 now（组件内取 new Date()），把 Date 钉住
// 让“分钟前”档稳定不漂。
const NOW = new Date('2026-01-02T00:13:00Z')

beforeEach(() => {
  setActivePinia(createPinia())
  vi.useFakeTimers({ now: NOW })
})

afterEach(() => {
  vi.useRealTimers()
})

function mountList(sessions: SessionSummary[], currentID = 'sess-a') {
  return mountWithApp(ChatSessionList, { props: { sessions, currentID } })
}

describe('ChatSessionList 行内要素（票 08 / ui 评审修复 3）', () => {
  it('标题行：展示名 + 远程 chip；副行：状态徽标 + “短标识 · 相对时间”', () => {
    const wrapper = mountList([row()])
    const item = wrapper.find('[data-testid="chat-session-item"]')
    expect(item.find('.chat-session-list__name').text()).toBe('hermes')
    expect(item.find('[data-testid="chat-session-remote"]').text()).toBe('远程')
    expect(item.find('[data-testid="chat-session-state"]').text()).toBe('进行中')
    // 副行时间戳：短标识与相对时间并列，取 last_event_at（3 分钟前）。
    const stamp = item.find('[data-testid="chat-session-stamp"]')
    expect(stamp.exists()).toBe(true)
    expect(stamp.find('[data-testid="chat-session-key"]').text()).toBe('c3d4')
    expect(stamp.find('[data-testid="chat-session-time"]').text()).toContain('分钟前')
    expect(stamp.text()).toContain('·')
    // 悬停标题保留完整时刻。
    expect(stamp.attributes('title')).toContain('01-02')
  })

  it('last_event_at 为 null 时相对时间回退 created_at（远程链路现状）', () => {
    const wrapper = mountList([row({ last_event_at: null, created_at: '2026-01-02T00:11:00Z' })])
    const stamp = wrapper.find('[data-testid="chat-session-stamp"]')
    expect(stamp.find('[data-testid="chat-session-time"]').text()).toContain('分钟前')
    // title 里是兜底时间的绝对形态（01-02 当天）。
    expect(stamp.attributes('title')).toContain('01-02')
  })

  it('两个时间都缺（旧服务端）：不渲染时间戳，短标识保留且不带分隔点', () => {
    const wrapper = mountList([row({ last_event_at: null, created_at: undefined })])
    const stamp = wrapper.find('[data-testid="chat-session-stamp"]')
    expect(stamp.find('[data-testid="chat-session-time"]').exists()).toBe(false)
    expect(stamp.find('[data-testid="chat-session-key"]').exists()).toBe(true)
    expect(stamp.text()).not.toContain('·')
  })

  it('hook 会话不标远程；短标识为空的行只给相对时间', () => {
    const wrapper = mountList([
      row({ id: 'b', source: 'hook' }),
      row({ id: 'c', short_key: '' }),
    ])
    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    expect(rows[0]!.find('[data-testid="chat-session-remote"]').exists()).toBe(false)
    const bare = rows[1]!.find('[data-testid="chat-session-stamp"]')
    expect(bare.find('[data-testid="chat-session-key"]').exists()).toBe(false)
    expect(bare.find('[data-testid="chat-session-time"]').exists()).toBe(true)
  })

  it('当前会话高亮；点行上报 select', async () => {
    const wrapper = mountList([row(), row({ id: 'sess-b' })], 'sess-b')
    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    expect(rows[0]!.attributes('data-active')).toBe('false')
    expect(rows[1]!.attributes('data-active')).toBe('true')

    await rows[0]!.trigger('click')
    expect(wrapper.emitted('select')?.[0]).toEqual(['sess-a'])
  })

  it('输入数组不被改动（不可变约定）', () => {
    const sessions = [row()]
    const snapshot = sessions.map((s) => ({ ...s }))
    mountList(sessions)
    expect(sessions).toEqual(snapshot)
  })
})
