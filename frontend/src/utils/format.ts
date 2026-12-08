// 时间与时长格式化：等待时长与剩余窗口的本地展示（api.md 第 1 节时间
// 是 RFC3339 UTC，展示按本地习惯）。时长用 M:SS / H:MM:SS 时钟形态，
// 语言无关，适合倒计时。
// formatDate 把 RFC3339 字符串转成本地“MM-dd HH:mm”；解析失败返回原文。
export function formatDate(iso: string): string {
  const at = new Date(iso)
  if (Number.isNaN(at.getTime())) return iso
  const pad = (n: number): string => String(n).padStart(2, '0')
  return `${pad(at.getMonth() + 1)}-${pad(at.getDate())} ${pad(at.getHours())}:${pad(at.getMinutes())}`
}

// RelativeTime 是相对时间的取值：单位键给 i18n 拼文案（time.justNow /
// time.minutesAgo / time.hoursAgo，后两个带 {n} 参数），absolute 直接给
// formatDate 的绝对文本——函数不碰文案，双语由 i18n 层负责（票 06）。
export type RelativeTime =
  | { unit: 'justNow' }
  | { unit: 'minutes'; count: number }
  | { unit: 'hours'; count: number }
  | { unit: 'absolute'; text: string }

// formatRelative 把时间点折算成相对时间的取值（票 06，spec 4.4）：
// 1 分钟内算“刚刚”，24 小时内给分钟/小时数（向下取整），更早或解析失败
// 回退绝对时间（formatDate，解析失败时它原样返回 iso）。now 由调用方
// 传入：组件用当前时刻，测试用固定基准，用例不看真实时钟。
export function formatRelative(iso: string, now: Date): RelativeTime {
  const at = new Date(iso)
  if (Number.isNaN(at.getTime())) return { unit: 'absolute', text: iso }
  const elapsed = Math.floor((now.getTime() - at.getTime()) / 1000)
  if (elapsed < 60) return { unit: 'justNow' }
  if (elapsed < 3600) return { unit: 'minutes', count: Math.floor(elapsed / 60) }
  if (elapsed < 24 * 3600) return { unit: 'hours', count: Math.floor(elapsed / 3600) }
  return { unit: 'absolute', text: formatDate(iso) }
}

// formatClock 把秒数拼成 M:SS（不足 1 小时）或 H:MM:SS；不为负。
export function formatClock(totalSeconds: number): string {
  const seconds = Math.max(0, Math.floor(totalSeconds))
  const pad = (n: number): string => String(n).padStart(2, '0')
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = seconds % 60
  if (hours > 0) return `${hours}:${pad(minutes)}:${pad(rest)}`
  return `${minutes}:${pad(rest)}`
}

// secondsLeftOf 按截止时间算剩余秒数（本地时钟，向上取整，不为负）。
// 截止时间为空或已过返回 0。
export function secondsLeftOf(waitUntil: string | null | undefined, now: Date): number {
  if (waitUntil === null || waitUntil === undefined) return 0
  const until = new Date(waitUntil).getTime()
  if (Number.isNaN(until)) return 0
  return Math.max(0, Math.ceil((until - now.getTime()) / 1000))
}

// elapsedSecondsOf 计算从开始时间到现在的已过秒数（不为负；解析失败 0）。
export function elapsedSecondsOf(createdAt: string, now: Date): number {
  const start = new Date(createdAt).getTime()
  if (Number.isNaN(start)) return 0
  return Math.max(0, Math.floor((now.getTime() - start) / 1000))
}

// copyText 复制文本到剪贴板：优先异步剪贴板 API，失败回退临时 textarea。
// 返回是否成功，页面据此提示。
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return fallbackCopy(text)
  }
}

function fallbackCopy(text: string): boolean {
  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.setAttribute('readonly', 'true')
  textarea.style.position = 'fixed'
  textarea.style.opacity = '0'
  document.body.appendChild(textarea)
  textarea.select()
  let ok = false
  try {
    ok = document.execCommand('copy')
  } catch {
    ok = false
  }
  document.body.removeChild(textarea)
  return ok
}
