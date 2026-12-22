// 票 68 新接口契约（规划 §2.1 / §2.2 / §2.3）：GET /agent/conversations 的
// 参数与回应 schema，以及 schema.ts 上新增字段的向前兼容（旧数据不补字段
// 也能解析）。只 mock 请求层：断言拼出的路径与参数，schema 用真实解析。
import { beforeEach, describe, expect, it, vi } from 'vitest'

const requestMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/client', () => ({
  request: requestMock,
  requestBlob: vi.fn(),
  voidSchema: {},
  ApiError: class ApiError extends Error {},
}))

const { listConversations } = await import('@/api/agentConversations')
const { conversationDriverSchema, conversationSchema, conversationPageSchema } = await import(
  '@/api/conversationSchema'
)
const { resumablePageSchema, resumableSessionSchema, sessionDetailSchema } = await import('@/api/schema')

const conversationItem = {
  id: 'web-1',
  session_key: 'key-1',
  cwd: '/x/hermes',
  project_name: 'hermes',
  title: '统一对话',
  display_name: '统一对话',
  short_key: 'c3d4',
  sub_agent: false,
  web_session_id: 'web-1',
  local_session_id: 'local-1',
  view_only: false,
  state: 'running',
  pending_requests: 0,
  driver: { state: 'web_running', agent_online: true, updated_at: '2026-01-02T00:30:00Z' },
  created_at: '2026-01-01T00:00:00Z',
}

function pathOf(callIndex = 0): string {
  return String(requestMock.mock.calls[callIndex]![0].path)
}

beforeEach(() => {
  requestMock.mockReset()
  requestMock.mockResolvedValue({
    data: { items: [conversationItem], total: 1, page: 1, limit: 50 },
  })
})

describe('listConversations（GET /agent/conversations）', () => {
  it('只带必填 agent_id 时路径最简，回应按分页对象解析', async () => {
    const page = await listConversations({ agent_id: 'ag-1' })
    expect(pathOf()).toBe('/agent/conversations?agent_id=ag-1')
    const call = requestMock.mock.calls[0]![0]
    expect(call.method).toBe('GET')
    expect(page.total).toBe(1)
    expect(page.page).toBe(1)
    expect(page.limit).toBe(50)
    expect(page.items).toHaveLength(1)
    expect(page.items[0]!.id).toBe('web-1')
    expect(page.items[0]!.driver.state).toBe('web_running')
  })

  it('folder / subtree / open / page / limit 按契约编码为字符串', async () => {
    await listConversations({
      agent_id: 'ag-1',
      folder: '/x/hermes',
      subtree: 0,
      open: 1,
      page: 2,
      limit: 100,
    })
    expect(pathOf()).toBe(
      '/agent/conversations?agent_id=ag-1&folder=%2Fx%2Fhermes&subtree=0&open=1&page=2&limit=100',
    )
  })

  it('subtree=true 编成 1；open=false 不带 open 参数', async () => {
    await listConversations({ agent_id: 'ag-1', subtree: true, open: false })
    expect(pathOf()).toBe('/agent/conversations?agent_id=ag-1&subtree=1')
  })
})

