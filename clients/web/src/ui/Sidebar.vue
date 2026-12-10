<script setup lang="ts">
import { computed } from 'vue'
import type { LitecomClient } from '../core/client'
import { ChannelKind, NotifyLevel, Presence } from '../gen/litecom/v1/types_pb'
import { strings } from '../strings'
import Avatar from './Avatar.vue'
import { shortcode } from './markdown'
import { displayName, state } from './store'

const props = defineProps<{ client: LitecomClient; selected: bigint | null; token: string; isAdmin: boolean }>()
const emit = defineEmits<{ select: [id: bigint]; dialog: [name: 'channel' | 'direct' | 'profile' | 'invite' | 'integrations']; signOut: []; threads: [] }>()
const unreadThreads = computed(() => {
  void state.tick
  return props.client.unreadThreads()
})

function presenceOf(id: bigint): 'online' | 'away' | 'offline' {
  const p = props.client.presence.get(id)
  return p === Presence.ONLINE ? 'online' : p === Presence.AWAY ? 'away' : 'offline'
}

const rows = computed(() => {
  void state.tick
  const me = props.client.user?.id
  return [...props.client.channels.entries()].map(([id, ch]) => {
    const info = ch.membership.channel!
    const others = ch.membership.memberIds.filter((m) => m !== me)
    const direct = info.kind === ChannelKind.DIRECT
    return {
      id,
      direct,
      name: direct ? (others.length ? others.map((o) => displayName(props.client, o)).join(', ') : strings.you) : info.name,
      other: direct && others.length === 1 ? others[0] : undefined,
      unread: info.lastSeq > ch.membership.readSeq && ch.membership.notifyLevel !== NotifyLevel.NONE,
      mentions: Number(ch.membership.mentionCount),
      muted: ch.membership.notifyLevel === NotifyLevel.NONE,
      private: info.kind === ChannelKind.PRIVATE,
      status: direct && others.length === 1 ? shortcode(props.client.users.get(others[0])?.statusEmoji ?? '') : '',
      statusText: direct && others.length === 1 ? props.client.users.get(others[0])?.statusText : undefined,
    }
  })
})
const channels = computed(() => rows.value.filter((r) => !r.direct).sort((a, b) => a.name.localeCompare(b.name)))
const directs = computed(() => rows.value.filter((r) => r.direct).sort((a, b) => a.name.localeCompare(b.name)))
const me = computed(() => {
  void state.tick
  return props.client.user ? props.client.users.get(props.client.user.id) ?? props.client.user : undefined
})
</script>

<template>
  <nav class="sidebar">
    <header class="me">
      <button v-if="me" class="plain" @click="emit('dialog', 'profile')">
        <Avatar :token="token" :user-id="me.id" :version="me.avatarVersion" :name="me.displayName || me.username" :presence="presenceOf(me.id)" />
        <span>{{ me.displayName || me.username }}</span>
      </button>
    </header>

    <button class="row threads-row" :class="{ unread: unreadThreads }" @click="emit('threads')">
      <span class="prefix">💬</span><span class="name">{{ strings.threads }}</span>
      <span v-if="unreadThreads" class="count">{{ unreadThreads }}</span>
    </button>
    <section>
      <h2>
        {{ strings.channels }}
        <button class="icon" :title="strings.newChannel" @click="emit('dialog', 'channel')">＋</button>
      </h2>
      <ul>
        <li v-for="r in channels" :key="String(r.id)">
          <button class="row" :class="{ active: r.id === selected, unread: r.unread, muted: r.muted }" @click="emit('select', r.id)">
            <span class="prefix">{{ r.private ? '🔒' : '#' }}</span>
            <span class="name">{{ r.name }}</span>
            <span v-if="r.mentions" class="count" :title="strings.mentions(r.mentions)">{{ r.mentions }}</span>
          </button>
        </li>
      </ul>
    </section>

    <section>
      <h2>
        {{ strings.directMessages }}
        <button class="icon" :title="strings.newMessage" @click="emit('dialog', 'direct')">＋</button>
      </h2>
      <ul>
        <li v-for="r in directs" :key="String(r.id)">
          <button class="row" :class="{ active: r.id === selected, unread: r.unread, muted: r.muted }" @click="emit('select', r.id)">
            <span class="dot" :class="r.other ? presenceOf(r.other) : 'offline'"></span>
            <span class="name">{{ r.name }}</span>
            <span v-if="r.status" :title="r.statusText">{{ r.status }}</span>
            <span v-if="r.mentions" class="count">{{ r.mentions }}</span>
          </button>
        </li>
      </ul>
    </section>

    <footer>
      <button v-if="isAdmin" class="link" @click="emit('dialog', 'invite')">{{ strings.inviteSomeone }}</button>
      <button v-if="isAdmin" class="link" @click="emit('dialog', 'integrations')">{{ strings.integrations }}</button>
      <button class="link" @click="emit('signOut')">{{ strings.signOut }}</button>
    </footer>
  </nav>
</template>
