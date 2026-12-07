// 浏览器推送登记（system-design 第 7 节）：设置页点击开启 → 登记
// Service Worker → pushManager.subscribe（VAPID 公钥取自服务端）→ 把
// 订阅交给服务端。服务端未配置推送（vapid-key 404）或浏览器不支持时
// 优雅降级：返回 supported=false / unavailable，界面隐藏入口不报错。
import { getVapidKey, subscribePush, deletePushSubscription } from '@/api/endpoints'
import { ApiError } from '@/api/client'

// urlBase64ToUint8Array 把 VAPID 公钥（base64url 字符串）转成
// applicationServerKey 需要的 Uint8Array。
export function urlBase64ToUint8Array(base64url: string): Uint8Array<ArrayBuffer> {
  const padding = '='.repeat((4 - (base64url.length % 4)) % 4)
  const base64 = (base64url + padding).replace(/-/g, '+').replace(/_/g, '/')
  const raw = atob(base64)
  const out = new Uint8Array(new ArrayBuffer(raw.length))
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i)
  return out
}

// pushSupported 报告当前环境能否推送：浏览器要有 Service Worker 与
// PushManager（jsdom、旧浏览器都没有）。
export function pushSupported(): boolean {
  return typeof navigator !== 'undefined' && 'serviceWorker' in navigator && 'PushManager' in window
}

// PushEnrollState 是登记的结果：enabled 表示推送已开启并已交给服务端；
// unavailable 表示服务端未启用推送（404，界面降级）；supported=false
// 表示浏览器不支持。
export type PushEnrollState = 'enabled' | 'unavailable' | 'unsupported'

// enablePush 走完整登记链：SW 注册（sw.js 由 vite-plugin-pwa 产出）→
// 等活动注册 → 取 VAPID 公钥（404 = 服务端未配置，降级）→ 订阅 →
// 交给服务端。已订阅过的浏览器直接复用既有订阅（pushManager.getSubscription）。
export async function enablePush(): Promise<PushEnrollState> {
  if (!pushSupported()) return 'unsupported'
  await navigator.serviceWorker.register('/sw.js')
  // 首次安装竞态：register() 返回的注册在 sw.js 装完前没有活动 worker，
  // 此时查询 pushManager 在 Firefox 上直接 AbortError（"Error retrieving
  // push subscription"，实测）、其它浏览器也可能竞态失败。serviceWorker
  // .ready 等到同作用域的活动注册再订阅。
  const registration = await navigator.serviceWorker.ready
  const key = await getVapidKey()
  if (key === null) return 'unavailable'
  // 查已有订阅在推送服务不可达时会 AbortError（实测 Firefox headless 与
  // 弱网环境：服务端连不上就拒绝查询）。查不到已有订阅不阻塞登记：
  // 按“没有既有订阅”直接订阅。
  const existing = await registration.pushManager.getSubscription().catch(() => null)
  const sub =
    existing ??
    (await registration.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: urlBase64ToUint8Array(key),
    }))
  const json = sub.toJSON()
  await subscribePush({
    endpoint: String(json.endpoint ?? ''),
    keys: { p256dh: String(json.keys?.p256dh ?? ''), auth: String(json.keys?.auth ?? '') },
  })
  return 'enabled'
}

// devicePushRegistered 报告本浏览器是否已有活动订阅。推送开关是按
// 设备的（ADR-0012）：账号级 notify_push 不再参与判定，每台设备的
// 开关只反映本机的登记状态。
export async function devicePushRegistered(): Promise<boolean> {
  if (!pushSupported()) return false
  const registration = await navigator.serviceWorker.getRegistration('/')
  if (!registration?.active) return false
  const sub = await registration.pushManager.getSubscription().catch(() => null)
  return sub !== null
}

// pushErrorHint 把登记链路里的浏览器异常翻译成界面提示键：权限被拒
// 与非安全上下文（HTTP 访问、证书错误）是最常见的两类失败，值得点明
// 真实原因，而不是一句笼统的“保存失败”。识别不了的返回 null，调用方
// 回退通用文案；ApiError 也不映射——服务端消息本身已可读。
export function pushErrorHint(err: unknown): string | null {
  if (err instanceof ApiError) return null
  const name = (err as { name?: unknown })?.name
  const message = String((err as { message?: unknown })?.message ?? '')
  if (name === 'NotAllowedError') return 'settings.pushPermissionDenied'
  if (name === 'SecurityError' || /insecure|secure context|ssl|not supported/i.test(message)) {
    return 'settings.pushInsecureContext'
  }
  return null
}

// disablePush 撤销订阅：推送服务端退订 + 服务端删除订阅行。两边都尽力
// 而为：订阅本来就不存在时同样算成功。worker 还没活动（刚注册、安装
// 中）时不会有可用订阅：按空操作返回，不冒 AbortError 的险。
export async function disablePush(): Promise<void> {
  if (!pushSupported()) return
  const registration = await navigator.serviceWorker.getRegistration('/')
  if (!registration?.active) return
  const sub = await registration.pushManager.getSubscription()
  if (sub) {
    const endpoint = sub.endpoint
    try {
      await deletePushSubscription(endpoint)
    } catch (err) {
      if (!(err instanceof ApiError)) throw err
    }
    await sub.unsubscribe()
  }
}
