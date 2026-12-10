// 代理面板纯逻辑单测（remote-agent 票 05，spec 3.11）：表驱动用例，不挂
// 组件。覆盖在线代理过滤、目录下拉选项构造、默认代理选择、目录保留、
// 分叉续开判定（ADR-0014：交互会话一律分叉）与跳转目标 ID 兜底。
import { describe, expect, it } from 'vitest'
import {
  folderOptions,
  isForkResume,
  onlineAgents,
  pickDefaultAgent,
  pickFolder,
  proxyDisplayName,
  resumeTargetId,
} from '@/components/agentPanelModel'
import type { AgentProxy, ResumableSession } from '@/api/schema'

function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return {
    agent_id: 'ag-1',
    name: '工作机',
    online: true,
    folders: ['/x/hermes', '/y/blog'],
    running_sessions: 2,
    ...overrides,
  }
}

function resumableRow(overrides: Partial<ResumableSession> = {}): ResumableSession {
  return {
    session_id: 'sess-r1',
    display_name: '修复登录页',
    summary: '先把失败的用例跑绿',
    created_at: '2026-12-01T00:00:00Z',
    interactive: false,
    ...overrides,
  }
}

describe('onlineAgents（在线代理过滤）', () => {
  it('只保留 online 为 true 的代理，顺序不变', () => {
    const rows = [proxyRow(), proxyRow({ agent_id: 'ag-2', online: false }), proxyRow({ agent_id: 'ag-3' })]
    const result = onlineAgents(rows)
    expect(result.map((p) => p.agent_id)).toEqual(['ag-1', 'ag-3'])
    // 输入数组不被改动（不可变约定）。
    expect(rows.map((p) => p.agent_id)).toEqual(['ag-1', 'ag-2', 'ag-3'])
  })

  it('缺 online 键（旧服务端缺省）按离线处理', () => {
    const missing = { agent_id: 'ag-9', name: '老代理' } as AgentProxy
    expect(onlineAgents([missing])).toEqual([])
  })
})

describe('folderOptions（目录下拉选项）', () => {
  it('返回代理白名单目录的去重副本，不改原数组', () => {
    const proxy = proxyRow({ folders: ['/a', '/b', '/a'] })
    const options = folderOptions(proxy)
    expect(options).toEqual(['/a', '/b'])
    options.push('/c')
    expect(proxy.folders).toEqual(['/a', '/b', '/a'])
  })

  it('代理缺 folders 键或代理不存在时空列表', () => {
    expect(folderOptions({ agent_id: 'ag-1' } as AgentProxy)).toEqual([])
    expect(folderOptions(undefined)).toEqual([])
  })
})

describe('pickDefaultAgent（默认代理）', () => {
  it('选第一个在线代理；没有在线代理时空串', () => {
    expect(pickDefaultAgent([proxyRow({ agent_id: 'ag-off', online: false }), proxyRow({ agent_id: 'ag-on' })])).toBe('ag-on')
    expect(pickDefaultAgent([proxyRow({ agent_id: 'ag-1', online: false })])).toBe('')
    expect(pickDefaultAgent([])).toBe('')
  })
})

describe('pickFolder（目录保留）', () => {
  it('当前目录还在新代理白名单里就保留', () => {
    expect(pickFolder(proxyRow({ folders: ['/x/hermes', '/y/blog'] }), '/y/blog')).toBe('/y/blog')
  })

  it('不在白名单（含空当前值）落第一个目录；没有目录空串', () => {
    expect(pickFolder(proxyRow({ folders: ['/x/hermes', '/y/blog'] }), '/other')).toBe('/x/hermes')
    expect(pickFolder(proxyRow({ folders: ['/x/hermes'] }), '')).toBe('/x/hermes')
    expect(pickFolder(proxyRow({ folders: [] }), '/x')).toBe('')
    expect(pickFolder(undefined, '/x')).toBe('')
  })
})

describe('isForkResume（分叉续开判定，ADR-0014）', () => {
  it('interactive 为 true（本地交互会话）才分叉；缺键按原地续开', () => {
    expect(isForkResume(resumableRow({ interactive: true }))).toBe(true)
    expect(isForkResume(resumableRow({ interactive: false }))).toBe(false)
    const missing = { session_id: 's' } as ResumableSession
    expect(isForkResume(missing)).toBe(false)
  })
})

describe('resumeTargetId（跳转目标 ID 兜底）', () => {
  it('服务端返回的会话 ID 非空就用它（分叉后是新 ID）；空串回退传入值', () => {
    expect(resumeTargetId('cs-forked', 'sess-r1')).toBe('cs-forked')
    expect(resumeTargetId('', 'sess-r1')).toBe('sess-r1')
  })
})

describe('proxyDisplayName（代理展示名）', () => {
  it('name 非空用 name；缺 name 或空串回退 agent_id', () => {
    expect(proxyDisplayName(proxyRow())).toBe('工作机')
    expect(proxyDisplayName({ agent_id: 'ag-9' } as AgentProxy)).toBe('ag-9')
    expect(proxyDisplayName(proxyRow({ name: '' }))).toBe('ag-1')
  })
})
