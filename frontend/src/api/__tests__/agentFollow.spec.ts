// 票 65 看进展端点契约（规划 §1.1）：POST /agent/sessions/follow。
// 只 mock 请求层：断言路径、请求体与 schema 解析（与 agentPaging.spec 同一手法）。
import { beforeEach, describe, expect, it, vi } from 'vitest'

const requestMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/client', () => ({
  request: requestMock,
  requestBlob: vi.fn(),
  voidSchema: {},
  ApiError: class ApiError extends Error {},
}))

const { agentFollowRequestSchema, agentFollowResultSchema, followLocalSession } = await import('@/api/agentFollow')

beforeEach(() => {
  requestMock.mockReset()
  requestMock.mockResolvedValue({ data: { follow_session_id: 'follow-1', online: true } })
})

describe('agentFollow（票 65 看进展契约）', () => {
  it('本机行模式：POST /agent/sessions/follow，体为 agent_id + local_session_id，回应解出两个字段', async () => {
    const result = await followLocalSession({ agent_id: 'ag-1', local_session_id: 'row-local-1' })
    expect(requestMock).toHaveBeenCalledWith({
      method: 'POST',
      path: '/agent/sessions/follow',
      body: { agent_id: 'ag-1', local_session_id: 'row-local-1' },
      schema: expect.anything(),
    })
    expect(result).toEqual({ follow_session_id: 'follow-1', online: true })
  })

  it('电脑条目模式：体为 agent_id + session_key + cwd；请求 schema 拒绝二选一都给或都不给', async () => {
    await followLocalSession({ agent_id: 'ag-1', session_key: 'uuid-1', cwd: '/x/hermes' })
    expect(requestMock.mock.calls[0]![0].body).toEqual({
      agent_id: 'ag-1',
      session_key: 'uuid-1',
      cwd: '/x/hermes',
    })
    expect(agentFollowRequestSchema.safeParse({ agent_id: 'ag-1' }).success).toBe(false)
    expect(
      agentFollowRequestSchema.safeParse({ agent_id: 'ag-1', local_session_id: 'l', session_key: 'k', cwd: '/x' }).success,
    ).toBe(false)
  })

  it('online=false 照常解析；online 缺键按 false 收', async () => {
    requestMock.mockResolvedValue({ data: { follow_session_id: 'follow-2', online: false } })
    await expect(followLocalSession({ agent_id: 'ag-1', local_session_id: 'l' })).resolves.toEqual({
      follow_session_id: 'follow-2',
      online: false,
    })
    expect(agentFollowResultSchema.parse({ follow_session_id: 'follow-3' })).toEqual({
      follow_session_id: 'follow-3',
      online: false,
    })
  })
})