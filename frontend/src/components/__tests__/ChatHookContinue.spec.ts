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
})