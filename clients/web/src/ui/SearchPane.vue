<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ServerError, type LitecomClient } from '../core/client'
import type { SearchHit } from '../gen/litecom/v1/frames_pb'
import { strings } from '../strings'
import { displayName, state } from './store'

const props = defineProps<{ client: LitecomClient; query: string }>()
const emit = defineEmits<{ close: []; open: [hit: SearchHit] }>()

const hits = ref<SearchHit[]>([])
const error = ref('')
const done = ref(false)

watch(
  () => props.query,
  async (q) => {
    done.value = false
    error.value = ''
    try {
      hits.value = await props.client.search(q)
    } catch (e) {
      hits.value = []
      error.value = e instanceof ServerError ? e.message : String(e)
    }
    done.value = true
  },
  { immediate: true },
)

// The server marks matches with U+0001 and U+0002.
function parts(snippet: string) {
  return snippet.split(/(\u0001[^\u0002]*\u0002)/).map((p) => (p.startsWith('\u0001') ? { mark: true, text: p.slice(1, -1) } : { mark: false, text: p }))
}

const rows = computed(() => {
  void state.tick
  return hits.value.map((h) => ({
    h,
    where: `#${props.client.channels.get(h.channelId)?.membership.channel?.name || '…'}`,
    who: displayName(props.client, h.authorId),
    when: new Date(Number(h.createdUnixMs)).toLocaleString(),
  }))
})
</script>

<template>
  <aside class="pane thread search">
    <header class="pane-header">
      <h1>{{ strings.search }}</h1>
      <button class="icon" :aria-label="strings.close" @click="emit('close')">✕</button>
    </header>
    <div class="list">
      <p v-if="error" class="error center">{{ error }}</p>
      <p v-else-if="done" class="muted center">{{ hits.length ? strings.searchResults(hits.length) : strings.noResults }}</p>
      <button v-for="r in rows" :key="`${r.h.channelId}/${r.h.seq}`" class="hit" @click="emit('open', r.h)">
        <span class="muted small">{{ r.where }}<template v-if="r.h.threadRootSeq"> · {{ strings.inThread }}</template> · {{ r.who }} · {{ r.when }}</span>
        <span class="snippet">
          <template v-for="(p, i) in parts(r.h.snippet)" :key="i"><mark v-if="p.mark">{{ p.text }}</mark><template v-else>{{ p.text }}</template></template>
        </span>
      </button>
    </div>
  </aside>
</template>
