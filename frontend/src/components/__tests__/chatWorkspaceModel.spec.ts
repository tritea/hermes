// 对话工作台列表行的纯逻辑用例（remote-agent 票 08 + 票 13 + 票 15）：
// 展示名兜底优先级、状态徽标文案键、远程来源判定、票 13 的按文件夹分组
// （组键、组头文案、组内排序与组间排序），以及票 15 的分叉续开目标代理
// 选取（唯一在线代理 / 目录子树命中 / 离线与多候选）。输入不被改动的约
// 定顺带钉住。
import { describe, expect, it } from 'vitest'
import {
  agentNamesInUse,
  agentSessionsInSubtree,
  groupLabel,
  groupSessions,
  isRemoteSession,
  pathInSubtree,
  pickForkAgent,
  sessionActivityISO,
  sessionDisplayName,
  sessionGroupKey,
  stateLabelKey,
  takenOverSessionIDs,
} from '@/components/chatWorkspaceModel'
import type { AgentProxy, SessionSummary } from '@/api/schema'

function row(overrides: Partial<SessionSummary> = {}): SessionSummary {
  return {
    id: 'sess-1',
    project_name: 'hermes',
    title: '',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    state: 'running',
    source: 'agent',
    ...overrides,
  }
}

describe('chatWorkspaceModel（票 08）', () => {
  it('sessionDisplayName：display_name 优先，回退 title → 项目名 → 会话 ID', () => {
    expect(sessionDisplayName(row())).toBe('hermes')
    expect(sessionDisplayName(row({ display_name: '', title: '我的标题' }))).toBe('我的标题')
    expect(sessionDisplayName(row({ display_name: '', title: '', project_name: 'blog' }))).toBe('blog')
    expect(sessionDisplayName(row({ display_name: '', title: '', project_name: undefined }))).toBe('sess-1')
  })

  it('stateLabelKey：封闭词汇映射文案键，缺键与未知取值返回 null（不渲染徽标）', () => {
    expect(stateLabelKey('running')).toBe('sessions.stateRunning')
    expect(stateLabelKey('waiting')).toBe('sessions.stateWaiting')
    expect(stateLabelKey('idle')).toBe('sessions.stateIdle')
    expect(stateLabelKey('ended')).toBe('sessions.stateEnded')
    expect(stateLabelKey(undefined)).toBeNull()
    expect(stateLabelKey('weird')).toBeNull()
  })

  it('isRemoteSession：source=agent 才是远程，缺键按 hook 收', () => {
    expect(isRemoteSession(row({ source: 'agent' }))).toBe(true)
    expect(isRemoteSession(row({ source: 'hook' }))).toBe(false)
    expect(isRemoteSession(row({ source: undefined }))).toBe(false)
  })

  // ui 评审修复 3【中】：列表行的相对时间取值。服务端的 agent 链路目前
  // 不回填 last_event_at（恒为 null），只认它列表行就永远没有时间——回退
  // created_at 兜底，两者都缺（旧服务端）给空串，调用方不渲染。
  it('sessionActivityISO：last_event_at 优先，null/缺键回退 created_at，都缺为空串', () => {
    expect(sessionActivityISO(row({ last_event_at: '2026-01-02T00:00:00Z', created_at: '2026-01-01T00:00:00Z' }))).toBe(
      '2026-01-02T00:00:00Z',
    )
    expect(sessionActivityISO(row({ last_event_at: null, created_at: '2026-01-01T00:00:00Z' }))).toBe('2026-01-01T00:00:00Z')
    expect(sessionActivityISO(row({ last_event_at: undefined, created_at: '2026-01-01T00:00:00Z' }))).toBe('2026-01-01T00:00:00Z')
    expect(sessionActivityISO(row({ last_event_at: null, created_at: undefined }))).toBe('')
  })

  it('输入数组与对象不被改动（不可变约定）', () => {
    const original = row()
    const snapshot = { ...original }
    sessionDisplayName(original)
    stateLabelKey(original.state)
    isRemoteSession(original)
    expect(original).toEqual(snapshot)
  })
})

