// 跟随状态行组件用例（票 64，方案 E）：none 不渲染任何节点；三档各自渲染
// 真实的中文文案（挂载走真实双语包），data-testid 节点在场——“存在”落到
// 真实节点与完整文案上。
import { describe, expect, it } from 'vitest'
import ChatFollowStatus from '@/components/ChatFollowStatus.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { FollowStatus } from '@/components/chatFollowStatus'

function mountStatus(status: FollowStatus): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatFollowStatus, { props: { status } })
}

describe('ChatFollowStatus（票 64 跟随状态行）', () => {
  it('none：不渲染状态行节点', () => {
    const wrapper = mountStatus({ kind: 'none' })
    expect(wrapper.find('[data-testid="chat-follow-status"]').exists()).toBe(false)
    expect(wrapper.find('.session-chat__follow').exists()).toBe(false)
  })

  it('just：渲染“电脑上的窗口：刚刚有更新”，testid 在场', () => {
    const wrapper = mountStatus({ kind: 'just' })
    const node = wrapper.find('[data-testid="chat-follow-status"]')
    expect(node.exists()).toBe(true)
    expect(node.classes()).toContain('session-chat__follow')
    expect(node.text()).toBe('电脑上的窗口：刚刚有更新')
  })

  it('minutes：渲染“电脑上的窗口：N 分钟前有更新”', () => {
    const wrapper = mountStatus({ kind: 'minutes', n: 5 })
    const node = wrapper.find('[data-testid="chat-follow-status"]')
    expect(node.exists()).toBe(true)
    expect(node.text()).toBe('电脑上的窗口：5 分钟前有更新')
  })

  it('hours：渲染“电脑上的窗口：N 小时前有更新”', () => {
    const wrapper = mountStatus({ kind: 'hours', n: 3 })
    const node = wrapper.find('[data-testid="chat-follow-status"]')
    expect(node.exists()).toBe(true)
    expect(node.text()).toBe('电脑上的窗口：3 小时前有更新')
  })
})
