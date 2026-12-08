// Service Worker（tech-patterns 4.15）：由 vite-plugin-pwa 以 injectManifest
// 编译成 sw.js。push 显示通知，notificationclick 在已有窗口内导航到
// 对应详情（没有窗口时打开新窗口）；
// /api/ 不注册任何缓存路由（服务端数据永不缓存）。处理逻辑在
// src/push/payload.ts，Vitest 覆盖（票 13 验收）。
import { cleanupOutdatedCaches, createHandlerBoundToURL, precacheAndRoute } from 'workbox-precaching'
import { NavigationRoute, registerRoute } from 'workbox-routing'
import { clientsClaim } from 'workbox-core'
import { notificationTagOf, parsePushPayload, planNotificationClick } from '@/push/payload'
import type { ClickableWindow } from '@/push/payload'

declare let self: ServiceWorkerGlobalScope

self.skipWaiting() // registerType: 'autoUpdate' 要求下面两行
clientsClaim()
cleanupOutdatedCaches()
precacheAndRoute(self.__WB_MANIFEST) // 预缓存带 hash 的资源
registerRoute(new NavigationRoute(createHandlerBoundToURL('/index.html')))

self.addEventListener('push', (event) => {
  const pushEvent = event as PushEvent
  let data: unknown
  try {
    data = pushEvent.data?.json()
  } catch {
    data = undefined
  }
  const payload = parsePushPayload(data)
  if (!payload) return
  event.waitUntil(
    self.registration.showNotification(payload.title, {
      body: payload.body,
      // tag 按 url 派生（票 07，spec 4.6）：不同条目堆叠、同条目覆盖。
      tag: notificationTagOf(payload),
      data: { url: payload.url },
    }),
  )
})

self.addEventListener('notificationclick', (event) => {
  const click = event as NotificationEvent
  click.notification.close()
  event.waitUntil(
    (async () => {
      const wins = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
      const plan = planNotificationClick(click.notification.data, wins as unknown as ClickableWindow[])
      if (plan.kind === 'navigate') {
        await plan.client.focus()
        await plan.client.navigate?.(plan.url)
        return
      }
      await self.clients.openWindow(plan.url)
    })(),
  )
})
