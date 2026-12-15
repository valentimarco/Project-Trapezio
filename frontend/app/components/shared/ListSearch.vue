<script setup lang="ts">
/**
 * The search box of every list page: one width, one icon, always the last
 * (right-most) control of the `ListToolbar`.
 */
defineProps<{
  placeholder?: string
}>()

const model = defineModel<string>({ default: '' })
</script>

<template>
  <UInput
    v-model="model"
    icon="i-lucide-search"
    :placeholder="placeholder ?? 'Search…'"
    class="w-60"
  />
</template>
