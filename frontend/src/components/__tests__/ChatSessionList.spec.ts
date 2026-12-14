// 工作台左栏会话列表的组件级用例（remote-agent 票 08 + ui 评审修复 3 +
// 票 13 分组 + 票 34 两行结构）：行内要素（标题、相对时间、状态点+词、
// 短编号、代理名/本机标/子代理/已接管 meta 小字）、取值链（last_event_at
// 优先、created_at 兜底、都缺不渲染）、点行上报选择，以及票 13 的按文件
// 夹分组（组头、折叠、默认展开活动组）。展示与导航由工作台视图负责；唯
// 一的组件内动作是票 32 的行级停止（免签止损，端点 mock 只此一只）。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import ChatSessionList from '@/components/ChatSessionList.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { SessionSummary } from '@/api/schema'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'

// 票 32：行级停止的 toast 断言落调用（jsdom 里 toast 异步挂载，节点断言
// 不稳）；其余 vant 导出全量照旧，UI 渲染不受影响。
const showToastMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/endpoints', () => ({
  interruptSession: vi.fn(),
}))

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
})

const interruptSession = vi.mocked(endpoints.interruptSession)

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
  showToastMock.mockReset()
  interruptSession.mockReset()
  interruptSession.mockResolvedValue(undefined)
})

// settle 微任务排水：本文件全局 fake timers（相对时间钉住“分钟前”档），
// flush 的 setTimeout 版本在假钟下不会走——组件 nextTick 与 mock 回包都
// 在微任务层完成，多排几轮即等价。
async function settle(times = 8): Promise<void> {
  await vi.dynamicImportSettled?.()
  for (let i = 0; i < times; i++) await Promise.resolve()
}

afterEach(() => {
  vi.useRealTimers()
})

function mountList(sessions: SessionSummary[], currentID = 'sess-a') {
  return mountWithApp(ChatSessionList, { props: { sessions, currentID } })
}

