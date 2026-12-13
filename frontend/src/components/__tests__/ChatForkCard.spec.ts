// 分叉续开卡用例（remote-agent 票 15，spec 决策 21 / ADR-0014）：hook 会
// 话工作台 composer 位置的主行动卡——大按钮发 fork 事件；代理离线/目标不
// 明两种禁用态各有文案；在途（busy）时按钮禁用防重复提交。端点不参与，
// 组件只上抛。票 19 方案 C：卡上补次级动作“接管原对话”（takeover 事件，
// 确认弹窗与调用都在父层）——主按钮仍是默认安全档分叉。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ChatForkCard from '@/components/ChatForkCard.vue'
import { mountWithApp } from '@/test-utils/mount'

async function flush(): Promise<void> {
  await vi.dynamicImportSettled?.()
  await new Promise((resolve) => setTimeout(resolve, 0))
}

function mountCard(props: Record<string, unknown> = {}) {
  return mountWithApp(ChatForkCard, { props })
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('ChatForkCard（票 15）', () => {
  it('渲染标题、说明与大按钮；ready 态点击发出 fork 事件', async () => {
    const wrapper = mountCard({ state: 'ready' })
    await flush()

    expect(wrapper.find('[data-testid="chat-fork-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-fork-title"]').text()).toBe('在远程继续这个对话')
    expect(wrapper.find('[data-testid="chat-fork-desc"]').text()).toContain('原来的对话')
    const button = wrapper.find('[data-testid="chat-fork-action"]')
    expect(button.exists()).toBe(true)
    expect(button.text()).toContain('在远程继续')
    expect(button.attributes('disabled')).toBeUndefined()

    await button.trigger('click')
    expect(wrapper.emitted('fork')).toHaveLength(1)
  })

  it('代理离线：按钮禁用并给离线文案，点击不发事件', async () => {
    const wrapper = mountCard({ state: 'offline' })
    await flush()

    const button = wrapper.find('[data-testid="chat-fork-action"]')
    expect(button.attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-fork-hint"]').text()).toContain('不在线')

    await button.trigger('click')
    expect(wrapper.emitted('fork')).toBeUndefined()
  })

  it('目标代理不明（多个在线无法收敛）：按钮禁用并给对应文案', async () => {
    const wrapper = mountCard({ state: 'ambiguous' })
    await flush()

    const button = wrapper.find('[data-testid="chat-fork-action"]')
    expect(button.attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="chat-fork-hint"]').text()).toContain('远程助手')

    await button.trigger('click')
    expect(wrapper.emitted('fork')).toBeUndefined()
  })

  it('busy（分叉在途）：按钮禁用防重复提交，恢复后可再点', async () => {
    const wrapper = mountCard({ state: 'ready', busy: false })
    await flush()

    await wrapper.find('[data-testid="chat-fork-action"]').trigger('click')
    expect(wrapper.emitted('fork')).toHaveLength(1)

    await wrapper.setProps({ busy: true })
    await flush()
    expect(wrapper.find('[data-testid="chat-fork-action"]').attributes('disabled')).toBeDefined()

    await wrapper.setProps({ busy: false })
    await flush()
    await wrapper.find('[data-testid="chat-fork-action"]').trigger('click')
    expect(wrapper.emitted('fork')).toHaveLength(2)
  })

  it('接管原对话（票 19 方案 C）：次级按钮 ready 态发 takeover 事件，主按钮不受影响', async () => {
    const wrapper = mountCard({ state: 'ready' })
    await flush()

    const button = wrapper.find('[data-testid="chat-fork-takeover"]')
    expect(button.exists()).toBe(true)
    expect(button.text()).toContain('接管原对话')
    expect(button.attributes('disabled')).toBeUndefined()

    await button.trigger('click')
    expect(wrapper.emitted('takeover')).toHaveLength(1)
  })

  it('接管按钮与主按钮同一把锁：offline/busy 禁用且不发事件', async () => {
    const wrapper = mountCard({ state: 'offline' })
    await flush()

    const button = wrapper.find('[data-testid="chat-fork-takeover"]')
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(wrapper.emitted('takeover')).toBeUndefined()

    await wrapper.setProps({ state: 'ready', busy: true })
    await flush()
    expect(wrapper.find('[data-testid="chat-fork-takeover"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-testid="chat-fork-takeover"]').trigger('click')
    expect(wrapper.emitted('takeover')).toBeUndefined()
  })
})
