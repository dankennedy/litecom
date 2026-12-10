<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api, ApiError, passkeys, passkeysSupported, type PasskeyInfo } from '../api'
import { ServerError, type LitecomClient } from '../core/client'
import { ChannelKind, Presence, UserRole, type Channel } from '../gen/litecom/v1/types_pb'
import { strings } from '../strings'
import Avatar from './Avatar.vue'
import Modal from './Modal.vue'
import { state } from './store'

const props = defineProps<{ client: LitecomClient; which: 'channel' | 'direct' | 'profile' | 'invite'; token: string }>()
const emit = defineEmits<{ close: []; select: [id: bigint] }>()
const error = ref('')
const busy = ref(false)

function fail(e: unknown) {
  error.value = e instanceof ServerError || e instanceof ApiError ? e.message : String(e)
}

// New or browse channels
const name = ref('')
const topic = ref('')
const isPrivate = ref(false)
const directory = ref<Channel[]>([])
onMounted(async () => {
  if (props.which === 'channel') {
    const f = await props.client.request({ case: 'listChannels', value: {} }).catch(() => undefined)
    if (f?.kind.case === 'channelList') directory.value = f.kind.value.channels.filter((c) => !props.client.channels.has(c.id))
  }
})
async function createChannel() {
  busy.value = true
  try {
    const f = await props.client.request({ case: 'createChannel', value: { kind: isPrivate.value ? ChannelKind.PRIVATE : ChannelKind.PUBLIC, name: name.value.trim().toLowerCase(), topic: topic.value.trim() } })
    if (f.kind.case === 'membership') emit('select', f.kind.value.channel!.id)
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}
async function join(id: bigint) {
  try {
    await props.client.request({ case: 'joinChannel', value: { channelId: id } })
    emit('select', id)
  } catch (e) {
    fail(e)
  }
}

// New direct message
const query = ref('')
const picked = ref<bigint[]>([])
const people = computed(() => {
  void state.tick
  const q = query.value.toLowerCase()
  return [...props.client.users.values()].filter((u) => u.id !== props.client.user?.id && u.role !== UserRole.BOT && (u.username.includes(q) || u.displayName.toLowerCase().includes(q)))
})
async function openDirect() {
  try {
    const f = await props.client.request({ case: 'openDirect', value: { userIds: picked.value } })
    if (f.kind.case === 'membership') emit('select', f.kind.value.channel!.id)
  } catch (e) {
    fail(e)
  }
}

// Profile
const me = computed(() => {
  void state.tick
  return props.client.user ? props.client.users.get(props.client.user.id) : undefined
})
const display = ref(props.client.user?.displayName ?? '')
const away = computed(() => {
  void state.tick
  return props.client.user && props.client.presence.get(props.client.user.id) === Presence.AWAY
})
async function saveProfile() {
  try {
    await props.client.request({ case: 'updateProfile', value: { displayName: display.value } })
    emit('close')
  } catch (e) {
    fail(e)
  }
}
async function upload(e: Event) {
  const file = (e.target as HTMLInputElement).files?.[0]
  if (!file) return
  try {
    await api.uploadAvatar(props.token, file)
  } catch (err) {
    fail(err)
  }
}
async function resetAvatar() {
  await fetch('/v1/users/me/avatar', { method: 'DELETE', headers: { Authorization: `Bearer ${props.token}` } })
}
function toggleAway() {
  void props.client.request({ case: 'setPresence', value: { presence: away.value ? Presence.ONLINE : Presence.AWAY } }).catch(fail)
}
const canNotify = ref(typeof Notification !== 'undefined' && Notification.permission === 'default')
async function enableNotifications() {
  await Notification.requestPermission()
  canNotify.value = false
}

// Passkeys
const keys = ref<PasskeyInfo[]>([])
const keyName = ref('')
const keyMessage = ref('')
const canPasskey = passkeysSupported()
async function loadKeys() {
  if (props.which === 'profile' && canPasskey) keys.value = await passkeys.list(props.token)
}
onMounted(loadKeys)
async function addKey() {
  error.value = ''
  keyMessage.value = ''
  try {
    await passkeys.register(props.token, keyName.value)
    keyName.value = ''
    keyMessage.value = strings.passkeyAdded
    await loadKeys()
  } catch (e) {
    if ((e as Error).name !== 'NotAllowedError') fail(e)
  }
}
async function removeKey(id: string) {
  await passkeys.remove(props.token, id)
  await loadKeys()
}

// Invite
const email = ref('')
const invite = ref<{ inviteUrl: string; emailed?: boolean }>()
const copied = ref(false)
async function createInvite() {
  try {
    invite.value = await api.createInvite(props.token, email.value)
  } catch (e) {
    fail(e)
  }
}
async function copy() {
  await navigator.clipboard.writeText(invite.value!.inviteUrl)
  copied.value = true
}
</script>

<template>
  <Modal v-if="which === 'channel'" :title="strings.newChannel" @close="emit('close')">
    <form @submit.prevent="createChannel">
      <label>{{ strings.channelName }}<input v-model="name" required pattern="[a-z0-9][a-z0-9_-]{0,39}" :title="strings.channelNameHint" autofocus /></label>
      <label>{{ strings.topic }}<input v-model="topic" maxlength="250" /></label>
      <label class="check"><input v-model="isPrivate" type="checkbox" /> {{ strings.privateChannel }}</label>
      <button type="submit" :disabled="busy">{{ strings.create }}</button>
    </form>
    <h3>{{ strings.browseChannels }}</h3>
    <p v-if="!directory.length" class="muted">{{ strings.noPublicChannels }}</p>
    <ul class="choices">
      <li v-for="c in directory" :key="String(c.id)">
        <span>#{{ c.name }} <span class="muted">{{ c.topic }}</span></span>
        <button @click="join(c.id)">{{ strings.join }}</button>
      </li>
    </ul>
    <p v-if="error" class="error">{{ error }}</p>
  </Modal>

  <Modal v-else-if="which === 'direct'" :title="strings.newMessage" @close="emit('close')">
    <input v-model="query" :placeholder="strings.people" autofocus />
    <ul class="choices">
      <li v-for="u in people" :key="String(u.id)">
        <label class="check">
          <input v-model="picked" type="checkbox" :value="u.id" />
          <Avatar :token="token" :user-id="u.id" :version="u.avatarVersion" :name="u.displayName || u.username" :size="24" />
          {{ u.displayName || u.username }} <span class="muted">@{{ u.username }}</span>
        </label>
      </li>
    </ul>
    <button :disabled="!picked.length" @click="openDirect">{{ strings.open }}</button>
    <p v-if="error" class="error">{{ error }}</p>
  </Modal>

  <Modal v-else-if="which === 'profile'" :title="strings.profile" @close="emit('close')">
    <form @submit.prevent="saveProfile">
      <div v-if="me" class="avatar-edit">
        <Avatar :token="token" :user-id="me.id" :version="me.avatarVersion" :name="me.displayName || me.username" :size="96" />
        <label class="button">{{ strings.uploadAvatar }}<input type="file" accept="image/png,image/jpeg,image/gif,image/webp" hidden @change="upload" /></label>
        <button type="button" class="link" @click="resetAvatar">{{ strings.removeAvatar }}</button>
      </div>
      <label>{{ strings.displayName }}<input v-model="display" required maxlength="64" /></label>
      <button type="submit">{{ strings.save }}</button>
    </form>
    <button class="link" @click="toggleAway">{{ away ? strings.setOnline : strings.setAway }}</button>
    <button v-if="canNotify" class="link" @click="enableNotifications">{{ strings.enableNotifications }}</button>
    <template v-if="canPasskey">
      <h3>{{ strings.passkeys }}</h3>
      <p class="muted">{{ strings.passkeysIntro }}</p>
      <ul class="choices">
        <li v-for="k in keys" :key="k.id">
          <span>{{ k.name || strings.passkeys }} <span v-if="k.lastUsedUnixMs" class="muted">{{ strings.lastUsed(new Date(k.lastUsedUnixMs).toLocaleDateString()) }}</span></span>
          <button @click="removeKey(k.id)">{{ strings.remove }}</button>
        </li>
        <li v-if="!keys.length" class="muted">{{ strings.noPasskeys }}</li>
      </ul>
      <form @submit.prevent="addKey">
        <input v-model="keyName" :placeholder="strings.passkeyName" maxlength="64" />
        <button type="submit">{{ strings.addPasskey }}</button>
      </form>
      <p v-if="keyMessage" class="muted">{{ keyMessage }}</p>
    </template>
    <p v-if="error" class="error">{{ error }}</p>
  </Modal>

  <Modal v-else :title="strings.inviteSomeone" @close="emit('close')">
    <form v-if="!invite" @submit.prevent="createInvite">
      <label>{{ strings.email }}<input v-model="email" type="email" required autofocus /></label>
      <button type="submit">{{ strings.createInvite }}</button>
    </form>
    <template v-else>
      <p>{{ strings.inviteCreated(!!invite.emailed) }}</p>
      <input :value="invite.inviteUrl" readonly @focus="($event.target as HTMLInputElement).select()" />
      <button @click="copy">{{ copied ? strings.copied : strings.copy }}</button>
    </template>
    <p v-if="error" class="error">{{ error }}</p>
  </Modal>
</template>
