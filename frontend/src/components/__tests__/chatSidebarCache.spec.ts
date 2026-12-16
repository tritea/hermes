// 侧栏小缓存的清空（remote-agent 票 45 评审）：手动刷新与登出都走同一个
// reset——两处缓存（文件夹索引、各目录分页）一起清，不给上一个账号的目录
// 留任何残留。
import { describe, expect, it } from 'vitest'
import { folderIndexCache, resetChatSidebarCache, resumablePageCache } from '@/components/chatSidebarCache'

describe('resetChatSidebarCache（票 45）', () => {
  it('清空文件夹索引与分页缓存', () => {
    folderIndexCache.set('ag-1', [{ folder: '/x/hermes', count: 2 }])
    resumablePageCache.set('ag-1|/x/hermes', { items: [], total: 2, offset: 0, limit: 50 })

    resetChatSidebarCache()

    expect(folderIndexCache.get('ag-1')).toBeUndefined()
    expect(resumablePageCache.get('ag-1|/x/hermes')).toBeUndefined()
    expect(folderIndexCache.size()).toBe(0)
    expect(resumablePageCache.size()).toBe(0)
  })
})