// 票 13（spec 决策 19）：会话列表按文件夹分组——组键是目录路径，组头显示
// 路径末段/项目名，组内按最近活动倒序，组间按组内最新活动倒序。
describe('会话分组（票 13，spec 决策 19）', () => {
  it('sessionGroupKey：cwd 优先，旧服务端缺 cwd 回退项目名，都缺空串', () => {
    expect(sessionGroupKey(row({ cwd: 'C:/work/demo', project_name: 'demo' }))).toBe('C:/work/demo')
    expect(sessionGroupKey(row({ cwd: undefined, project_name: 'demo' }))).toBe('demo')
    expect(sessionGroupKey(row({ cwd: undefined, project_name: undefined }))).toBe('')
    expect(sessionGroupKey(row({ cwd: '', project_name: undefined }))).toBe('')
  })

  it('groupLabel：取路径末段（Windows/Unix 分隔符都认），项目名兜底时原样返回', () => {
    expect(groupLabel('C:/work/demo/subproj')).toBe('subproj')
    expect(groupLabel('E:\\Workspace\\golang\\hermes')).toBe('hermes')
    expect(groupLabel('demo')).toBe('demo')
    expect(groupLabel('')).toBe('')
  })

  it('groupSessions：按组键分桶，组内按最近活动倒序（last_event_at 优先）', () => {
    const sessions = [
      row({ id: 'old', cwd: 'C:/w', last_event_at: '2026-01-01T00:00:00Z', created_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'new', cwd: 'C:/w', last_event_at: '2026-01-03T00:00:00Z', created_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'mid', cwd: 'C:/w', last_event_at: null, created_at: '2026-01-02T00:00:00Z' }),
    ]
    const groups = groupSessions(sessions)
    expect(groups).toHaveLength(1)
    // 组内最新活动在前。
    expect(groups[0]!.rows.map((s) => s.id)).toEqual(['new', 'mid', 'old'])
  })

  it('groupSessions：无 last_event_at 回退 created_at；都缺沉底（排在有时间的后面）', () => {
    const sessions = [
      row({ id: 'no-time', cwd: 'C:/w', last_event_at: null, created_at: undefined }),
      row({ id: 'with-time', cwd: 'C:/w', created_at: '2026-01-01T00:00:00Z' }),
    ]
    const groups = groupSessions(sessions)
    expect(groups[0]!.rows.map((s) => s.id)).toEqual(['with-time', 'no-time'])
  })

  it('groupSessions：组间按组内最新活动倒序；并列时按组键字典序', () => {
    const sessions = [
      row({ id: 'a2', cwd: 'C:/older', last_event_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'b1', cwd: 'C:/newer', last_event_at: '2026-01-05T00:00:00Z' }),
      row({ id: 'a1', cwd: 'C:/older', last_event_at: '2026-01-02T00:00:00Z' }),
    ]
    const groups = groupSessions(sessions)
    expect(groups.map((g) => g.key)).toEqual(['C:/newer', 'C:/older'])
    // 组内也倒序。
    expect(groups[1]!.rows.map((s) => s.id)).toEqual(['a1', 'a2'])
  })

  it('groupSessions：组键带 count/label；输入数组不被改动（不可变约定）', () => {
    const sessions = [
      row({ id: 'x', cwd: 'C:/w', last_event_at: '2026-01-01T00:00:00Z' }),
      row({ id: 'y', cwd: 'C:/w', last_event_at: '2026-01-02T00:00:00Z' }),
    ]
    const snapshot = sessions.map((s) => ({ ...s }))
    const groups = groupSessions(sessions)
    expect(groups[0]!.key).toBe('C:/w')
    expect(groups[0]!.label).toBe('w')
    expect(groups[0]!.rows).toHaveLength(2)
    expect(sessions).toEqual(snapshot)
  })
})

// —— 票 15（spec 决策 21）：分叉续开的目标代理选取 ——
// hook 会话行不带代理归属（token purpose=hooks），目标代理只能从在线代
// 理里挑：唯一在线直接用；多个在线时目录子树命中者优先且唯一命中才可用；
// 其余一律不给可点按钮（offline / ambiguous），让服务端契约兜底。

function proxy(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'agent-a', name: '工作机', online: true, folders: ['C:/work'], running_sessions: 0, ...overrides }
}

