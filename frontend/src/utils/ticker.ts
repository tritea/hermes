// 本地秒级时钟：等待时长与剩余窗口的逐秒走动（system-design 第 7 节
// “请求详情”里的“已经等待了多久”）。组件卸载时清理定时器。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import type { Ref } from 'vue'

export function useTicker(intervalMs = 1000): Ref<Date> {
  const now = ref<Date>(new Date())
  let timer: number | undefined
  onMounted(() => {
    timer = window.setInterval(() => {
      now.value = new Date()
    }, intervalMs)
  })
  onBeforeUnmount(() => {
    if (timer !== undefined) window.clearInterval(timer)
  })
  return now
}
