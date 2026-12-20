// 票 65：看进展目标远程助手的纯判定（chatViewModel.pickFollowAgent）：
// 与接管同尺子但不要求在线；目录在允许文件夹内命中唯一助手即可选，离线也
// 可选（online 随结果回报）；唯一助手不覆盖目录 → notAllowed；多助手命中
// 不了 → ambiguous；没有助手 → offline；cwd 为空交给服务器。
import { describe, expect, it } from 'vitest'
import { pickFollowAgent } from '@/components/chatViewModel'
import type { AgentProxy } from '@/api/schema'

function proxy(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'ag-1', name: '工作机', online: true, folders: ['C:/work'], running_sessions: 0, ...overrides }
}

describe('pickFollowAgent（票 65 看进展目标判定）', () => {
  it('目录命中唯一在线助手：ready，带 agentId 与 online=true', () => {
    expect(pickFollowAgent([proxy()], 'C:/work/sub')).toEqual({ state: 'ready', agentId: 'ag-1', online: true })
  })

  it('目录命中唯一离线助手：仍 ready，online=false（离线可点并给提示）', () => {
    expect(pickFollowAgent([proxy({ online: false })], 'C:/work')).toEqual({ state: 'ready', agentId: 'ag-1', online: false })
  })

  it('唯一助手不覆盖目录：notAllowed', () => {
    expect(pickFollowAgent([proxy({ folders: ['D:/other'] })], 'C:/work')).toEqual({
      state: 'notAllowed',
      agentId: '',
      online: false,
    })
  })

  it('多个助手命中不了（或命中多个）：ambiguous', () => {
    const proxies = [proxy({ agent_id: 'a', folders: ['C:/work'] }), proxy({ agent_id: 'b', folders: ['D:/blog'] })]
    expect(pickFollowAgent(proxies, 'E:/misc')).toEqual({ state: 'ambiguous', agentId: '', online: false })
    const both = [proxy({ agent_id: 'a', folders: ['C:/work'] }), proxy({ agent_id: 'b', folders: ['C:/'] })]
    expect(pickFollowAgent(both, 'C:/work/x')).toEqual({ state: 'ambiguous', agentId: '', online: false })
  })

  it('没有助手：offline；cwd 为空时唯一助手交给服务器（ready）', () => {
    expect(pickFollowAgent([], 'C:/work')).toEqual({ state: 'offline', agentId: '', online: false })
    expect(pickFollowAgent([proxy({ online: false })], '')).toEqual({ state: 'ready', agentId: 'ag-1', online: false })
  })
})