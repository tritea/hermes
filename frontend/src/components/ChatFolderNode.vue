<script setup lang="ts">
// 对话树的一个文件夹段（票 55，spec 决策 65；递归组件——模板里的
// <ChatFolderNode> 引用的是本组件自身，Vue SFC 按文件名自引用）。文件夹
// 行：旋转箭头 + 内联 SVG 文件夹图标 + 名称（最多两行，票 55 修订）+
// 右侧灰色会话数；展开后是引导线包住的下一层——先会话行、后子文件夹段
// （缩进 28→44→56 封顶，每层一条淡竖引导线，封顶后不再叠加）。纯展示：
// 数据由侧栏装配（TreeSection），动作只上抛。
import { useI18n } from 'vue-i18n'
import type { SidebarRowView, TreeSection } from '@/components/chatSidebarModel'
import ChatSidebarRow from '@/components/ChatSidebarRow.vue'

withDefaults(
  defineProps<{
    section: TreeSection
    // depth 本段所在层级（根段 0，展开一层 +1）：行与子目录据此标深度，
    // 缩进在深层收窄（票 55 修复：不让缩进把标题吃没）。
    depth?: number
    // currentId 当前打开的会话行 ID（已知行高亮），层层下传。
    currentId: string
    // stoppingIds 停止在途/已落定的行 ID 集合，层层下传。
    stoppingIds: ReadonlySet<string>
    // endingIds 结束在途的行 ID 集合（票 60），层层下传。
    endingIds: ReadonlySet<string>
  }>(),
  { depth: 0 },
)

const emit = defineEmits<{
  toggle: [path: string]
  open: [row: SidebarRowView, folderPath: string]
  stop: [row: SidebarRowView]
  end: [row: SidebarRowView]
  loadMore: [path: string]
}>()

const { t } = useI18n({ useScope: 'global' })

// 递归自引用：SFC 按文件名自引用即可（Vue 3.2+ 编译期解析）；显式命名
// 便于调试工具识别。
defineOptions({ name: 'ChatFolderNode' })
</script>

<template>
  <section
    class="chat-folder"
    :data-folder="section.node.path"
    :data-depth="depth"
    :data-expanded="section.expanded ? 'true' : 'false'"
    :data-expandable="section.expandable ? 'true' : 'false'"
    data-testid="chat-folder"
  >
    <!-- 票 52：范围外的目录没有展开箭头（点它也不会发请求），行直接展示
         已知会话。 -->
    <button
      type="button"
      class="chat-folder__head"
      :data-expandable="section.expandable ? 'true' : 'false'"
      :aria-expanded="section.expanded ? 'true' : 'false'"
      data-testid="chat-folder-head"
      @click="emit('toggle', section.node.path)"
    >
      <!-- 展开 90° 旋转的箭头（票 55；150ms 过渡，减少动态效果下退化）。 -->
      <svg
        v-if="section.expandable"
        class="chat-folder__chev"
        :class="{ 'chat-folder__chev--open': section.expanded }"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
        data-testid="chat-folder-arrow"
        aria-hidden="true"
      >
        <path d="M6 3.5 10.5 8 6 12.5" />
      </svg>
      <!-- 内联 SVG 文件夹图标（票 55：Vant 没有文件夹图标，也不引库）。 -->
      <svg
        class="chat-folder__icon"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.2"
        stroke-linejoin="round"
        aria-hidden="true"
      >
        <path d="M2 4.8c0-.7.6-1.3 1.3-1.3h2.9l1.5 1.6h5c.7 0 1.3.6 1.3 1.3v5.8c0 .7-.6 1.3-1.3 1.3H3.3c-.7 0-1.3-.6-1.3-1.3V4.8z" />
      </svg>
      <!-- 名称（票 55 修订）：最多两行、行尾可见（手机没有悬停提示，
           data-clamp 是两行截断的标记）；完整路径仍在 title 提示里。 -->
      <span
        class="chat-folder__label"
        :title="section.node.path"
        data-clamp="2"
        data-testid="chat-folder-label"
      >
        {{ section.node.label !== '' ? section.node.label : t('sessions.groupUnknown') }}
      </span>
      <!-- 会话数（评审）：首屏加载前列不出来就干脆不显示；加载后取服务端
           总数。本机页签与兜底目录给已知行数。 -->
      <span v-if="section.badge !== null" class="chat-folder__count tabular" data-testid="chat-folder-count">
        {{ section.badge }}
      </span>
    </button>

    <!-- 展开的下一层：一条淡竖引导线 + 缩进 16px/层（票 55）。 -->
    <div v-if="section.expanded" class="chat-folder__branch" data-testid="chat-folder-rows">
      <ChatSidebarRow
        v-for="row in section.rows"
        :key="row.key"
        :row="row"
        :depth="depth + 1"
        :current="row.kind === 'known' && row.id === currentId"
        :stopping="stoppingIds.has(row.id)"
        :ending="endingIds.has(row.id)"
        :endable="row.cancellable"
        @open="emit('open', row, section.node.path)"
        @stop="emit('stop', row)"
        @end="emit('end', row)"
      />
      <!-- 票 68 审查：扫描页是离线时的最后快照（stale=true）时给一句说明。 -->
      <p v-if="section.stale" class="chat-folder__note" data-testid="chat-folder-stale">
        {{ t('chatConversation.staleScanNote') }}
      </p>
      <p v-if="section.loading" class="chat-folder__note" data-testid="chat-folder-loading">
        {{ t('chatSidebar.loadingMore') }}
      </p>
      <p
        v-else-if="section.loaded && section.rows.length === 0 && !section.hasMore"
        class="chat-folder__note"
      >{{ t('chatSidebar.folderEmpty') }}</p>
      <!-- 递归的子文件夹段（先会话、后子文件夹；票 55）。 -->
      <ChatFolderNode
        v-for="child in section.children"
        :key="child.key"
        :section="child"
        :depth="depth + 1"
        :current-id="currentId"
        :stopping-ids="stoppingIds"
        :ending-ids="endingIds"
        @toggle="(path: string) => emit('toggle', path)"
        @open="(row: SidebarRowView, path: string) => emit('open', row, path)"
        @stop="(row: SidebarRowView) => emit('stop', row)"
        @end="(row: SidebarRowView) => emit('end', row)"
        @load-more="(path: string) => emit('loadMore', path)"
      />
      <!-- 底部“加载更多”（票 55）：显式一行，滚动到底也会自动续页。 -->
      <button
        v-if="section.hasMore && !section.loading"
        type="button"
        class="chat-folder__note chat-folder__more"
        data-testid="chat-folder-more"
        @click="emit('loadMore', section.node.path)"
      >{{ t('chatSidebar.loadMore') }}</button>
    </div>
  </section>
