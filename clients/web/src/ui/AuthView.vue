<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api, ApiError, passkeys, passkeysSupported, type Session } from '../api'
import { strings } from '../strings'

// One screen for the three ways in: sign in, first-admin setup (/setup#token) and joining from
// an invite (/invite#token). Tokens travel in the URL fragment, which browsers never send to
// the server, so they stay out of logs.
const props = defineProps<{ mode: 'login' | 'setup' | 'invite'; token: string }>()
const emit = defineEmits<{ signedIn: [session: Session] }>()

const username = ref('')
const displayName = ref('')
const password = ref('')
const error = ref('')
const busy = ref(false)
const invitedEmail = ref('')
const blocked = ref('')

onMounted(async () => {
  if (props.mode !== 'login' && !props.token) blocked.value = strings.missingToken
  if (props.mode === 'invite' && props.token) {
    try {
      invitedEmail.value = (await api.lookupInvite(props.token)).email
    } catch {
      blocked.value = strings.inviteInvalid
    }
  }
})

const canPasskey = props.mode === 'login' && passkeysSupported()

async function passkey() {
  busy.value = true
  error.value = ''
  try {
    emit('signedIn', await passkeys.signIn())
  } catch (e) {
    error.value = e instanceof ApiError ? e.message : (e as Error).name === 'NotAllowedError' ? '' : String(e)
  } finally {
    busy.value = false
  }
}

async function submit() {
  busy.value = true
  error.value = ''
  try {
    const session =
      props.mode === 'setup'
        ? await api.setup(props.token, username.value, displayName.value, password.value)
        : props.mode === 'invite'
          ? await api.register(props.token, username.value, displayName.value, password.value)
          : await api.login(username.value, password.value)
    history.replaceState(null, '', '/')
    emit('signedIn', session)
  } catch (e) {
    error.value = e instanceof ApiError ? e.message : strings.serverUnreachable
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <main class="auth">
    <form class="card" @submit.prevent="submit">
      <h1>{{ mode === 'setup' ? strings.setupTitle : mode === 'invite' ? strings.inviteTitle : strings.appName }}</h1>
      <p v-if="blocked" class="error" role="alert">{{ blocked }}</p>
      <template v-else>
        <p v-if="mode === 'setup'" class="muted">{{ strings.setupIntro }}</p>
        <p v-if="mode === 'invite' && invitedEmail" class="muted">{{ strings.inviteFor(invitedEmail) }}</p>
        <label>{{ strings.username }}<input v-model="username" autocomplete="username" required autofocus /></label>
        <label v-if="mode !== 'login'">{{ strings.displayName }}<input v-model="displayName" :placeholder="strings.displayNameHint" maxlength="64" /></label>
        <label>{{ strings.password }}<input v-model="password" type="password" :autocomplete="mode === 'login' ? 'current-password' : 'new-password'" minlength="8" required :placeholder="mode === 'login' ? '' : strings.passwordHint" /></label>
        <p v-if="error" class="error" role="alert">{{ error }}</p>
        <button type="submit" :disabled="busy">{{ busy ? strings.signingIn : mode === 'login' ? strings.signIn : strings.createAccount }}</button>
        <template v-if="canPasskey">
          <p class="muted center">{{ strings.or }}</p>
          <button type="button" :disabled="busy" @click="passkey">{{ strings.signInWithPasskey }}</button>
        </template>
      </template>
    </form>
  </main>
</template>
