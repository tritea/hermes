// 推送登记用例（票 13）：VAPID 公钥转 Uint8Array 的解码正确性、
// 浏览器不支持时优雅降级、服务端 404（未配置）降级、完整登记链把
// 订阅交给服务端、撤销订阅删除服务端订阅行。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { disablePush, enablePush, pushSupported, urlBase64ToUint8Array } from '@/push/enroll'
import * as endpoints from '@/api/endpoints'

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
  const registration = {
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

  it('环境不支持时直接返回', async () => {
    await disablePush()
    expect(deletePushSubscription).not.toHaveBeenCalled()
  })
})
