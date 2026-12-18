// 会话对话面板用例的共享辅助（测试基础设施，非生产代码）：fixture 造数、
// 挂载包装与滚动替身。从 SessionChatPanel.spec 拆出的公共部分——票 55 把
// 超限的 spec 按职责拆文件，这些造数与包装被多个 spec 共享（vi.mock 仍在
// 各 spec 内联：mock 工厂与模块注册表是文件级的，搬进辅助模块反而绕）。
// 纯函数与纯造数：输入对象不被改动。
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'
import { vi } from 'vitest'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import { StreamEventType } from '@/api/schema'
import type { AgentMessage, MessagesPage, SessionDetail, StreamEvent } from '@/api/schema'

// flush 等微任务队列排空（挂载后的拉取、事件触发的一次拉取都靠它）。
export async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

// messageRow 造一条 agent_messages 行（契约：seq/role/content_type/text/
// created_at）；缺省是普通 user 文本消息。
export function messageRow(seq: number, overrides: Partial<AgentMessage> = {}): AgentMessage {
  return {
    seq,
    role: 'user',
    content_type: 'text',
    text: `消息-${seq}`,
    created_at: '2026-01-02T00:00:00Z',
    ...overrides,
  }
}

// pageOf 造一页消息（has_more 缺省 false）。
export function pageOf(messages: AgentMessage[], hasMore = false): MessagesPage {
  return { messages, has_more: hasMore }
}

// agentMessageEvent 造一条长轮询会派发的 agent.message 轻量信号（载荷只
// 有 claude_session_id + max_seq，正文一律按 seq 回拉，spec 3.5）。
export function agentMessageEvent(claudeSessionID: string, maxSeq: number, seq: number): StreamEvent {
  return {
    seq,
    type: StreamEventType.AgentMessage,
    ref_id: claudeSessionID,
    payload: { claude_session_id: claudeSessionID, max_seq: maxSeq },
    created_at: '2026-01-02T00:10:00Z',
  }
}

// requestEvent 造一条请求事件（票 09 契约：载荷是请求摘要视图，带
// session 块——与 GET /requests 的列表条目同形）。
export function requestEvent(
  type: (typeof StreamEventType)[keyof typeof StreamEventType],
  seq: number,
  overrides: {
    requestID?: string
    sessionID?: string
    status?: string
    toolName?: string
    summary?: string
    secondsLeft?: number
    kind?: string
  } = {},
): StreamEvent {
  const sessionID = overrides.sessionID ?? 'sess-1'
  return {
    seq,
    type,
    ref_id: overrides.requestID ?? 'req-1',
    payload: {
      id: overrides.requestID ?? 'req-1',
      kind: overrides.kind ?? 'permission',
      status: overrides.status ?? 'pending',
      tool_name: overrides.toolName ?? 'Bash',
      summary: overrides.summary ?? 'command=npm test',
      created_at: '2026-01-02T00:10:00Z',
      session: { id: sessionID, project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
      token: { id: 'tok-1', name: 'proxy' },
      wait_until: '2026-01-02T00:12:00Z',
      seconds_left: overrides.secondsLeft ?? 120,
    },
    created_at: '2026-01-02T00:10:00Z',
  }
}

// summaryRow 造一条请求摘要（listRequestsHistory 的列表条目）。
export function summaryRow(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    id: 'req-1',
    kind: 'permission',
    status: 'pending',
    tool_name: 'Bash',
    summary: 'command=npm test',
    created_at: '2026-01-02T00:10:00Z',
    session: { id: 'sess-1', project_name: 'hermes', cwd: '/w', state: 'running', title: '', short_key: 'c3d4', sub_agent: false },
    token: { id: 'tok-1', name: 'proxy' },
    wait_until: '2026-01-02T00:12:00Z',
    seconds_left: 120,
    ...overrides,
  }
}

// detailRow 造会话详情（缺省不带 source：旧服务端形态，按 hook 收）。
export function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'sess-1',
    state: 'running',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    queued_instructions: 0,
    created_at: '2026-01-01T00:00:00Z',
    first_seen_at: '2026-01-01T00:00:00Z',
    ended_at: null,
    ...overrides,
  }
}

// mountPanel 挂页签形态的面板。
export function mountPanel(running = false, ended = false): VueWrapper {
  return mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running, ended } }) as VueWrapper
}

// mountPanelFull 挂工作台形态（fullHeight）：布局契约与页签形态分开验证。
export function mountPanelFull(running = false, ended = false): VueWrapper {
  return mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running, ended, fullHeight: true } }) as VueWrapper
}

// stubScrollMetrics 让 jsdom 元素具备可断言的滚动几何：默认 scrollTop 为 0。
export function stubScrollMetrics(
  stream: DOMWrapper<Element>,
  metrics: { scrollHeight: number; clientHeight: number; scrollTop?: number },
): HTMLElement {
  const el = stream.element as HTMLElement
  Object.defineProperty(el, 'scrollHeight', { value: metrics.scrollHeight, configurable: true })
  Object.defineProperty(el, 'clientHeight', { value: metrics.clientHeight, configurable: true })
  el.scrollTop = metrics.scrollTop ?? 0
  return el
}
