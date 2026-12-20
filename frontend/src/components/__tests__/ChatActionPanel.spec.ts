// 票 65：底部动作面板上的“看进展”（电脑上的条目）。电脑条目出按钮；
// 目录不在允许的文件夹 / 多助手命中不了时禁用并说明；远程助手离线仍可点
// 并给离线说明；已知行不出“看进展”。
import { describe, expect, it } from 'vitest'
import ChatActionPanel from '@/components/ChatActionPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { FollowTarget } from '@/components/chatViewModel'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import type { SessionSummary } from '@/api/schema'

const knownSession: SessionSummary = {
  id: 'sess-a',
  state: 'idle',
  project_name: 'hermes',
  display_name: 'hermes',
  short_key: 'c3d4',
  sub_agent: false,
  pending_requests: 0,
  source: 'agent',
  last_event_at: '2026-01-01T00:00:00Z',
  created_at: '2026-01-01T00:00:00Z',
}

const readyFollow: FollowTarget = { state: 'ready', agentId: 'ag-1', online: true }

function computerRow(overrides: Partial<SidebarRowView> = {}): SidebarRowView {
  return {
    key: 'computer-uuid-1',
    kind: 'computer',
    id: 'uuid-1',
    title: '电脑上的旧对话',
    summary: '摘要',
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
      summary: '摘要',
      created_at: '2026-01-01T00:00:00Z',
      interactive: false,
      folder: '/x/hermes',
    },
    ...overrides,
  }
}

function mountPanel(row: SidebarRowView | null, followTarget: FollowTarget, agentOnline = true): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatActionPanel, {
    props: { row, busy: false, followTarget, agentOnline },
  })
}

describe('ChatActionPanel（票 65 看进展）', () => {
  it('电脑条目：出“看进展”主按钮与说明，点击发出 view', async () => {
    const wrapper = mountPanel(computerRow(), readyFollow)
    const button = wrapper.find('[data-testid="chat-action-view"]')
    expect(button.exists()).toBe(true)
    expect(button.text()).toContain('看进展')
    expect(button.text()).toContain('只读：看电脑上的最新内容，不起进程')
    expect(button.classes()).toContain('chat-action__button--primary')
    expect(button.attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="chat-action-view-offline"]').exists()).toBe(false)
    await button.trigger('click')
    expect(wrapper.emitted('view')).toHaveLength(1)
  })

  it('目录不在允许的文件夹：按钮禁用并说明，提示经 aria-describedby 关联', async () => {
    const wrapper = mountPanel(computerRow(), { state: 'notAllowed', agentId: '', online: true })
    const button = wrapper.find('[data-testid="chat-action-view"]')
    expect(button.attributes('disabled')).toBeDefined()
    const hint = wrapper.find('[data-testid="chat-action-view-hint"]')
    expect(hint.text()).toContain('允许的文件夹')
    expect(hint.text()).not.toContain('白名单')
    expect(hint.attributes('id')).toBe('chat-action-view-hint')
    expect(button.attributes('aria-describedby')).toBe('chat-action-view-hint')
    await button.trigger('click')
    expect(wrapper.emitted('view')).toBeUndefined()
  })

  it('多个助手命中不了 / 没有可用助手：禁用并给看进展专用说明', () => {
    const ambiguous = mountPanel(computerRow(), { state: 'ambiguous', agentId: '', online: true })
    expect(ambiguous.find('[data-testid="chat-action-view"]').attributes('disabled')).toBeDefined()
    const ambiguousHint = ambiguous.find('[data-testid="chat-action-view-hint"]')
    expect(ambiguousHint.text()).toContain('几台')
    expect(ambiguousHint.text()).toContain('无法确定')

    const none = mountPanel(computerRow(), { state: 'offline', agentId: '', online: false }, false)
    expect(none.find('[data-testid="chat-action-view"]').attributes('disabled')).toBeDefined()
    expect(none.find('[data-testid="chat-action-view-hint"]').text()).toContain('还没有远程助手')
  })

  it('远程助手离线：不禁用，按钮下给离线说明并关联，点击仍发出 view', async () => {
    const wrapper = mountPanel(computerRow(), { state: 'ready', agentId: 'ag-1', online: false }, false)
    const button = wrapper.find('[data-testid="chat-action-view"]')
    expect(button.attributes('disabled')).toBeUndefined()
    const offline = wrapper.find('[data-testid="chat-action-view-offline"]')
    expect(offline.text()).toBe('电脑上的远程助手不在线，暂时看不到完整内容；恢复在线后会自动补齐')
    expect(offline.attributes('id')).toBe('chat-action-view-offline')
    expect(button.attributes('aria-describedby')).toBe('chat-action-view-offline')
    await button.trigger('click')
    expect(wrapper.emitted('view')).toHaveLength(1)
  })

  it('已知行不出“看进展”：继续与复制照旧', () => {
    const wrapper = mountPanel(computerRow({ kind: 'known', onlyComputer: false, onComputer: true, known: knownSession }), readyFollow)
    expect(wrapper.find('[data-testid="chat-action-view"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-action-continue"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-action-fork"]').exists()).toBe(true)
  })
})