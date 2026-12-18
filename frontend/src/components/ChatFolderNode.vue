<script setup lang="ts">
// 对话树的一个文件夹段（票 55，spec 决策 65；递归组件——模板里的
// <ChatFolderNode> 引用的是本组件自身，Vue SFC 按文件名自引用）。文件夹
// 行：旋转箭头 + 内联 SVG 文件夹图标 + 名称 + 右侧灰色会话数；展开后是
// 引导线包住的下一层——先会话行、后子文件夹段（每层缩进 16px、一条淡竖
// 引导线）。纯展示：数据由侧栏装配（TreeSection），动作只上抛。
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
  }>(),
  { depth: 0 },
)

const emit = defineEmits<{
  toggle: [path: string]
  open: [row: SidebarRowView, folderPath: string]
  stop: [row: SidebarRowView]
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
      <span class="chat-folder__label" :title="section.node.path" data-testid="chat-folder-label">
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
        @open="emit('open', row, section.node.path)"
        @stop="emit('stop', row)"
      />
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
        @toggle="(path: string) => emit('toggle', path)"
        @open="(row: SidebarRowView, path: string) => emit('open', row, path)"
        @stop="(row: SidebarRowView) => emit('stop', row)"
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
    align-items: center;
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
  &__chev {
    flex: none;
    width: 14px;
    height: 14px;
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
    color: var(--ink-3);
  }

  &__label {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-2);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__count {
    flex: none;
    font-size: var(--fs-12);
    color: var(--ink-3);
    font-variant-numeric: tabular-nums;
  }

  // 展开的下一层：16px 缩进 + 淡竖引导线贯穿本层（票 55）。嵌套时自然
  // 累积（子段自己的 margin 再 +16px，引导线跟着左移）。
  &__branch {
    position: relative;
    margin-left: 16px;
    padding-left: 20px;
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

// 缩进封顶（票 55 修复）：每层 16px margin + 20px padding 会在三四层后
// 把标题挤到只剩两三个字。第二层收窄、第三层起不再累积——累计约 64px，
// 引导线仍逐层左移；行高（--row-touch）不变。
.chat-folder__branch .chat-folder__branch {
  margin-left: 8px;
  padding-left: 12px;
}

.chat-folder__branch .chat-folder__branch .chat-folder__branch {
  margin-left: 0;
  padding-left: 8px;
}

.chat-folder__branch .chat-folder__branch .chat-folder__branch .chat-folder__branch {
  margin-left: 0;
  padding-left: 0;
}
</style>
