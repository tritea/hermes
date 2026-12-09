// renderMarkdown 单元用例：markdown 解析 + DOMPurify 白名单消毒的钉子。
// WHY：body 是 hook/机器产出的不可信内容，这些用例把“能渲染什么、绝不能
// 落进 DOM 什么”钉死——script/iframe/事件属性/javascript: 链接必须被剥，
// 链接必须带 target=_blank 与 rel="noopener noreferrer"。
import { describe, expect, it } from 'vitest'
import { renderMarkdown } from '@/notices/markdown'

describe('renderMarkdown 解析', () => {
  it('标题/加粗/行内代码/列表/链接渲染为对应元素', () => {
    const html = renderMarkdown('## 标题\n\n**加粗** 与 `代码`\n\n- 列表项\n\n[链接](https://example.com)')
    expect(html).toContain('<h2>标题</h2>')
    expect(html).toContain('<strong>加粗</strong>')
    expect(html).toContain('<code>代码</code>')
    expect(html).toContain('<li>列表项</li>')
    expect(html).toContain('<a href="https://example.com"')
  })

  it('纯文本回退：无 markdown 语法的输入只产出单个段落', () => {
    const html = renderMarkdown('只是普通的一段说明文字。')
    expect(html).toBe('<p>只是普通的一段说明文字。</p>')
  })

  it('空串返回空串', () => {
    expect(renderMarkdown('')).toBe('')
  })
})

describe('renderMarkdown 消毒（XSS 钉子）', () => {
  it('script 标签连同内容整体移除', () => {
    const html = renderMarkdown('<script>alert(1)</script>')
    expect(html).not.toContain('<script')
    expect(html).not.toContain('alert(1)')
  })

  it('img 标签与其事件属性一并去除（不在白名单）', () => {
    const html = renderMarkdown('<img src=x onerror=alert(1)>')
    expect(html).not.toContain('<img')
    expect(html).not.toContain('onerror')
    expect(html).not.toContain('alert(1)')
  })

  it('iframe/embed/object 等嵌入标签移除', () => {
    const html = renderMarkdown('<iframe src="https://evil.example"></iframe><embed src="x"><object data="x"></object>')
    expect(html).not.toContain('<iframe')
    expect(html).not.toContain('<embed')
    expect(html).not.toContain('<object')
  })

  it('javascript: 链接剥掉 href，锚文本保留', () => {
    const html = renderMarkdown('[点我](javascript:alert(1))')
    expect(html).not.toContain('javascript:')
    expect(html).toContain('>')
    expect(html).toContain('点我')
  })

  it('事件属性（onclick 等）一律剥除', () => {
    const html = renderMarkdown('<p onclick="alert(1)" onmouseover="alert(1)">正文</p>')
    expect(html).not.toContain('onclick')
    expect(html).not.toContain('onmouseover')
    expect(html).toContain('正文')
  })

  it('链接统一加固 target=_blank 与 rel=noopener noreferrer', () => {
    const html = renderMarkdown('[外链](https://example.com)')
    expect(html).toContain('target="_blank"')
    expect(html).toContain('rel="noopener noreferrer"')
  })
})
