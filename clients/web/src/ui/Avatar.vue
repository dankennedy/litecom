<script setup lang="ts">
import { ref, watchEffect } from 'vue'
import { avatarURL } from '../api'

const props = withDefaults(defineProps<{ token: string; userId: bigint; version: bigint; name: string; size?: number; presence?: 'online' | 'away' | 'offline' }>(), { size: 32 })
const src = ref<string>()
watchEffect(() => {
  src.value = undefined
  avatarURL(props.token, props.userId, props.version, props.size > 64 ? 256 : 64)
    .then((u) => (src.value = u))
    .catch(() => {})
})
</script>

<template>
  <span class="avatar" :style="{ width: `${size}px`, height: `${size}px` }">
    <img v-if="src" :src="src" :alt="name" />
    <span v-else class="initial">{{ name.slice(0, 1).toUpperCase() }}</span>
    <span v-if="presence" class="dot" :class="presence" :title="presence"></span>
  </span>
</template>
