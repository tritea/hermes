// 工作台左栏会话列表的组件级用例（remote-agent 票 08 + ui 评审修复 3 +
// 票 13 分组）：行内要素（标题、远程 chip、代理名、状态徽标）、副行“短
// 标识 · 相对时间”及其取值链（last_event_at 优先、created_at 兜底、都缺
// 不渲染）、点行上报选择，以及票 13 的按文件夹分组（组头、折叠、默认展开
// 活动组）。纯展示组件：数据与导航都由工作台视图负责，端点无涉。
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
    expect(item.find('[data-testid="chat-session-state"]').text()).toBe('正在工作')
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

// 票 13（spec 决策 19）：会话列表按文件夹分组——组头（路径末段 + 会话数）
// 可折叠，含活动会话（running/waiting）的组默认展开，其余组默认折叠。
describe('ChatSessionList 分组（票 13，spec 决策 19）', () => {
  it('组头：路径末段作组名，会话数并列；会话行归在组内', () => {
    const wrapper = mountList([
      row({ id: 'a', cwd: 'C:/work/demo' }),
      row({ id: 'b', cwd: 'C:/work/demo', short_key: 'e5f6' }),
    ])
    const groups = wrapper.findAll('[data-testid="chat-session-group"]')
    // 同目录的会话归同一组。
    expect(groups).toHaveLength(1)
    expect(groups[0]!.find('[data-testid="chat-session-group-label"]').text()).toBe('demo')
    expect(groups[0]!.find('[data-testid="chat-session-group-count"]').text()).toBe('2')
    expect(groups[0]!.findAll('[data-testid="chat-session-item"]')).toHaveLength(2)
    expect(groups[0]!.attributes('data-folder')).toBe('C:/work/demo')
  })

  it('不同目录各自成组，组间按最新活动倒序', () => {
    const wrapper = mountList([
      row({ id: 'old', cwd: 'C:/w/old-proj', last_event_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'new', cwd: 'C:/w/new-proj', last_event_at: '2026-01-05T00:00:00Z' }),
    ])
    const labels = wrapper.findAll('[data-testid="chat-session-group-label"]').map((n) => n.text())
    // 组间按最新活动倒序。
    expect(labels).toEqual(['new-proj', 'old-proj'])
  })

  it('含活动会话（running/waiting）的组默认展开；只有静默会话的组默认折叠', () => {
    const wrapper = mountList([
      row({ id: 'active', cwd: 'C:/w/live', state: 'running', last_event_at: '2026-01-02T00:10:00Z' }),
      row({ id: 'quiet', cwd: 'C:/w/done', state: 'ended', last_event_at: '2026-01-01T00:10:00Z' }),
    ])
    const groups = wrapper.findAll('[data-testid="chat-session-group"]')
    expect(groups).toHaveLength(2)
    expect(groups[0]!.attributes('data-expanded')).toBe('true')
    expect(groups[0]!.findAll('[data-testid="chat-session-item"]')).toHaveLength(1)
    expect(groups[1]!.attributes('data-expanded')).toBe('false')
    // 折叠组不渲染行。
    expect(groups[1]!.findAll('[data-testid="chat-session-item"]')).toHaveLength(0)
  })

  it('没有任何活动会话时全部组默认展开（全收起等于空列表，不收）', () => {
    const wrapper = mountList([
      row({ id: 'done-a', cwd: 'C:/w/done', state: 'ended', last_event_at: '2026-01-01T00:10:00Z' }),
      row({ id: 'done-b', cwd: 'C:/w/archived', state: 'idle', last_event_at: '2026-01-02T00:10:00Z' }),
    ])
    for (const group of wrapper.findAll('[data-testid="chat-session-group"]')) {
      expect(group.attributes('data-expanded')).toBe('true')
      expect(group.findAll('[data-testid="chat-session-item"]')).toHaveLength(1)
    }
  })

  it('点组头切换折叠；折叠状态在组件内存（不持久化）', async () => {
    // 没有活动会话：默认全展开，点组头收起、再点展开。
    const wrapper = mountList([row({ id: 'quiet', cwd: 'C:/w/done', state: 'ended' })])
    const head = wrapper.find('[data-testid="chat-session-group-head"]')
    expect(head.attributes('aria-expanded')).toBe('true')
    await head.trigger('click')
    expect(wrapper.find('[data-testid="chat-session-group-head"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.findAll('[data-testid="chat-session-item"]')).toHaveLength(0)
    await head.trigger('click')
    expect(wrapper.find('[data-testid="chat-session-group-head"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.findAll('[data-testid="chat-session-item"]')).toHaveLength(1)
  })

  it('组头 title 提示完整目录路径', () => {
    const wrapper = mountList([row({ id: 'a', cwd: 'C:/work/demo/sub' })])
    const head = wrapper.find('[data-testid="chat-session-group-head"]')
    expect(head.attributes('title')).toBe('C:/work/demo/sub')
  })

  it('缺 cwd 与项目名（旧服务端）归兜底组，组头用 i18n 文案', () => {
    const wrapper = mountList([row({ id: 'a', project_name: undefined, cwd: undefined })])
    expect(wrapper.find('[data-testid="chat-session-group-label"]').text()).toBe('未知目录')
  })

  it('远程会话行标注代理名（token_name），缺名不渲染标记', () => {
    const wrapper = mountList([
      row({ id: 'named', cwd: 'C:/w/a', token_name: '工作机' }),
      row({ id: 'unnamed', cwd: 'C:/w/b', token_name: undefined }),
    ])
    const items = wrapper.findAll('[data-testid="chat-session-item"]')
    expect(items[0]!.find('[data-testid="chat-session-agent"]').text()).toBe('工作机')
    expect(items[1]!.find('[data-testid="chat-session-agent"]').exists()).toBe(false)
  })
})

// 票 16（spec 决策 23）：/sessions 页并入本组件后，原扁平列表的行语义
// （“N 条待处理”徽标、子代理标记、ended 行置灰）随迁，两个页面同一形态。
describe('ChatSessionList 行语义随迁（票 16）', () => {
  it('pending_requests > 0 渲染“N 条待处理”徽标；为 0 不渲染', () => {
    // 组内并列活动时间按 id 排序：给在等行更新的活动时刻，钉住行序。
    const wrapper = mountList([
      row({ id: 'waiting', state: 'waiting', pending_requests: 3, last_event_at: '2026-01-02T00:12:00Z' }),
      row({ id: 'calm', pending_requests: 0 }),
    ])
    const items = wrapper.findAll('[data-testid="chat-session-item"]')
    const pending = items[0]!.find('[data-testid="chat-session-pending"]')
    expect(pending.exists(), '在等的行要有待处理徽标').toBe(true)
    expect(pending.text()).toContain('3 条待处理')
    expect(items[1]!.find('[data-testid="chat-session-pending"]').exists(), '0 条不渲染徽标').toBe(false)
  })

  it('子代理行带子代理标记；主会话行没有', () => {
    const wrapper = mountList([
      row({ id: 'sub', sub_agent: true, last_event_at: '2026-01-02T00:12:00Z' }),
      row({ id: 'main', sub_agent: false }),
    ])
    const items = wrapper.findAll('[data-testid="chat-session-item"]')
    expect(items[0]!.find('[data-testid="chat-session-subagent"]').text()).toContain('子任务')
    expect(items[1]!.find('[data-testid="chat-session-subagent"]').exists()).toBe(false)
  })

  it('ended 行根元素带置灰修饰类（含 “ended”）', () => {
    const wrapper = mountList([row({ id: 'done', state: 'ended' })])
    const item = wrapper.find('[data-testid="chat-session-item"]')
    expect(item.classes().some((c) => c.includes('ended'))).toBe(true)
  })
})

// 票 22（spec 决策 34）：双行血统——接管 hook 会话后 hooks 行与 agent 行
// 并存，工作台以 agent 行为准，hooks 行标“已接管”。
describe('ChatSessionList 已接管标记（票 22，spec 决策 34）', () => {
  it('与 agent 行同键的 hooks 行标“已接管”；agent 行本身不标', () => {
    const wrapper = mountList([
      row({ id: 'hook-row', source: 'hook', session_key: 'same-key', state: 'idle' }),
      row({ id: 'agent-row', source: 'agent', session_key: 'same-key' }),
    ])
    // 排序会让活动更新的行在前，按 id 找行，不依赖顺序。
    const items = wrapper.findAll('[data-testid="chat-session-item"]')
    const hookRow = items.find((n) => n.attributes('data-session-id') === 'hook-row')!
    const agentRow = items.find((n) => n.attributes('data-session-id') === 'agent-row')!
    expect(hookRow.find('[data-testid="chat-session-taken-over"]').exists()).toBe(true)
    expect(hookRow.find('[data-testid="chat-session-taken-over"]').text()).toBe('已接管')
    expect(agentRow.find('[data-testid="chat-session-taken-over"]').exists()).toBe(false)
  })

  it('键不同（未接管）或键缺失的 hooks 行不标', () => {
    const wrapper = mountList([
      row({ id: 'hook-other', source: 'hook', session_key: 'key-a', state: 'idle' }),
      row({ id: 'agent-other', source: 'agent', session_key: 'key-b' }),
      row({ id: 'hook-no-key', source: 'hook', state: 'idle' }),
    ])
    for (const id of ['hook-other', 'hook-no-key']) {
      const rowNode = wrapper.findAll('[data-testid="chat-session-item"]').find((n) => n.attributes('data-session-id') === id)!
      expect(rowNode.find('[data-testid="chat-session-taken-over"]').exists()).toBe(false)
    }
  })
})
