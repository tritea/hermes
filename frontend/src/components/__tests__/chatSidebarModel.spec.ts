// 聊天侧栏纯逻辑（remote-agent 票 45，spec 决策 51）：文件夹成树（已知
// 会话的目录 ∪ 文件夹索引，按路径嵌套、空目录不出现）、页签互不混入、
// 已知行与“仅电脑”行的去重与动作可选项、分页停点。全部纯函数，输入不被
// 改动。
import { describe, expect, it } from 'vitest'
import type { AgentFolder, ResumableSession, SessionSummary } from '@/api/schema'
import {
  assistantActiveCount,
  assistantSessionCount,
  assistantSessions,
  collectMorePaths,
  compactFolderTree,
  folderCoveredBy,
  folderEntries,
  folderRows,
  folderTree,
  hookSessionKeys,
  indexOwnCounts,
  knownSessionKeys,
  mergedFolderLabel,
  MERGED_LABEL_MAX,
  normalizePath,
  pageHasMore,
  sectionTree,
  sessionFolder,
  sessionsForTab,
  visibleFolders,
  withInheritedAncestors,
  type FolderNode,
  type SidebarRowView,
} from '@/components/chatSidebarModel'

function t(key: string, params?: Record<string, unknown>): string {
  return params === undefined ? key : `${key}:${JSON.stringify(params)}`
}

function session(overrides: Partial<SessionSummary> = {}): SessionSummary {
  return {
    id: 'sess-a',
    state: 'idle',
    project_name: 'hermes',
    cwd: '/x/hermes',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    pending_requests: 0,
    last_event_at: '2026-01-02T00:00:00Z',
    created_at: '2026-01-01T00:00:00Z',
    source: 'agent',
    session_key: 'key-a',
    ...overrides,
  }
}

function entry(folder: string): ResumableSession {
  return {
    session_id: `uuid-${folder}`,
    display_name: '',
    summary: `摘要 ${folder}`,
    created_at: '2026-01-02T00:00:00Z',
    interactive: false,
    folder,
  }
}

// resumableInteractive 造一条“Hermes 认得但不在已知分页里”的电脑条目。
function resumableInteractive(): ResumableSession {
  return {
    ...entry('/x/hermes'),
    session_id: 'uuid-interactive',
    summary: '摘要 interactive',
    interactive: true,
  }
}

// resumableManaged 造一条 interactive=false 的电脑条目（代理托管，但不在
// 已加载的 /sessions 第一页里）。
function resumableManaged(): ResumableSession {
  return {
    ...entry('/x/hermes'),
    session_id: 'uuid-managed',
    summary: '摘要 managed',
    interactive: false,
  }
}

function rowOf(rows: SidebarRowView[], title: string): SidebarRowView {
  const row = rows.find((r) => r.title === title)
  expect(row, `找不到标题为 ${title} 的行`).toBeDefined()
  return row!
}

