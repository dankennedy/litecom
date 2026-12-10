<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { api, saveSession, type Session } from '../api'
import { LitecomClient } from '../core/client'
import { browserStorage } from '../core/storage'
import { UserRole } from '../gen/litecom/v1/types_pb'
import { strings } from '../strings'
import Dialogs from './Dialogs.vue'
import Integrations from './Integrations.vue'
import MessagePane from './MessagePane.vue'
import Sidebar from './Sidebar.vue'
import ListPane from './ListPane.vue'
import SearchPane from './SearchPane.vue'
import ThreadPane from './ThreadPane.vue'
import type { SearchHit } from '../gen/litecom/v1/frames_pb'
import { watchNotifications } from './notify'
import { bind, state } from './store'

const props = defineProps<{ session: Session }>()
const emit = defineEmits<{ signedOut: [] }>()

const wsURL = `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/v1/ws`
const client = new LitecomClient({ url: wsURL, token: props.session.token, storage: browserStorage() })
const unbind = bind(client)
client.start()

const LAST = 'litecom.lastChannel'
const selected = ref<bigint | null>(localStorage.getItem(LAST) ? BigInt(localStorage.getItem(LAST)!) : null)
const thread = ref<{ channelId: bigint; rootSeq: bigint } | null>(null)
// The right-hand panel shows at most one of: a thread, search results, pins or followed threads.
const list = ref<{ kind: 'pins'; channelId: bigint } | { kind: 'threads' } | null>(null)
const searchInput = ref('')
const searchQuery = ref<string | null>(null)
const focusSeq = ref<bigint | null>(null)
function runSearch() {
  const q = searchInput.value.trim()
  if (q) {
    thread.value = null
    list.value = null
    searchQuery.value = q
  }
}
function jump(channelId: bigint, seq: bigint) {
  selected.value = channelId
  focusSeq.value = seq
}
function openThread(channelId: bigint, rootSeq: bigint) {
  selected.value = channelId
  thread.value = { channelId, rootSeq }
}
function openHit(hit: SearchHit) {
  if (hit.threadRootSeq !== 0n) {
    selected.value = hit.channelId
    thread.value = { channelId: hit.channelId, rootSeq: hit.threadRootSeq }
    return
  }
  selected.value = hit.channelId
  focusSeq.value = hit.seq
}
const dialog = ref<'channel' | 'direct' | 'profile' | 'invite' | 'integrations' | null>(null)
const stopNotify = watchNotifications(client, (id) => id === selected.value)

const status = computed(() => {
  void state.tick
  return client.status
})
const isAdmin = computed(() => {
  void state.tick
  return client.user?.role === UserRole.ADMIN
})

// Fall back to the first channel when none is selected or the selected one is gone.
watch(
  () => [state.tick, selected.value],
  () => {
    if (client.status !== 'ready') return
    if (selected.value === null || !client.channels.has(selected.value)) {
      selected.value = client.channels.keys().next().value ?? null
    }
  },
)
watch(selected, (id) => {
  if (id !== null) localStorage.setItem(LAST, String(id))
  thread.value = null
})
watch(thread, (t) => {
  if (t) {
    searchQuery.value = null
    list.value = null
  }
})
watch(status, (s) => {
  if (s === 'signedOut') signOut(false)
})

function select(id: bigint) {
  selected.value = id
  dialog.value = null
}

async function signOut(callServer = true) {
  if (callServer) await api.logout(props.session.token)
  client.stop()
  saveSession(null)
  emit('signedOut')
}

onBeforeUnmount(() => {
  stopNotify()
  unbind()
  client.stop()
})
</script>

<template>
  <div class="chat" :class="{ 'with-thread': thread || searchQuery || list }">
    <Sidebar :client="client" :selected="selected" :token="session.token" :is-admin="isAdmin" @select="select" @dialog="dialog = $event" @sign-out="signOut()" @threads="(thread = null), (searchQuery = null), (list = { kind: 'threads' })" />
    <main>
      <div class="toolbar">
        <div id="channel-title" class="channel-title"></div>
        <form class="searchbar" role="search" @submit.prevent="runSearch">
          <input v-model="searchInput" type="search" :placeholder="strings.searchPlaceholder" :aria-label="strings.search" />
        </form>
        <div id="channel-tools" class="channel-tools"></div>
      </div>
      <p v-if="status === 'offline'" class="banner warn" role="status">{{ strings.offline }}</p>
      <p v-else-if="status === 'connecting' || status === 'syncing'" class="banner" role="status">{{ status === 'connecting' ? strings.connecting : strings.syncing }}</p>
      <MessagePane v-if="selected !== null" :key="String(selected)" :client="client" :channel-id="selected" :token="session.token" :focus-seq="focusSeq" @focused="focusSeq = null" @pins="(thread = null), (searchQuery = null), (list = { kind: 'pins', channelId: selected! })" @thread="thread = { channelId: selected!, rootSeq: $event }" />
      <section v-else class="pane empty"><p class="muted">{{ strings.noChannel }}</p></section>
    </main>
    <ListPane v-if="list && !thread && !searchQuery" :key="list.kind" :client="client" :kind="list.kind" :channel-id="list.kind === 'pins' ? list.channelId : undefined" @close="list = null" @jump="jump" @thread="openThread" />
    <SearchPane v-if="searchQuery && !thread" :client="client" :query="searchQuery" @close="searchQuery = null" @open="openHit" />
    <ThreadPane v-if="thread" :key="`${thread.channelId}/${thread.rootSeq}`" :client="client" :channel-id="thread.channelId" :root-seq="thread.rootSeq" :token="session.token" @close="thread = null" />
    <Integrations v-if="dialog === 'integrations'" :client="client" :token="session.token" @close="dialog = null" />
    <Dialogs v-else-if="dialog" :client="client" :which="dialog" :token="session.token" @close="dialog = null" @select="select" />
  </div>
</template>
