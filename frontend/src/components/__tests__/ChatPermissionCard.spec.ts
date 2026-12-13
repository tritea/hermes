// 对话内权限卡的验签状态用例（票 24）：代理挑战验签失败（可能被篡改）时
// 标红并禁用批准，拒绝永远可用；未配对同样禁用批准并给配对引导。
import { describe, expect, it } from 'vitest'
import ChatPermissionCard from '@/components/ChatPermissionCard.vue'
import { mountWithApp } from '@/test-utils/mount'

function card(
  challengeState?: 'verified' | 'invalid' | 'no_pairing',
  agentRisk?: string,
  agentSession?: boolean,
  rememberTool?: boolean,
) {
  return {
    id: 'req-1',
    toolName: 'Bash',
    summary: 'echo hi',
    createdAt: '2026-01-01T00:00:00Z',
    waitUntil: null,
    secondsLeft: 0,
    status: 'pending' as const,
    deciding: false,
    contentText: 'echo hi',
    challengeState,
    agentRisk,
    agentSession,
    rememberTool,
  }
}

function mountCard(challengeState?: 'verified' | 'invalid' | 'no_pairing', agentRisk?: string) {
  return mountWithApp(ChatPermissionCard, { props: { card: card(challengeState, agentRisk), denyOnTimeout: false } })
}

describe('ChatPermissionCard 的挑战验签状态（票 24）', () => {
  it('验签失败：标红警告、批准禁用、拒绝仍可用', async () => {
    const wrapper = mountCard('invalid')
    expect(wrapper.find('[data-testid="chat-perm-warn-invalid"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-perm-allow"]').attributes('disabled')).toBeDefined()
    const deny = wrapper.find('[data-testid="chat-perm-deny"]')
    expect(deny.attributes('disabled')).toBeUndefined()
    await deny.trigger('click')
    expect(wrapper.emitted('decide')?.[0]).toEqual([{ type: 'deny' }])
  })

  it('未配对：给配对引导、批准禁用、拒绝可用', async () => {
    const wrapper = mountCard('no_pairing')
    expect(wrapper.find('[data-testid="chat-perm-warn-unpaired"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-perm-allow"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-perm-deny"]').attributes('disabled')).toBeUndefined()
  })

  it('验签通过：无警告、批准可点', async () => {
    const wrapper = mountCard('verified')
    expect(wrapper.find('[data-testid="chat-perm-warn-invalid"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-perm-warn-unpaired"]').exists()).toBe(false)
    const allow = wrapper.find('[data-testid="chat-perm-allow"]')
    expect(allow.attributes('disabled')).toBeUndefined()
    await allow.trigger('click')
    expect(wrapper.emitted('decide')?.[0]).toEqual([{ type: 'allow' }])
  })

  it('旧助手（无挑战）：保持原行为，批准可点', async () => {
    const wrapper = mountCard(undefined)
    expect(wrapper.find('[data-testid="chat-perm-allow"]').attributes('disabled')).toBeUndefined()
  })
})

describe('ChatPermissionCard 的本机风险分级（票 27）', () => {
  it('红色：显示醒目警示条', () => {
    const wrapper = mountCard('verified', 'red')
    expect(wrapper.find('[data-testid="chat-perm-high-risk"]').text()).toBe('本机判定：高风险操作')
  })

  it('黄色/绿色：不显示警示条（维持现状）', () => {
    expect(mountCard('verified', 'yellow').find('[data-testid="chat-perm-high-risk"]').exists()).toBe(false)
    expect(mountCard('verified', 'green').find('[data-testid="chat-perm-high-risk"]').exists()).toBe(false)
  })
})

describe('ChatPermissionCard 的“本对话内不再询问”（票 28）', () => {
  function mountRemember(agentSession: boolean | undefined, rememberTool?: boolean) {
    return mountWithApp(ChatPermissionCard, {
      props: { card: card('verified', undefined, agentSession, rememberTool), denyOnTimeout: false },
    })
  }

  it('远程助手会话：显示次级按钮与高风险说明，点击提交 allow + remember_tool', async () => {
    const wrapper = mountRemember(true)
    const button = wrapper.find('[data-testid="chat-perm-remember"]')
    expect(button.exists()).toBe(true)
    expect(button.text()).toBe('本对话内不再询问')
    expect(wrapper.find('[data-testid="chat-perm-remember-hint"]').text()).toBe('高风险操作仍会询问')
    await button.trigger('click')
    expect(wrapper.emitted('decide')?.[0]).toEqual([{ type: 'allow', remember_tool: true }])
  })

  it('非远程会话（本机上报/旧服务端）：不显示该按钮', () => {
    expect(mountRemember(false).find('[data-testid="chat-perm-remember"]').exists()).toBe(false)
    expect(mountRemember(undefined).find('[data-testid="chat-perm-remember"]').exists()).toBe(false)
  })

  it('已决策：带记忆的允许显示“本次对话内已允许”', () => {
    const wrapper = mountWithApp(ChatPermissionCard, {
      props: {
        card: { ...card('verified', undefined, true, true), status: 'approved' as const },
        denyOnTimeout: false,
      },
    })
    expect(wrapper.find('[data-testid="chat-perm-decided"]').text()).toBe('本次对话内已允许')
  })

  it('普通允许仍显示“已批准”', () => {
    const wrapper = mountWithApp(ChatPermissionCard, {
      props: {
        card: { ...card('verified', undefined, true, false), status: 'approved' as const },
        denyOnTimeout: false,
      },
    })
    expect(wrapper.find('[data-testid="chat-perm-decided"]').text()).toBe('已批准')
  })
})