describe('folderEntries / folderTree（票 45 ①）', () => {
  it('目录 = 已知会话的目录 ∪ 文件夹索引；计数只数本页已知行（索引计数不展示）', () => {
    const index: AgentFolder[] = [
      { folder: '/z/blog', count: 5 },
      { folder: '/x/hermes', count: 2 },
    ]
    const sessions = [
      session({ id: 's1', cwd: '/x/hermes/sub' }),
      session({ id: 's2', cwd: '/x/hermes' }),
      session({ id: 's3', cwd: '/y/tools' }),
    ]
    const entries = folderEntries(index, sessions)
    expect(entries.map((e) => e.folder), '按路径排序').toEqual(['/x/hermes', '/x/hermes/sub', '/y/tools', '/z/blog'])
    // 评审：文件夹徽标不能与服务端索引计数打架（索引数的是电脑上的全部
    // 记录，聊天页签只渲染远程行）——模型只给“本页已知行数”，组件在首屏
    // 加载前列不出总数就干脆不显示。
    expect(entries.find((e) => e.folder === '/x/hermes')!.count, '只数已知行，不抄索引计数').toBe(1)
    expect(entries.find((e) => e.folder === '/x/hermes/sub')!.count).toBe(1)
    expect(entries.find((e) => e.folder === '/z/blog')!.count, '索引里只有目录、本页没有已知行').toBe(0)
  })

  it('空索引 + 空会话 → 空树；索引里的目录即使本页没有已知行也出现', () => {
    expect(folderEntries([], [])).toEqual([])
    expect(folderTree([])).toEqual([])
    expect(folderEntries([{ folder: '/x/empty', count: 0 }], []).map((e) => e.folder)).toEqual(['/x/empty'])
  })

  it('子目录嵌套在祖先下，兄弟节点同层；末段是展示名', () => {
    const tree = folderTree(folderEntries(
      [{ folder: '/x/hermes', count: 1 }, { folder: '/x/hermes/sub', count: 2 }, { folder: '/x/blog', count: 3 }],
      [],
    ))
    // 根节点按路径排序：/x/blog 在 /x/hermes 之前（b < h）。
    expect(tree).toHaveLength(2)
    expect(tree[0]!.path).toBe('/x/blog')
    expect(tree[0]!.children).toEqual([])
    expect(tree[1]!.path).toBe('/x/hermes')
    expect(tree[1]!.label).toBe('hermes')
    expect(tree[1]!.children.map((c) => c.path)).toEqual(['/x/hermes/sub'])
  })

  it('Windows 路径大小写与分隔符归一（同一目录只出现一次）', () => {
    const tree = folderTree(folderEntries(
      [{ folder: 'C:/Work', count: 1 }, { folder: 'c:\\work', count: 2 }],
      [],
    ))
    expect(tree).toHaveLength(1)
    expect(tree[0]!.path, '保留首次出现的原样路径').toBe('C:/Work')
  })

  it('扁平化按展开状态：折叠的祖先不渲染子目录', () => {
    const tree = folderTree(folderEntries(
      [{ folder: '/x/hermes', count: 1 }, { folder: '/x/hermes/sub', count: 1 }],
      [],
    ))
    expect(visibleFolders(tree, new Set()).map((v) => v.node.path)).toEqual(['/x/hermes'])
    const expanded = visibleFolders(tree, new Set(['/x/hermes']))
    expect(expanded.map((v) => [v.node.path, v.depth])).toEqual([
      ['/x/hermes', 0],
      ['/x/hermes/sub', 1],
    ])
  })

  // 票 55：递归的渲染段——每个文件夹一段，带上展开/可展开/行/徽标/分页
  // 状态，子文件夹收在 children 里（模板按“先会话后子文件夹”渲染）。
  it('sectionTree 按展开状态装配渲染段：深度递增、折叠的子目录不装配', () => {
    const tree = folderTree(folderEntries(
      [{ folder: '/x/hermes', count: 2 }, { folder: '/x/hermes/sub', count: 1 }],
      [],
    ))
    const resolve = (path: string) => ({
      badge: 1,
      rows: [],
      loading: false,
      loaded: true,
      hasMore: path === '/x/hermes',
      expandable: true,
    })
    const sections = sectionTree(tree, new Set(['/x/hermes']), 0, resolve)
    expect(sections).toHaveLength(1)
    const root = sections[0]!
    expect(root.key).toBe('/x/hermes')
    expect(root.depth).toBe(0)
    expect(root.expanded).toBe(true)
    expect(root.hasMore).toBe(true)
    expect(root.children).toHaveLength(1)
    expect(root.children[0]!.depth).toBe(1)
    expect(root.children[0]!.expanded).toBe(false)
    expect(collectMorePaths(sections), '滚到底时该续页的目录').toEqual(['/x/hermes'])
  })
})

