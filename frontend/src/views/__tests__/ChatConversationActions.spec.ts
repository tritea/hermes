// 票 68：对话页输入框下方的动作区（规划 §3 C3.3）——在电脑上继续
// （仅网页上在跑时出现）、复制一份继续（继续网页/留话且可续开时出现，
// 次级）、没有可用助手与远程助手离线的说明。文案走真实双语包。
import { describe, expect, it } from 'vitest'
import ChatConversationActions from '@/components/ChatConversationActions.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { ComposerMode } from '@/components/conversationModel'
import type { ConversationDriver } from '@/api/conversationSchema'

function mountActions(overrides: {
  mode?: ComposerMode
  driver?: ConversationDriver
  agentOnline?: boolean
  canFork?: boolean
  busy?: boolean
  interjectUnavailable?: boolean
} = {}): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatConversationActions, {
    props: {
      mode: 'send',
      driver: 'web_running',
      agentOnline: true,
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

  it('没有可用助手：只给 noAgent 说明，不显示离线说明与按钮', () => {
    const wrapper = mountActions({ mode: 'none', driver: 'none', agentOnline: false })
    expect(wrapper.text()).toContain('这个目录不在任何远程助手的允许范围内，不能在网页上继续')
    expect(wrapper.text()).not.toContain('远程助手不在线')
    expect(wrapper.find('button').exists()).toBe(false)
  })

  it('远程助手离线：给离线说明（有助手时）', () => {
    const wrapper = mountActions({ mode: 'continue_web', driver: 'none', agentOnline: false, canFork: false })
    expect(wrapper.text()).toContain('电脑上的远程助手不在线，恢复后才能在网页上继续或留话')
    expect(wrapper.text()).not.toContain('不在任何远程助手的允许范围内')
  })

  it('在途（busy）：按钮加载并禁用，不重复触发', async () => {
    const wrapper = mountActions({ busy: true })
    const button = wrapper.find('[data-testid="conversation-continue-computer"]')
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    expect(wrapper.emitted('continueComputer')).toBeUndefined()
  })

  it('留话形态但不可插话（没装 hook）：显示 noHook 说明', () => {
    const wrapper = mountActions({ mode: 'interject', driver: 'local_running', interjectUnavailable: true })
    expect(wrapper.find('[data-testid="conversation-interject-unavailable"]').text()).toContain('还没装 Hermes 的 hook')
  })
})