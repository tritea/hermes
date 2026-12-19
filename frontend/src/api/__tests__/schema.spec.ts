// 资源 schema 的解析用例：按 api.md 形态能收；封闭词汇之外的值按普通
// 字符串收（向前兼容）；畸形正文让对应 schema 失败而不是抛异常。
import { describe, expect, it } from 'vitest'
import {
  agentMessageSchema,
  agentProxySchema,
  issuedLoginSchema,
  noticeItemSchema,
  noticePayloadSchema,
  planContentSchema,
  questionContentSchema,
  requestDetailSchema,
  requestSummarySchema,
  sessionDetailSchema,
  sessionSummarySchema,
  tokenItemSchema,
} from '@/api/schema'

const summaryPayload = {
  id: '01JZZZZZZZZZZZZZZZZZZZZZZZ',
  kind: 'permission',
  status: 'pending',
  tool_name: 'Bash',
  summary: 'npm test',
  created_at: '2026-01-01T00:00:00Z',
  session: { id: 's1', project_name: 'hermes', cwd: '/x/hermes', state: 'waiting' },
  token: { id: 'u1', name: '工作笔记本' },
  wait_until: null,
  seconds_left: 240,
}

describe('requestSummarySchema', () => {
  it('按 api.md 第 7 节形态解析', () => {
    const parsed = requestSummarySchema.parse(summaryPayload)
    expect(parsed.token.name).toBe('工作笔记本')
    expect(parsed.seconds_left).toBe(240)
    expect(parsed.wait_until).toBeNull()
  })

  it('未知 kind/status 按普通字符串收，不让解析失败', () => {
    const parsed = requestSummarySchema.parse({ ...summaryPayload, kind: 'future_kind', status: 'future_state' })
    expect(parsed.kind).toBe('future_kind')
  })

  it('缺 seconds_left 失败（列表依赖剩余秒数）', () => {
    const broken = { ...summaryPayload } as Record<string, unknown>
    delete broken.seconds_left
    expect(requestSummarySchema.safeParse(broken).success).toBe(false)
  })
})

describe('requestDetailSchema', () => {
  it('在摘要之上收 risk_flags/content/decision', () => {
    const parsed = requestDetailSchema.parse({
      ...summaryPayload,
      risk_flags: ['recursive_delete'],
      content: { command: 'rm -rf /', description: '清理' },
      decision: null,
      response_status: '',
    })
    expect(parsed.risk_flags).toEqual(['recursive_delete'])
    expect(parsed.decision).toBeNull()
  })

  it('结束后的 decision 带附言或答案', () => {
    const parsed = requestDetailSchema.parse({
      ...summaryPayload,
      status: 'denied',
      risk_flags: [],
      content: { command: 'x' },
      decision: { type: 'deny', via: 'web', message: '先不要' },
      response_status: 'sent',
    })
    expect(parsed.decision?.message).toBe('先不要')
    expect(parsed.decision?.via).toBe('web')
  })
})

describe('questionContentSchema', () => {
  it('解析 questions 数组：label 必需、multiSelect 缺省为 false', () => {
    const parsed = questionContentSchema.parse({
      questions: [
        { question: '部署到哪？', options: [{ label: '测试环境' }, { label: '生产环境', description: '谨慎' }], multiSelect: true },
        { question: '继续吗？', options: [{ label: '继续' }] },
      ],
    })
    expect(parsed.questions[0]?.multiSelect).toBe(true)
    expect(parsed.questions[1]?.multiSelect).toBe(false)
    expect(parsed.questions[1]?.options[0]?.description).toBeUndefined()
  })

  it('空 questions、缺 label 都失败；零选项的题放行（表单侧不可提交，拒绝通道仍在）', () => {
    expect(questionContentSchema.safeParse({ questions: [] }).success).toBe(false)
    expect(questionContentSchema.safeParse({ questions: [{ question: 'q', options: [{ description: 'x' }] }] }).success).toBe(false)
    expect(questionContentSchema.safeParse({ questions: 'bad' }).success).toBe(false)
    expect(questionContentSchema.safeParse({ questions: [{ question: 'q', options: [] }] }).success).toBe(true)
  })
})

describe('planContentSchema', () => {
  it('解析 plan 全文', () => {
    expect(planContentSchema.parse({ plan: '# 计划\n1. …' }).plan).toContain('1. …')
  })

  it('plan 缺失或不是字符串失败', () => {
    expect(planContentSchema.safeParse({}).success).toBe(false)
    expect(planContentSchema.safeParse({ plan: 3 }).success).toBe(false)
  })
})