describe('页签过滤（票 45 ④ / ⑨）', () => {
  it('聊天 = 远程来源；本机对话 = hook 来源；互不混入', () => {
    const sessions = [
      session({ id: 'remote', source: 'agent' }),
      session({ id: 'local', source: 'hook' }),
      session({ id: 'legacy', source: undefined }),
    ]
    expect(sessionsForTab(sessions, 'chat').map((s) => s.id)).toEqual(['remote'])
    expect(sessionsForTab(sessions, 'local').map((s) => s.id)).toEqual(['local', 'legacy'])
  })

  // 票 52：助手是列表的划分单位——聊天页签的已知行按选中助手过滤
// （token_name 与助手名同一把尺子）；没有助手名（旧服务端/没有助手）就
// 不过滤，保持旧行为。
  it('assistantSessions 只留选中助手的行；助手名为空不过滤', () => {
    const rows = [
      session({ id: 'a', token_name: '工作机' }),
      session({ id: 'b', token_name: '备用机' }),
      session({ id: 'x', token_name: '' }),
    ]
    expect(assistantSessions(rows, '工作机').map((s) => s.id)).toEqual(['a'])
    expect(assistantSessions(rows, '备用机').map((s) => s.id)).toEqual(['b'])
    expect(assistantSessions(rows, '').map((s) => s.id)).toEqual(['a', 'b', 'x'])
    // 输入不被改动。
    expect(rows.map((s) => s.id)).toEqual(['a', 'b', 'x'])
  })

  // 票 52：取数前先判目录是否落在助手的允许文件夹子树内（与 pathInSubtree
  // 同一判定），不在范围内就不发请求。
  it('folderCoveredBy：允许根覆盖子树（Windows 大小写/分隔符同语义）', () => {
    expect(folderCoveredBy(['C:/work'], 'C:/work/demo')).toBe(true)
    expect(folderCoveredBy(['C:/work'], 'C:\\Work')).toBe(true)
    expect(folderCoveredBy(['C:/work'], 'C:/worker')).toBe(false)
    expect(folderCoveredBy(['C:/work', 'D:/blog'], 'D:/blog/2024')).toBe(true)
    expect(folderCoveredBy([], 'C:/work')).toBe(false)
  })

  it('同一会话键只显示一条：已知行吸收电脑上的同键记录（可继续也可复制）', () => {
    const known = [session({ id: 'sess-a', session_key: 'key-a' })]
    const keys = knownSessionKeys(known)
    expect(keys.has('key-a')).toBe(true)
    const matched = entry('/x/hermes')
    matched.session_id = 'key-a'
    const rows = folderRows(known, [matched], new Date('2026-01-02T01:00:00Z'), t)
    expect(rows).toHaveLength(1)
    const row = rows[0]!
    expect(row.kind).toBe('known')
    expect(row.onComputer).toBe(true)
    expect(row.resumable?.session_id).toBe('key-a')
  })

  it('仅电脑的条目单独成行，标记 onlyComputer（动作=接管/复制）', () => {
    const rows = folderRows([], [entry('/x/hermes')], new Date('2026-01-02T01:00:00Z'), t)
    expect(rows).toHaveLength(1)
    expect(rows[0]!.kind).toBe('computer')
    expect(rows[0]!.onlyComputer).toBe(true)
    expect(rows[0]!.cancellable).toBe(false)
  })

  // 票 47：interactive 的语义是“终端交互会话”（true=不是代理托管、续开
  // 要分叉），不是“Hermes 认得它”。电脑条目没有 Hermes 会话行 ID，无论
  // interactive 取什么值，都只能接管/复制——一律标“仅电脑”。
  it('电脑条目一律标仅电脑（interactive 的两种取值都一样）', () => {
    const rows = folderRows(
      [],
      [entry('/x/hermes'), resumableInteractive(), resumableManaged()],
      new Date('2026-01-02T01:00:00Z'),
      t,
    )
    expect(rows).toHaveLength(3)
    expect(rows.every((row) => row.onlyComputer), '全部是仅电脑行').toBe(true)
    expect(rows.every((row) => row.kind === 'computer')).toBe(true)
  })

  // 票 47 兜底（服务端未升级时）：命中已加载 hook 会话键的电脑条目一律不
  // 渲染——那些 transcript 归“本机对话”，不该在聊天页签冒充可接管的历史。
  it('命中 hook 会话键的电脑条目被兜底滤掉，其余照常渲染', () => {
    const hookOwned: ResumableSession = { ...entry('/x/hermes'), session_id: 'hook-key', summary: 'hook 的记录' }
    const rows = folderRows(
      [],
      [hookOwned, entry('/x/hermes')],
      new Date('2026-01-02T01:00:00Z'),
      t,
      new Set(['hook-key']),
    )
    expect(rows).toHaveLength(1)
    expect(rows[0]!.summary).toBe('摘要 /x/hermes')
  })

  it('hookSessionKeys 只收非远程来源且有会话键的行', () => {
    const keys = hookSessionKeys([
      session({ id: 'a', source: 'agent', session_key: 'agent-key' }),
      session({ id: 'h', source: 'hook', session_key: 'hook-key' }),
      session({ id: 'e', source: 'hook', session_key: '' }),
      session({ id: 'legacy', source: undefined, session_key: 'legacy-key' }),
    ])
    expect([...keys].sort()).toEqual(['hook-key', 'legacy-key'])
  })
})