describe('pickForkAgent（票 15，spec 决策 21）', () => {
  it('唯一在线代理：直接可用，目录不在白名单也交给服务端校验', () => {
    expect(pickForkAgent([proxy()], 'D:/elsewhere')).toEqual({ state: 'ready', agentId: 'agent-a' })
    expect(pickForkAgent([proxy()], '')).toEqual({ state: 'ready', agentId: 'agent-a' })
  })

  it('无在线代理：offline，不给 agent_id（分叉卡禁用）', () => {
    expect(pickForkAgent([proxy({ online: false })], 'C:/work')).toEqual({ state: 'offline', agentId: '' })
    expect(pickForkAgent([], 'C:/work')).toEqual({ state: 'offline', agentId: '' })
    // 旧服务端缺 online 键按离线收（与 agentPanelModel.onlineAgents 同一口径）。
    expect(pickForkAgent([proxy({ online: undefined })], 'C:/work')).toEqual({ state: 'offline', agentId: '' })
  })

  it('多个在线代理：目录子树唯一命中者优先；无命中或多个命中都 ambiguous', () => {
    const online = [proxy({ agent_id: 'agent-a', folders: ['C:/work'] }), proxy({ agent_id: 'agent-b', folders: ['D:/blog'] })]
    expect(pickForkAgent(online, 'C:/work/demo')).toEqual({ state: 'ready', agentId: 'agent-a' })
    expect(pickForkAgent(online, 'd:/blog/2024')).toEqual({ state: 'ready', agentId: 'agent-b' })
    // 会话目录谁的子树都不是：无法收敛。
    expect(pickForkAgent(online, 'E:/misc')).toEqual({ state: 'ambiguous', agentId: '' })
    // 会话目录在两个代理的白名单交集里：同样无法收敛。
    expect(pickForkAgent([proxy({ agent_id: 'agent-a', folders: ['C:/work'] }), proxy({ agent_id: 'agent-b', folders: ['C:/work/demo'] })], 'C:/work/demo')).toEqual({
      state: 'ambiguous',
      agentId: '',
    })
  })

  it('pathInSubtree：前缀按目录段匹配，Windows 大小写不敏感，反斜杠混用可判', () => {
    expect(pathInSubtree('C:/work/demo', 'C:/work')).toBe(true)
    expect(pathInSubtree('C:\\work\\demo', 'c:/WORK')).toBe(true)
    expect(pathInSubtree('C:/work', 'C:/work')).toBe(true)
    expect(pathInSubtree('C:/worker', 'C:/work')).toBe(false)
    expect(pathInSubtree('C:/work', 'C:/work/demo')).toBe(false)
    expect(pathInSubtree('', 'C:/work')).toBe(false)
    expect(pathInSubtree('C:/work', '')).toBe(false)
  })
})

// —— 票 34（spec 决策 42）：代理显示名的整表判定 ——
// 单代理部署下每行重复同名是噪音：代理名只在“列表里出现多于一个不同代
// 理名”时才进行内（meta 行）。判定是纯客户端投影：只数代理托管
// （source=agent）行的非空 token_name，去重去空；组件拿集合的大小决定
// 整列显隐。
describe('agentNamesInUse（票 34，spec 决策 42）', () => {
  it('只数代理托管行的非空 token_name，去重去空', () => {
    const sessions = [
      row({ id: 'a', token_name: '工作机' }),
      row({ id: 'b', token_name: '工作机' }),
      row({ id: 'c', token_name: '笔记本' }),
      row({ id: 'hook', source: 'hook', token_name: '工作机' }),
      row({ id: 'no-name', token_name: undefined }),
    ]
    expect(agentNamesInUse(sessions)).toEqual(new Set(['工作机', '笔记本']))
  })

  it('全部同名或全无名时集合不超过一，行内据此整列省略', () => {
    expect(agentNamesInUse([row({ token_name: '工作机' }), row({ token_name: '工作机' })])).toEqual(new Set(['工作机']))
    expect(agentNamesInUse([row({ token_name: undefined })])).toEqual(new Set())
    expect(agentNamesInUse([])).toEqual(new Set())
  })

  it('输入数组不被改动（不可变约定）', () => {
    const sessions = [row({ token_name: '工作机' })]
    const snapshot = sessions.map((s) => ({ ...s }))
    agentNamesInUse(sessions)
    expect(sessions).toEqual(snapshot)
  })
})

