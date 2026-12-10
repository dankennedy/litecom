<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { strings } from '../strings'

defineProps<{ title: string }>()
const emit = defineEmits<{ close: [] }>()
const dialog = ref<HTMLDialogElement>()
onMounted(() => dialog.value?.showModal?.())
</script>

<template>
  <dialog ref="dialog" class="modal" @close="emit('close')" @cancel.prevent="emit('close')">
    <header>
      <h2>{{ title }}</h2>
      <button class="icon" :aria-label="strings.close" @click="emit('close')">✕</button>
    </header>
    <slot />
  </dialog>
</template>
