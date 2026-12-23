// CLI 注入标签收敛行的组件级用例（remote-agent 票 76）：默认收起、点开见
// 原文、原文经插值转义（<b> 按字面显示）；纯标注消息没有正文段；user 之外
// 的角色不转换。解析规则本身在 chatHarnessMarks.spec.ts 钉住；挂载方式同
// ChatTimelineRow.spec.ts。
import { describe, expect, it } from 'vitest'
import ChatTimelineRow from '@/components/ChatTimelineRow.vue'
import { mountWithApp } from '@/test-utils/mount'
import type { AgentMessage } from '@/api/schema'
import type { TimelineItem } from '@/components/chatTimeline'

function messageRow(text: string, overrides: Partial<AgentMessage> = {}): TimelineItem {
  return {
    kind: 'message',
    key: 'msg-1',
    msg: {
      seq: 1,
      role: 'user',
      content_type: 'text',
      text,
      created_at: '2026-01-02T00:00:00Z',
      ...overrides,
    },
  }
}

function mountRow(item: TimelineItem): ReturnType<typeof mountWithApp> {
  return mountWithApp(ChatTimelineRow, { props: { item, denyOnTimeout: false } })
}

describe('CLI 注入标签的收敛行（票 76）', () => {
  it('系统提示注记默认收起：只有小字行，没有展开区，也没有正文气泡', () => {
    const wrapper = mountRow(messageRow('<system-reminder>保持简短</system-reminder>'))
    const toggle = wrapper.find('[data-testid="chat-harness-toggle"]')
    expect(toggle.exists()).toBe(true)
    expect(toggle.text()).toBe('系统提示 1 段')
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="chat-harness-body"]').exists()).toBe(false)
    // 纯标注消息（正文为空）成立：连正文气泡都没有。
    expect(wrapper.find('.session-chat__bubble').exists()).toBe(false)
  })

  it('点开见原文（含标签原样），再点收起', async () => {
    const wrapper = mountRow(messageRow('<system-reminder>保持简短</system-reminder>\n正文在手'))
    const toggle = wrapper.find('[data-testid="chat-harness-toggle"]')
    await toggle.trigger('click')
    const body = wrapper.find('[data-testid="chat-harness-body"]')
    expect(body.exists()).toBe(true)
    expect(toggle.attributes('aria-expanded')).toBe('true')
    // 原文是逐字的 transcript 原文（含标签）。
    expect(body.text()).toContain('<system-reminder>保持简短</system-reminder>')
    // 正文段照走气泡通道。
    expect(wrapper.find('.session-chat__bubble').text()).toBe('正文在手')
    await toggle.trigger('click')
    expect(wrapper.find('[data-testid="chat-harness-body"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-harness-toggle"]').attributes('aria-expanded')).toBe('false')
  })

  it('展开区原文经插值转义：尖括号按字面显示，不产生元素', async () => {
    const wrapper = mountRow(messageRow('<system-reminder>看到 <b>x</b> 就当纯文本</system-reminder>'))
    await wrapper.find('[data-testid="chat-harness-toggle"]').trigger('click')
    const body = wrapper.find('[data-testid="chat-harness-body"]')
    expect(body.text()).toContain('<b>x</b>')
    expect(body.element.querySelectorAll('b')).toHaveLength(0)
    expect(body.element.querySelectorAll('script')).toHaveLength(0)
  })

  it('命令与输出的单行文案：三连 + 相邻输出合并成一句', async () => {
    const wrapper = mountRow(
      messageRow(
        '<command-message>model</command-message>\n<command-name>/model</command-name>\n<command-args>opus</command-args>\n<local-command-stdout>switched</local-command-stdout>',
      ),
    )
    const toggle = wrapper.find('[data-testid="chat-harness-toggle"]')
    expect(toggle.text()).toBe('运行 /model opus · 输出')
    await toggle.trigger('click')
    expect(wrapper.find('[data-testid="chat-harness-body"]').text()).toContain('<command-name>/model</command-name>')
  })

  it('IDE 打开/选中与命令输出的其余文案', () => {
    const opened = mountRow(
      messageRow('<ide_opened_file>The user opened the file /home/me/app/src/main.ts in the IDE. This may or may not be related to the current task.</ide_opened_file>'),
    )
    expect(opened.find('[data-testid="chat-harness-toggle"]').text()).toBe('在 IDE 打开了 /home/me/app/src/main.ts')

    const selected = mountRow(
      messageRow('<ide_selection>The user selected the lines 5 to 10 from /home/me/app/src/chat.vue. This may or may not be related to the current task.</ide_selection>'),
    )
    expect(selected.find('[data-testid="chat-harness-toggle"]').text()).toBe('在 IDE 选中了 chat.vue:5-10')

    const bash = mountRow(messageRow('<bash-input>git status</bash-input>\n<bash-stdout>On main</bash-stdout>'))
    expect(bash.find('[data-testid="chat-harness-toggle"]').text()).toBe('运行 git status · 输出')

    const loneStdout = mountRow(messageRow('<local-command-stdout>some output</local-command-stdout>'))
    expect(loneStdout.find('[data-testid="chat-harness-toggle"]').text()).toBe('命令输出')
  })

  it('空标签拼不出原料：小字行回退兜底文案，不只剩箭头（审查轻5）', () => {
    const wrapper = mountRow(messageRow('<ide_opened_file>   </ide_opened_file>'))
    expect(wrapper.find('[data-testid="chat-harness-toggle"]').text()).toBe('IDE 上下文')
  })

  it('system 行不转换（早退）：注入文本走系统行通道（审查轻6）', () => {
    const wrapper = mountRow(messageRow('<system-reminder>系统行里的提示</system-reminder>', { role: 'system' }))
    expect(wrapper.find('[data-testid="chat-harness-toggle"]').exists()).toBe(false)
    expect(wrapper.find('.session-chat__system').exists()).toBe(true)
  })

  it('只对 user 行生效：assistant 行的注入文本不转换', () => {
    const wrapper = mountRow(messageRow('<system-reminder>助手机器读到的提示</system-reminder>', { role: 'assistant' }))
    expect(wrapper.find('[data-testid="chat-harness-toggle"]').exists()).toBe(false)
    // assistant 正文照旧整段走 markdown 消毒通道（消毒白名单剥掉未知标签，
    // 保留里面的文字），不产生收敛行。
    expect(wrapper.find('.session-chat__bubble--assistant').exists()).toBe(true)
    expect(wrapper.find('.session-chat__bubble--assistant').text()).toContain('助手机器读到的提示')
    expect(wrapper.find('.session-chat__bubble--assistant').text()).not.toContain('<system-reminder>')
  })
})
