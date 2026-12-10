<script setup lang="ts">
import { computed, defineAsyncComponent, ref } from 'vue'
import { loadSession, saveSession, type Session } from './api'
import AuthView from './ui/AuthView.vue'
// The chat screen, with the rich editor, is a separate download so the sign-in screen stays small.
const ChatView = defineAsyncComponent(() => import('./ui/ChatView.vue'))
import './ui/style.css'

const session = ref<Session | null>(loadSession())
const path = ref(location.pathname)
const token = location.hash.slice(1)

const mode = computed(() => (path.value.startsWith('/setup') ? 'setup' : path.value.startsWith('/invite') ? 'invite' : 'login'))

function signedIn(s: Session) {
  saveSession(s)
  session.value = s
  path.value = '/'
}
</script>

<template>
  <ChatView v-if="session && mode === 'login'" :session="session" @signed-out="session = null" />
  <AuthView v-else :mode="mode" :token="token" @signed-in="signedIn" />
</template>
