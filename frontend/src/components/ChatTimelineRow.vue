<script setup lang="ts">
// 消息流的一行（从 SessionChatPanel 拆出的渲染职责；票 55 换观感）：审批
// 卡 / 决策痕迹 / 发送回显 / 持久化消息。票 55 的版式——助手回复是页面底
// 色上的普通文本（不加底色块、限宽、行高放宽）；用户消息是浅色圆角气泡
// （--bubble-user-bg 配深色字），送达状态移到气泡外；“本轮结束”收敛成末
// 尾淡色小字，“已停止”保持醒目（警示色小胶囊）。纯展示：判定在
// chatTimeline，决策提交在面板。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ChatPermissionCard from '@/components/ChatPermissionCard.vue'
import ChatImageBubble from '@/components/ChatImageBubble.vue'
import type { DecisionBody } from '@/api/endpoints'
import type { AgentMessage } from '@/api/schema'
import { traceLabelKey } from '@/components/chatPermissions'
import { rejectionReasonKey } from '@/components/agentRejections'
import { interjectionPending } from '@/components/chatInterjectModel'
import { instructionNoteKey, sayRouteNoteKey } from '@/components/chatSayRoute'
import { isStoppedMarker, turnEndOf } from '@/components/chatTimeline'
import type { TimelineItem } from '@/components/chatTimeline'
import { isImageMessage } from '@/api/images'
import MarkdownBody from '@/components/MarkdownBody.vue'

const props = defineProps<{
  item: TimelineItem
  denyOnTimeout: boolean
  // sessionID 与 agentOnline 供图片气泡取图用（票 56）：未知在线按在线
  // 处理，取图自己用 409 收敛。
  sessionID?: string
  agentOnline?: boolean
}>()

const emit = defineEmits<{
  resend: [echo: Extract<TimelineItem, { kind: 'echo' }>]
  dismiss: [echo: Extract<TimelineItem, { kind: 'echo' }>]
  decide: [card: Extract<TimelineItem, { kind: 'card' }>, body: DecisionBody]
  // expandImage 点开图片气泡的全屏看图（面板持有一份打开状态与预览 URL）。
  expandImage: [message: AgentMessage, previewUrl: string | null]
  // revoke 撤销一条排队中的插话（票 67）：接口调用在面板/工作台编排。
  revoke: [id: string]
}>()

const { t } = useI18n({ useScope: 'global' })

// hasSessionID 缺会话 ID 时取图路径会拼成 /sessions//…：这种消息不渲染
// 图片分支，降级成占位卡（票 56 审查）。
const hasSessionID = computed(() => (props.sessionID ?? '') !== '')

// onImageExpand 把气泡的展开事件转给面板（带预览 URL）。判别联合在模板
// 的内联箭头里收窄不了，这里显式收窄一次。
function onImageExpand(previewUrl: string | null): void {
  if (props.item.kind !== 'message') return
  emit('expandImage', props.item.msg, previewUrl)
}

// rejectReasonText 原因码 → 白话文案（i18n；code 是代理侧封闭词汇）。
function rejectReasonText(code: string): string {
  return t(rejectionReasonKey(code))
}

// echoStatus 回显状态小字的文案（票 10/27/32/73）：失败先给未送达原因/
// 发送失败；未失败且回应 route 非空时优先用统一发话的路由标注（网页路径）；
// 回应未到/旧服务端（route 空串）沿用既有“发送中/已送达/并入当前轮”。
const echoStatus = computed(() => {
  if (props.item.kind !== 'echo') return ''
  const { echo } = props.item
  if (echo.status === 'failed' && echo.rejectCode !== undefined) {
    return t('sessions.chatEchoRejected', { reason: rejectReasonText(echo.rejectCode) })
  }
  if (echo.status !== 'failed') {
    const noteKey = sayRouteNoteKey(echo.route ?? '')
    if (noteKey !== '') return t(noteKey)
  }
  if (echo.status === 'sent' && echo.wasRunning) return t('sessions.chatEcho_sentSteered')
  return t(`sessions.chatEcho_${echo.status}`)
})

