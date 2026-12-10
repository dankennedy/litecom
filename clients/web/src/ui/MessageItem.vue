<script setup lang="ts">
import { computed, ref } from 'vue'
import type { LitecomClient } from '../core/client'
import type { MessageView } from '../core/fold'
import { UserRole } from '../gen/litecom/v1/types_pb'
import { strings } from '../strings'
import Avatar from './Avatar.vue'
import FileView from './FileView.vue'
import Markdown from './Markdown.vue'
import RichEditor from './editor/RichEditor.vue'
import { shortcode } from './markdown'
import { displayName } from './store'

const props = defineProps<{
  client: LitecomClient
  channelId: bigint
  msg: MessageView
  token: string
  grouped: boolean
  editing: boolean
  inThread?: boolean
  pending?: boolean
}>()
const emit = defineEmits<{ thread: [seq: bigint]; edit: [seq: bigint | null] }>()

const quick = ['👍', '❤️', '😂', '🎉', '👀', '🙏']
const me = computed(() => props.client.user)
const author = computed(() => props.client.users.get(props.msg.authorId))
const name = computed(() => props.msg.senderName || displayName(props.client, props.msg.authorId))
const mine = computed(() => props.msg.authorId === me.value?.id)
const isBot = computed(() => author.value?.role === UserRole.BOT)
const time = computed(() => new Date(props.msg.createdAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }))
const fullTime = computed(() => new Date(props.msg.createdAt).toLocaleString())
const showPicker = ref(false)

function saveEdit(markdown: string) {
  if (markdown && markdown !== props.msg.text) props.client.edit(props.channelId, props.msg.seq, markdown)
  emit('edit', null)
}

function toggle(emoji: string) {
  const users = props.msg.reactions.get(emoji) ?? []
  const has = !!me.value && users.includes(me.value.id)
  props.client.react(props.channelId, props.msg.seq, emoji, !has)
  showPicker.value = false
}

function remove() {
  if (confirm(strings.confirmDelete)) props.client.remove(props.channelId, props.msg.seq)
}

const canDelete = computed(() => mine.value || me.value?.role === UserRole.ADMIN)
const reactions = computed(() =>
  [...props.msg.reactions].map(([emoji, users]) => ({
    emoji,
    glyph: shortcode(emoji),
    count: users.length,
    mine: !!me.value && users.includes(me.value.id),
    who: users.map((u) => displayName(props.client, u)).join(', '),
  })),
)
</script>

<template>
  <div v-if="msg.kind !== 'message'" class="system">
    <template v-if="msg.kind === 'joined'">{{ strings.joined(displayName(client, msg.subjectId!)) }}</template>
    <template v-else-if="msg.kind === 'left'">{{ strings.left(displayName(client, msg.subjectId!)) }}</template>
    <template v-else>
      {{ name }}
      <template v-if="msg.newName">{{ strings.renamed(msg.newName) }}</template>
      <template v-if="msg.newTopic">{{ strings.topicSet(msg.newTopic) }}</template>
    </template>
  </div>
  <article v-else :id="pending ? undefined : `msg-${channelId}-${msg.seq}`" class="message" :class="{ grouped, pending, deleted: msg.deleted }">
    <div class="gutter">
      <Avatar v-if="!grouped && author" :token="token" :user-id="msg.authorId" :version="author.avatarVersion" :name="name" />
      <time v-else :datetime="new Date(msg.createdAt).toISOString()" :title="fullTime">{{ time }}</time>
    </div>
    <div class="body">
      <header v-if="!grouped">
        <strong class="author">{{ name }}</strong>
        <span v-if="author?.statusEmoji" class="status" :title="author.statusText">{{ shortcode(author.statusEmoji) }}</span>
        <span v-if="isBot" class="badge">bot</span>
        <span v-if="msg.pinned" class="badge pin">📌 {{ strings.pinned }}</span>
        <time :title="fullTime">{{ time }}</time>
      </header>
      <p v-if="msg.deleted" class="muted">{{ strings.deleted }}</p>
      <p v-else-if="msg.expired" class="muted">{{ strings.expired }}</p>
      <div v-else-if="editing" class="edit">
        <RichEditor :client="client" :placeholder="strings.editPlaceholder" :initial="msg.text" mode="edit" @submit="saveEdit" @cancel="emit('edit', null)" />
      </div>
      <template v-else>
        <div :class="{ action: msg.action }">
          <span v-if="msg.action" class="author">{{ name }}&nbsp;</span>
          <Markdown :text="msg.text" :me="me?.username" />
          <span v-if="msg.edited" class="muted small">{{ strings.edited }}</span>
          <span v-if="pending" class="muted small">{{ strings.sending }}</span>
        </div>
        <div v-if="msg.files.length" class="files">
          <FileView v-for="f in msg.files" :key="f.id" :file="f" :token="token" />
        </div>
        <div v-for="(a, i) in msg.attachments" :key="i" class="attachment" :style="{ borderColor: a.color || undefined }">
          <a v-if="a.title && a.titleUrl" :href="a.titleUrl" target="_blank" rel="noopener noreferrer nofollow"><strong>{{ a.title }}</strong></a>
          <strong v-else-if="a.title">{{ a.title }}</strong>
          <Markdown v-if="a.text" :text="a.text" />
          <img v-if="a.imageUrl" :src="a.imageUrl" :alt="a.title" loading="lazy" referrerpolicy="no-referrer" />
        </div>
        <div v-if="reactions.length" class="reactions">
          <button v-for="r in reactions" :key="r.emoji" :class="{ mine: r.mine }" :title="r.who" @click="toggle(r.emoji)">
            {{ r.glyph }} {{ r.count }}
          </button>
        </div>
        <button v-if="!inThread && msg.threadRootSeq !== 0n" class="link replies" @click="emit('thread', msg.threadRootSeq)">{{ strings.repliedInThread }}</button>
        <button v-if="!inThread && msg.replyCount > 0" class="link replies" @click="emit('thread', msg.seq)">
          {{ strings.replies(msg.replyCount) }}
        </button>
      </template>
    </div>
    <div v-if="!msg.deleted && !msg.expired && !pending && !editing" class="actions">
      <button class="icon" :title="strings.react" @click="showPicker = !showPicker">☺</button>
      <button v-if="!inThread && msg.threadRootSeq === 0n" class="icon" :title="strings.reply" @click="emit('thread', msg.seq)">💬</button>
      <button class="icon" :title="msg.pinned ? strings.unpin : strings.pin" @click="client.pin(channelId, msg.seq, !msg.pinned)">📌</button>
      <button v-if="mine" class="icon" :title="strings.edit" @click="emit('edit', msg.seq)">✎</button>
      <button v-if="canDelete" class="icon" :title="strings.delete" @click="remove">🗑</button>
      <div v-if="showPicker" class="picker">
        <button v-for="e in quick" :key="e" class="icon" @click="toggle(e)">{{ e }}</button>
      </div>
    </div>
  </article>
</template>
