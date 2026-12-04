// 源码安全扫描（工单 08 验收：源码里不得出现 v-html，用一个测试断言）：
// 扫 src 下所有生产源码（.vue/.ts），断言无 v-html、无 console.log。
// 安全约束出自 system-design 第 7 节“安全约束”（全站不使用 v-html，不
// 渲染 HTML 或 Markdown）。测试目录自身豁免：断言文件必须写出这两个
// 字面量本身。
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const srcRoot = join(dirname(fileURLToPath(import.meta.url)), '..', '..')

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

  it('源码不使用 v-html（全站不渲染 HTML/Markdown）', () => {
    const offenders = files.filter((f) => readFileSync(f, 'utf8').includes('v-html'))
    expect(offenders.map((f) => f.replace(srcRoot, ''))).toEqual([])
  })

  it('源码没有 console.log（生产代码不留调试输出）', () => {
    const offenders = files.filter((f) => /\bconsole\.log\b/.test(readFileSync(f, 'utf8')))
    expect(offenders.map((f) => f.replace(srcRoot, ''))).toEqual([])
  })
})
