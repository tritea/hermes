// 对话内停止键用例（remote-agent 票 21，spec 决策 33）：运行中的 composer
// 停止键出现（方块停止图标，claude code 同款）；点击调
// POST /sessions/{id}/interrupt（进程保留，只打断当前生成），乐观清掉
// “正在生成”指示、等状态事件收敛（running prop 转 false 后停止键消失）；
// 停止请求失败 toast、指示恢复可重试；在途防重复提交；非运行态没有停止键。
// 票 32（对话即队列）：生成中发送键不再隐藏——发送与停止并排，输入框保持
// 可用；生成中发送照常走 POST（steering），回显对账后标“已并入当前轮”；
// 两个按钮互不阻塞。票 32 追加：远程会话“已结束”不再禁输入（服务端经
// message.send 自动续开原对话），hooks 会话维持禁用。端点全部 mock。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { mountWithApp } from '@/test-utils/mount'
import { ApiError } from '@/api/client'
import { StreamEventType } from '@/api/schema'
import type { StreamEvent } from '@/api/schema'
import { dispatchEvent } from '@/realtime/wiring'
import * as endpoints from '@/api/endpoints'

vi.mock('@/api/endpoints', () => ({
  listSessionMessages: vi.fn(),
  sendSessionMessage: vi.fn(),
  interruptSession: vi.fn(),
  getClaudeSession: vi.fn(),
  getSettings: vi.fn(),
  listInstructions: vi.fn(),
  createInstruction: vi.fn(),
  cancelInstruction: vi.fn(),
  listSessionEvents: vi.fn(),
  listRequests: vi.fn(),
  listRequestsHistory: vi.fn(),
  getRequestDetail: vi.fn(),
  submitDecision: vi.fn(),
  listNotices: vi.fn(),
  markNoticeRead: vi.fn(),
  endNoticeHold: vi.fn(),
}))

// vant 只替身 showToast（jsdom 里 toast 异步挂载，节点断言不稳）：失败
// 路径的断言落在调用上。
const showToastMock = vi.hoisted(() => vi.fn())

vi.mock('vant', async () => {
  const actual = await vi.importActual<typeof import('vant')>('vant')
  return { ...actual, showToast: showToastMock }
})

const listSessionMessages = vi.mocked(endpoints.listSessionMessages)
const getSettings = vi.mocked(endpoints.getSettings)
const listRequestsHistory = vi.mocked(endpoints.listRequestsHistory)
const getRequestDetail = vi.mocked(endpoints.getRequestDetail)
const interruptSession = vi.mocked(endpoints.interruptSession)
const sendSessionMessage = vi.mocked(endpoints.sendSessionMessage)

async function flush(times = 4): Promise<void> {
  for (let i = 0; i < times; i++) {
    await vi.dynamicImportSettled?.()
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

function mountPanel(running = false): VueWrapper {
  return mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running } }) as VueWrapper
}

// mountEndedPanel 挂“会话已结束”形态：remote 指明来源（票 32 起远程会话
// 的 ended 不再禁输入），agentOffline 指明所在远程助手是否在线。
function mountEndedPanel(remote = false, agentOffline = false): VueWrapper {
  return mountWithApp(SessionChatPanel, {
    props: { sessionID: 'sess-1', running: false, ended: true, remote, agentOffline },
  }) as VueWrapper
}

// agentMessageEvent 造一条 agent.message 轻量信号（载荷只有 claude_session_id
// 与 max_seq，正文一律按 seq 回拉）——回显对账的触发器。
function agentMessageEvent(maxSeq: number): StreamEvent {
  return {
    seq: 1,
    type: StreamEventType.AgentMessage,
    ref_id: 'sess-1',
    payload: { claude_session_id: 'sess-1', max_seq: maxSeq },
    created_at: '2026-01-02T00:10:00Z',
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  showToastMock.mockReset()
  listSessionMessages.mockReset()
  getSettings.mockReset()
  listRequestsHistory.mockReset()
  getRequestDetail.mockReset()
  interruptSession.mockReset()
  sendSessionMessage.mockReset()
  // 挂载路径的缺省回包：空消息流、无 pending 权限、deny 兜底开启。
  listSessionMessages.mockResolvedValue({ messages: [], has_more: false })
  getSettings.mockResolvedValue({ instruction_templates: [], deny_on_timeout: true } as never)
  listRequestsHistory.mockResolvedValue({ items: [], total: 0 })
  getRequestDetail.mockRejectedValue(new Error('no detail in this test'))
  interruptSession.mockResolvedValue(undefined)
  sendSessionMessage.mockResolvedValue(undefined)
})

