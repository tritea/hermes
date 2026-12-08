// 推送载荷与通知点击的纯逻辑（system-design 第 7 节“浏览器推送”）：
// 载荷是服务端拼的封闭三键集合（title、body、url），这里解析并决定
// notificationclick 的去处。sw.ts 与 Vitest 共用同一份，处理逻辑有测试
// 覆盖（票 13 验收：Vitest 覆盖处理逻辑）。

// PushPayload 是推送消息的形态：服务端只发标题、正文与站内深链。
export interface PushPayload {
  title: string
  body: string
  url: string
}

// parsePushPayload 解析推送事件的数据：不是合法 JSON 或缺 title 的一律
// 返回 undefined（忽略这条推送，绝不弹空通知）。
export function parsePushPayload(raw: unknown): PushPayload | undefined {
  if (typeof raw !== 'object' || raw === null) return undefined
  const obj = raw as Record<string, unknown>
  if (typeof obj.title !== 'string' || obj.title === '') return undefined
  const body = typeof obj.body === 'string' ? obj.body : ''
  const url = typeof obj.url === 'string' && obj.url !== '' ? obj.url : '/'
  return { title: obj.title, body, url }
}

// notificationTarget 决定点击通知的去处：载荷带了站内深链就用它
//（请求详情 /requests/:id、提醒详情 /notices/:id 或会话详情
// /sessions/:id），否则回收件箱。
export function notificationTarget(data: unknown): string {
  const parsed = parsePushPayload(data)
  return parsed?.url ?? '/'
}

// notificationTagOf 派生通知的 tag（票 07，spec 4.6）：按载荷 url 派生后
// 不同条目各占一条通知（固定 tag 会让后到的推送把先前的顶掉），同 url 的
// 更新覆盖旧条。
export function notificationTagOf(payload: { url: string }): string {
  return `hermes-${payload.url}`
}

// ClickableWindow 是 Service Worker 里窗口客户端的最小能力：focus 必有，
// navigate 取决于浏览器实现。
export interface ClickableWindow {
  focus: () => unknown
  navigate?: (url: string) => unknown
}

// NotificationClickPlan 是点击通知的处置方案：已有可导航窗口就 focus 后
// navigate；否则 openWindow。抽成纯函数便于 Vitest 覆盖（票 P2-04）。
export type NotificationClickPlan =
  | { kind: 'navigate'; client: ClickableWindow; url: string }
  | { kind: 'open'; url: string }

// planNotificationClick 决定点击通知的处置：有窗口且支持 navigate 时在
// 原窗口内导航到载荷 url；没有窗口或导航不受支持时打开新窗口。
export function planNotificationClick(data: unknown, clients: readonly ClickableWindow[]): NotificationClickPlan {
  const url = notificationTarget(data)
  const existing = clients.find(
    (client) => typeof client.focus === 'function' && typeof client.navigate === 'function',
  )
  if (existing !== undefined) return { kind: 'navigate', client: existing, url }
  return { kind: 'open', url }
}
