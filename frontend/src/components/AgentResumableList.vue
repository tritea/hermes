<script setup lang="ts">
// 可续开列表（remote-agent 票 05，spec 3.11 / ADR-0014）：代理对白名单
// 目录下本地 transcripts 的扫描结果。interactive=true 的条目是本地终端
// 交互会话——续开将 --fork-session 分叉出新会话 ID，行上带“将分叉”标记；
// 代理托管的会话原地续开，无标记。纯展示组件：数据与续开动作由调用方
// 提供（票 17 起是 /sessions 页的 L3 钻取层）。票 19 方案 C：行上两档
// 动作——主按钮=分叉（默认安全档），次级=“接管原对话”（确认弹窗由
// 调用方编排，组件只上抛事件）。
//
// 行可读性（票 16，spec 决策 24）：标题用首条消息摘要（人话），整段 UUID
// 不再上标题；副行是“短标识 · 相对时间”，归属目录只留末段（完整路径在
// title 提示）——取值复用 agentPanelModel/chatWorkspaceModel 纯函数，样式
// 与分组列表行同语言。票 17（spec 决策 26）起列表按钻取层级挂在 L3，行上
// 再标一次代理名（用户追问“这行到底是哪个代理的”）；摘要缺失/乱码时标题
// 兜底“未命名会话 · 短标识”（resumableTitle 内部判定）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ResumableSession } from '@/api/schema'
import { formatDate } from '@/utils/format'
import { groupLabel, relativeLabel } from '@/components/chatWorkspaceModel'
import { isForkResume, resumableShortKey, resumableTitle } from '@/components/agentPanelModel'

const props = defineProps<{
  items: ResumableSession[]
  // resuming 有一次续开进行中时锁住所有行按钮，避免重复下发。
  resuming: boolean
  // agentName 是行内标注的代理名（L3 按代理+根发起查询，天然归属）；
  // 空串（调用方没有代理上下文）不渲染徽标。
  agentName: string
}>()

const emit = defineEmits<{ resume: [item: ResumableSession]; takeover: [item: ResumableSession] }>()

const { t } = useI18n({ useScope: 'global' })

// RowView 行的展示视图：标题、短标识、相对时间与目录末段一次拼好，模板
// 只渲染。全部新对象：输入数组与对象不被改动（不可变约定）。
interface RowView {
  item: ResumableSession
  title: string
  shortKey: string
  time: string
  timeTitle: string
  fork: boolean
  folder: string
  folderTitle: string
}

// toRow 取值链（票 16）：时间用 created_at（代理扫描回报的 transcript 起
// 始时刻），缺键不渲染；目录只留末段，完整路径挂 title；标题经
// resumableTitle（票 17：缺失/乱码兜底“未命名会话 · 短标识”）。
function toRow(item: ResumableSession): RowView {
  const iso = item.created_at ?? ''
  return {
    item,
    title: resumableTitle(item, t),
    shortKey: resumableShortKey(item.session_id),
    time: iso === '' ? '' : relativeLabel(iso, new Date(), t),
    timeTitle: iso === '' ? '' : formatDate(iso),
    fork: isForkResume(item),
    folder: item.folder ?? '',
    folderTitle: item.folder ?? '',
  }
}

// rows 行视图随 props 重算（换代理/目录后 resumable 数组整表替换）：计算
// 属性而非一次性快照，列表才跟得上刷新。全部新对象，不改输入。
const rows = computed(() => props.items.map(toRow))
</script>

