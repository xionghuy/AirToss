import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  build: {
    target: ['es2020', 'safari14'],
    // Go can only embed files within its package directory.
    outDir: '../backend/dist',
    emptyOutDir: true,
  },
})
