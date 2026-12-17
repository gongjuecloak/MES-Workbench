import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'

// 构建产物直接落到 web/assets —— Go 端 go:embed all:assets 原样嵌入，无需改动后端。
// Vite 默认产物结构：index.html + assets/index-[hash].js/css，与 Go 的
// "GET /{$} → index.html" 和 "GET /assets/ → FileServer" 完全吻合。
export default defineConfig({
  plugins: [vue()],
  base: '/',
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  build: {
    outDir: '../assets',
    emptyOutDir: true,
    assetsDir: 'assets',
    rollupOptions: {
      output: {
        entryFileNames: 'assets/app-[hash].js',
        chunkFileNames: 'assets/chunk-[hash].js',
        assetFileNames: 'assets/[name]-[hash][extname]',
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://127.0.0.1:8787',
      '/images': 'http://127.0.0.1:8787',
      '/html': 'http://127.0.0.1:8787',
      '/share': 'http://127.0.0.1:8787',
      '/qr': 'http://127.0.0.1:8787',
      '/print': 'http://127.0.0.1:8787',
      '/logs': 'http://127.0.0.1:8787',
    },
  },
})