// turnEndCopy “本轮结束”系统行的收敛文案（票 34/39）：命中才收敛，其余
// 系统行走原 markdown 通道。
const turnEndCopy = computed(() => {
  if (props.item.kind !== 'message') return ''
  const view = turnEndOf(props.item.msg.text)
  if (view === null) return ''
  return view.stopped
    ? t('sessions.chatTurnEndStopped', { duration: view.duration })
    : t('sessions.chatTurnEnded', { duration: view.duration })
})

// turnEndStopped 用户主动停止的一轮：保持醒目（比普通“本轮结束”重一档）。
const turnEndStopped = computed(() => {
  if (props.item.kind !== 'message') return false
  return turnEndOf(props.item.msg.text)?.stopped === true
})

function onDecide(body: DecisionBody): void {
  if (props.item.kind === 'card') emit('decide', props.item, body)
}

// interjectStatus 插话气泡的状态行文案键（委托 chatSayRoute 的统一映射）；
// onRevoke 收窄判别联合再发事件。
const interjectStatus = computed(() =>
  props.item.kind === 'interject' ? instructionNoteKey(props.item.item) : '',
)

function onRevoke(): void {
  if (props.item.kind !== 'interject') return
  emit('revoke', props.item.item.id)
}
</script>

<template>
  <!-- 已决策卡随流上滚（票 09）。 -->
  <ChatPermissionCard
    v-if="props.item.kind === 'card'"
    :card="props.item.card"
    :deny-on-timeout="props.denyOnTimeout"
    @decide="onDecide"
  />

  <!-- 权限决策痕迹（票 09 场景 A）：用户离开期间已终态的权限请求。 -->
  <div v-else-if="props.item.kind === 'trace'" class="session-chat__trace" data-testid="chat-request-trace">
    {{ t(traceLabelKey(props.item.trace.status), { tool: props.item.trace.toolName }) }}
  </div>

  <!-- 回显副本（票 10；票 55 起状态移到气泡外）：matchedSeq 命中的顶替
       持久化行，未对账的排在最新处。 -->
  <div
    v-else-if="props.item.kind === 'echo'"
    class="session-chat__row session-chat__row--user"
    data-testid="chat-echo"
    :data-status="props.item.echo.status"
  >
    <div class="session-chat__bubble session-chat__bubble--echo">
      <span class="session-chat__echo-text">{{ props.item.echo.text }}</span>
    </div>
    <!-- 送达状态在气泡外下方（票 55）。 -->
    <span class="session-chat__echo-meta">
      <span class="session-chat__echo-status" data-testid="chat-echo-status" :title="echoStatus">{{ echoStatus }}</span>
      <template v-if="props.item.echo.status === 'failed'">
        <button type="button" class="session-chat__echo-action" data-testid="chat-echo-resend" @click="emit('resend', props.item)">
          {{ t('sessions.chatEchoResend') }}
        </button>
        <button
          type="button"
          class="session-chat__echo-action"
          :aria-label="t('sessions.chatEchoDismiss')"
          data-testid="chat-echo-dismiss"
          @click="emit('dismiss', props.item)"
        >
          ×
        </button>
      </template>
    </span>
  </div>

  <!-- 插话气泡（票 67）：用户侧气泡 + 气泡外状态行；排队中的带“撤销”。
       它不是会话正文，是“留给电脑上的对话”的一句话，状态从排队中到已
       送达（按送达途径分两句）/已撤销/已过期。 -->
  <div
    v-else-if="props.item.kind === 'interject'"
    class="session-chat__row session-chat__row--user"
    data-testid="chat-interject"
  >
    <div class="session-chat__bubble session-chat__bubble--echo">
      <span class="session-chat__echo-text">{{ props.item.item.text }}</span>
    </div>
    <span class="session-chat__echo-meta">
      <span class="session-chat__echo-status" data-testid="chat-interject-status" :title="t(interjectStatus)">{{ t(interjectStatus) }}</span>
      <button
        v-if="interjectionPending(props.item.item)"
        type="button"
        class="session-chat__echo-action"
        data-testid="chat-interject-revoke"
        @click="onRevoke"
      >{{ t('chatInterject.revoke') }}</button>
    </span>
  </div>

  <!-- 持久化消息行。 -->
  <template v-else>
    <!-- 实时图片（票 56，ADR-0015）：content_type=image 的占位消息渲染成
         图片气泡（滚到可见才取图），点开进全屏看图；占位解析不出的旧
         数据/坏占位、以及缺会话 ID（拼不出取图路径）的消息降级到下方
         “暂不支持”卡（schema.ts 头注的同一约定）。 -->
    <ChatImageBubble
      v-if="isImageMessage(props.item.msg) && hasSessionID"
      :sessionID="props.sessionID ?? ''"
      :message="props.item.msg"
      :agentOnline="props.agentOnline"
      @expand="onImageExpand"
    />
    <!-- 未知内容类型：占位卡。 -->
    <div v-else-if="props.item.msg.content_type !== 'text'" class="session-chat__unsupported" data-testid="chat-unsupported">
      {{ t('sessions.chatUnsupported') }}
    </div>
    <div
      v-else
      class="session-chat__row"
      :class="`session-chat__row--${isStoppedMarker(props.item.msg) ? 'system' : props.item.msg.role}`"
      data-testid="chat-message"
      :data-seq="props.item.msg.seq"
      :data-role="props.item.msg.role"
    >
      <!-- 本机窗口徽标（票 33）：接管后旧窗口写入、由代理补传的消息。 -->
      <span v-if="props.item.msg.origin === 'local_window'" class="session-chat__origin" data-testid="chat-origin-local">
        {{ t('sessions.chatLocalWindow') }}
      </span>
      <!-- 旧数据的英文打断标记（票 39，spec 决策 47）：收敛成醒目的
           “已停止”小胶囊，不再冒充用户气泡。行版式按系统行走，data-role
           保留真实身份；全文精确匹配的取舍照实说：只有用户亲手敲出与标记
           一字不差的原文才会撞上（重载后同样被收敛），概率近乎为零。 -->
      <span v-if="isStoppedMarker(props.item.msg)" class="session-chat__stopped" data-testid="chat-system">
        <!-- 内联 SVG 方块（票 55：不引入图标库）。 -->
        <svg viewBox="0 0 12 12" fill="currentColor" aria-hidden="true">
          <rect x="1.8" y="1.8" width="8.4" height="8.4" rx="2" />
        </svg>
        {{ t('sessions.chatStoppedMarker') }}
      </span>
      <!-- 助手回复：页面底色上的普通文本（票 55：不加底色块）。 -->
      <MarkdownBody
        v-else-if="props.item.msg.role !== 'system'"
        class="session-chat__bubble"
        :class="{ 'session-chat__bubble--assistant': props.item.msg.role === 'assistant' }"
        :text="props.item.msg.text"
      />
      <!-- “本轮结束”系统行（票 34/39）：末尾一行淡色小字；用户主动停止的
           轮次保持醒目；原文进悬浮 title；带错误附言与格式不明的行不收敛
           （错误要完整可读），走原 markdown 通道。 -->
      <span
        v-else-if="turnEndCopy !== ''"
        class="session-chat__system session-chat__system--turnend"
        :class="{ 'session-chat__system--stopped-turn': turnEndStopped }"
        data-testid="chat-system"
        :title="props.item.msg.text"
      >{{ turnEndCopy }}</span>
      <MarkdownBody v-else class="session-chat__system" data-testid="chat-system" :text="props.item.msg.text" />
    </div>
  </template>
