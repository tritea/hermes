// 认证状态变化的极简事件源：api/client 在续期成功或彻底失败时发出，
// 实时装配（realtime/wiring）据此重启或停止长轮询循环。与 Pinia 解耦，
// 让 client 在无 store 的单元测试里也能用。
type AuthListener = () => void

const lostListeners: AuthListener[] = []
const recoveredListeners: AuthListener[] = []
// 票 46：邮箱验证通过。默认全拦后长轮询也会因 403 step_up_required 停下，
// 验证成功要像续期成功一样把循环拉起来——同一手法，独立的信号。
const stepUpUnlockedListeners: AuthListener[] = []

export function onAuthLost(listener: AuthListener): () => void {
  lostListeners.push(listener)
  return () => removeListener(lostListeners, listener)
}

export function emitAuthLost(): void {
  for (const listener of [...lostListeners]) listener()
}

export function onAuthRecovered(listener: AuthListener): () => void {
  recoveredListeners.push(listener)
  return () => removeListener(recoveredListeners, listener)
}

export function emitAuthRecovered(): void {
  for (const listener of [...recoveredListeners]) listener()
}

export function onStepUpUnlocked(listener: AuthListener): () => void {
  stepUpUnlockedListeners.push(listener)
  return () => removeListener(stepUpUnlockedListeners, listener)
}

export function emitStepUpUnlocked(): void {
  for (const listener of [...stepUpUnlockedListeners]) listener()
}

function removeListener(list: AuthListener[], listener: AuthListener): void {
  const index = list.indexOf(listener)
  if (index >= 0) list.splice(index, 1)
}