// —— 票 22（spec 决策 34）：双行血统——“已接管”标记 ——
// 接管 hook 会话后 hooks 行与 agent 行并存（同一 session_key 两行，各自
// 演进）：hooks 行标“已接管”，agent 行仍是主要的活动对话行。判定是纯
// 客户端投影（列表字段已带 session_key/source，不新增请求）。
describe('takenOverSessionIDs（票 22，spec 决策 34）', () => {
  it('同键 agent 行存在 → hooks 行进集合；agent 行永不进集合', () => {
    const sessions = [
      row({ id: 'hook-row', source: 'hook', session_key: 'same-key' }),
      row({ id: 'agent-row', source: 'agent', session_key: 'same-key' }),
    ]
    expect(takenOverSessionIDs(sessions)).toEqual(new Set(['hook-row']))
  })

  it('键不同（未接管）两个来源都不标', () => {
    const sessions = [
      row({ id: 'hook-row', source: 'hook', session_key: 'key-a' }),
      row({ id: 'agent-row', source: 'agent', session_key: 'key-b' }),
    ]
    expect(takenOverSessionIDs(sessions)).toEqual(new Set())
  })

  it('键缺失或空串（旧服务端/分叉临时键）不参与判定', () => {
    const sessions = [
      row({ id: 'hook-no-key', source: 'hook' }),
      row({ id: 'agent-empty-key', source: 'agent', session_key: '' }),
      row({ id: 'hook-empty-key', source: 'hook', session_key: '' }),
      row({ id: 'hook-other', source: 'hook', session_key: 'key-c' }),
      row({ id: 'agent-real', source: 'agent', session_key: 'key-c' }),
    ]
    expect(takenOverSessionIDs(sessions)).toEqual(new Set(['hook-other']))
  })

  it('多个 hook 行同键并存（子代理行等）一起标；输入数组与对象不被改动', () => {
    const sessions = [
      row({ id: 'hook-1', source: 'hook', session_key: 'key-d' }),
      row({ id: 'hook-2', source: 'hook', session_key: 'key-d' }),
      row({ id: 'agent-1', source: 'agent', session_key: 'key-d' }),
    ]
    const snapshot = sessions.map((s) => ({ ...s }))
    expect(takenOverSessionIDs(sessions)).toEqual(new Set(['hook-1', 'hook-2']))
    expect(sessions).toEqual(snapshot)
  })

  it('空列表返回空集合', () => {
    expect(takenOverSessionIDs([])).toEqual(new Set())
  })
})

// —— 票 17（spec 决策 26）：/sessions 钻取式入口 ——
// L2 根目录行的会话数与 L3 下半的活跃代理会话，都按“cwd 子树内的代理会
// 语”客户端过滤（不新增请求，读码确认 cwd/source 已在列表字段里）；hook
// 会话属“本机会话”区，不进代理层级，同一函数两处复用。
describe('agentSessionsInSubtree（票 17，spec 决策 26）', () => {
  it('只留 source=agent 且 cwd 在 root 子树内的会话，顺序保持', () => {
    const rows = [
      row({ id: 'in-root', source: 'agent', cwd: 'C:/work' }),
      row({ id: 'in-sub', source: 'agent', cwd: 'C:/work/demo/deep' }),
      row({ id: 'outside', source: 'agent', cwd: 'D:/elsewhere' }),
      row({ id: 'hook-in-subtree', source: 'hook', cwd: 'C:/work/demo' }),
      row({ id: 'no-cwd', source: 'agent' }),
    ]
    const result = agentSessionsInSubtree(rows, 'C:/work')
    expect(result.map((s) => s.id)).toEqual(['in-root', 'in-sub'])
    // 输入数组不被改动（不可变约定）。
    expect(rows.map((s) => s.id)).toEqual(['in-root', 'in-sub', 'outside', 'hook-in-subtree', 'no-cwd'])
  })

  it('Windows 反斜杠路径与大小写混用照常判定', () => {
    const rows = [row({ id: 'win', source: 'agent', cwd: 'E:\\Work\\Demo' })]
    expect(agentSessionsInSubtree(rows, 'e:/work').map((s) => s.id)).toEqual(['win'])
  })

  it('root 为空串（未选根）返回空列表；输入列表为空返回空', () => {
    expect(agentSessionsInSubtree([row({ source: 'agent', cwd: 'C:/work' })], '')).toEqual([])
    expect(agentSessionsInSubtree([], 'C:/work')).toEqual([])
  })
})
