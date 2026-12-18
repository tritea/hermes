// 对话工作台用例的共享辅助（测试基础设施，非生产代码）：fixture 造数、
// matchMedia 替身与事件构造。票 55 把超限的 ChatWorkspaceView.spec 按
// 职责拆文件（主 spec / hook 只读 / 实时收敛），这些造数被多个 spec 共享
// （vi.mock 仍在各 spec 内联：mock 工厂与模块注册表是文件级的）。纯造数：
// 输入对象不被改动。
import type { VueWrapper } from '@vue/test-utils'
import { vi } from 'vitest'
import { mountWithApp } from '@/test-utils/mount'
import ChatWorkspaceView from '@/views/ChatWorkspaceView.vue'
import { StreamEventType } from '@/api/schema'
import type { AgentProxy, SessionDetail, SessionSummary, StreamEvent } from '@/api/schema'

// flush 等微任务队列排空（挂载后的拉取、事件触发的一次拉取都靠它）。
export async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

// stubWide 装 matchMedia 替身：jsdom 对媒体查询没有布局实现，宽窄由用例
// 决定（true=桌面双栏，false=窄屏单栏）。票 55 起有两个断点——900（双栏）
// 与 1280（三栏），替身按查询串区分：desktop 只作用于 1280 的那条。
export function stubWide(matches: boolean, desktop = false): void {
  vi.stubGlobal(
    'matchMedia',
    vi.fn().mockImplementation((query: string) => ({
      matches: query.includes('1280') ? desktop : matches,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
    })),
  )
}

// sessionRow 造一行会话列表（票 52：token_name 对齐默认助手“工作机”）。
export function sessionRow(overrides: Partial<SessionSummary> = {}): SessionSummary {
  return {
    id: 'sess-a',
    state: 'running',
    project_name: 'hermes',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    pending_requests: 0,
    source: 'agent',
    token_name: '工作机',
    last_event_at: new Date(Date.now() - 3 * 60_000).toISOString(),
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

// detailRow 造会话详情（缺省远程会话：来源只影响 composer 形态）。
export function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'sess-a',
    state: 'running',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    source: 'agent',
    session_key: 'claude-key-a',
    queued_instructions: 0,
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

// proxyRow 造一行代理面板数据（分叉/接管目标候选，与 agentPanelModel
// 的 fixture 同形）。
export function proxyRow(overrides: Partial<AgentProxy> = {}): AgentProxy {
  return { agent_id: 'agent-1', name: '工作机', online: true, folders: ['C:/work'], running_sessions: 0, ...overrides }
}

// mountWorkspace 挂工作台视图（路由由各 spec 的 vue-router 替身提供）。
export function mountWorkspace(): VueWrapper {
  return mountWithApp(ChatWorkspaceView) as VueWrapper
}

// deltaEvent 造一条 agent.delta 流式片段（票 08 契约：载荷只有会话 ID、
// 流 ID、块序号与增量文本，不落库）。
export function deltaEvent(claudeSessionID: string, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.AgentDelta,
    ref_id: claudeSessionID,
    payload: { claude_session_id: claudeSessionID, stream_id: 's1', block_index: 0, text: '流式片段' },
    created_at: '2026-01-02T00:10:00Z',
  }
}

// agentMessageEvent 造一条 agent.message 轻量信号（载荷只有会话 ID 与
// max_seq，正文按 seq 回拉）：轮次进展的服务端信号。
export function agentMessageEvent(claudeSessionID: string, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.AgentMessage,
    ref_id: claudeSessionID,
    payload: { claude_session_id: claudeSessionID, max_seq: 1 },
    created_at: '2026-01-02T00:10:00Z',
  }
}

// agentSessionEndedEvent 造一条 agent.session_ended（票 35）：代理断线时
// 服务端把该接入码名下未结束的行标 ended 后逐行发布（载荷只有行 ID）。
export function agentSessionEndedEvent(rowID: string, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.AgentSessionEnded,
    ref_id: rowID,
    payload: { claude_session_id: rowID },
    created_at: '2026-01-02T00:15:00Z',
  }
}