describe('对话内停止键（票 21，spec 决策 33）', () => {
  it('非运行态：只有发送键，没有停止键', async () => {
    const wrapper = mountPanel(false)
    await flush()

    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
  })

  it('运行态：发送键与停止键并排（票 32 对话即队列）——停止键带停止语义的 aria 标签与方块图标', async () => {
    const wrapper = mountPanel(true)
    await flush()

    const stop = wrapper.find('[data-testid="chat-stop"]')
    expect(stop.exists()).toBe(true)
    expect(stop.attributes('aria-label')).toBe('停止生成')
    // 停止图标是方块（claude code 同款视觉），不是文字按钮。
    expect(stop.find('.session-chat__stop-icon').exists()).toBe(true)
    // 票 32：生成中不再隐藏发送键——两个按钮并存，输入框保持可用。
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeUndefined()
  })

  it('运行态点发送：照常调 POST（steering），不触发停止流程', async () => {
    const wrapper = mountPanel(true)
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('排队一条')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()

    expect(sendSessionMessage).toHaveBeenCalledTimes(1)
    expect(sendSessionMessage).toHaveBeenCalledWith('sess-1', '排队一条')
    // 两个按钮互不替代：发送不打断生成（interrupt 不被调），“正在生成”
    // 指示也不因发送而消失。
    expect(interruptSession).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(true)
  })

  it('生成中发送的回显对账后标“已并入当前轮”（与普通“已送达”区分）', async () => {
    const wrapper = mountPanel(true)
    await flush()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('并入这条')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(wrapper.find('[data-testid="chat-echo"]').attributes('data-status')).toBe('sending')

    // 服务端回放（本会话 user 行）到达：副本转 sent，文案用“并入当前轮”档。
    listSessionMessages.mockResolvedValueOnce({
      messages: [{ seq: 1, role: 'user', content_type: 'text', text: '并入这条', created_at: '2026-01-02T00:00:00Z' }],
      has_more: false,
    })
    dispatchEvent(agentMessageEvent(1))
    await flush()

    const echo = wrapper.find('[data-testid="chat-echo"]')
    expect(echo.attributes('data-status')).toBe('sent')
    expect(echo.find('[data-testid="chat-echo-status"]').text()).toBe('已并入当前轮')
  })

  it('停止在途时发送照常可用（互不阻塞）', async () => {
    let release!: (v: void) => void
    interruptSession.mockImplementationOnce(() => new Promise<void>((resolve) => { release = resolve }))
    const wrapper = mountPanel(true)
    await flush()

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    // interrupt 在途：停止键禁用防重复，但发送不被牵连。
    expect(wrapper.find('[data-testid="chat-stop"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-testid="chat-input"] textarea').setValue('打断前也在排队')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sendSessionMessage).toHaveBeenCalledTimes(1)
    expect(sendSessionMessage).toHaveBeenCalledWith('sess-1', '打断前也在排队')

    release()
    await flush()
    expect(interruptSession).toHaveBeenCalledTimes(1)
  })

  it('点击停止：调 POST interrupt，乐观清掉“正在生成”指示', async () => {
    const wrapper = mountPanel(true)
    await flush()
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(true)

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await flush()

    expect(interruptSession).toHaveBeenCalledTimes(1)
    expect(interruptSession).toHaveBeenCalledWith('sess-1')
    // 乐观收敛：不等状态事件，“正在生成”指示立刻消失。
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(false)
  })

  it('在途防重复提交：stopping 门内再点不重复调用', async () => {
    let release!: (v: void) => void
    interruptSession.mockImplementationOnce(() => new Promise<void>((resolve) => { release = resolve }))
    const wrapper = mountPanel(true)
    await flush()

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    release()
    await flush()

    expect(interruptSession).toHaveBeenCalledTimes(1)
  })

  it('停止失败：toast 提示，“正在生成”指示恢复，可再次点击', async () => {
    interruptSession.mockRejectedValueOnce(new ApiError(409, 'agent_offline', '代理不在线'))
    const wrapper = mountPanel(true)
    await flush()

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('代理不在线')
    // 失败恢复：指示回到 running 的真实状态，停止键仍在（可重试）。
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(true)

    interruptSession.mockResolvedValueOnce(undefined)
    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await flush()
    expect(interruptSession).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(false)
  })

  it('停止失败且错误不带消息：回退通用失败文案', async () => {
    interruptSession.mockRejectedValueOnce(new Error('network down'))
    const wrapper = mountPanel(true)
    await flush()

    await wrapper.find('[data-testid="chat-stop"]').trigger('click')
    await flush()

    expect(showToastMock).toHaveBeenCalledWith('停止失败')
  })

  it('状态事件收敛：running 转 false 后停止键消失、发送键恢复', async () => {
    const wrapper = mountPanel(true)
    await flush()
    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(true)

    // 轮次信号 → 父层详情刷新 → running prop 收敛（面板只看 prop）。
    await wrapper.setProps({ running: false })
    await flush()

    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-send"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-generating"]').exists()).toBe(false)
  })

  it('ended：维持既有禁用发送形态，不出现停止键', async () => {
    const wrapper = mountWithApp(SessionChatPanel, { props: { sessionID: 'sess-1', running: false, ended: true } }) as VueWrapper
    await flush()

    expect(wrapper.find('[data-testid="chat-stop"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-ended"]').exists()).toBe(true)
  })

  // —— 票 32 追加（用户实测痛点）：远程会话“已结束”只是这一轮的句点，
  // message.send 服务端自动续开原对话（spec 3 决策 6）——禁输入等于把
  // 多设备继续对话的门焊死。远程 ended 不再禁用 composer；hooks 维持。 ——

  it('远程会话已结束：输入与发送仍可用，不再显示“会话已结束”', async () => {
    const wrapper = mountEndedPanel(true)
    await flush()

    expect(wrapper.find('[data-testid="chat-ended"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="chat-send"]').attributes('disabled')).toBeUndefined()

    await wrapper.find('[data-testid="chat-input"] textarea').setValue('唤醒它')
    await wrapper.find('[data-testid="chat-send"]').trigger('click')
    await flush()
    expect(sendSessionMessage).toHaveBeenCalledWith('sess-1', '唤醒它')
  })

  it('远程会话已结束且助手离线：给“上线后自动继续”提示，输入仍可用', async () => {
    const wrapper = mountEndedPanel(true, true)
    await flush()

    const hint = wrapper.find('[data-testid="chat-agent-offline"]')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toContain('不在线')
    expect(wrapper.find('[data-testid="chat-input"] textarea').attributes('disabled')).toBeUndefined()
  })

  it('远程会话已结束且助手在线：不插提示（发送即自然续开）', async () => {
    const wrapper = mountEndedPanel(true, false)
    await flush()

    expect(wrapper.find('[data-testid="chat-agent-offline"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-ended"]').exists()).toBe(false)
  })
})
