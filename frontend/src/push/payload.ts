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
//（请求详情 /requests/:id），否则回收件箱。
export function notificationTarget(data: unknown): string {
  const parsed = parsePushPayload(data)
  return parsed?.url ?? '/'
}