describe('conversationSchema（§2.1 列表条目与 §2.3 详情块）', () => {
  it('驱动状态是封闭词汇：四种字面量，其余拒绝', () => {
    for (const state of ['local_running', 'local_waiting', 'web_running', 'none']) {
      expect(conversationDriverSchema.safeParse(state).success).toBe(true)
    }
    expect(conversationDriverSchema.safeParse('running').success).toBe(false)
  })

  it('列表条目解析出全部契约字段；分页回应是 {items,total,page,limit}', () => {
    const parsed = conversationSchema.parse(conversationItem)
    expect(parsed.web_session_id).toBe('web-1')
    expect(parsed.local_session_id).toBe('local-1')
    expect(parsed.driver.agent_online).toBe(true)
    expect(parsed.created_at).toBe('2026-01-01T00:00:00Z')
    const page = conversationPageSchema.parse({ items: [conversationItem], total: 1, page: 1, limit: 50 })
    expect(page.items).toHaveLength(1)
    expect(page.total).toBe(1)
  })

  it('详情块（§2.3 的 agent_id / row_ids 形态）同样能被 conversationSchema 解析且字段不被丢掉', () => {
    const detailBlock = {
      id: 'web-1',
      agent_id: 'ag-1',
      web_session_id: 'web-1',
      local_session_id: 'local-1',
      row_ids: ['web-1', 'local-1'],
      driver: { state: 'local_running', agent_online: true, updated_at: '2026-01-02T00:30:00Z' },
    }
    const parsed = conversationSchema.parse(detailBlock)
    expect(parsed.id).toBe('web-1')
    expect(parsed.agent_id).toBe('ag-1')
    expect(parsed.row_ids).toEqual(['web-1', 'local-1'])
    expect(parsed.driver.state).toBe('local_running')
    // 票 72：旧服务端缺 last_prompt 按空串收。
    expect(parsed.last_prompt).toBe('')
  })

  it('票 72：last_prompt 是字符串，列表条目与详情块原样收下', () => {
    const listItem = conversationSchema.parse({ ...conversationItem, last_prompt: '最后一条提问' })
    expect(listItem.last_prompt).toBe('最后一条提问')
    const detailBlock = conversationSchema.parse({
      id: 'web-1',
      driver: { state: 'none', agent_online: true, updated_at: '2026-01-02T00:30:00Z' },
      last_prompt: '最后一条提问',
    })
    expect(detailBlock.last_prompt).toBe('最后一条提问')
  })

  it('sessionDetailSchema 的 conversation 可为 null 或缺键（旧服务端/存量 fixture 不补也能通过）', () => {
    const base = {
      id: 'sess-1',
      display_name: 'hermes',
      queued_instructions: 0,
    }
    const missing = sessionDetailSchema.parse(base)
    expect(missing.conversation ?? null).toBeNull()
    const nulled = sessionDetailSchema.parse({ ...base, conversation: null })
    expect(nulled.conversation).toBeNull()
    const withBlock = sessionDetailSchema.parse({
      ...base,
      conversation: {
        id: 'web-1',
        agent_id: 'ag-1',
        web_session_id: 'web-1',
        local_session_id: null,
        row_ids: ['web-1'],
        driver: { state: 'web_running', agent_online: true, updated_at: '2026-01-02T00:30:00Z' },
      },
    })
    expect(withBlock.conversation?.row_ids).toEqual(['web-1'])
    expect(withBlock.conversation?.agent_id).toBe('ag-1')
  })
})

describe('可续开契约新增字段（§2.2）', () => {
  it('条目新增 conversation_id（null 表示只在电脑上），旧数据缺键不失败', () => {
    const withID = resumableSessionSchema.parse({
      session_id: 'uuid-1',
      conversation_id: 'web-1',
    })
    expect(withID.conversation_id).toBe('web-1')
    const onlyComputer = resumableSessionSchema.parse({ session_id: 'uuid-2', conversation_id: null })
    expect(onlyComputer.conversation_id).toBeNull()
    const old = resumableSessionSchema.parse({ session_id: 'uuid-3' })
    expect(old.conversation_id ?? null).toBeNull()
  })

  it('分页回应新增 stale / scanned_at；旧回应缺键不失败', () => {
    const fresh = resumablePageSchema.parse({
      items: [],
      total: 0,
      offset: 0,
      limit: 50,
      stale: true,
      scanned_at: '2026-01-02T00:30:00Z',
    })
    expect(fresh.stale).toBe(true)
    expect(fresh.scanned_at).toBe('2026-01-02T00:30:00Z')
    const old = resumablePageSchema.parse({ items: [], total: 0, offset: 0, limit: 50 })
    expect(old.stale === true).toBe(false)
  })
})