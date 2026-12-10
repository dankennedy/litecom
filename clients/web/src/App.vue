<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { strings } from './strings'

const version = ref<string | null>(null)
const unreachable = ref(false)

onMounted(async () => {
  try {
    const res = await fetch('/version')
    version.value = ((await res.json()) as { version: string }).version
  } catch {
    unreachable.value = true
  }
})
</script>

<template>
  <main class="app">
    <h1>{{ strings.appName }}</h1>
    <p v-if="version">{{ strings.serverVersion(version) }}</p>
    <p v-else-if="unreachable" role="alert">{{ strings.serverUnreachable }}</p>
  </main>
</template>

<style>
:root {
  font-family: system-ui, sans-serif;
  color-scheme: light dark;
}
.app {
  padding: 2rem;
}
</style>
