import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { VitePWA } from 'vite-plugin-pwa'

export default defineConfig({
  plugins: [
    vue(),
    // 浏览器推送（system-design 第 7 节）：injectManifest 自己写 Service
    // Worker（push / notificationclick 两个处理器在 src/sw.ts），插件只负责
    // 把预缓存清单注入进去并编译成 sw.js。
    VitePWA({
      strategies: 'injectManifest',
      srcDir: 'src',
      filename: 'sw.ts',
      registerType: 'autoUpdate',
      manifest: {
        name: 'Hermes',
        short_name: 'Hermes',
        description: 'Hermes 收件箱：处理待确认的事项、查看会话与提醒',
        start_url: '/',
        // 票 45：装到主屏幕后不带浏览器界面、按竖屏使用（聊天工具形态）。
        display: 'standalone',
        orientation: 'portrait',
        background_color: '#ffffff',
        theme_color: '#4f5be7',
      },
    }),
  ],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: { proxy: { '/api': { target: 'http://127.0.0.1:8080', changeOrigin: true } } }, // 开发时代理到 hermes serve
  build: { outDir: '../web/dist', emptyOutDir: true }, // outDir 在工程外，emptyOutDir 必须显式为 true
})