describe('issuedLoginSchema', () => {
  const settings = {
    notify_email: true,
    notify_push: false,
    grace_seconds: 15,
    wait_seconds: 300,
    notify_hourly_cap: 30,
    followup_seconds: 60,
    deny_on_timeout: false,
    deny_message: '',
    instruction_ttl_hours: 72,
    locale: 'zh-CN',
    reject_templates: [],
    instruction_templates: [],
    turn_notice_idle_minutes: 10,
  }
  const user = { id: 'u', email: 'a@b.c', role: 'user', status: 'active', email_verified: true, created_at: '2026-01-01T00:00:00Z', settings }

  it('login 带 expires_in，verify-email 不带也收', () => {
    const full = issuedLoginSchema.parse({ access_token: 'a', refresh_token: 'r', expires_in: 7200, user })
    expect(full.expires_in).toBe(7200)
    const minimal = issuedLoginSchema.parse({ access_token: 'a', refresh_token: 'r', user })
    expect(minimal.expires_in).toBeUndefined()
  })

  it('user.settings 缺字段失败（settings 是完整视图）', () => {
    expect(
      issuedLoginSchema.safeParse({
        access_token: 'a', refresh_token: 'r',
        user: { ...user, settings: { locale: 'zh-CN' } },
      }).success,
    ).toBe(false)
  })
})

describe('tokenItemSchema', () => {
  const policy = {
    watch_mode: true,
    event_policy: {
      'permission-request': true,
      stop: false,
      'user-prompt-submit': true,
      'session-end': false,
    },
    stop_hold_seconds: 120,
  }

  it('解析值守策略；last_used_at / revoked_at 可空', () => {
    const parsed = tokenItemSchema.parse({
      id: 't1', name: 'n', public_id: 'pub12', created_at: '2026-01-01T00:00:00Z',
      last_used_at: null, revoked_at: null, ...policy,
    })
    expect(parsed.last_used_at).toBeNull()
    expect(parsed.watch_mode).toBe(true)
    expect(parsed.event_policy.stop).toBe(false)
    expect(parsed.stop_hold_seconds).toBe(120)
  })

  it('event_policy 缺任一事件键失败（服务端总是补齐四个键）', () => {
    const broken = {
      id: 't1', name: 'n', public_id: 'pub12', created_at: '2026-01-01T00:00:00Z',
      last_used_at: null, revoked_at: null, watch_mode: false, stop_hold_seconds: 60,
      event_policy: { 'permission-request': true, stop: true, 'user-prompt-submit': true },
    }
    expect(tokenItemSchema.safeParse(broken).success).toBe(false)
  })
})

describe('noticeItemSchema', () => {
  const base = {
    id: 'n1', kind: 'turn_finished', title: '一轮结束', body: '最后回复',
    read_at: null, created_at: '2026-01-01T00:00:00Z', session_id: 's-1',
  }

  it('hold_ended_at 接受时间戳、null 与缺键', () => {
    expect(noticeItemSchema.parse({ ...base, hold_ended_at: '2026-01-01T00:01:00Z' }).hold_ended_at)
      .toBe('2026-01-01T00:01:00Z')
    expect(noticeItemSchema.parse({ ...base, hold_ended_at: null }).hold_ended_at).toBeNull()
    expect(noticeItemSchema.parse(base).hold_ended_at).toBeUndefined()
  })
})

describe('noticePayloadSchema', () => {
  it('宽松收摘要视图：空对象也通过，供票 11/13 定稿前兜底', () => {
    expect(noticePayloadSchema.parse({}).title).toBeUndefined()
    const parsed = noticePayloadSchema.parse({ id: 'n1', kind: 'turn_finished', title: '一轮结束', body: '最后回复' })
    expect(parsed.title).toBe('一轮结束')
  })

  it('字段类型不符失败（store 层会退回空对象）', () => {
    expect(noticePayloadSchema.safeParse({ title: 42 }).success).toBe(false)
  })
})

// —— 票 02：会话短标识（spec 4.1 拍板：短标识 4 位、子代理独立、display_name 标题优先） ——

describe('sessionSummarySchema（票 02）', () => {
  const base = {
    id: 's1',
    project_name: 'hermes',
    title: '',
    cwd: '/x/hermes',
    state: 'running',
  }

  it('解析 display_name / short_key / sub_agent', () => {
    const parsed = sessionSummarySchema.parse({
      ...base,
      display_name: '修复登录页',
      short_key: 'c3d4',
      sub_agent: true,
    })
    expect(parsed.display_name).toBe('修复登录页')
    expect(parsed.short_key).toBe('c3d4')
    expect(parsed.sub_agent).toBe(true)
  })

  it('display_name 必填（后端恒带：标题优先的展示名）', () => {
    expect(sessionSummarySchema.safeParse(base).success).toBe(false)
  })

  it('short_key / sub_agent 缺键按默认收（旧服务端兼容，票 02）', () => {
    const parsed = sessionSummarySchema.parse({ ...base, display_name: 'hermes' })
    expect(parsed.short_key).toBe('')
    expect(parsed.sub_agent).toBe(false)
  })

  it('sessionDetailSchema 沿用三个新字段（详情只多详情专有的键）', () => {
    const parsed = sessionDetailSchema.parse({
      ...base,
      display_name: '修复登录页',
      short_key: 'g7h8',
      sub_agent: true,
      queued_instructions: 2,
    })
    expect(parsed.display_name).toBe('修复登录页')
    expect(parsed.short_key).toBe('g7h8')
    expect(parsed.sub_agent).toBe(true)
  })
})

