// formatRelative 单测（票 06：列表行的相对时间）。契约：
//
//   formatRelative(iso: string, now: Date)
//     < 1 分钟            → { unit: 'justNow' }
//     24 小时内            → { unit: 'minutes' | 'hours', count: n }（向下取整）
//     ≥ 24 小时            → { unit: 'absolute', text: formatDate(iso) }
//
// 双语文案走 i18n（time.justNow / time.minutesAgo / time.hoursAgo，
// minutesAgo、hoursAgo 带 {n} 参数），函数只给数字与单位键；解析失败的
// iso 与 formatDate 同一处理——回退 absolute。
import { describe, expect, it } from 'vitest'
import { formatDate, formatRelative } from '@/utils/format'

// 固定的“现在”：相对时间与固定基准算，用例不看真实时钟。
const NOW = new Date('2026-12-08T12:00:00+08:00')

// isoBefore 造 NOW 之前若干秒的时间点。
function isoBefore(seconds: number): string {
  return new Date(NOW.getTime() - seconds * 1000).toISOString()
}

interface RelativeCase {
  name: string
  iso: string
  want: ReturnType<typeof formatRelative>
}

// 表驱动：四段区间与取整、边界（24 小时整回退）。
const cases: RelativeCase[] = [
  { name: '30 秒前是刚刚', iso: isoBefore(30), want: { unit: 'justNow' } },
  { name: '90 秒前是 1 分钟前（向下取整）', iso: isoBefore(90), want: { unit: 'minutes', count: 1 } },
  { name: '3 分钟前', iso: isoBefore(3 * 60), want: { unit: 'minutes', count: 3 } },
  { name: '59 分钟前仍是分钟', iso: isoBefore(59 * 60), want: { unit: 'minutes', count: 59 } },
  { name: '60 分钟前进位到 1 小时', iso: isoBefore(60 * 60), want: { unit: 'hours', count: 1 } },
  { name: '23 小时前仍在 24 小时内', iso: isoBefore(23 * 3600), want: { unit: 'hours', count: 23 } },
  { name: '23 小时 59 分取整为 23 小时', iso: isoBefore(23 * 3600 + 59 * 60), want: { unit: 'hours', count: 23 } },
  { name: '24 小时整回退绝对时间', iso: isoBefore(24 * 3600), want: { unit: 'absolute', text: formatDate(isoBefore(24 * 3600)) } },
  { name: '3 天前回退绝对时间', iso: isoBefore(3 * 24 * 3600), want: { unit: 'absolute', text: formatDate(isoBefore(3 * 24 * 3600)) } },
]

describe('formatRelative（票 06）', () => {
  it.each(cases)('$name', ({ iso, want }) => {
    expect(formatRelative(iso, NOW)).toEqual(want)
  })

  it('解析失败的 iso 回退绝对时间（原文照抄）', () => {
    expect(formatRelative('不是时间', NOW)).toEqual({ unit: 'absolute', text: '不是时间' })
  })
})
