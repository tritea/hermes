// 票 65：只读对话底部说明与动作块（ChatHookContinue）的“看进展”入口。
// 两种变体的说明、按钮顺序、禁用与离线提示；挂载走真实双语包。
import { describe, expect, it } from 'vitest'
import ChatHookContinue from '@/components/ChatHookContinue.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { FollowTarget } from '@/components/chatViewModel'
import type { ForkTarget } from '@/components/chatWorkspaceModel'

const readyFork: ForkTarget = { state: 'ready', agentId: 'ag-1' }
const readyFollow: FollowTarget = { state: 'ready', agentId: 'ag-1', online: true }

function mountContinue(overrides: {
  target?: ForkTarget
  busy?: boolean
  follow?: FollowTarget
  following?: boolean
  variant?: 'hook' | 'view'
  // 票 67：说明开关与插话原因（缺省维持既有形态）。
  compact?: boolean
  interjectReason?: 'no_hook' | null
  hideView?: boolean
} = {}): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatHookContinue, {
    props: {
      target: readyFork,
      busy: false,
      follow: readyFollow,
      following: false,
      variant: 'hook',
      ...overrides,
    },
  })
}

function buttonOrder(wrapper: ReturnType<typeof mountWithApp>): string[] {
  return wrapper
    .findAll('button')
    .map((node) => node.attributes('data-testid') ?? '')
    .filter((id) => id !== '')
}

