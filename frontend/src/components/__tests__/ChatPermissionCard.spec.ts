// 对话内权限卡的验签状态用例（票 24）：代理挑战验签失败（可能被篡改）时
// 标红并禁用批准，拒绝永远可用；未配对同样禁用批准并给配对引导。
import { describe, expect, it } from 'vitest'
import ChatPermissionCard from '@/components/ChatPermissionCard.vue'
import { mountWithApp } from '@/test-utils/mount'

function card(challengeState?: 'verified' | 'invalid' | 'no_pairing') {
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
  }
}

function mountCard(challengeState?: 'verified' | 'invalid' | 'no_pairing') {
  return mountWithApp(ChatPermissionCard, { props: { card: card(challengeState), denyOnTimeout: false } })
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
