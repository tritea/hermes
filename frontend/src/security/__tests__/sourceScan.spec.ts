// 源码安全扫描（工单 08 验收：源码里不得出现 v-html，用一个测试断言）：
// 扫 src 下所有生产源码（.vue/.ts），断言无越界 v-html、无 console.log。
//
// 约束沿革：原为“全站不使用 v-html，不渲染 HTML 或 Markdown”（system-
// design 第 7 节“安全约束”）；提醒详情正文改为 markdown 渲染后收窄为
// 白名单制——v-html 只许出现在提醒详情正文（NoticeDetailView.vue），且
// 绑定值必须来自 renderMarkdown 的消毒输出（marked 解析 + DOMPurify
// 白名单消毒，见 notices/markdown.ts）。白名单之外的任何 v-html 仍视为
// 违规，绑定原始未消毒字段同样违规。
// 测试目录自身豁免：断言文件必须写出这两个字面量本身。
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const srcRoot = join(dirname(fileURLToPath(import.meta.url)), '..', '..')

// v-html 白名单（POSIX 风格相对路径）：许可位置=提醒详情正文与远程会话
// 的对话正文（票 04 的 MarkdownBody 组件，同一消毒通道 renderMarkdown）。
const V_HTML_ALLOWLIST = ['/views/NoticeDetailView.vue', '/components/MarkdownBody.vue']

// relPath 归一化为 POSIX 风格相对路径：Windows 下路径分隔符是反斜杠，
// 白名单按 / 比较。
function relPath(file: string): string {
  return file.replace(srcRoot, '').replaceAll('\\', '/')
}

function collectSourceFiles(dir: string): string[] {
  const out: string[] = []
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    const stat = statSync(full)
    if (stat.isDirectory()) {
      if (entry === '__tests__') continue // 豁免测试文件自身
      out.push(...collectSourceFiles(full))
      continue
    }
    if (entry.endsWith('.vue') || entry.endsWith('.ts')) out.push(full)
  }
  return out
}

describe('frontend source security scan', () => {
  const files = collectSourceFiles(srcRoot)

  it('扫描到源码文件（防呆：目录结构变化时不能空跑）', () => {
    expect(files.length).toBeGreaterThan(30)
    expect(files.some((f) => f.endsWith('.vue'))).toBe(true)
  })

  it('v-html 只允许出现在白名单文件（全站唯一：提醒详情正文）', () => {
    const offenders = files
      .filter((f) => readFileSync(f, 'utf8').includes('v-html'))
      .map(relPath)
      .filter((rel) => !V_HTML_ALLOWLIST.includes(rel))
    expect(offenders).toEqual([])
  })

  it('白名单里的 v-html 必须只绑定 renderMarkdown 的消毒输出', () => {
    for (const rel of V_HTML_ALLOWLIST) {
      const file = files.find((f) => relPath(f) === rel)
      expect(file, `白名单文件缺失：${rel}`).toBeTruthy()
      const source = readFileSync(file as string, 'utf8')
      // 绑定值必须经由 renderMarkdown（notices/markdown.ts：marked 解析
      // + DOMPurify 白名单消毒）；直接绑定 notice.body 等原始字段算违规。
      expect(source).toContain('renderMarkdown')
      const bindings = Array.from(source.matchAll(/v-html="([^"]+)"/g), (m) => m[1])
      expect(bindings.length).toBeGreaterThan(0)
      expect(bindings.filter((b) => b !== 'renderedBody')).toEqual([])
    }
  })

  it('源码没有 console.log（生产代码不留调试输出）', () => {
    const offenders = files.filter((f) => /\bconsole\.log\b/.test(readFileSync(f, 'utf8')))
    expect(offenders.map((f) => f.replace(srcRoot, ''))).toEqual([])
  })
})