describe('ChatHookContinue（票 65 看进展入口）', () => {
  it('hook 变体：原两条只读说明不变；“看进展”在“在电脑上继续”上面', () => {
    const wrapper = mountContinue()
    const readonly = wrapper.find('[data-testid="hook-readonly"]')
    expect(readonly.text()).toContain('本机记录')
    expect(readonly.text()).toContain('批准')
    expect(wrapper.find('[data-testid="hook-view"]').text()).toBe('看进展')
    expect(wrapper.find('[data-testid="hook-continue"]').text()).toBe('在电脑上继续')
    expect(buttonOrder(wrapper)).toEqual(['hook-view', 'hook-continue'])
  })

  it('view 变体：说明换成只读跟随页文案，不再承诺审批；按钮顺序不变', () => {
    const wrapper = mountContinue({ variant: 'view' })
    const readonly = wrapper.find('[data-testid="hook-readonly"]')
    expect(readonly.text()).toContain('这里显示的是电脑上这条对话的最新内容')
    expect(readonly.text()).not.toContain('审批卡照旧显示')
    expect(readonly.text()).not.toContain('同意或拒绝')
    expect(readonly.text()).not.toContain('本机记录')
    expect(buttonOrder(wrapper)).toEqual(['hook-view', 'hook-continue'])
  })

  it('目录不在允许的文件夹：看进展禁用并复用现有说明，提示经 aria-describedby 关联', async () => {
    const wrapper = mountContinue({ follow: { state: 'notAllowed', agentId: '', online: true } })
    const button = wrapper.find('[data-testid="hook-view"]')
    expect(button.attributes('disabled')).toBeDefined()
    const hint = wrapper.find('[data-testid="hook-view-hint"]')
    expect(hint.text()).toContain('允许的文件夹')
    expect(hint.text()).not.toContain('白名单')
    expect(hint.attributes('id')).toBe('hook-view-hint')
    expect(button.attributes('aria-describedby')).toBe('hook-view-hint')
    await button.trigger('click')
    expect(wrapper.emitted('view')).toBeUndefined()
  })

  it('多个助手命中不了 / 没有助手：看进展禁用并给专用说明（不复用继续的文案）', () => {
    const ambiguous = mountContinue({ follow: { state: 'ambiguous', agentId: '', online: true } })
    expect(ambiguous.find('[data-testid="hook-view"]').attributes('disabled')).toBeDefined()
    const ambiguousHint = ambiguous.find('[data-testid="hook-view-hint"]')
    expect(ambiguousHint.text()).toContain('几台')
    expect(ambiguousHint.text()).toContain('无法确定')
    expect(ambiguousHint.text()).not.toContain('在线')

    const none = mountContinue({ follow: { state: 'offline', agentId: '', online: false } })
    expect(none.find('[data-testid="hook-view"]').attributes('disabled')).toBeDefined()
    expect(none.find('[data-testid="hook-view-hint"]').text()).toContain('还没有远程助手')
  })

  it('助手离线：看进展仍可点，常显离线说明并关联，点击发出 view', async () => {
    const wrapper = mountContinue({ follow: { state: 'ready', agentId: 'ag-1', online: false } })
    const button = wrapper.find('[data-testid="hook-view"]')
    expect(button.attributes('disabled')).toBeUndefined()
    const offline = wrapper.find('[data-testid="hook-view-offline"]')
    expect(offline.text()).toBe('电脑上的远程助手不在线，暂时看不到完整内容；恢复在线后会自动补齐')
    expect(offline.attributes('id')).toBe('hook-view-offline')
    expect(button.attributes('aria-describedby')).toBe('hook-view-offline')
    await button.trigger('click')
    expect(wrapper.emitted('view')).toHaveLength(1)
  })

  it('“在电脑上继续”禁用时，提示经 aria-describedby 关联', () => {
    const wrapper = mountContinue({ target: { state: 'notAllowed', agentId: '' } })
    const button = wrapper.find('[data-testid="hook-continue"]')
    expect(button.attributes('disabled')).toBeDefined()
    const hint = wrapper.find('[data-testid="hook-continue-hint"]')
    expect(hint.attributes('id')).toBe('hook-continue-hint')
    expect(button.attributes('aria-describedby')).toBe('hook-continue-hint')
  })

  it('在途（following）：看进展转加载态，不重复发出 view', async () => {
    const wrapper = mountContinue({ following: true })
    const button = wrapper.find('[data-testid="hook-view"]')
    expect(button.classes()).toContain('van-button--loading')
    await button.trigger('click')
    expect(wrapper.emitted('view')).toBeUndefined()
  })

  // 票 67：compact（插话输入框在上方承担说明）与 interjectReason（没装 hook）
  // 的缺省与行为。缺省维持既有形态：说明照渲染、无插话专属节点。
  it('缺省：compact=false 说明照渲染，interjectReason=null 无插话专属节点', () => {
    const wrapper = mountContinue()
    expect(wrapper.find('.chat-hook-continue__note').exists()).toBe(true)
    expect(wrapper.text()).toContain('本机记录')
    expect(wrapper.find('[data-testid="interject-no-hook"]').exists()).toBe(false)
  })

  it('compact=true：两条说明不渲染，动作按钮保留', () => {
    const wrapper = mountContinue({ compact: true })
    expect(wrapper.find('.chat-hook-continue__note').exists()).toBe(false)
    expect(wrapper.find('[data-testid="hook-view"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="hook-continue"]').exists()).toBe(true)
  })

  it("interjectReason='no_hook'：第一条说明换成“没装 hook”，挂 interject-no-hook 节点", () => {
    const wrapper = mountContinue({ interjectReason: 'no_hook' })
    const noHook = wrapper.find('[data-testid="interject-no-hook"]')
    expect(noHook.exists()).toBe(true)
    expect(noHook.text()).toContain('还没装 Hermes 的 hook')
    // 第二条（审批说明）不受影响——hook 变体仍说明这里能审批。
    expect(wrapper.text()).toContain('批准')
  })

  // 票 67 审查修复 3：插话页面的“看进展”由输入框旁的内联入口承担，
  // 动作块收掉重复按钮（说明与提示一并收起），保留“在电脑上继续”。
  it('hideView=true：不渲染“看进展”按钮与它的提示，仍保留“在电脑上继续”', () => {
    const wrapper = mountContinue({ compact: true, hideView: true, follow: { state: 'notAllowed', agentId: '', online: true } })
    expect(wrapper.find('[data-testid="hook-view"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="hook-view-hint"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="hook-view-offline"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="hook-continue"]').exists()).toBe(true)
    expect(buttonOrder(wrapper)).toEqual(['hook-continue'])
  })
})