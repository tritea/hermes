<script setup lang="ts">
// 值守等待卡片（ADR-0009/0011，票 04 从 InboxView 原样搬出）：一轮结束、
// 挂起等你继续，可发下一条指令让 Claude 续做，或结束这次等待。票 70 起
// 留话改走插话（useHoldInterject：签名经远程助手验证，选不到助手/离线时
// 禁用并说明）；草稿与结束中标记按卡片实例自持（每张卡一个组件实例，互
// 不影响）。
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { endNoticeHold } from '@/api/endpoints'
import type { NoticesEntry } from '@/stores/notices'
import { useHoldInterject } from '@/notices/useHoldInterject'

const props = defineProps<{ item: NoticesEntry }>()
const { t } = useI18n({ useScope: 'global' })

const reply = ref('')
const ending = ref(false)
const {
  noteKey: holdNoteKey,
  disabled: holdDisabled,
  sending: holdSending,
  send: holdSend,
} = useHoldInterject({
  sessionID: () => props.item.sessionId,
  t,
  toast: showToast,
})

// sendReply 发送并继续：经共用留话函数给该会话留一句话（插话接口，创建
// “下一轮结束”指令），挂起中的 Stop 经总线立即送达。等待结束后服务端发
// notice.updated（票 08，spec 4.7），store 原地更新、卡片自动移出待处理。
// 失败由 useHoldInterject toast，返回值 false 时保留草稿。
async function sendReply(): Promise<void> {
  const text = reply.value.trim()
  if (text === '' || holdSending.value) return
  const ok = await holdSend(text)
  if (!ok) return
  reply.value = ''
  showSuccessToast(t('inbox.stopPendingSent'))
}

// endWait 结束这次等待：服务端唤醒挂起、回空回应，Claude 停止本轮。
// 收件箱同样靠 notice.updated 事件移除这张卡片（票 08）。
async function endWait(): Promise<void> {
  if (ending.value) return
  ending.value = true
  try {
    await endNoticeHold(props.item.id)
    showSuccessToast(t('inbox.stopPendingEnded'))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    ending.value = false
  }
}
</script>

<template>
  <div class="stop-pending card" data-testid="stop-pending">
    <div class="stop-pending__head">
      <span class="stop-pending__title">{{ t('inbox.stopPendingTitle') }}</span>
      <span class="stop-pending__project">{{ props.item.title }}</span>
    </div>
    <p v-if="props.item.body !== ''" class="stop-pending__body">{{ props.item.body }}</p>
    <van-field
      v-model="reply"
      type="textarea"
      rows="2"
      autosize
      :placeholder="t('inbox.stopPendingPlaceholder')"
      data-testid="stop-pending-input"
    />
    <div class="stop-pending__actions">
      <van-button
        round
        block
        type="primary"
        size="small"
        :loading="holdSending"
        :disabled="reply.trim() === '' || holdDisabled"
        data-testid="stop-pending-send"
        @click="sendReply"
      >
        {{ t('inbox.stopPendingSend') }}
      </van-button>
      <van-button
        round
        block
        plain
        size="small"
        :loading="ending"
        data-testid="stop-pending-end"
        @click="endWait"
      >
        {{ t('inbox.stopPendingEnd') }}
      </van-button>
    </div>
    <p class="stop-pending__hint" data-testid="stop-pending-note">
      {{ holdNoteKey === '' ? t('inbox.stopPendingHint') : t(holdNoteKey) }}
    </p>
  </div>
</template>

<style lang="scss" scoped>
.stop-pending {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  margin-bottom: var(--sp-3);
  padding: var(--sp-4);

  &__head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-2);
  }

  &__title {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
  }

  &__project {
    min-width: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__body {
    margin: 0;
    font-size: var(--fs-13);
    color: var(--ink-3);
    white-space: pre-wrap;
    word-break: break-word;
  }

  &__actions {
    display: flex;
    gap: var(--sp-2);

    > * {
      flex: 1;
    }
  }

  &__hint {
    margin: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
  }
}
</style>
