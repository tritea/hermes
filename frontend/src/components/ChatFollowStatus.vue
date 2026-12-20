<script setup lang="ts">
// 跟随状态行（票 64，方案 E）：对话里有本机窗口写入的消息时，对话区顶部
// 一行“电脑上的窗口：刚刚/N 分钟前/N 小时前有更新”（GLOSSARY 的跟随）。
// 档位计算在 chatFollowStatus 纯函数，30 秒的刷新节拍在 SessionChatPanel；
// 这里只按档位取词与渲染，none 不渲染任何节点。文案在 i18n 的 chatFollow
// 命名空间（zh-CN.follow.ts / en-US.follow.ts）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { FollowStatus } from '@/components/chatFollowStatus'

const props = defineProps<{ status: FollowStatus }>()

const { t } = useI18n({ useScope: 'global' })

// label 按档位取词；none 在模板层就不渲染，兜底空串不会出现在页面上。
const label = computed<string>(() => {
  const status = props.status
  if (status.kind === 'just') return t('chatFollow.justNow')
  if (status.kind === 'minutes') return t('chatFollow.minutesAgo', { n: status.n })
  if (status.kind === 'hours') return t('chatFollow.hoursAgo', { n: status.n })
  return ''
})
</script>

<template>
  <!-- 样式类借用面板的 BEM（session-chat__follow 定义在 SessionChatPanel.scss）：
       scoped 样式可达子组件根节点，视觉沿用对话页现有的字号与灰阶。 -->
  <div v-if="props.status.kind !== 'none'" class="session-chat__follow" data-testid="chat-follow-status">
    {{ label }}
  </div>
</template>
