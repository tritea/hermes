// 票 55 独立审查的样式契约（读源钉住，jsdom 无布局）：桌面三栏的固定基
// 准宽、流式气泡的正文版式、审批卡按钮排布与可读性下限、“已停止”醒目化、
// 触屏目标尺寸。仓库先例：SessionChatPanel.spec 的样式契约同样读源。
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

function read(rel: string): string {
  // __tests__ 在 src/components 下：上两层到 src，rel 从 src 内相对路径写。
  return readFileSync(join(dirname(fileURLToPath(import.meta.url)), '..', '..', rel), 'utf8')
}

describe('票 55 审查样式契约', () => {
  it('审查①：桌面三栏是固定基准宽（520px），不再与主区对半分', () => {
    const src = read('components/ChatSidebar.vue')
    const block = src.match(/&--columns\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(block).toContain('width: 520px')
    expect(block).toContain('flex: 0 0 auto')
    expect(block).not.toContain('flex: 1')
    expect(block).toContain('grid-template-columns: minmax(208px, 232px) minmax(0, 1fr)')
  })

  it('审查③：流式气泡的正文版式留在面板（scoped 一致，流式不再退回浏览器默认字号）', () => {
    const src = read('components/SessionChatPanel.scss')
    const bubble = src.match(/\.session-chat__bubble\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(bubble).toContain('font-size: var(--fs-14)')
    const assistant = src.match(/\.session-chat__bubble--assistant\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(assistant).toContain('background: transparent')
    expect(assistant).toContain('line-height: 1.75')
  })

  it('审查⑮：消息列最大宽 720px（对齐效果图）', () => {
    const src = read('components/SessionChatPanel.scss')
    const col = src.match(/&__col\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(col).toContain('max-width: 720px')
    expect(col).not.toContain('760px')
  })

  it('审查⑥：审批卡手机上第一行 [批准][拒绝][附言拒绝] 等宽，“不再询问”与提示放第二行', () => {
    const src = read('components/ChatPermissionCard.vue')
    const actions = src.match(/&__actions\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(actions).toContain('grid-template-columns: repeat(3, 1fr)')
    const orderOf = (testid: string): string => {
      const rule = src.match(new RegExp(`\\[data-testid='${testid}'\\]\\s*\\{([^}]*)\\}`))?.[1] ?? ''
      const order = rule.match(/order:\s*(\d)/)?.[1] ?? ''
      return order
    }
    expect(Number(orderOf('chat-perm-allow'))).toBeLessThan(Number(orderOf('chat-perm-deny')))
    expect(Number(orderOf('chat-perm-deny'))).toBeLessThan(Number(orderOf('chat-perm-deny-with-message')))
    expect(Number(orderOf('chat-perm-deny-with-message'))).toBeLessThan(Number(orderOf('chat-perm-remember')))
  })

  it('审查⑦：用户主动停止的“本轮结束 · 已停止”行也用醒目的警示胶囊', () => {
    const src = read('components/ChatTimelineRow.vue')
    const stoppedTurn = src.match(/&--stopped-turn\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(stoppedTurn).toContain('var(--danger-tint)')
    expect(stoppedTurn).toContain('var(--danger)')
    expect(stoppedTurn).toContain('font-weight: 600')
  })

  it('审查⑧：触屏目标——文件夹行高走 --row-touch，停止图标与侧栏图标钮有透明点击扩展区', () => {
    const folder = read('components/ChatFolderNode.vue')
    const head = folder.match(/&__head\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(head).toContain('min-height: var(--row-touch)')

    const row = read('components/ChatSidebarRow.vue')
    const stop = row.match(/&__stop\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(stop).toContain('inset: -9px')

    const sidebar = read('components/ChatSidebar.vue')
    expect(sidebar).toContain('inset: -8px')
  })

  it('审查⑬：可读性下限——辅助文字不浅于第三档灰、不小于 12px', () => {
    const perm = read('components/ChatPermissionCard.vue')
    expect(perm).not.toContain('var(--fs-11)')
    expect(perm).not.toContain('color: var(--ink-4)')

    const steps = read('components/ChatToolStepsBlock.vue')
    expect(steps).not.toContain('color: var(--ink-4)')

    for (const rel of ['components/ChatActionPanel.vue', 'components/ChatNewConversationPanel.vue']) {
      const src = read(rel)
      expect(src, rel).not.toContain('var(--fs-11)')
      expect(src, rel).not.toContain('color: var(--ink-4)')
    }
  })

  it('审查⑭：工具名的连接符按语言取（中文顿号、英文逗号）', () => {
    const zh = read('i18n/locales/zh-CN.ts')
    const en = read('i18n/locales/en-US.ts')
    expect(zh).toMatch(/chatStepsSeparator: '、'/)
    expect(en).toMatch(/chatStepsSeparator: ', '/)
  })
})
