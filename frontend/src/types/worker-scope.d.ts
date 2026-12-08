// Worker 作用域的类型补充（票 07 的测试支撑，纯类型、无运行时）：
// sw.ts 由 tsconfig.sw.json 以 WebWorker lib 单独编译；sw.spec.ts 经 @/sw
// 引入后，vitest 工程（tsconfig.vitest.json，DOM lib）也要装载它。这里给
// DOM 侧补齐 Service Worker 作用域的最小声明，仅为类型检查，不改变任何
// 生产行为。
interface ServiceWorkerGlobalScope {
  registration: ServiceWorkerRegistration
  clients: Clients
  skipWaiting(): Promise<void>
  addEventListener(
    type: 'push',
    listener: (event: PushEvent) => unknown,
    options?: boolean | AddEventListenerOptions,
  ): void
  addEventListener(
    type: 'notificationclick',
    listener: (event: NotificationEvent) => unknown,
    options?: boolean | AddEventListenerOptions,
  ): void
}

interface PushEvent extends ExtendableEvent {
  readonly data: PushMessageData | null
  waitUntil(promise: Promise<unknown>): void
}

interface NotificationEvent extends ExtendableEvent {
  readonly notification: Notification
  waitUntil(promise: Promise<unknown>): void
}