</template>

<style lang="scss" scoped>
// 行与气泡的版式（从 SessionChatPanel.scss 迁入并按票 55 重绘）：类名
// 不变——气泡契约测试读源位置同步更新到本文件。
.session-chat__row {
  display: flex;
  min-width: 0;

  // 用户消息（票 55）：浅色圆角气泡配深色字；行是纵向列——气泡在上，
  // 送达状态小字在气泡外下方。
  &--user {
    flex-direction: column;
    align-items: flex-end;
    gap: 3px;

    .session-chat__bubble {
      background: var(--bubble-user-bg);
      color: var(--ink-1);
      border-radius: var(--radius-lg);
      border-bottom-right-radius: 6px;
      max-width: 82%;
      padding: 8px 13px;
      font-size: var(--fs-14);
      line-height: 1.6;
    }

    // 发送失败的回显副本（票 10）：换警示底色，状态小字与就地操作转红。
    &[data-status='failed'] {
      .session-chat__bubble--echo {
        background: var(--danger-tint);
        color: var(--danger);
      }

      .session-chat__echo-meta,
      .session-chat__echo-action {
        color: var(--danger);
      }

      .session-chat__echo-action {
        background: transparent;
        border: 1px solid var(--danger);
      }
    }
  }

  &--assistant {
    justify-content: flex-start;
  }

  // system：居中小字（可读性底线：不浅于第三档灰，票 55）。
  &--system {
    justify-content: center;
  }
}

