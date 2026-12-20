// 票 65：侧栏动作 useChatSidebarActions.viewRow——电脑条目点“看进展”：
// 按会话键 + 目录调跟随接口，成功后收起面板并进入跟随行（离线也进入）；
// 失败 toast 服务端消息；目标不可用时不发请求。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/api/client'
import { followLocalSession } from '@/api/agentFollow'
import type { AgentProxy } from '@/api/schema'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import { useChatSidebarActions } from '@/components/useChatSidebarActions'

vi.mock('@/api/agentFollow', () => ({ followLocalSession: vi.fn() }))
vi.mock('@/api/endpoints', () => ({
  interruptSession: vi.fn(),
  resumeAgentSession: vi.fn(),
  stopAllAgentSessions: vi.fn(),
  stopSession: vi.fn(),
}))
vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showConfirmDialog: vi.fn() }
})

const followMock = vi.mocked(followLocalSession)

function computerRow(overrides: Partial<SidebarRowView> = {}): SidebarRowView {
  return {
    key: 'computer-uuid-1',
    kind: 'computer',
    id: 'uuid-1',
    title: '电脑上的旧对话',
    summary: '',
    shortKey: 'c5d6',
    showKey: false,
    state: '',
    active: false,
    remote: true,
    onlyComputer: true,
    onComputer: false,
    cancellable: false,
    time: '',
    timeTitle: '',
    known: null,
    resumable: {
      session_id: 'uuid-1',
      display_name: '',
      summary: '',
      created_at: '2026-01-01T00:00:00Z',
      interactive: false,
      folder: '',
    },
    ...overrides,
  }
}

function proxy(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'ag-1', name: '工作机', online: true, folders: ['/x/hermes'], running_sessions: 0, ...overrides }
}

function setup(selected: AgentProxy | undefined = proxy()) {
  const opened: string[] = []
  const toasts: string[] = []
  const actions = useChatSidebarActions({
    selectedProxy: () => selected,
    t: (key) => key,
    toast: (message) => toasts.push(message),
    openSession: (id) => opened.push(id),
    afterStopAll: () => {},
    afterEnded: () => {},
  })
  return { actions, opened, toasts }
}

beforeEach(() => {
  followMock.mockReset()
  followMock.mockResolvedValue({ follow_session_id: 'follow-row-1', online: true })
})

describe('useChatSidebarActions.viewRow（票 65）', () => {
  it('电脑条目：按 agent_id + session_key + cwd 调跟随，收起面板并进入跟随行', async () => {
    const { actions, opened, toasts } = setup()
    actions.openRow(computerRow(), '/x/hermes')
    expect(actions.actionRow.value).not.toBeNull()

    await actions.viewRow()

    expect(followMock).toHaveBeenCalledWith({ agent_id: 'ag-1', session_key: 'uuid-1', cwd: '/x/hermes' })
    expect(opened).toEqual(['follow-row-1'])
    expect(actions.actionRow.value).toBeNull()
    expect(actions.actionBusy.value).toBe(false)
    expect(toasts).toEqual([])
  })

  it('条目自带 folder 时优先用它；离线助手仍进入（页面给离线提示）', async () => {
    const { actions, opened } = setup(proxy({ online: false }))
    const row = computerRow({
      resumable: {
        session_id: 'uuid-sub',
        display_name: '',
        summary: '',
        created_at: '2026-01-01T00:00:00Z',
        interactive: false,
        folder: '/x/hermes/sub',
      },
    })
    actions.openRow(row, '/x/hermes')
    await actions.viewRow()

    expect(followMock).toHaveBeenCalledWith({ agent_id: 'ag-1', session_key: 'uuid-sub', cwd: '/x/hermes/sub' })
    expect(opened).toEqual(['follow-row-1'])
  })

  it('失败：toast 服务端消息，不进入，面板留着可重试', async () => {
    followMock.mockRejectedValueOnce(new ApiError(409, 'conflict', '这个对话记录不对'))
    const { actions, opened, toasts } = setup()
    actions.openRow(computerRow(), '/x/hermes')
    await actions.viewRow()

    expect(toasts).toEqual(['这个对话记录不对'])
    expect(opened).toEqual([])
    expect(actions.actionRow.value).not.toBeNull()
    expect(actions.actionBusy.value).toBe(false)
  })

  it('非服务端错误：toast 白话兜底', async () => {
    followMock.mockRejectedValueOnce(new Error('network'))
    const { actions, toasts } = setup()
    actions.openRow(computerRow(), '/x/hermes')
    await actions.viewRow()
    expect(toasts).toEqual(['chatView.failed'])
  })

  it('目录不在允许的文件夹：不发请求；非电脑条目也不发', async () => {
    const outside = setup(proxy({ folders: ['/y/blog'] }))
    outside.actions.openRow(computerRow(), '/x/hermes')
    await outside.actions.viewRow()
    expect(followMock).not.toHaveBeenCalled()
    expect(outside.opened).toEqual([])

    const known = setup()
    known.actions.openRow(computerRow({ kind: 'known', onlyComputer: false }), '/x/hermes')
    await known.actions.viewRow()
    expect(followMock).not.toHaveBeenCalled()
  })
})