<template>
  <div class="agent-resumable" data-testid="agent-resumable">
    <h3 class="agent-resumable__title">{{ t('agentPanel.resumable') }}</h3>
    <p v-if="props.items.length === 0" class="agent-resumable__empty" data-testid="agent-resumable-empty">
      {{ t('agentPanel.resumableEmpty') }}
    </p>
    <div v-for="row in rows" :key="row.item.session_id" class="agent-resumable__row" data-testid="agent-resumable-item">
      <div class="agent-resumable__main">
        <div class="agent-resumable__head">
          <span class="agent-resumable__name" data-testid="agent-resume-title">{{ row.title }}</span>
          <!-- 行内代理名（票 17 用户追问）：弱化文本只标归属，不与标题抢
               视觉（与分组列表行的代理名同一语言）。 -->
          <span v-if="props.agentName !== ''" class="agent-resumable__agent" data-testid="agent-resume-agent">
            {{ props.agentName }}
          </span>
          <span v-if="row.fork" class="agent-resumable__fork" data-testid="agent-resume-fork">
            {{ t('agentPanel.forkMark') }}
          </span>
        </div>
        <!-- 副行（票 16）：短标识 · 相对时间，与分组列表行同语言；只缺
             时间只给短标识，分隔点不落单。悬停给完整时刻。 -->
        <p class="agent-resumable__stamp" data-testid="agent-resume-stamp" :title="row.timeTitle">
          <span class="agent-resumable__key tabular" data-testid="agent-resume-key">{{ row.shortKey }}</span>
          <span v-if="row.time !== ''" class="agent-resumable__dot">·</span>
          <span v-if="row.time !== ''" class="agent-resumable__time tabular" data-testid="agent-resume-time">{{ row.time }}</span>
        </p>
        <!-- 归属子目录（票 13，spec 决策 18）：子树扫描后每条有自己的归属
             目录（票 16 起只留末段，完整路径在 title 提示）；缺键（旧服务
             端）不渲染。 -->
        <p
          v-if="row.folder !== ''"
          class="agent-resumable__folder"
          data-testid="agent-resume-folder"
          :title="row.folderTitle"
        >{{ groupLabel(row.folder) }}</p>
      </div>
      <!-- 续开两档（票 19 方案 C，spec 决策 31）：主按钮=分叉档（默认安全），
           次级动作=接管原对话——确认弹窗在调用方（父层编排），这里只上抛。 -->
      <div class="agent-resumable__actions">
        <van-button
          size="small"
          plain
          type="primary"
          :disabled="props.resuming"
          data-testid="agent-resume"
          @click="emit('resume', row.item)"
        >{{ t('agentPanel.resume') }}</van-button>
        <van-button
          size="small"
          plain
          :disabled="props.resuming"
          data-testid="agent-takeover"
          @click="emit('takeover', row.item)"
        >{{ t('agentPanel.takeover') }}</van-button>
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.agent-resumable {
  &__title {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    margin: 0 0 var(--sp-1);
  }

  &__empty {
    font-size: var(--fs-12);
    color: var(--ink-4);
    margin: 0;
  }

  &__row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    padding: var(--sp-2) var(--sp-3);
    margin-bottom: var(--sp-2);
    box-shadow: var(--shadow-xs);
  }

  &__main {
    flex: 1;
    min-width: 0;
  }

  &__head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__name {
    flex: 1;
    min-width: 0;
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 行内代理名（票 17）：弱化文本，窄行截断不换行。
  &__agent {
    flex-shrink: 0;
    max-width: 40%;
    font-size: var(--fs-11);
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 分叉标记（ADR-0014）：交互会话续开会分叉出新会话，与“子代理”标记
  // 同族的警示色小徽标。
  &__fork {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--warning);
    background: var(--warning-tint);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  // 副行（票 16）：短标识（等宽淡色小徽标）与相对时间靠左成组，与分组
  // 列表行的“短标识 · 相对时间”同一语言。
  &__stamp {
    display: inline-flex;
    align-items: baseline;
    gap: 5px;
    min-width: 0;
    margin: 2px 0 0;
  }

  &__key {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-family: var(--font-mono);
    background: var(--surface-2);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  &__dot {
    flex-shrink: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }

  &__time {
    min-width: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 归属子目录（票 13）：比摘要更弱一档的路径行（票 16 起只留末段），
  // 窄行整行截断不换行。
  &__folder {
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-family: var(--font-mono);
    margin: 2px 0 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 续开两档的动作组（票 19 方案 C）：主次按钮竖排贴右，窄行不挤压标题。
  &__actions {
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: var(--sp-1);
  }
}
</style>
