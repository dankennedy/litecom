<script setup lang="ts">
import { ref, watchEffect } from 'vue'
import { fileURL } from '../api'
import type { FileRef } from '../gen/litecom/v1/events_pb'
import { strings } from '../strings'
import Modal from './Modal.vue'

// One file in a message: an image preview that opens full size, or a download card.
const props = defineProps<{ file: FileRef; token: string }>()
const preview = ref<string>()
const full = ref<string>()
const open = ref(false)

watchEffect(() => {
  preview.value = undefined
  if (props.file.hasPreview) fileURL(props.token, props.file.id, true).then((u) => (preview.value = u)).catch(() => {})
})

async function show() {
  full.value = await fileURL(props.token, props.file.id, false)
  open.value = true
}

async function download() {
  const a = document.createElement('a')
  a.href = await fileURL(props.token, props.file.id, false)
  a.download = props.file.name
  a.click()
}
</script>

<template>
  <figure v-if="file.hasPreview" class="file image">
    <button class="plain" :title="file.name" @click="show">
      <img v-if="preview" :src="preview" :alt="file.name" :width="Math.min(360, file.width)" />
      <span v-else class="placeholder" :style="{ aspectRatio: `${file.width} / ${file.height}` }"></span>
    </button>
    <Modal v-if="open" :title="file.name" @close="open = false">
      <img :src="full" :alt="file.name" class="full" />
      <button @click="download">{{ strings.download }}</button>
    </Modal>
  </figure>
  <div v-else class="file card">
    <span class="icon-doc">📄</span>
    <span class="meta"><strong>{{ file.name }}</strong><span class="muted small">{{ strings.fileSize(Number(file.size)) }}</span></span>
    <button @click="download">{{ strings.download }}</button>
  </div>
</template>
