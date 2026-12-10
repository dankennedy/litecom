<script setup lang="ts">
import { ref } from 'vue'
import { ServerError, type LitecomClient } from '../core/client'
import { strings } from '../strings'
import RichEditor from './editor/RichEditor.vue'

const props = defineProps<{ client: LitecomClient; channelId: bigint; threadRootSeq?: bigint; placeholder: string; channelName?: string }>()
const emit = defineEmits<{ editLast: [] }>()

const error = ref('')
const alsoInChannel = ref(false)
const editor = ref<InstanceType<typeof RichEditor>>()

// Slash commands are sent as the plain text typed; everything else as Markdown.
async function submit(markdown: string, plain: string) {
  error.value = ''
  if (/^\/[a-z0-9_-]+(\s|$)/i.test(plain)) {
    try {
      await props.client.runCommand(props.channelId, plain, props.threadRootSeq ?? 0n)
    } catch (e) {
      error.value = strings.commandFailed(e instanceof ServerError ? e.message : String(e))
    }
    return
  }
  props.client.post(props.channelId, markdown, props.threadRootSeq ?? 0n, alsoInChannel.value)
  alsoInChannel.value = false
}

defineExpose({ focus: () => editor.value?.focus() })
</script>

<template>
  <div class="composer">
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <RichEditor ref="editor" :client="client" :placeholder="placeholder" @submit="submit" @edit-last="emit('editLast')" @typing="client.typing(channelId, threadRootSeq ?? 0n)" />
    <label v-if="threadRootSeq" class="check small-print"><input v-model="alsoInChannel" type="checkbox" /> {{ strings.alsoSendTo(channelName || strings.channel) }}</label>
  </div>
</template>