describe('folderRows（票 45 排序与行视图；票 55 行解剖）', () => {
  it('已知行按最近活动倒序在前，仅电脑行按时间倒序在后', () => {
    const known = [
      session({ id: 'old', title: '旧的', display_name: '旧的', last_event_at: '2026-01-01T00:00:00Z' }),
      session({ id: 'new', title: '新的', display_name: '新的', last_event_at: '2026-01-03T00:30:00Z', state: 'running', pending_requests: 2 }),
    ]
    const older = entry('/x/hermes')
    older.session_id = 'uuid-older'
    older.created_at = '2026-01-01T00:00:00Z'
    const newer = entry('/x/hermes')
    newer.session_id = 'uuid-newer'
    newer.created_at = '2026-01-03T00:00:00Z'
    const rows = folderRows(known, [older, newer], new Date('2026-01-03T01:00:00Z'), t)
    expect(rows.map((r) => r.kind)).toEqual(['known', 'known', 'computer', 'computer'])
    expect(rows[0]!.id).toBe('new')
    expect(rows[1]!.id).toBe('old')
    expect(rows[2]!.resumable?.session_id).toBe('uuid-newer')
    expect(rows[0]!.cancellable, '运行中的远程行可停止').toBe(true)
    expect(rows[0]!.active, '运行中的行带活跃圆点标记').toBe(true)
    expect(rows[1]!.active).toBe(false)
    expect(rowOf(rows, '新的').time, '相对时间走同一套文案').toContain('time.')
  })

  // 票 55 审查 ④：waiting（等你确认）也是活跃——行上有圆点、可停止，
  // 助手行的“进行中”计数把 waiting 一并算进去（不恢复状态文字）。
  it('waiting 的行也是活跃行（圆点 + 可停止），active 计入 waiting', () => {
    const waiting = session({ id: 'w1', state: 'waiting', display_name: '等你确认', token_name: '工作机' })
    const rows = folderRows([waiting], [], new Date('2026-01-02T01:00:00Z'), t)
    expect(rows[0]!.active, 'waiting 行带圆点').toBe(true)
    expect(rows[0]!.cancellable, 'waiting 行可停止').toBe(true)
    expect(assistantActiveCount([waiting], '工作机'), '进行中计数计入 waiting').toBe(1)
    expect(assistantActiveCount([session({ state: 'idle', token_name: '工作机' })], '工作机')).toBe(0)
  })

  // 票 55：会话行标题 = 标题 → 对话的第一句话（可续开扫描带回的摘要）→
  // “未命名对话”。项目名不再当侧栏行标题（同一文件夹里全叫项目名分不出
  // 谁是谁）；服务器已知行没有现成首条消息字段时不新增请求。
  it('已知行标题：标题优先，其次首条消息摘要，都没有叫未命名对话', () => {
    const titled = session({ id: 't1', display_name: '自定义', title: '自定义标题' })
    const withSummary = session({ id: 't2', display_name: 'hermes', session_key: 'key-sum' })
    const matched = entry('/x/hermes')
    matched.session_id = 'key-sum'
    matched.summary = '帮我把登录页改一下'
    const bare = session({ id: 't3', display_name: 'hermes' })
    const rows = folderRows([titled, withSummary, bare], [matched], new Date('2026-01-02T01:00:00Z'), t)
    expect(rowOf(rows, '自定义标题').id).toBe('t1')
    expect(rowOf(rows, '帮我把登录页改一下').id, '摘要来自同键的电脑记录').toBe('t2')
    expect(rowOf(rows, 'agentPanel.untitledSession').id, '没有标题也没有摘要：未命名对话').toBe('t3')
  })

  // 票 55：短标识只在同名会话旁显示——文件夹内标题唯一的行不摆短标识，
  // 标题撞名的行都摆，用于分辨谁是谁。
  it('短标识只在同名会话旁显示（文件夹内标题去重判定）', () => {
    const dupA = session({ id: 'd1', title: '同一个名字', display_name: '同一个名字', short_key: 'aaaa' })
    const dupB = session({ id: 'd2', title: '同一个名字', display_name: '同一个名字', short_key: 'bbbb' })
    const unique = session({ id: 'd3', title: '独一无二', display_name: '独一无二', short_key: 'cccc' })
    const rows = folderRows([dupA, dupB, unique], [], new Date('2026-01-02T01:00:00Z'), t)
    expect(rows.filter((r) => r.title === '同一个名字').every((r) => r.showKey === true), '同名行都显示短标识').toBe(true)
    expect(rowOf(rows, '独一无二').showKey, '标题唯一不显示').toBe(false)
    expect(rows.filter((r) => r.title === '同一个名字').map((r) => r.shortKey).sort()).toEqual(['aaaa', 'bbbb'])
  })

  // 票 55：助手行第二行“N 个对话 · M 个进行中”的 N：该助手名下已知的
  // 远程对话数（列表首页现成字段，不新增请求）。
  it('assistantSessionCount 按助手名数已知的远程对话', () => {
    const rows = [
      session({ id: 'a', token_name: '工作机' }),
      session({ id: 'b', token_name: '工作机' }),
      session({ id: 'c', token_name: '备用机' }),
      session({ id: 'h', source: 'hook', token_name: '工作机' }),
    ]
    expect(assistantSessionCount(rows, '工作机')).toBe(2)
    expect(assistantSessionCount(rows, '备用机')).toBe(1)
    expect(assistantSessionCount(rows, '没有的助手')).toBe(0)
  })
})