</template>

<style lang="scss" scoped>
// 文件夹段（票 55）：文件夹行是一行安静的平面行；展开层用 margin+padding
// 做出每层 16px 的缩进，::before 画一条淡竖引导线（颜色 --tree-guide）。
.chat-folder {
  display: flex;
  flex-direction: column;

  &__head {
    display: flex;
    // 票 55 修订：名称可换两行——箭头/图标/计数对齐第一行（顶对齐 + 少量
    // 上移补偿），行高只在名称真的换行时才长高（min-height 仍是触屏行高）。
    align-items: flex-start;
    gap: var(--sp-2);
    width: 100%;
    min-height: var(--row-touch);
    padding: 8px var(--sp-2);
    border: none;
    border-radius: var(--radius-sm);
    background: transparent;
    text-align: left;
    cursor: pointer;
    color: var(--ink-2);
    transition: background var(--dur) var(--ease);

    &:hover {
      background: var(--surface-2);
    }

    // 票 52：范围外的目录不是可展开节点（没有箭头、点击无动作）。
    &[data-expandable='false'] {
      cursor: default;
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
      outline-offset: -2px;
    }
  }

  // 展开时旋转 90°（票 55）；150ms 体系动效，减少动态效果下由全局退化。
  // 上移 2px：与首行（13px 字、1.4 行高 ≈ 18px）居中对齐。
  &__chev {
    flex: none;
    width: 14px;
    height: 14px;
    margin-top: 2px;
    color: var(--ink-3);
    transition: transform var(--dur) var(--ease);

    &--open {
      transform: rotate(90deg);
    }
  }

  &__icon {
    flex: none;
    width: 15px;
    height: 15px;
    margin-top: 2px;
    color: var(--ink-3);
  }

  // 名称最多两行（票 55 修订）：-webkit-line-clamp 截到两行、行尾自带省
  // 略号——长文件夹名的结尾保持可见（手机没有悬停提示）；不设 nowrap，
  // 行高只在真的换行时才长高。长单词（无空格的目录名）也允许断行。
  &__label {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-13);
    font-weight: 600;
    line-height: 1.4;
    color: var(--ink-2);
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    overflow: hidden;
    overflow-wrap: anywhere;
  }

  &__count {
    flex: none;
    margin-top: 2px;
    font-size: var(--fs-12);
    color: var(--ink-3);
    font-variant-numeric: tabular-nums;
  }

  // 展开的下一层：缩进 + 一条淡竖引导线贯穿本层（票 55）。嵌套时累积，
  // 但收窄并封顶（见文件尾：累计 28 → 44 → 56px），引导线逐层左移。
  &__branch {
    position: relative;
    margin-left: 12px;
    padding-left: 16px;
    margin-top: 2px;
    display: flex;
    flex-direction: column;

    &::before {
      content: '';
      position: absolute;
      left: 3px;
      top: 4px;
      bottom: 6px;
      width: 1px;
      border-radius: 1px;
      background: var(--tree-guide);
    }
  }

  &__note {
    margin: 0;
    padding: var(--sp-2) 0 6px;
    font-size: var(--fs-12);
    color: var(--ink-3);
    font-variant-numeric: tabular-nums;
  }

  // “加载更多”（票 55）：一行可点的安静文字（滚动到底也会自动续页）。
  &__more {
    border: none;
    background: transparent;
    text-align: center;
    cursor: pointer;
    transition: color var(--dur) var(--ease);

    &:hover {
      color: var(--ink-2);
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
      outline-offset: 2px;
      border-radius: var(--radius-sm);
    }
  }
}

// 缩进收窄并提前封顶（票 55 修订）：累计 28 → 44 → 56px，第三层起不再
// 累积。深层名称不再被缩进挤没（折叠链又把路径并成一行，行数也更少）；
// 引导线只跟着“真的在缩进”的层走：第四层起与第三层同缩进、不再叠加自己
// 的引导线（::before 关掉），同一缩进处始终只有一条淡竖线；行高
// （--row-touch）不变。
.chat-folder__branch .chat-folder__branch {
  margin-left: 4px;
  padding-left: 12px;
}

.chat-folder__branch .chat-folder__branch .chat-folder__branch {
  margin-left: 0;
  padding-left: 12px;
}

.chat-folder__branch .chat-folder__branch .chat-folder__branch .chat-folder__branch {
  margin-left: 0;
  padding-left: 0;

  &::before {
    display: none;
  }
}
</style>