describe('ChatSessionList 行内要素（票 08 / ui 评审修复 3 / 票 34 两行结构）', () => {
  it('行结构：第 1 行名称+相对时间；第 2 行 meta=状态点+状态词 · 短编号', () => {
    const wrapper = mountList([row()])
    const item = wrapper.find('[data-testid="chat-session-item"]')
    expect(item.find('.chat-session-list__name').text()).toBe('hermes')
    // 状态统一为“彩色点+词”（票 34）：点元素在场，文字仍在
    // chat-session-state 内（既有断言语义不变）。
    expect(item.find('[data-testid="chat-session-state"]').text()).toBe('正在工作')
    expect(item.find('.chat-session-list__statedot').exists(), '状态点元素要在场').toBe(true)
    // “远程”chip 删除（票 34）：代理行不再有来源 chip，也不标“本机”
    // （少数派 source≠agent 才标）。
    expect(item.find('[data-testid="chat-session-remote"]').exists()).toBe(false)
    expect(item.find('[data-testid="chat-session-local"]').exists()).toBe(false)
    // 相对时间收进行首右侧（取 last_event_at，3 分钟前），悬停保留完整时刻。
    const time = item.find('[data-testid="chat-session-time"]')
    expect(time.text()).toContain('分钟前')
    expect(time.attributes('title')).toContain('01-02')
    // meta 行一体小字：状态词 · 短编号。
    const meta = item.find('.chat-session-list__meta')
    expect(meta.find('[data-testid="chat-session-key"]').text()).toBe('c3d4')
    expect(meta.text()).toContain('·')
  })

  it('last_event_at 为 null 时相对时间回退 created_at（远程链路现状）', () => {
    const wrapper = mountList([row({ last_event_at: null, created_at: '2026-01-02T00:11:00Z' })])
    const time = wrapper.find('[data-testid="chat-session-time"]')
    expect(time.text()).toContain('分钟前')
    // title 里是兜底时间的绝对形态（01-02 当天）。
    expect(time.attributes('title')).toContain('01-02')
  })

  it('两个时间都缺（旧服务端）：行首不渲染相对时间，短编号仍在 meta 行', () => {
    const wrapper = mountList([row({ last_event_at: null, created_at: undefined })])
    expect(wrapper.find('[data-testid="chat-session-time"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-session-key"]').exists()).toBe(true)
  })

  it('hook 会话标“本机”小字、代理会话不标来源；短编号为空的行 meta 不出现悬空分隔点', () => {
    const wrapper = mountList([
      row({ id: 'b', source: 'hook' }),
      row({ id: 'c', short_key: '' }),
    ])
    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    expect(rows[0]!.find('[data-testid="chat-session-local"]').text()).toBe('本机')
    expect(rows[1]!.find('[data-testid="chat-session-local"]').exists()).toBe(false)
    // 状态词在、短编号缺：分隔点不落单。
    const bareState = rows[1]!.find('[data-testid="chat-session-state"]')
    expect(bareState.exists()).toBe(true)
    expect(bareState.text()).not.toContain('·')
    expect(rows[1]!.find('[data-testid="chat-session-key"]').exists()).toBe(false)
    expect(rows[1]!.find('[data-testid="chat-session-time"]').exists()).toBe(true)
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

  it('代理名只在多个不同代理时显示（票 34）：单代理整列省略，多代理各归各行 meta', () => {
    // 整表只有一个代理名：行内一律不显示（单代理部署下每行重复同名是噪音）。
    const single = mountList([
      row({ id: 'named', cwd: 'C:/w/a', token_name: '工作机' }),
      row({ id: 'unnamed', cwd: 'C:/w/b', token_name: undefined }),
    ])
    let items = single.findAll('[data-testid="chat-session-item"]')
    expect(items[0]!.find('[data-testid="chat-session-agent"]').exists()).toBe(false)
    expect(items[1]!.find('[data-testid="chat-session-agent"]').exists()).toBe(false)

    // 出现第二个不同代理名：各行 meta 带自己的归属名。
    const multi = mountList([
      row({ id: 'named', cwd: 'C:/w/a', token_name: '工作机' }),
      row({ id: 'other', cwd: 'C:/w/b', token_name: '笔记本' }),
    ])
    items = multi.findAll('[data-testid="chat-session-item"]')
    expect(items[0]!.find('[data-testid="chat-session-agent"]').text()).toBe('工作机')
    expect(items[1]!.find('[data-testid="chat-session-agent"]').text()).toBe('笔记本')
  })
})

// 票 16（spec 决策 23）：/sessions 页并入本组件后，原扁平列表的行语义
// （“N 条待处理”徽标、子代理标记、ended 行置灰）随迁，两个页面同一形态。
describe('ChatSessionList 行语义随迁（票 16）', () => {
  it('pending_requests > 0 渲染名称旁的待处理数点（票 34 收成小数字点）；为 0 不渲染', () => {
    // 组内并列活动时间按 id 排序：给在等行更新的活动时刻，钉住行序。
    const wrapper = mountList([
      row({ id: 'waiting', state: 'waiting', pending_requests: 3, last_event_at: '2026-01-02T00:12:00Z' }),
      row({ id: 'calm', pending_requests: 0 }),
    ])
    const items = wrapper.findAll('[data-testid="chat-session-item"]')
    const pending = items[0]!.find('[data-testid="chat-session-pending"]')
    expect(pending.exists(), '在等的行要有待处理数点').toBe(true)
    // 点内是数字本身；完整的“N 条待处理”文案在悬停 title（可读性不减）。
    expect(pending.text()).toBe('3')
    expect(pending.attributes('title')).toContain('3 条待处理')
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

// 票 32：行级停止——活动（running/waiting）的远程会话行给行内“停止”小
// 按钮（hooks 行与已收敛行不给）；点击调既有免签端点（与会话详情同路，
// 未配对浏览器同样可用），行状态交给既有状态事件流收敛（组件不手工改行）；
// stop/keydown 阻断冒泡，行导航不被误触；在途置 busy 防重复提交，失败 toast。
describe('ChatSessionList 行级停止（票 32）', () => {
  it('远程 running/waiting 行有行内“停止”按钮', () => {
    const wrapper = mountList([
      row({ id: 'live', state: 'running', last_event_at: '2026-01-02T00:12:00Z' }),
      row({ id: 'wait', state: 'waiting', pending_requests: 1, last_event_at: '2026-01-02T00:11:00Z' }),
    ])
    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    const live = rows.find((n) => n.attributes('data-session-id') === 'live')!
    const wait = rows.find((n) => n.attributes('data-session-id') === 'wait')!
    expect(live.find('[data-testid="chat-session-stop"]').exists()).toBe(true)
    expect(wait.find('[data-testid="chat-session-stop"]').text()).toBe('停止')
  })

  it('hooks 行与已收敛（idle/ended）行没有停止按钮', () => {
    const wrapper = mountList([
      row({ id: 'hook', source: 'hook', state: 'running', last_event_at: '2026-01-02T00:12:00Z' }),
      row({ id: 'idle', state: 'idle', last_event_at: '2026-01-02T00:11:30Z' }),
      row({ id: 'done', state: 'ended', last_event_at: '2026-01-02T00:11:00Z' }),
    ])
    const rows = wrapper.findAll('[data-testid="chat-session-item"]')
    for (const id of ['hook', 'idle', 'done']) {
      const stop = rows.find((n) => n.attributes('data-session-id') === id)!.find('[data-testid="chat-session-stop"]')
      expect(stop.exists(), `${id} 行不应有停止按钮`).toBe(false)
    }
  })

  it('点停止：调 interrupt 端点，且不触发行导航（冒泡被拦截）', async () => {
    const wrapper = mountList([row()])
    await wrapper.find('[data-testid="chat-session-stop"]').trigger('click')
    await settle()

    expect(interruptSession).toHaveBeenCalledTimes(1)
    expect(interruptSession).toHaveBeenCalledWith('sess-a')
    // 行内按钮不得触发行选择（stop 传播阻断）。
    expect(wrapper.emitted('select')).toBeUndefined()
  })

  it('在途 busy：按钮禁用，返回后恢复（行状态由事件流收敛，不手工改）', async () => {
    let release!: (v: void) => void
    interruptSession.mockImplementationOnce(() => new Promise<void>((resolve) => { release = resolve }))
    const wrapper = mountList([row()])
    await wrapper.find('[data-testid="chat-session-stop"]').trigger('click')
    await settle()
    expect(wrapper.find('[data-testid="chat-session-stop"]').attributes('disabled')).toBeDefined()

    release()
    await settle()
    expect(wrapper.find('[data-testid="chat-session-stop"]').attributes('disabled')).toBeUndefined()
    // 组件不手工改写行状态：状态徽标仍按 props 渲染，收敛交给事件流。
    expect(wrapper.find('[data-testid="chat-session-state"]').text()).toBe('正在工作')
  })

  it('停止失败：toast 服务端消息，按钮恢复可重试', async () => {
    interruptSession.mockRejectedValueOnce(new ApiError(409, 'agent_offline', '远程助手不在线'))
    const wrapper = mountList([row()])
    await wrapper.find('[data-testid="chat-session-stop"]').trigger('click')
    await settle()

    expect(showToastMock).toHaveBeenCalledWith('远程助手不在线')
    expect(wrapper.find('[data-testid="chat-session-stop"]').attributes('disabled')).toBeUndefined()
  })
})