// —— 票 58：可选模型与推理强度 ——

describe('agentProxySchema 清单（票 58）', () => {
  const base = { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x'], running_sessions: 0 }

  it('解析 models / efforts / default_model / default_effort', () => {
    const parsed = agentProxySchema.parse({
      ...base,
      models: [{ id: 'default', label: '默认（当前：claude-sonnet-4-6）' }, { id: 'sonnet', label: 'claude-sonnet-4-6' }],
      efforts: ['low', 'medium', 'high', 'max'],
      default_model: 'sonnet',
      default_effort: 'high',
    })
    expect(parsed.models).toEqual([
      { id: 'default', label: '默认（当前：claude-sonnet-4-6）' },
      { id: 'sonnet', label: 'claude-sonnet-4-6' },
    ])
    expect(parsed.efforts).toEqual(['low', 'medium', 'high', 'max'])
    expect(parsed.default_model).toBe('sonnet')
    expect(parsed.default_effort).toBe('high')
  })

  it('旧服务端缺键：清单为空、缺省为空串（网页不出下拉）', () => {
    const parsed = agentProxySchema.parse(base)
    expect(parsed.models).toEqual([])
    expect(parsed.efforts).toEqual([])
    expect(parsed.default_model).toBe('')
    expect(parsed.default_effort).toBe('')
  })

  it('label 缺省按空串收（展示层回退 id）', () => {
    expect(agentProxySchema.parse({ ...base, models: [{ id: 'opus' }] }).models).toEqual([
      { id: 'opus', label: '' },
    ])
  })
})

describe('sessionSummarySchema effort（票 58）', () => {
  const base = { id: 's1', display_name: 'hermes' }

  it('带 effort 时原样收；旧服务端缺键按空串收', () => {
    expect(sessionSummarySchema.parse({ ...base, model: 'sonnet', effort: 'high' }).effort).toBe('high')
    expect(sessionSummarySchema.parse(base).effort).toBe('')
    expect(sessionSummarySchema.parse({ ...base, effort: 'weird' }).effort).toBe('weird')
  })
})

describe('requestSummarySchema.session（票 02）', () => {
  it('session 块补 title / short_key / sub_agent，cwd 保留', () => {
    const parsed = requestSummarySchema.parse({
      ...summaryPayload,
      session: { ...summaryPayload.session, title: '修复登录页', short_key: 'c3d4', sub_agent: false },
    })
    expect(parsed.session.title).toBe('修复登录页')
    expect(parsed.session.short_key).toBe('c3d4')
    expect(parsed.session.sub_agent).toBe(false)
    expect(parsed.session.cwd).toBe('/x/hermes')
  })
})

// —— 票 03：提醒带会话摘要块（spec 4.5：session {id, display_name, short_key, sub_agent, exists}） ——

describe('notice session 块（票 03）', () => {
  const noticeBase = {
    id: 'n1',
    kind: 'turn_finished',
    title: 'hermes',
    body: '最后回复',
    read_at: null,
    created_at: '2026-01-01T00:00:00Z',
    session_id: 's-1',
  }
  const sessionBlock = { id: 's-1', display_name: '修复登录页', short_key: 'c3d4', sub_agent: false, exists: true }

  it('noticeItemSchema 解析 session 块，session_id 保留不动', () => {
    const parsed = noticeItemSchema.parse({ ...noticeBase, session: sessionBlock })
    expect(parsed.session).toEqual(sessionBlock)
    expect(parsed.session_id).toBe('s-1')
  })

  it('exists:false 的空块（会话行已被清理）也收', () => {
    const empty = { id: 's-1', display_name: '', short_key: '', sub_agent: false, exists: false }
    const parsed = noticeItemSchema.parse({ ...noticeBase, session: empty })
    expect(parsed.session).toEqual(empty)
  })

  it('noticePayloadSchema 收 session 块（notice.created 载荷与 REST 同形）', () => {
    const parsed = noticePayloadSchema.parse({ id: 'n1', kind: 'turn_finished', session: sessionBlock })
    expect(parsed.session).toEqual(sessionBlock)
  })

  it('旧载荷没有 session 键时容忍（.optional()）', () => {
    expect(noticeItemSchema.parse(noticeBase).session).toBeUndefined()
    expect(noticePayloadSchema.parse({ id: 'n1' }).session).toBeUndefined()
  })
})

describe('agentMessageSchema', () => {
  const base = { seq: 3, role: 'user', content_type: 'text', text: '正文', created_at: '2026-01-02T00:00:00Z' }

  it('服务端回应带消息 id（取图按 message_id 定位，票 56）', () => {
    const parsed = agentMessageSchema.parse({ ...base, id: '0f0e1d2c-3b4a-4958-8677-666655554444' })
    expect(parsed.id).toBe('0f0e1d2c-3b4a-4958-8677-666655554444')
  })

  it('旧服务端缺 id 键时收下为 undefined（消息流不因缺 id 失败）', () => {
    expect(agentMessageSchema.parse(base).id).toBeUndefined()
  })
})
