// 票 45 的分页端点契约（票 43 提供）：新前端一律带分页参数——
// /agent/folders 取轻量文件夹索引；/agent/resumable 与 /agent/dirs 带上
// offset/limit（可续开另带 subtree=0），回应是 {items,total,offset,limit}
// 对象。只 mock 请求层：断言拼出的路径与参数，schema 用真实解析。
import { beforeEach, describe, expect, it, vi } from 'vitest'

const requestMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/client', () => ({
  request: requestMock,
  requestBlob: vi.fn(),
  voidSchema: {},
  ApiError: class ApiError extends Error {
    constructor(
      public status: number,
      public code: string,
      message: string,
    ) {
      super(message)
    }
  },
}))

const { listAgentDirs, listAgentFolders, listResumableSessions } = await import('@/api/endpoints')

function pathOf(callIndex = 0): string {
  return String(requestMock.mock.calls[callIndex]![0].path)
}

beforeEach(() => {
  requestMock.mockReset()
  requestMock.mockResolvedValue({ data: [] })
})

describe('agentPaging 端点（票 45，票 43 契约）', () => {
  it('listAgentFolders 按 agent_id 取轻量文件夹索引', async () => {
    requestMock.mockResolvedValue({ data: [{ folder: '/x/hermes', count: 3 }] })
    const rows = await listAgentFolders('ag-1')
    expect(pathOf()).toBe('/agent/folders?agent_id=ag-1')
    expect(rows).toEqual([{ folder: '/x/hermes', count: 3 }])
  })

  it('listResumableSessions 默认带 offset=0&limit=50&subtree=0，回应按分页对象解析', async () => {
    requestMock.mockResolvedValue({
      data: {
        items: [
          {
            session_id: 'a1b2c3d4-e5f6-4a5b-8c9d-0e1f2a3b4c5d',
            display_name: '修复登录页',
            summary: '',
            created_at: '',
            interactive: false,
            folder: '/x/hermes',
          },
        ],
        total: 61,
        offset: 0,
        limit: 50,
      },
    })
    const page = await listResumableSessions('ag-1', '/x/hermes')
    expect(pathOf()).toBe('/agent/resumable?agent_id=ag-1&folder=%2Fx%2Fhermes&offset=0&limit=50&subtree=0')
    expect(page.total).toBe(61)
    expect(page.items).toHaveLength(1)
  })

  it('listResumableSessions 按传入分页与 subtree 取值', async () => {
    requestMock.mockResolvedValue({ data: { items: [], total: 0, offset: 0, limit: 50 } })
    await listResumableSessions('ag-1', '/x/hermes', { offset: 50, limit: 50, subtree: true })
    expect(pathOf()).toContain('offset=50')
    expect(pathOf()).toContain('subtree=1')
  })

  it('listAgentDirs 带 offset/limit 并解析分页对象（不发送 subtree）', async () => {
    requestMock.mockResolvedValue({
      data: { items: [{ name: 'subproj', path: '/x/hermes/subproj' }], total: 1, offset: 0, limit: 50 },
    })
    const page = await listAgentDirs('ag-1', '/x/hermes', { offset: 0, limit: 50 })
    expect(pathOf()).toBe('/agent/dirs?agent_id=ag-1&folder=%2Fx%2Fhermes&offset=0&limit=50')
    expect(page.items).toEqual([{ name: 'subproj', path: '/x/hermes/subproj' }])
  })
})