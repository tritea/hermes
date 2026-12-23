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
describe('票 74 侧栏第二层头部不重复安全区', () => {
  it('窄屏下第二层头部去掉顶部安全区（叠在第一层头部下面）', () => {
    const src = read('components/ChatSidebar.vue')
    const block = src.match(/&__level\s*\{([\s\S]*?)\n  \}/)?.[1] ?? ''
    expect(block).toContain('@media (max-width: 899.98px)')
    const mq = block.match(/@media \(max-width: 899\.98px\)\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(mq).toContain('height: 52px')
    expect(mq).toContain('padding-top: 0')
  })
})

  it('票 55 修订：桌面是单列两级钻取（固定 300px），不再有三栏 grid', () => {
    const src = read('components/ChatSidebar.vue')
    expect(src).not.toContain('chat-sidebar--columns')
    expect(src).not.toContain('grid-template-columns: minmax(208px, 232px)')
    expect(src).not.toContain('width: 520px')
    const block = src.match(/@media \(min-width: 900px\)\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(block).toContain('flex: 0 0 300px')
    expect(block).toContain('width: 300px')

    // 工作台不再按 1280 切三栏、也不再自动选助手。
    const ws = read('views/ChatWorkspaceView.vue')
    expect(ws).not.toContain('1280')
    expect(ws).not.toContain('autoAgent')
    expect(ws).not.toContain('desktop')
  })

  it('票 55 修复：滚动列表给手机标签栏让位（共享 --tabbar-height）', () => {
    const tokens = read('styles/tokens.scss')
    // 2026-12-19 起含底部安全区（viewport-fit=cover 刘海屏）。
    expect(tokens).toMatch(/--tabbar-height:\s*calc\(60px \+ env\(safe-area-inset-bottom, 0px\)\)/)
    for (const rel of ['components/ChatSidebarTree.vue', 'components/ChatAgentList.vue']) {
      const src = read(rel)
      expect(src, rel).toContain('calc(var(--tabbar-height) + var(--sp-3))')
    }
    expect(read('views/ChatWorkspaceView.vue')).toContain('calc(100dvh - var(--tabbar-height))')
  })

  it('票 55 修复：树与助手列表有可见的细滚动条（与消息流同口径）', () => {
    for (const rel of ['components/ChatSidebarTree.vue', 'components/ChatAgentList.vue']) {
      const src = read(rel)
      expect(src, rel).toContain('scrollbar-width: thin')
      expect(src, rel).toContain('scrollbar-color: var(--border-strong) transparent')
      expect(src, rel).toContain('&::-webkit-scrollbar')
      expect(src, rel).toContain('width: 6px')
    }
  })

  it('票 55 修订：缩进 28→44→56 封顶、封顶后不叠引导线；文件夹名两行、会话名单行', () => {
    const folder = read('components/ChatFolderNode.vue')
    // 累计缩进 28（12+16）→ 44（+4+12）→ 56（+0+12）；第四层起 0（与第三
    // 层同缩进）。
    expect(folder).toContain('margin-left: 12px')
    expect(folder).toContain('padding-left: 16px')
    expect(folder).toContain('.chat-folder__branch .chat-folder__branch {')
    expect(folder).toContain('margin-left: 4px')
    expect(folder).toContain('padding-left: 12px')
    expect(folder).toContain('.chat-folder__branch .chat-folder__branch .chat-folder__branch {')
    expect(folder).toContain(
      '.chat-folder__branch .chat-folder__branch .chat-folder__branch .chat-folder__branch {',
    )
    // 封顶后不再叠加引导线：第四层的分支不画自己的 ::before——同一缩进处
    // 只有一条淡竖线（该规则是文件最后一个规则，从选择器处截到结尾）。
    const capped = folder.slice(folder.indexOf('.chat-folder__branch .chat-folder__branch .chat-folder__branch .chat-folder__branch'))
    expect(capped).toContain('margin-left: 0')
    expect(capped).toContain('padding-left: 0')
    expect(capped).toContain('&::before')
    expect(capped).toContain('display: none')

    // 文件夹名最多两行（line-clamp 自带行尾省略号），不再是单行 nowrap；
    // 箭头/图标/计数对齐第一行（顶对齐）。
    const label = folder.match(/&__label\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(label).toContain('-webkit-line-clamp: 2')
    expect(label).toContain('overflow: hidden')
    expect(label).not.toContain('white-space: nowrap')
    const head = folder.match(/&__head\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(head).toContain('align-items: flex-start')
    const count = folder.match(/&__count\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(count).toContain('flex: none')

    // 会话行标题保持单行省略 + title 提示（悬停/读屏兜底）。
    const row = read('components/ChatSidebarRow.vue')
    const title = row.match(/&__title\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(title).toContain('white-space: nowrap')
    expect(title).toContain('text-overflow: ellipsis')

    // 窄侧栏（桌面 300px）里时间让位给标题；容器由树/助手列表声明。
    expect(row).toContain('@container (max-width: 360px)')
    expect(row).toContain('.chat-row__time')
    for (const rel of ['components/ChatSidebarTree.vue', 'components/ChatAgentList.vue']) {
      expect(read(rel), rel).toContain('container-type: inline-size')
    }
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

  it('票 71 A：全屏时正文列放宽——默认仍限宽 720px，工作台全屏类下经 :deep 放开（退出恢复）', () => {
    const panel = read('components/SessionChatPanel.scss')
    const col = panel.match(/&__col\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(col, '面板默认仍是 720px 居中限宽（退出全屏恢复这条）').toContain('max-width: 720px')

    // 类名契约与放宽规则（jsdom 无布局，读源钉住）：工作台根元素随全屏
    // 状态挂/摘 chat-workspace--fullscreen；其样式块经 :deep 下钻把正文列
    // 放宽到占满（max-width: none，内边距在列自身规则里保留）。
    const ws = read('views/ChatWorkspaceView.vue')
    expect(ws).toContain("'chat-workspace--fullscreen'")
    const override = ws.match(/&--fullscreen\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(override, '全屏类下钻到面板正文列').toContain(':deep(.session-chat__col)')
    expect(override, '全屏时列放宽到占满').toContain('max-width: none')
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

  it('票 61 审查：侧栏只保留标题栏那一颗全屏钮，第二层头部不再放（两层头部同屏不撞车）', () => {
    const src = read('components/ChatSidebar.vue')
    expect(src).not.toContain('chat-tree-fullscreen')
    expect(src).not.toContain('chat-sidebar__fs-narrow')
    // 标题栏那颗仍在（第一层两个层级都可见）。
    expect(src).toContain('testid="chat-fullscreen"')
  })

  it('审查⑬：可读性下限——辅助文字不浅于第三档灰、不小于 12px', () => {
    const perm = read('components/ChatPermissionCard.vue')
    expect(perm).not.toContain('var(--fs-11)')
    expect(perm).not.toContain('color: var(--ink-4)')

    const steps = read('components/ChatToolStepsBlock.vue')
    expect(steps).not.toContain('color: var(--ink-4)')

    // 票 73：动作区退场，页头菜单与侧栏菜单分别由 ChatHeaderMenu.vue、ChatSidebarMenu.vue 承担。
    for (const rel of ['components/ChatHeaderMenu.vue', 'components/ChatSidebarMenu.vue', 'components/ChatNewConversationPanel.vue']) {
      const src = read(rel)
      expect(src, rel).not.toContain('var(--fs-11)')
      expect(src, rel).not.toContain('color: var(--ink-4)')
    }
  })

  it('票 73 布局约束：输入框上方临时行单行可横向滚动，输入框是输入区最后一个元素', () => {
    const lineComp = read('components/ChatComposerLine.vue')
    const line = lineComp.match(/\.chat-composer-line\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(line).toContain('white-space: nowrap')
    expect(line).toContain('overflow-x: auto')
    expect(lineComp).toContain('data-testid="composer-line"')

    const ws = read('views/ChatWorkspaceView.vue')
    // 输入区槽里 ChatComposer 在临时行组件之后且是最后一个元素。
    const slot = ws.slice(ws.indexOf('<template #composer>'))
    const lineAt = slot.indexOf('<ChatComposerLine')
    const composerAt = slot.search(/<ChatComposer\s/)
    expect(lineAt).toBeGreaterThan(-1)
    expect(composerAt).toBeGreaterThan(lineAt)
    expect(slot).not.toContain('ChatConversationActions')
  })

  it('审查⑭：工具名的连接符按语言取（中文顿号、英文逗号）', () => {
    const zh = read('i18n/locales/zh-CN.ts')
    const en = read('i18n/locales/en-US.ts')
    expect(zh).toMatch(/chatStepsSeparator: '、'/)
    expect(en).toMatch(/chatStepsSeparator: ', '/)
  })

  it('票 76：补传标注行纵排（--relayed 切 column）、标注小字单行不折（nowrap，无共存换行属性）', () => {
    const src = read('components/ChatTimelineRow.vue')
    // jsdom 无布局：带标注的行靠 --relayed 类切纵排（标注在上、正文在下）。
    const relayed = src.match(/\.session-chat__row--relayed\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(relayed).toContain('flex-direction: column')
    // 标注小字保持单行：nowrap 是唯一换行口径，不与换行控制属性共存。
    const origin = src.match(/\.session-chat__origin\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(origin).toContain('white-space: nowrap')
    expect(origin).not.toContain('overflow-wrap')
    expect(origin).not.toContain('word-break')
  })

  it('票 77：过程收起条封顶可压缩（长工具名清单不撑破限宽列），省略号随封顶生效', () => {
    const src = read('components/ChatToolStepsBlock.vue')
    const bar = src.match(/&__bar\s*\{([^}]*)\}/)?.[1] ?? ''
    // 收缩适应条没有 max-width 时永远取内容宽度——长摘要越过 86% 限宽与
    // 720px 列撑出横向滚动条；min-width: 0 让 __text 的省略号真正生效。
    expect(bar).toContain('max-width: 100%')
    expect(bar).toContain('min-width: 0')
    expect(bar).toContain('align-self: flex-start')
  })
})
