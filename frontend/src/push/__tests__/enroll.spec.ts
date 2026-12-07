// 推送登记用例（票 13）：VAPID 公钥转 Uint8Array 的解码正确性、
// 浏览器不支持时优雅降级、服务端 404（未配置）降级、完整登记链把
// 订阅交给服务端、撤销订阅删除服务端订阅行。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { devicePushRegistered, disablePush, enablePush, pushErrorHint, pushSupported, urlBase64ToUint8Array } from '@/push/enroll'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'

vi.mock('@/api/endpoints', () => ({
  getVapidKey: vi.fn(),
  subscribePush: vi.fn(),
  deletePushSubscription: vi.fn(),
}))

const getVapidKey = vi.mocked(endpoints.getVapidKey)
const subscribePush = vi.mocked(endpoints.subscribePush)
const deletePushSubscription = vi.mocked(endpoints.deletePushSubscription)

// jsdom 没有 navigator.serviceWorker：登记链的降级路径直接覆盖；
// 完整链路用可注入的假 SW 环境逐段验证（stubGlobal 模拟注册表）。
type SubRecord = {
  endpoint: string
  toJSON: () => { endpoint: string; keys: { p256dh: string; auth: string } }
  unsubscribe: () => Promise<boolean>
}

let registered: { subscription: SubRecord | null } | null = null

function installFakePush(subscription: SubRecord | null): void {
  // pushManager 在真实浏览器里挂在 registration 上：假环境保持同一形态。
  // active 模拟活动 worker（真实浏览器安装完成后才有，pushManager 查询的
  // 前提）；ready 与真实浏览器同契约：等注册表里同作用域的活动注册。
  const registration = {
    active: { scriptURL: '/sw.js' },
    subscription,
    pushManager: {
      getSubscription: vi.fn().mockResolvedValue(subscription),
      subscribe: vi.fn().mockImplementation(async () => {
        const sub: SubRecord = {
          endpoint: 'https://push.example/new',
          toJSON: () => ({
            endpoint: 'https://push.example/new',
            keys: { p256dh: 'p256dh-key', auth: 'auth-key' },
          }),
          unsubscribe: async () => true,
        }
        registration.subscription = sub
        return sub
      }),
    },
  }
  registered = registration as unknown as { subscription: SubRecord | null }
  const registry = {
    register: vi.fn().mockResolvedValue(registration),
    getRegistration: vi.fn().mockResolvedValue(registration),
    ready: Promise.resolve(registration),
  }
  Object.defineProperty(navigator, 'serviceWorker', { value: registry, configurable: true })
  Object.defineProperty(window, 'PushManager', { value: class {}, configurable: true })
}

function removeFakePush(): void {
  Object.defineProperty(navigator, 'serviceWorker', { value: undefined, configurable: true })
  delete (window as unknown as { PushManager?: unknown }).PushManager
}

beforeEach(() => {
  getVapidKey.mockReset()
  subscribePush.mockReset()
  deletePushSubscription.mockReset()
  removeFakePush()
})

describe('urlBase64ToUint8Array', () => {
  it('解码 base64url（补齐、换表）', () => {
    const bytes = urlBase64ToUint8Array('BCFruCrZ-_7_9pxPDpn4sb93ZE3a-PVPVFDa-DQyOw5pY21K8d7eqzQrWS6fND-mryOJp42RmsLXB1rkruhdy_I')
    // 固定输入的首字节是 0x04（未压缩 EC 点的前缀）。
    expect(bytes[0]).toBe(0x04)
    expect(bytes.length).toBe(65)
  })
})

describe('pushSupported', () => {
  it('jsdom 缺 Service Worker 时不支持', () => {
    expect(pushSupported()).toBe(false)
  })

  it('安装假环境后支持', () => {
    installFakePush(null)
    expect(pushSupported()).toBe(true)
  })
})

