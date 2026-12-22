// 票 68：对话页输入框下方的动作区（规划 §3 C3.3）——在电脑上继续
// （仅网页上在跑时出现）、复制一份继续（继续网页/留话且可续开时出现，
// 次级）。票 71 B：说明行退场（离线/没有可用助手/没装 hook 的说明收敛成
// 输入框上方的一行小提示），没有可用按钮时整块不渲染。文案走真实双语包。
import { describe, expect, it } from 'vitest'
import ChatConversationActions from '@/components/ChatConversationActions.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { ComposerMode } from '@/components/conversationModel'
import type { ConversationDriver } from '@/api/conversationSchema'

function mountActions(overrides: {
  mode?: ComposerMode
  driver?: ConversationDriver
  canFork?: boolean
  busy?: boolean
} = {}): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatConversationActions, {
    props: {
      mode: 'send',
      driver: 'web_running',
      canFork: false,
      busy: false,
      ...overrides,
    },
  })
}

describe('ChatConversationActions（票 68）', () => {
  it('网页上在跑：显示“在电脑上继续”，点击发出 continueComputer', async () => {
    const wrapper = mountActions({ mode: 'send', driver: 'web_running' })
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(true)
    const button = wrapper.find('[data-testid="conversation-continue-computer"]')
    expect(button.exists()).toBe(true)
    expect(button.text()).toBe('在电脑上继续')
    expect(wrapper.find('[data-testid="conversation-fork"]').exists()).toBe(false)
    await button.trigger('click')
    expect(wrapper.emitted('continueComputer')).toHaveLength(1)
  })

  it('网页上在跑且可分叉：次级“复制一份继续”与“在电脑上继续”并列', async () => {
    const wrapper = mountActions({ mode: 'send', driver: 'web_running', canFork: true })
    expect(wrapper.find('[data-testid="conversation-continue-computer"]').exists()).toBe(true)
    const fork = wrapper.find('[data-testid="conversation-fork"]')
    expect(fork.exists()).toBe(true)
    expect(fork.text()).toBe('复制一份继续')
    await fork.trigger('click')
    expect(wrapper.emitted('fork')).toHaveLength(1)
  })

  it('继续网页 / 留话且可续开：复制一份继续（次级按钮），点击发出 fork', async () => {
    for (const [mode, driver] of [['continue_web', 'none'], ['interject', 'local_running']] as const) {
      const wrapper = mountActions({ mode, driver, canFork: true })
      const fork = wrapper.find('[data-testid="conversation-fork"]')
      expect(fork.exists()).toBe(true)
      expect(fork.text()).toBe('复制一份继续')
      expect(wrapper.find('[data-testid="conversation-continue-computer"]').exists()).toBe(false)
      await fork.trigger('click')
      expect(wrapper.emitted('fork')).toHaveLength(1)
      wrapper.unmount()
    }
  })

  it('没有可用助手：说明行退场，整块不渲染（说明收敛到输入框上方的小提示）', () => {
    const wrapper = mountActions({ mode: 'none', driver: 'none' })
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('这个目录不在任何远程助手的允许范围内，不能在网页上继续')
    expect(wrapper.find('button').exists()).toBe(false)
  })

  it('远程助手离线：不再渲染长说明行，可用的按钮照旧（可复制一份继续）', () => {
    const wrapper = mountActions({ mode: 'continue_web', driver: 'none', canFork: true })
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="conversation-fork"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('电脑上的远程助手不在线，恢复后才能在网页上继续或留话')
  })

  it('远程助手离线且没有可用按钮：整块不渲染', () => {
    const wrapper = mountActions({ mode: 'continue_web', driver: 'none', canFork: false })
    expect(wrapper.find('[data-testid="conversation-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="conversation-offline"]').exists()).toBe(false)
  })

  it('在途（busy）：按钮加载并禁用，不重复触发', async () => {
    const wrapper = mountActions({ busy: true })
    const button = wrapper.find('[data-testid="conversation-continue-computer"]')
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(wrapper.emitted('continueComputer')).toBeUndefined()
  })

  it('留话形态但不可插话（没装 hook）：说明行退场（收敛到输入框上方的小提示）', () => {
    const wrapper = mountActions({ mode: 'interject', driver: 'local_running' })
    expect(wrapper.find('[data-testid="conversation-interject-unavailable"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('还没装 Hermes 的 hook')
  })
})