.session-chat__bubble {
  // min-width: 0 + overflow-wrap：长 URL/长单词不把气泡撑破。
  min-width: 0;
  max-width: 86%;
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--radius-md);
  background: var(--surface-2);
  color: var(--ink-1);
  font-size: var(--fs-14);
  overflow-wrap: anywhere;
  word-break: break-word;
}

// 助手回复（票 55，spec 决策 65）：页面底色上的普通文本——不加底色块，
// 限最大宽度、行高放宽；列表/代码块等块级内容仍全宽（MarkdownBody）。
.session-chat__bubble--assistant {
  background: transparent;
  padding: 0;
  max-width: 100%;
  min-width: 0;
  font-size: var(--fs-14);
  line-height: 1.75;
}

// 系统行 + “本轮结束”收敛行（票 34/55）：淡色小字 + tabular 数字；用户
// 主动停止的轮次重一档（已停止保持醒目，票 55）。
.session-chat__system {
  min-width: 0;
  max-width: 92%;
  color: var(--ink-3);
  font-size: var(--fs-12);
  text-align: center;
  overflow-wrap: anywhere;
  word-break: break-word;

  &--turnend {
    font-variant-numeric: tabular-nums;
  }

  // 用户主动停止的一轮（票 55 审查⑦）：“已停止保持醒目”对真实停止路径
  // 同样成立——与旧标记行同族的警示胶囊，不再是 12px 灰字。
  &--stopped-turn {
    display: inline-flex;
    align-items: center;
    padding: 4px 12px;
    border-radius: 999px;
    background: var(--danger-tint);
    color: var(--danger);
    font-weight: 600;
  }
}

// “已停止”小胶囊（票 39 的旧标记行；票 55 起醒目化）。
.session-chat__stopped {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 12px;
  border-radius: 999px;
  background: var(--danger-tint);
  color: var(--danger);
  font-size: var(--fs-12);
  font-weight: 600;

  svg {
    width: 10px;
    height: 10px;
  }
}

// 本机窗口徽标（票 33）：来源提示，弱化呈现。
.session-chat__origin {
  flex: none;
  align-self: center;
  padding: 1px var(--sp-2);
  border-radius: 999px;
  border: 1px solid var(--border);
  background: var(--surface-2);
  color: var(--ink-3);
  font-size: var(--fs-12);
  white-space: nowrap;
}

// 流式中的气泡（票 08）的打字光标挂在面板的行包装上；这里只管终稿。

// 回显状态小字（票 55：气泡外下方）与就地操作。票 73：路线标注属于这条
// 消息自身，单行显示，过长省略（title 给全文）。
.session-chat__echo-meta {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-1);
  max-width: 82%;
  padding-right: 2px;
  font-size: var(--fs-12);
  color: var(--ink-3);
  white-space: nowrap;
  overflow: hidden;
}

.session-chat__echo-text {
  overflow-wrap: anywhere;
  word-break: break-word;
}

.session-chat__echo-status {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-variant-numeric: tabular-nums;
}

.session-chat__echo-action {
  border: none;
  background: transparent;
  color: var(--ink-3);
  border-radius: var(--radius-sm);
  padding: 0 var(--sp-1);
  font-size: var(--fs-12);
  cursor: pointer;
  transition: color var(--dur) var(--ease);

  &:hover {
    color: var(--ink-1);
  }
}

// 权限决策痕迹（票 09 场景 A）：system 行同款灰字，带左侧图标点。
.session-chat__trace {
  align-self: center;
  max-width: 92%;
  font-size: var(--fs-12);
  color: var(--ink-3);
  text-align: center;
  overflow-wrap: anywhere;
  word-break: break-word;

  &::before {
    content: '·';
    margin-right: 4px;
  }
}

// 占位卡（未知内容类型）：虚线弱提示。
.session-chat__unsupported {
  align-self: center;
  padding: var(--sp-2) var(--sp-3);
  border: 1px dashed var(--border-strong);
  border-radius: var(--radius-md);
  background: var(--placeholder-bg);
  font-size: var(--fs-12);
  color: var(--ink-3);
}
</style>
