// 聊天侧栏纯逻辑（remote-agent 票 45，spec 决策 51）：文件夹成树（已知
// 会话的目录 ∪ 文件夹索引，按路径嵌套、空目录不出现）、页签互不混入、
// 已知行与“仅电脑”行的去重与动作可选项、分页停点。全部纯函数，输入不被
// 改动。
import { describe, expect, it } from 'vitest'
import type { AgentFolder, ResumableSession, SessionSummary } from '@/api/schema'
import {
  folderEntries,
  folderRows,
  folderTree,
  knownSessionKeys,
  pageHasMore,
  sessionFolder,
  sessionsForTab,
  visibleFolders,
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

  // 评审：interactive=true 是服务端“这个会话键属于当前用户”的标记——它
  // 说明 Hermes 认得这条对话，只是可能落在已知第一页之外；不应再标“仅
  // 电脑”、也不该让用户以为要接管别人家的会话。
  it('interactive 条目（Hermes 认得、落在已知第一页之外）不标仅电脑，按继续处理', () => {
    const rows = folderRows([], [entry('/x/hermes'), resumableInteractive()], new Date('2026-01-02T01:00:00Z'), t)
    const known = rowOf(rows, '摘要 interactive')
    expect(known.kind, '仍然要靠续开拿到 Hermes 行，不是已知行本身').toBe('computer')
    expect(known.onlyComputer, 'interactive 不算仅电脑').toBe(false)
    expect(known.resumable?.interactive).toBe(true)
  })
})

describe('folderRows（票 45 排序与行视图）', () => {
  it('已知行按最近活动倒序在前，仅电脑行按时间倒序在后', () => {
    const known = [
      session({ id: 'old', display_name: '旧的', last_event_at: '2026-01-01T00:00:00Z' }),
      session({ id: 'new', display_name: '新的', last_event_at: '2026-01-03T00:30:00Z', state: 'running', pending_requests: 2 }),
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
    expect(rows[0]!.pending).toBe(2)
    expect(rows[0]!.cancellable, '运行中的远程行可停止').toBe(true)
    expect(rows[0]!.stateKey).toBe('sessions.stateRunning')
    expect(rowOf(rows, '新的').time, '相对时间走同一套文案').toContain('time.')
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