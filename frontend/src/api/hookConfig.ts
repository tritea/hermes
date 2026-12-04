// hook 配置模板的页面渲染（api.md 第 6 节）：模板里的 Authorization 是
// 占位符 Bearer __TOKEN__，由页面用创建时拿到的明文替换。服务端不保存
// 明文，事后无法再生成带 Token 的配置，所以替换只发生在创建成功的那次。
import type { HookConfig } from '@/api/schema'

const tokenPlaceholder = 'Bearer __TOKEN__'

// renderHookConfig 返回替换明文后的完整 JSON 文本（pretty 2 空格缩进），
// 直接放进等宽代码块展示与复制。
export function renderHookConfig(config: HookConfig, plaintext: string): string {
  const rendered: HookConfig = {
    ...config,
    hooks: Object.fromEntries(
      Object.entries(config.hooks).map(([event, matchers]) => [
        event,
        matchers.map((matcher) => ({
          hooks: matcher.hooks.map((hook) => ({
            ...hook,
            // 替换口径只看 Authorization 头（api.md 第 6 节），其余头原样。
            headers: Object.fromEntries(
              Object.entries(hook.headers).map(([name, value]) => [
                name,
                name === 'Authorization' && value === tokenPlaceholder ? `Bearer ${plaintext}` : value,
              ]),
            ),
          })),
        })),
      ]),
    ),
  }
  return JSON.stringify(rendered, null, 2)
}
