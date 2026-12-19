// 移动端视口契约（软键盘收起后输入区下留白缺口的修复，读源钉住，jsdom
// 无布局；仓库先例：chat55StyleContract.spec 同样读源）：
// 1. 布局根的 100vh 后必须跟 100dvh——动态地址栏下 100vh 偏高，文档静止
//    时可滚动，键盘收起后浏览器不还原滚动偏移就是缺口的根源；
// 2. viewport meta 带 interactive-widget=resizes-content——Chromium 上键盘
//    直接缩放布局视口，100dvh 布局随开随收、文档无需滚动；
// 3. 不加 viewport-fit=cover——越权改动 iOS safe-area 行为，不在本票范围。
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// __tests__ 在 src 下：上两层到 frontend 根。
const frontendRoot = join(dirname(fileURLToPath(import.meta.url)), '..', '..')

function read(rel: string): string {
  return readFileSync(join(frontendRoot, rel), 'utf8')
}

describe('移动端视口契约', () => {
  it('viewport meta：宽度锁定 + Chromium 键盘随布局视口缩放；不加 viewport-fit=cover', () => {
    const html = read('index.html')
    const meta = html.match(/<meta name="viewport" content="([^"]+)"/)?.[1] ?? ''
    expect(meta).toContain('width=device-width')
    expect(meta).toContain('initial-scale=1.0')
    expect(meta).toContain('interactive-widget=resizes-content')
    expect(meta).not.toContain('viewport-fit=cover')
  })

  it('布局根 100vh 必须跟 100dvh 兜底（先旧后新的顺序）', () => {
    const shell = read('src/styles/app.scss').match(/\.app-shell\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(shell).toContain('min-height: 100vh')
    expect(shell).toContain('min-height: 100dvh')
    expect(shell.indexOf('100vh')).toBeLessThan(shell.indexOf('100dvh'))

    const auth = read('src/styles/auth-page.scss').match(/\.auth-page\s*\{([^}]*)\}/)?.[1] ?? ''
    expect(auth).toContain('min-height: 100vh')
    expect(auth).toContain('min-height: 100dvh')
    expect(auth.indexOf('100vh')).toBeLessThan(auth.indexOf('100dvh'))
  })

  it('工作台布局沿用现有 100dvh 口径不动', () => {
    const ws = read('src/views/ChatWorkspaceView.vue')
    expect(ws).toContain('height: 100vh;\n  height: 100dvh;')
    expect(ws).toContain('calc(100dvh - var(--tabbar-height))')
  })

  it('消息流与新建会话面板的 max-height 上限不动（装饰性上限不是文档可滚动源）', () => {
    const panel = read('src/components/SessionChatPanel.scss')
    expect(panel).toContain('max-height: 60vh')
    const newConv = read('src/components/ChatNewConversationPanel.vue')
    expect(newConv).toContain('max-height: 88vh')
  })
})