describe('enablePush', () => {
  it('环境不支持时直接降级，不打任何接口', async () => {
    expect(await enablePush()).toBe('unsupported')
    expect(getVapidKey).not.toHaveBeenCalled()
  })

  it('服务端未配置推送（404 → null）降级，不登记订阅', async () => {
    installFakePush(null)
    getVapidKey.mockResolvedValue(null)
    expect(await enablePush()).toBe('unavailable')
    expect(subscribePush).not.toHaveBeenCalled()
  })

  it('完整链路：订阅并交给服务端', async () => {
    installFakePush(null)
    getVapidKey.mockResolvedValue('pub-key')
    subscribePush.mockResolvedValue(undefined)
    expect(await enablePush()).toBe('enabled')
    expect(subscribePush).toHaveBeenCalledWith({
      endpoint: 'https://push.example/new',
      keys: { p256dh: 'p256dh-key', auth: 'auth-key' },
    })
  })

  it('已有订阅时复用（不重复 subscribe）', async () => {
    installFakePush({
      endpoint: 'https://push.example/old',
      toJSON: () => ({
        endpoint: 'https://push.example/old',
        keys: { p256dh: 'p256dh-old', auth: 'auth-old' },
      }),
      unsubscribe: async () => true,
    })
    getVapidKey.mockResolvedValue('pub-key')
    subscribePush.mockResolvedValue(undefined)
    expect(await enablePush()).toBe('enabled')
    expect(subscribePush).toHaveBeenCalledWith({
      endpoint: 'https://push.example/old',
      keys: { p256dh: 'p256dh-old', auth: 'auth-old' },
    })
  })

  it('首次安装竞态：等 serviceWorker.ready 的活动注册再查询订阅', async () => {
    // register() 返回的注册可能还没有活动 worker（真实浏览器的首次安装）：
    // Firefox 上直接查询 pushManager 会 AbortError。登记必须落在 ready
    // 给出的活动注册上。
    installFakePush(null)
    const registry = navigator.serviceWorker as unknown as {
      register: ReturnType<typeof vi.fn>
      ready: Promise<unknown>
    }
    const installingOnly = {} // 无 pushManager、无 active：安装中的注册
    registry.register.mockResolvedValue(installingOnly)
    getVapidKey.mockResolvedValue('pub-key')
    subscribePush.mockResolvedValue(undefined)
    expect(await enablePush()).toBe('enabled')
    expect(subscribePush).toHaveBeenCalledWith({
      endpoint: 'https://push.example/new',
      keys: { p256dh: 'p256dh-key', auth: 'auth-key' },
    })
  })

  it('查询已有订阅失败（推送服务不可达 AbortError）不阻塞登记', async () => {
    installFakePush(null)
    const registry = navigator.serviceWorker as unknown as { ready: Promise<unknown> }
    const readyReg = (await registry.ready) as {
      pushManager: { getSubscription: ReturnType<typeof vi.fn> }
    }
    readyReg.pushManager.getSubscription.mockRejectedValue(new DOMException('no', 'AbortError'))
    getVapidKey.mockResolvedValue('pub-key')
    subscribePush.mockResolvedValue(undefined)
    expect(await enablePush()).toBe('enabled')
    expect(subscribePush).toHaveBeenCalledWith({
      endpoint: 'https://push.example/new',
      keys: { p256dh: 'p256dh-key', auth: 'auth-key' },
    })
  })
})

describe('disablePush', () => {
  it('撤销订阅并删除服务端订阅行', async () => {
    const unsubscribe = vi.fn().mockResolvedValue(true)
    installFakePush({
      endpoint: 'https://push.example/old',
      toJSON: () => ({ endpoint: 'https://push.example/old', keys: { p256dh: 'p', auth: 'a' } }),
      unsubscribe,
    })
    deletePushSubscription.mockResolvedValue(undefined)
    await disablePush()
    expect(deletePushSubscription).toHaveBeenCalledWith('https://push.example/old')
    expect(unsubscribe).toHaveBeenCalledTimes(1)
  })

  it('没有订阅时是幂等空操作', async () => {
    installFakePush(null)
    await disablePush()
    expect(deletePushSubscription).not.toHaveBeenCalled()
  })

  it('worker 还没活动时不查询订阅（不会 AbortError 失败）', async () => {
    installFakePush(null)
    const registry = navigator.serviceWorker as unknown as {
      getRegistration: ReturnType<typeof vi.fn>
    }
    // 安装中的注册没有 active：撤销应当按“本就没有可用订阅”空操作。
    registry.getRegistration.mockResolvedValue({ installing: {} })
    await disablePush()
    expect(deletePushSubscription).not.toHaveBeenCalled()
  })

  it('环境不支持时直接返回', async () => {
    await disablePush()
    expect(deletePushSubscription).not.toHaveBeenCalled()
  })
})

describe('pushErrorHint', () => {
  it('权限被拒映射到权限提示', () => {
    expect(pushErrorHint(new DOMException('permission denied', 'NotAllowedError'))).toBe(
      'settings.pushPermissionDenied',
    )
  })

  it('非安全上下文映射到 HTTPS 提示', () => {
    expect(
      pushErrorHint(new DOMException("The URL protocol of this origin ('http://x') is not supported", 'SecurityError')),
    ).toBe('settings.pushInsecureContext')
    expect(pushErrorHint(new TypeError('Failed to register a ServiceWorker: An SSL certificate error occurred'))).toBe(
      'settings.pushInsecureContext',
    )
  })

  it('其它错误与 API 错误不映射（由调用方回退通用文案/服务端消息）', () => {
    expect(pushErrorHint(new TypeError('boom'))).toBeNull()
    expect(pushErrorHint(new ApiError(500, 'internal', '服务器错误'))).toBeNull()
  })
})

describe('devicePushRegistered', () => {
  it('本设备有订阅返回 true，没有或不支持返回 false', async () => {
    installFakePush(null)
    expect(await devicePushRegistered()).toBe(false)

    installFakePush({
      endpoint: 'https://push.example/old',
      toJSON: () => ({ endpoint: 'https://push.example/old', keys: { p256dh: 'k', auth: 'a' } }),
      unsubscribe: async () => true,
    })
    expect(await devicePushRegistered()).toBe(true)

    removeFakePush()
    expect(await devicePushRegistered()).toBe(false)
  })
})
