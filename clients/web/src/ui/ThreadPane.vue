<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { LitecomClient } from '../core/client'
import { strings } from '../strings'
import Composer from './Composer.vue'
import MessageList from './MessageList.vue'
import { pendingViews } from './pending'
import { displayName, state } from './store'

const props = defineProps<{ client: LitecomClient; channelId: bigint; rootSeq: bigint; token: string }>()
const emit = defineEmits<{ close: [] }>()
const editing = ref<bigint | null>(null)

// Viewing the thread reads its replies.
watch(
  () => {
    void state.tick
    const msgs = props.client.threadMessages(props.channelId, props.rootSeq)
    return msgs.length ? msgs[msgs.length - 1].seq : 0n
  },
  (last) => {
    if (last && document.visibilityState === 'visible') void props.client.markThreadRead(props.channelId, props.rootSeq, last)
  },
  { immediate: true },
)
const following = computed(() => {
  void state.tick
  return props.client.isFollowing(props.channelId, props.rootSeq)
})

watch(
  () => [props.channelId, props.rootSeq] as const,
  ([ch, root], old) => {
    if (old) props.client.closeThread(old[0], old[1])
    void props.client.openThread(ch, root).catch(() => {})
  },
  { immediate: true },
)
onBeforeUnmount(() => props.client.closeThread(props.channelId, props.rootSeq))

const messages = computed(() => {
  void state.tick
  return props.client.threadMessages(props.channelId, props.rootSeq)
})
const typing = computed(() => {
  void state.tick
  return props.client.typingUsers(props.channelId, props.rootSeq).map((id) => displayName(props.client, id))
})
const channelName = computed(() => {
  void state.tick
  const name = props.client.channels.get(props.channelId)?.membership.channel?.name
  return name ? `#${name}` : ''
})
const pending = computed(() => {
  void state.tick
  return pendingViews(props.client.pending(props.channelId), props.client.user?.id ?? 0n, props.rootSeq)
})
</script>

<template>
  <aside class="pane thread">
    <header class="pane-header">
      <h1>{{ strings.thread }}</h1>
      <button class="link" @click="client.setThreadFollow(channelId, rootSeq, !following)">{{ following ? strings.unfollow : strings.follow }}</button>
      <button class="icon" :aria-label="strings.close" @click="emit('close')">✕</button>
    </header>
    <MessageList
      :client="client"
      :channel-id="channelId"
      :token="token"
      :messages="messages"
      :pending="pending"
      :has-older="false"
      :editing="editing"
      in-thread
      @edit="editing = $event"
    />
    <p class="typing muted small-print" aria-live="polite">{{ typing.length ? strings.typing(typing) : '' }}</p>
    <Composer :client="client" :channel-id="channelId" :token="token" :thread-root-seq="rootSeq" :channel-name="channelName" :placeholder="strings.replyPlaceholder" />
  </aside>
</template>
