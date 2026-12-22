// 会话详情页的会话名规则（票 72）：显式标题 → conversation.last_prompt
// （最近一条用户提问）→ display_name → 项目名；名字单行省略并带 title 全文。
// 端点全部 mock（只关心会话摘要卡的会话名）。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionDetailView from '@/views/SessionDetailView.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { SessionDetail } from '@/api/schema'
import { conversationSchema } from '@/api/conversationSchema'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  getClaudeSession: vi.fn(),
  getSettings: vi.fn(),
  listInstructions: vi.fn(),
  cancelInstruction: vi.fn(),
  listAgentProxies: vi.fn(),
  listSessionEvents: vi.fn(),
  listRequests: vi.fn(),
  submitDecision: vi.fn(),
  listNotices: vi.fn(),
  markNoticeRead: vi.fn(),
  endNoticeHold: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: 'sess-1' }, query: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

const getClaudeSession = vi.mocked(endpoints.getClaudeSession)
const getSettings = vi.mocked(endpoints.getSettings)
const listInstructions = vi.mocked(endpoints.listInstructions)
const listAgentProxies = vi.mocked(endpoints.listAgentProxies)
const listSessionEvents = vi.mocked(endpoints.listSessionEvents)
const listRequests = vi.mocked(endpoints.listRequests)
const listNotices = vi.mocked(endpoints.listNotices)
const markNoticeRead = vi.mocked(endpoints.markNoticeRead)

function detailRow(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    id: 'sess-1',
    state: 'running',
    project_name: 'hermes',
    cwd: '/x/hermes',
    token_name: '工作机',
    display_name: 'hermes',
    short_key: 'c3d4',
    sub_agent: false,
    queued_instructions: 0,
    last_event_at: '2026-01-02T00:00:00Z',
    created_at: '2026-01-01T00:00:00Z',
    interject: {
      enabled: true,
      local_session_id: 'sess-1',
      state: 'running',
      hold_until: null,
      hold_notice_id: null,
    },
    ...overrides,
  }
}

function identityConversation(lastPrompt: string, title = '') {
  return conversationSchema.parse({
    id: 'web-canon',
    title,
    agent_id: 'ag-1',
    web_session_id: 'web-canon',
    local_session_id: 'sess-1',
    row_ids: ['web-canon', 'sess-1'],
    last_prompt: lastPrompt,
    driver: { state: 'none', agent_online: true, updated_at: '2026-01-02T00:00:00Z' },
  })
}

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function mountDetail(): VueWrapper {
  return mountWithApp(SessionDetailView, {
    global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
  }) as VueWrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  getClaudeSession.mockReset()
  getSettings.mockReset()
  listInstructions.mockReset()
  listAgentProxies.mockReset()
  listSessionEvents.mockReset()
  listRequests.mockReset()
  listNotices.mockReset()
  markNoticeRead.mockReset()
  getClaudeSession.mockResolvedValue(detailRow())
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listInstructions.mockResolvedValue([])
  listAgentProxies.mockResolvedValue([])
  listSessionEvents.mockResolvedValue([])
  listRequests.mockResolvedValue([])
  listNotices.mockResolvedValue([])
  markNoticeRead.mockResolvedValue(undefined)
})

describe('SessionDetailView 会话名（票 72）', () => {
  it('无标题时用 conversation.last_prompt 覆盖 display_name，长文本带 title 全文', async () => {
    const prompt = `${'长'.repeat(120)}…`
    getClaudeSession.mockResolvedValue(
      detailRow({
        title: '',
        display_name: 'hermes',
        project_name: 'hermes',
        conversation: identityConversation(prompt),
      }),
    )
    const wrapper = mountDetail()
    await flush()

    const name = wrapper.find('[data-testid="session-identity"] .session-chip__name')
    expect(name.exists()).toBe(true)
    expect(name.text()).toBe(prompt)
    expect(name.attributes('title')).toBe(prompt)
  })

  it('有显式标题时标题优先于 last_prompt', async () => {
    getClaudeSession.mockResolvedValue(
      detailRow({
        title: '我的标题',
        display_name: '我的标题',
        conversation: identityConversation('最后一条提问', '我的标题'),
      }),
    )
    const wrapper = mountDetail()
    await flush()

    const name = wrapper.find('[data-testid="session-identity"] .session-chip__name')
    expect(name.text()).toBe('我的标题')
    expect(name.attributes('title')).toBe('我的标题')
  })

  it('last_prompt 为空时回退 display_name，再空回退项目名', async () => {
    getClaudeSession.mockResolvedValue(
      detailRow({
        title: '',
        display_name: 'hermes',
        project_name: 'hermes',
        conversation: identityConversation(''),
      }),
    )
    const fallback = mountDetail()
    await flush()
    expect(fallback.find('[data-testid="session-identity"] .session-chip__name').text()).toBe('hermes')
    fallback.unmount()

    getClaudeSession.mockResolvedValue(
      detailRow({
        title: '',
        display_name: '',
        project_name: 'blog',
        conversation: identityConversation(''),
      }),
    )
    const project = mountDetail()
    await flush()
    expect(project.find('[data-testid="session-identity"] .session-chip__name').text()).toBe('blog')
  })
})
