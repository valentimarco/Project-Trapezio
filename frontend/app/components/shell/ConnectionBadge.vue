<script setup lang="ts">
import { computed } from 'vue'
import type { ConnectionState } from '~/stores/events'

/**
 * The SSE connection state as a badge ("Visual design": live → success,
 * everything else means the stream is waiting → warning).
 */
const props = defineProps<{
  state: ConnectionState
}>()

const color = computed(() => (props.state === 'live' ? 'success' as const : 'warning' as const))
const label = computed(() => (props.state === 'live' ? 'live' : props.state))
</script>

<template>
  <UBadge :color="color" variant="subtle">{{ label }}</UBadge>
</template>