describe('sessionFolder / 分页停点（票 45 ②③）', () => {
  it('目录键：cwd 缺省回退空串（兜底组）', () => {
    expect(sessionFolder(session({ cwd: '/x/hermes' }))).toBe('/x/hermes')
    expect(sessionFolder(session({ cwd: undefined }))).toBe('')
  })

  it('offset + 返回条数 >= total 时停止；否则继续', () => {
    expect(pageHasMore({ offset: 0, items: new Array(50).fill(null), total: 61 })).toBe(true)
    expect(pageHasMore({ offset: 50, items: new Array(11).fill(null), total: 61 })).toBe(false)
    expect(pageHasMore({ offset: 0, items: [], total: 0 })).toBe(false)
  })
})

// —— 票 55 修订：过路文件夹并成一行（视图层变换，服务端数据不动）——
// 只有没有自有会话、且恰好一个子文件夹的目录才是过路：并进链尾，行标签
// 'a / b / c'；合并节点的 path/键 = 链尾真实路径（懒加载、范围外判定、
// 展开状态、徽标都按链尾继续工作）。
describe('compactFolderTree（票 55 修订：折叠过路文件夹链）', () => {
  // treeOf 从索引条目（计数进树前被清零，评审钉过的口径）与已知会话（真
  // 实的“自有会话”计数来源）建树。
  const treeOf = (
    entries: Array<{ folder: string; count?: number }>,
    sessions: SessionSummary[] = [],
  ): FolderNode[] =>
    folderTree(folderEntries(entries.map((entry) => ({ ...entry, count: entry.count ?? 0 })), sessions))

  it('三级链并成一行：键与计数取链尾，标签按 a / b / c 连接', () => {
    const tree = treeOf(
      [{ folder: '/x/a' }, { folder: '/x/a/b' }, { folder: '/x/a/b/c' }],
      [
        session({ id: 'c1', cwd: '/x/a/b/c' }),
        session({ id: 'c2', cwd: '/x/a/b/c' }),
        session({ id: 'c3', cwd: '/x/a/b/c' }),
      ],
    )
    const compacted = compactFolderTree(tree)
    expect(compacted).toHaveLength(1)
    const merged = compacted[0]!
    expect(merged.path, '合并节点的身份 = 链尾真实路径').toBe('/x/a/b/c')
    expect(normalizePath(merged.path)).toBe('/x/a/b/c')
    expect(merged.count, '计数取链尾').toBe(3)
    expect(merged.label, '分隔符是带空格的 a / b / c').toBe('a / b / c')
    expect(merged.children).toEqual([])
    // 输入树全程不被改动。
    expect(tree[0]!.label).toBe('a')
    expect(tree[0]!.children).toHaveLength(1)
  })

  it('只在“无自有会话且恰好一个子目录”时合并：有会话或两个子目录都停', () => {
    // b 有自己的会话：a 并进 b 为止，b 不再往下并（c 仍是独立行）。
    const withOwn = compactFolderTree(treeOf(
      [{ folder: '/x/a' }, { folder: '/x/a/b' }, { folder: '/x/a/b/c' }],
      [
        session({ id: 'b1', cwd: '/x/a/b' }),
        session({ id: 'b2', cwd: '/x/a/b' }),
        session({ id: 'c1', cwd: '/x/a/b/c' }),
      ],
    ))
    expect(withOwn).toHaveLength(1)
    expect(withOwn[0]!.label).toBe('a / b')
    expect(withOwn[0]!.count).toBe(2)
    expect(withOwn[0]!.children.map((c) => c.label)).toEqual(['c'])

    // a 下有两个子目录：a 不是过路，原样三行。
    const branching = compactFolderTree(treeOf([
      { folder: '/x/a' },
      { folder: '/x/a/b1' },
      { folder: '/x/a/b2' },
    ]))
    expect(branching).toHaveLength(1)
    expect(branching[0]!.label).toBe('a')
    expect(branching[0]!.children.map((c) => c.label)).toEqual(['b1', 'b2'])

    // a 自己有会话（已知行）：绝不合并，b 仍是它的子行。
    const ownRow = compactFolderTree(treeOf(
      [{ folder: '/x/a' }, { folder: '/x/a/b' }],
      [session({ id: 'a1', cwd: '/x/a' })],
    ))
    expect(ownRow.map((n) => n.label)).toEqual(['a'])
    expect(ownRow[0]!.children.map((c) => c.label)).toEqual(['b'])
  })

  it('索引里缺席或计数为 0 的过路照折；索引计数 > 0 的目录不折（折叠会藏行）', () => {
    const tree = treeOf([{ folder: '/x/a' }, { folder: '/x/a/b' }])
    // 索引缺席：视为无自有会话，照折。
    expect(compactFolderTree(tree, indexOwnCounts([]))[0]!.label).toBe('a / b')
    // 索引里计数为 0：同样是过路，照折。
    expect(compactFolderTree(tree, indexOwnCounts([{ folder: '/x/a', count: 0 }]))[0]!.label).toBe('a / b')
    // 索引说 a 自有 5 条：不折（这些行不进树就会被藏掉）。
    expect(compactFolderTree(tree, indexOwnCounts([{ folder: '/x/a', count: 5 }]))[0]!.label).toBe('a')
    // Windows 拼写差异按归一键对照。
    expect(compactFolderTree(tree, indexOwnCounts([{ folder: '/X/A', count: 5 }]))[0]!.label).toBe('a')
  })

  it('合并节点的展开状态仍挂在链尾键上：sectionTree 按链尾装配子目录', () => {
    const tree = compactFolderTree(treeOf(
      [
        { folder: '/x/a' },
        { folder: '/x/a/b' },
        { folder: '/x/a/b/c' },
        { folder: '/x/a/b/c/d' },
        { folder: '/x/a/b/c/d/d1' },
      ],
      [
        session({ id: 'd1', cwd: '/x/a/b/c/d' }),
        session({ id: 'd2', cwd: '/x/a/b/c/d' }),
        session({ id: 'x1', cwd: '/x/a/b/c/d/d1' }),
      ],
    ))
    expect(tree, 'a→b→c 全是过路：整链并成一行，链尾是 d').toHaveLength(1)
    expect(tree[0]!.path).toBe('/x/a/b/c/d')
    const resolve = (path: string) => ({
      badge: 2,
      rows: [],
      loading: false,
      loaded: true,
      hasMore: path === '/x/a/b/c/d',
      expandable: true,
    })
    const collapsed = sectionTree(tree, new Set(), 0, resolve)
    expect(collapsed[0]!.key).toBe('/x/a/b/c/d')
    expect(collapsed[0]!.expanded).toBe(false)
    expect(collapsed[0]!.children).toEqual([])
    const open = sectionTree(tree, new Set(['/x/a/b/c/d']), 0, resolve)
    expect(open[0]!.expanded).toBe(true)
    expect(open[0]!.children.map((c) => c.key)).toEqual(['/x/a/b/c/d/d1'])
    expect(collectMorePaths(open), '滚到底续页取链尾').toEqual(['/x/a/b/c/d'])
  })

  it('折叠链标签过长时头部省略，末段始终完整可见', () => {
    expect(mergedFolderLabel(['subtree', 'deep'])).toBe('subtree / deep')
    const segments = Array.from({ length: 9 }, (_, i) => `folder-${i}`)
    expect(segments.join(' / ').length).toBeGreaterThan(MERGED_LABEL_MAX)
    const label = mergedFolderLabel(segments)
    expect(label.startsWith('…'), '头部以省略号起头').toBe(true)
    expect(label.endsWith('folder-8'), '末段完整保留').toBe(true)
    expect(label.length).toBeLessThanOrEqual(MERGED_LABEL_MAX)
    // 末段自己就超长：保末段尾部，仍以省略号起头。
    const longLeaf = mergedFolderLabel(['x', 'f'.repeat(80)])
    expect(longLeaf.startsWith('…')).toBe(true)
    expect(longLeaf.endsWith('f'.repeat(MERGED_LABEL_MAX - 1))).toBe(true)
    // 折叠树走同一规则。
    const chain = segments.map((_, i) => `/x/${segments.slice(0, i + 1).join('/')}`)
    const tree = treeOf(chain.map((folder) => ({ folder })))
    expect(compactFolderTree(tree)[0]!.label).toBe(label)
  })
})

