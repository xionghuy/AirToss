<script setup lang="ts">
import { ref } from 'vue'
import { Download, Hand, LoaderCircle, X } from 'lucide-vue-next'

defineProps<{ name: string; src: string; downloadUrl: string }>()
defineEmits<{ close: [] }>()
const status = ref<'loading' | 'ready' | 'error'>('loading')
</script>

<template>
  <div class="veil photoViewer" role="dialog" aria-modal="true" aria-label="存到照片">
    <div class="between">
      <span class="clip">{{ name }}</span>
      <button aria-label="关闭预览" @click="$emit('close')"><X /></button>
    </div>
    <div class="stage" @click.self="$emit('close')">
      <LoaderCircle v-if="status === 'loading'" class="spin" aria-label="加载原图" />
      <p v-if="status === 'error'">无法预览原图，请下载到「文件」后打开。</p>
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
      <p v-if="status === 'ready'" class="row"><Hand :size="18" />长按图片，选择「存储到照片」</p>
      <a :href="downloadUrl" :download="name"><Download :size="15" />下载到「文件」</a>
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
.stage {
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
