<script setup lang="ts">
import { tagDownload } from './api'
import { ref } from 'vue'
import { Download, Hand, LoaderCircle, X } from 'lucide-vue-next'

defineProps<{ name: string; src: string; downloadUrl: string; ios: boolean; index: number; count: number }>()
const emit = defineEmits<{ close: []; step: [delta: number] }>()
let start: Touch | undefined
function touchStart(e: TouchEvent) {
  start = e.touches.length === 1 && (window.visualViewport?.scale ?? 1) <= 1 ? e.touches[0] : undefined
}
function touchEnd(e: TouchEvent) {
  const first = start
  start = undefined
  const last = e.changedTouches[0]
  if (!first || !last || last.identifier !== first.identifier || e.touches.length) return
  const dx = last.clientX - first.clientX, dy = last.clientY - first.clientY
  if (Math.abs(dx) < 45 || Math.abs(dx) < Math.abs(dy) * 1.5) return
  if (e.cancelable) e.preventDefault()
  emit('step', dx < 0 ? 1 : -1)
}
const status = ref<'loading' | 'ready' | 'error'>('loading')
</script>

<template>
  <div class="veil photoViewer" role="dialog" aria-modal="true" :aria-label="ios ? '存到照片' : '图片预览'">
    <div class="between">
      <span class="clip">{{ name }}</span>
      <span v-if="count > 1" class="position" aria-live="polite">{{ index + 1 }} / {{ count }}</span>
      <button aria-label="关闭预览" @click="$emit('close')"><X /></button>
    </div>
    <div class="stage" @touchstart.passive="touchStart" @touchend="touchEnd" @touchcancel="start = undefined" @click.self="$emit('close')">
      <LoaderCircle v-if="status === 'loading'" class="spin" aria-label="加载原图" />
      <p v-if="status === 'error'">无法预览原图，请下载后打开。</p>
      <img
        v-else
        :src="src"
        :alt="name"
        :class="{ loading: status === 'loading' }"
        @load="status = 'ready'"
        @error="status = 'error'"
      />
    </div>
    <div class="actions">
      <p v-if="ios && status === 'ready'" class="row"><Hand :size="18" />长按图片，选择「存储到照片」</p>
      <a :href="downloadUrl" :download="name" @click="tagDownload"><Download :size="15" />{{ ios ? '下载到「文件」' : '下载原图' }}</a>
    </div>
  </div>
</template>

<style scoped>
.photoViewer {
  background: #000;
  color: white;
  grid-template-rows: auto minmax(0, 1fr) auto;
  grid-template-columns: minmax(0, 1fr);
  padding: max(10px, env(safe-area-inset-top)) 0 max(12px, env(safe-area-inset-bottom));
}
.between {
  width: 100%;
  padding: 0 14px 10px 20px;
}
button {
  flex: none;
  width: 42px;
  height: 42px;
  border-radius: 50%;
  background: #ffffff1a;
}
.position {
  margin-left: auto;
  padding: 0 14px;
  color: #ccc;
  white-space: nowrap;
  font-size: 14px;
}
.stage {
  touch-action: pan-y pinch-zoom;
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  text-align: center;
}
.stage img {
  max-height: 100%;
  -webkit-touch-callout: default;
  -webkit-user-drag: auto;
}
.loading {
  position: absolute;
  visibility: hidden;
}
.actions {
  padding-top: 18px;
  text-align: center;
}
.actions p {
  justify-content: center;
  gap: 6px;
}
.actions a {
  min-height: 44px;
  color: #a6c9ff;
  font-size: 14px;
  gap: 5px;
}
</style>
