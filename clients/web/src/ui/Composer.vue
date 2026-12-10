<script setup lang="ts">
import { computed, ref } from 'vue'
import { ApiError, uploadFile, type UploadedFile } from '../api'
import { ServerError, type LitecomClient } from '../core/client'
import { strings } from '../strings'
import RichEditor from './editor/RichEditor.vue'

const props = defineProps<{ client: LitecomClient; channelId: bigint; threadRootSeq?: bigint; placeholder: string; channelName?: string; token: string }>()
const emit = defineEmits<{ editLast: [] }>()

const error = ref('')
const alsoInChannel = ref(false)
const editor = ref<InstanceType<typeof RichEditor>>()

interface Upload {
  key: number
  name: string
  progress: number
  file?: UploadedFile
  error?: string
}
const uploads = ref<Upload[]>([])
let nextKey = 0
const uploading = computed(() => uploads.value.some((u) => !u.file && !u.error))
const ready = computed(() => uploads.value.filter((u) => u.file))

function addFiles(files: File[]) {
  for (const f of files) {
    const up: Upload = { key: nextKey++, name: f.name, progress: 0 }
    uploads.value.push(up)
    const item = uploads.value[uploads.value.length - 1]
    uploadFile(props.token, f, (p) => (item.progress = p))
      .then((file) => (item.file = file))
      .catch((e) => (item.error = e instanceof ApiError ? e.message : String(e)))
  }
}

function removeUpload(key: number) {
  uploads.value = uploads.value.filter((u) => u.key !== key)
}

const dragging = ref(false)
function drop(e: DragEvent) {
  dragging.value = false
  if (e.dataTransfer?.files.length) addFiles([...e.dataTransfer.files])
}

// Slash commands are sent as the plain text typed; everything else as Markdown, with any
// finished uploads attached.
async function submit(markdown: string, plain: string) {
  error.value = ''
  if (/^\/[a-z0-9_-]+(\s|$)/i.test(plain) && uploads.value.length === 0) {
    try {
      await props.client.runCommand(props.channelId, plain, props.threadRootSeq ?? 0n)
    } catch (e) {
      error.value = strings.commandFailed(e instanceof ServerError ? e.message : String(e))
    }
    return
  }
  if (uploading.value) {
    error.value = strings.waitForUploads
    return
  }
  props.client.post(props.channelId, markdown, props.threadRootSeq ?? 0n, alsoInChannel.value, ready.value.map((u) => u.file!.id))
  alsoInChannel.value = false
  uploads.value = []
}

defineExpose({ focus: () => editor.value?.focus() })
</script>

<template>
  <div class="composer" :class="{ dragging }" @dragover.prevent="dragging = true" @dragleave="dragging = false" @drop.prevent="drop">
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <ul v-if="uploads.length" class="uploads">
      <li v-for="u in uploads" :key="u.key" :class="{ failed: u.error }">
        <span class="name">{{ u.name }}</span>
        <span class="muted small">{{ u.error ?? (u.file ? strings.fileSize(Number(u.file.size)) : strings.uploading(Math.round(u.progress * 100))) }}</span>
        <button type="button" class="icon" :aria-label="strings.remove" @click="removeUpload(u.key)">✕</button>
      </li>
    </ul>
    <p v-if="dragging" class="drop-hint">{{ strings.dropFiles }}</p>
    <RichEditor
      ref="editor"
      :client="client"
      :placeholder="placeholder"
      :allow-empty="ready.length > 0"
      @submit="submit"
      @edit-last="emit('editLast')"
      @typing="client.typing(channelId, threadRootSeq ?? 0n)"
      @files="addFiles"
    />
    <label v-if="threadRootSeq" class="check small-print"><input v-model="alsoInChannel" type="checkbox" /> {{ strings.alsoSendTo(channelName || strings.channel) }}</label>
  </div>
</template>
