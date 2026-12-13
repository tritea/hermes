// 代理面板纯逻辑单测（remote-agent 票 05，spec 3.11）：表驱动用例，不挂
// 组件。覆盖在线代理过滤、目录下拉选项构造、默认代理选择、目录保留、
// 分叉续开判定（ADR-0014：交互会话一律分叉）、跳转目标 ID 兜底，票 16
// 的可续开行取值（短标识 8 hex 与去 UUID 化标题），以及票 17 的可读性
// 判定与“未命名会话”兜底标题（摘要缺失/乱码不再上标题）。
import { describe, expect, it } from 'vitest'
import {
  folderOptions,
  isForkResume,
  isReadableText,
  onlineAgents,
  pickDefaultAgent,
  pickFolder,
  proxyDisplayName,
  resumableShortKey,
  resumableTitle,
  resumeTargetId,
} from '@/components/agentPanelModel'
import type { Translate } from '@/components/chatWorkspaceModel'
import type { AgentProxy, ResumableSession } from '@/api/schema'

// 纯函数层的 t 用桩实现：模型只负责把文案键与参数拼对，真实文案（中英
// 双语）由挂真实 i18n 的组件用例钉住（SessionsAgentPanel.spec.ts）。
const t: Translate = (key, params) =>
  key === 'agentPanel.untitledSession' ? `未命名对话 · ${params?.key ?? ''}` : key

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

// 票 16（spec 决策 24）：可续开行去 UUID 化——短标识取会话 ID（UUID）的
// 前 8 位 hex，标题用首条消息摘要，UUID 不再作为标题出现。
describe('resumableShortKey（可续开行短标识，票 16）', () => {
  it('UUID 会话 ID 取前 8 位 hex，分隔符不占位', () => {
    expect(resumableShortKey('a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d')).toBe('a1b2c3d4')
    expect(resumableShortKey('A1B2C3D4-E5F6-4A5B-8C9D-0E1F2A3B4C5D')).toBe('A1B2C3D4')
  })

  it('非 UUID 的会话 ID 去连字符后截前 8 位；不足给全量；空串空串', () => {
    expect(resumableShortKey('sess-r1')).toBe('sessr1')
    expect(resumableShortKey('abc')).toBe('abc')
    expect(resumableShortKey('')).toBe('')
  })
})

describe('resumableTitle（可续开行标题，票 16；兜底票 17）', () => {
  it('首条消息摘要（summary）优先——人话上标题，UUID 退场', () => {
    expect(resumableTitle(resumableRow(), t)).toBe('先把失败的用例跑绿')
  })

  it('summary 为空回退 display_name（claude 索引里的摘要也是人话）', () => {
    expect(resumableTitle(resumableRow({ summary: '' }), t)).toBe('修复登录页')
    expect(resumableTitle(resumableRow({ summary: undefined }), t)).toBe('修复登录页')
  })

  it('两个来源都空回退“未命名对话 · 短标识”，整段 UUID 不再作为标题出现', () => {
    const bare = resumableRow({ session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d', summary: '', display_name: '' })
    expect(resumableTitle(bare, t)).toBe('未命名对话 · a1b2c3d4')
  })

  // 票 17（spec 决策 26）：早期测试写过乱码摘要（编码损坏，字符里大量
  // U+FFFD 替换符）——不可读的摘要当缺失处理，落到下一个来源或兜底标题，
  // 乱码不再上标题。
  it('乱码摘要（高比例替换符）当缺失：回退可读的 display_name', () => {
    const mojibake = resumableRow({ summary: '�9���~�9��~��', display_name: '修复登录页' })
    expect(resumableTitle(mojibake, t)).toBe('修复登录页')
  })

  it('乱码摘要与不可读 display_name 同时存在：兜底“未命名对话 · 短标识”', () => {
    const bad = resumableRow({
      session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d',
      summary: '�������ȴ�����',
      display_name: '���',
    })
    expect(resumableTitle(bad, t)).toBe('未命名对话 · a1b2c3d4')
  })

  it('偶发替换符不误伤长摘要（占比低于阈值仍算可读）', () => {
    const mostly = resumableRow({ summary: '正常标题里混入一个�替换符，整体仍可读' })
    expect(resumableTitle(mostly, t)).toBe('正常标题里混入一个�替换符，整体仍可读')
  })
})

// 票 17：文本可读性判定（乱码检测）。判定口径：空串不可读；替换符
// （U+FFFD）与控制字符（C0/C1）占比达到阈值即不可读——编码损坏的摘要
// 的共同特征就是这两种字符扎堆。
describe('isReadableText（可读性判定，票 17）', () => {
  it('空串不可读；正常中英文可读', () => {
    expect(isReadableText('')).toBe(false)
    expect(isReadableText('修复登录页')).toBe(true)
    expect(isReadableText('fix the login page')).toBe(true)
  })

  it('全替换符不可读；高比例替换符不可读', () => {
    expect(isReadableText('����')).toBe(false)
    expect(isReadableText('正常两个字��������')).toBe(false)
  })

  it('控制字符占比高不可读；零星控制/替换字符不误伤', () => {
    expect(isReadableText('\u0001\u0002\u0003\u0004')).toBe(false)
    expect(isReadableText('一段二十个字的正常摘要，末尾混入一个�字符')).toBe(true)
  })
})
