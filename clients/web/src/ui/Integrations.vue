<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ApiError, integrations, type Integration } from '../api'
import type { LitecomClient } from '../core/client'
import { ChannelKind } from '../gen/litecom/v1/types_pb'
import { strings } from '../strings'
import Modal from './Modal.vue'
import { state } from './store'

const props = defineProps<{ client: LitecomClient; token: string }>()
const emit = defineEmits<{ close: [] }>()
type Kind = 'incoming' | 'outgoing' | 'commands' | 'bots'

const lists = ref<Record<Kind, Integration[]>>({ incoming: [], outgoing: [], commands: [], bots: [] })
const secret = ref('')
const error = ref('')

const channels = computed(() => {
  void state.tick
  return [...props.client.channels.values()]
    .map((c) => c.membership.channel!)
    .filter((c) => c.kind !== ChannelKind.DIRECT)
    .sort((a, b) => a.name.localeCompare(b.name))
})
const channelName = (id?: string) => (id && id !== '0' ? `#${channels.value.find((c) => String(c.id) === id)?.name ?? id}` : strings.allPublic)

async function load() {
  for (const k of ['incoming', 'outgoing', 'commands', 'bots'] as Kind[]) lists.value[k] = await integrations.list(props.token, k)
}
onMounted(load)

const incoming = ref({ name: '', channelId: '' })
const outgoing = ref({ name: '', channelId: '0', url: '', triggers: '' })
const command = ref({ name: '', url: '', description: '' })
const botName = ref('')
async function botToken(id: string, revoke: boolean) {
  secret.value = await integrations.botToken(props.token, id, revoke)
}

async function create(kind: Kind, body: unknown, reveal: (r: Record<string, string>) => string) {
  error.value = ''
  try {
    secret.value = reveal(await integrations.create<Record<string, string>>(props.token, kind, body))
    await load()
  } catch (e) {
    error.value = e instanceof ApiError ? e.message : String(e)
  }
}

async function remove(kind: Exclude<Kind, 'bots'>, id: string) {
  await integrations.remove(props.token, kind, id)
  await load()
}
</script>

<template>
  <Modal :title="strings.integrations" @close="emit('close')">
    <p v-if="secret" class="ephemeral">{{ strings.showOnce }}<br /><input :value="secret" readonly @focus="($event.target as HTMLInputElement).select()" /></p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>

    <h3>{{ strings.incomingWebhooks }}</h3>
    <p class="muted">{{ strings.incomingIntro }}</p>
    <ul class="choices">
      <li v-for="h in lists.incoming" :key="h.id">
        <span>{{ h.name }} <span class="muted">{{ channelName(h.channelId) }}</span></span>
        <button @click="remove('incoming', h.id)">{{ strings.remove }}</button>
      </li>
    </ul>
    <form @submit.prevent="create('incoming', { name: incoming.name, channelId: incoming.channelId }, (r) => r.url)">
      <label>{{ strings.channelName }}<input v-model="incoming.name" required maxlength="64" /></label>
      <label>{{ strings.channel }}
        <select v-model="incoming.channelId" required>
          <option v-for="c in channels" :key="String(c.id)" :value="String(c.id)">#{{ c.name }}</option>
        </select>
      </label>
      <button type="submit">{{ strings.create }}</button>
    </form>

    <h3>{{ strings.outgoingWebhooks }}</h3>
    <p class="muted">{{ strings.outgoingIntro }}</p>
    <ul class="choices">
      <li v-for="h in lists.outgoing" :key="h.id">
        <span>{{ h.name }} <span class="muted">{{ channelName(h.channelId) }} {{ h.triggerWords?.join(', ') }}</span></span>
        <button @click="remove('outgoing', h.id)">{{ strings.remove }}</button>
      </li>
    </ul>
    <form
      @submit.prevent="
        create('outgoing', { name: outgoing.name, channelId: outgoing.channelId, url: outgoing.url, triggerWords: outgoing.triggers.split(',').map((w) => w.trim()).filter(Boolean) }, (r) => r.signingSecret)
      "
    >
      <label>{{ strings.channelName }}<input v-model="outgoing.name" required maxlength="64" /></label>
      <label>{{ strings.channel }}
        <select v-model="outgoing.channelId">
          <option value="0">{{ strings.allPublic }}</option>
          <option v-for="c in channels" :key="String(c.id)" :value="String(c.id)">#{{ c.name }}</option>
        </select>
      </label>
      <label>{{ strings.receiverUrl }}<input v-model="outgoing.url" type="url" required /></label>
      <label>{{ strings.triggerWords }}<input v-model="outgoing.triggers" /></label>
      <button type="submit">{{ strings.create }}</button>
    </form>

    <h3>{{ strings.extensionCommands }}</h3>
    <p class="muted">{{ strings.commandsIntro }}</p>
    <ul class="choices">
      <li v-for="c in lists.commands" :key="c.id">
        <span>/{{ c.name }} <span class="muted">{{ c.description }}</span></span>
        <button @click="remove('commands', c.id)">{{ strings.remove }}</button>
      </li>
    </ul>
    <form @submit.prevent="create('commands', { ...command }, (r) => r.signingSecret)">
      <label>{{ strings.commandName }}<input v-model="command.name" required pattern="/?[a-z0-9][a-z0-9_-]{0,31}" /></label>
      <label>{{ strings.receiverUrl }}<input v-model="command.url" type="url" required /></label>
      <label>{{ strings.description }}<input v-model="command.description" /></label>
      <button type="submit">{{ strings.create }}</button>
    </form>

    <h3>{{ strings.bots }}</h3>
    <p class="muted">{{ strings.botsIntro }}</p>
    <ul class="choices">
      <li v-for="b in lists.bots" :key="b.id">
        <span>{{ b.name }}</span>
        <span>
          <button @click="botToken(b.id, false)">{{ strings.newToken }}</button>
          <button @click="botToken(b.id, true)">{{ strings.revoke }}</button>
        </span>
      </li>
    </ul>
    <form @submit.prevent="create('bots', { name: botName }, (r) => r.token)">
      <label>{{ strings.channelName }}<input v-model="botName" required maxlength="64" /></label>
      <button type="submit">{{ strings.create }}</button>
    </form>
  </Modal>
</template>