// —— 票 55 修订：补回被省略的祖先段 ——
// 文件夹索引只上报有自有会话的目录（agent/folders.go 的 count>0），过路目录
// 在树里没有节点，子目录会变成根、只显示末段（多个同名末段分不清）。这个
// 纯变换把“最近的真实祖先（树里的节点或允许根）与节点之间”的段补进标签。
describe('withInheritedAncestors（票 55 修订：补回被省略的祖先段）', () => {
  const nodesOf = (folders: string[]): FolderNode[] =>
    folderTree(folderEntries(folders.map((folder) => ({ folder, count: 0 })), []))

  const findNode = (nodes: readonly FolderNode[], path: string): FolderNode | undefined => {
    const key = normalizePath(path)
    for (const node of nodes) {
      if (normalizePath(node.path) === key) return node
      const child = findNode(node.children, path)
      if (child !== undefined) return child
    }
    return undefined
  }

  const nodeAt = (nodes: readonly FolderNode[], path: string): FolderNode => {
    const node = findNode(nodes, path)
    if (node === undefined) throw new Error(`找不到节点 ${path}`)
    return node
  }

  it('根节点补回允许根之下被省略的段：.../chain/only → chain / only', () => {
    const out = withInheritedAncestors(nodesOf(['/workspace/chain/only']), ['/workspace'])
    expect(out).toHaveLength(1)
    expect(out[0]!.path).toBe('/workspace/chain/only')
    expect(out[0]!.label).toBe('chain / only')
  })

  it('嵌套缺段：subtree 下 deep/down 标 deep / down，再下一层 floor 只标 floor', () => {
    const out = withInheritedAncestors(
      nodesOf(['/workspace/subtree', '/workspace/subtree/deep/down', '/workspace/subtree/deep/down/floor']),
      ['/workspace'],
    )
    expect(nodeAt(out, '/workspace/subtree').label).toBe('subtree')
    expect(nodeAt(out, '/workspace/subtree/deep/down').label).toBe('deep / down')
    expect(nodeAt(out, '/workspace/subtree/deep/down/floor').label).toBe('floor')
  })

  it('省略段超过 3 段时只留最近两段，前面用 … / 收', () => {
    const out = withInheritedAncestors(nodesOf(['/workspace/a/b/c/d/leaf']), ['/workspace'])
    expect(out[0]!.label).toBe('… / c / d / leaf')
  })

  it('盘符段不占宽度：丢掉前导 E: / C:', () => {
    // 允许根 E:/work 不在树里：其下的 chain/only 只补允许根之下的段。
    const throughRoot = withInheritedAncestors(nodesOf(['E:/work/chain/only']), ['E:/work'])
    expect(throughRoot[0]!.label).toBe('chain / only')
    expect(throughRoot[0]!.label.startsWith('E:')).toBe(false)
    // 没有允许根边界时，前导盘符同样不显示。
    expect(withInheritedAncestors(nodesOf(['E:/work']), [])[0]!.label).toBe('work')
  })

  it('混合分隔符与 Windows 大小写差异按归一路径对照，展示保留原拼写', () => {
    const out = withInheritedAncestors(nodesOf(['C:\\Work\\Chain\\only']), ['c:/work'])
    expect(out[0]!.label).toBe('Chain / only')
  })

  it('允许根本身（树里没有祖先）保持裸末段；允许根的直接子目录也不编造祖先', () => {
    expect(withInheritedAncestors(nodesOf(['/workspace']), ['/workspace'])[0]!.label).toBe('workspace')
    expect(withInheritedAncestors(nodesOf(['/workspace/project']), ['/workspace'])[0]!.label).toBe('project')
  })

  it('只改 label：path/count/children 与输入对象原样保留（不可变）', () => {
    const tree = nodesOf(['/workspace/chain/only', '/workspace/chain/only/floor'])
    const before = JSON.stringify(tree)
    const out = withInheritedAncestors(tree, ['/workspace'])
    expect(JSON.stringify(tree), '输入不被改动').toBe(before)
    expect(out[0]).not.toBe(tree[0])
    expect(out[0]!.path).toBe(tree[0]!.path)
    expect(out[0]!.count).toBe(tree[0]!.count)
    expect(out[0]!.children[0]).not.toBe(tree[0]!.children[0])
  })

  // 上一次修复漏掉的真实数据形状：索引只有 count>0 的目录（没有过路节点），
  // 嵌套目录因此直接成为根——标签必须自己带上被省略的祖先段。
  it('真实数据形状：索引只含 count>0 的目录，行标签仍带祖先', () => {
    const index: AgentFolder[] = [
      { folder: '/workspace/subtree/deep/down', count: 4 },
      { folder: '/workspace/chain/only', count: 2 },
    ]
    const sessions = [
      session({ id: 'k1', cwd: '/workspace/subtree/deep/down/floor' }),
      session({ id: 'k2', cwd: '/workspace/subtree/deep/down' }),
    ]
    const tree = compactFolderTree(
      withInheritedAncestors(folderTree(folderEntries(index, sessions)), ['/workspace']),
      indexOwnCounts(index),
    )
    expect(nodeAt(tree, '/workspace/chain/only').label).toBe('chain / only')
    const down = nodeAt(tree, '/workspace/subtree/deep/down')
    expect(down.label).toBe('subtree / deep / down')
    expect(down.children.map((child) => child.label)).toEqual(['floor'])
    expect(tree.map((node) => node.label), '不再有只剩末段的 down 行').not.toContain('down')
  })

  it('compactFolderTree 接在补段之后：链标签不重复（subtree / deep / down 只出现一次）', () => {
    const tree = nodesOf([
      '/workspace/subtree',
      '/workspace/subtree/deep',
      '/workspace/subtree/deep/down',
    ])
    const compacted = compactFolderTree(withInheritedAncestors(tree, ['/workspace']))
    expect(compacted).toHaveLength(1)
    expect(compacted[0]!.label).toBe('subtree / deep / down')
  })
})