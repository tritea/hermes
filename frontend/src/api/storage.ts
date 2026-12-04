// 登录凭证的本地存储（system-design 第 7 节登录态）：Access Token 与
// refresh token 存 localStorage，所有请求都带 Authorization 头。
// 只放凭证本身，不放用户数据；登出时清除。
const accessKey = 'hermes.access_token'
const refreshKey = 'hermes.refresh_token'

export function getAccessToken(): string | null {
  return window.localStorage.getItem(accessKey)
}

export function getRefreshToken(): string | null {
  return window.localStorage.getItem(refreshKey)
}

export function setTokens(accessToken: string, refreshToken: string): void {
  window.localStorage.setItem(accessKey, accessToken)
  window.localStorage.setItem(refreshKey, refreshToken)
}

export function clearTokens(): void {
  window.localStorage.removeItem(accessKey)
  window.localStorage.removeItem(refreshKey)
}

export function hasTokens(): boolean {
  return getAccessToken() !== null && getRefreshToken() !== null
}
