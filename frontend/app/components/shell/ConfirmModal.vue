<script setup lang="ts">
import type { InUseDetail } from '~/types'
import { inUseText } from '~/utils/inUse'

/**
 * The confirmation behind every destructive action ("Visual design": a
 * `UModal` built with `useOverlay`, stating what will happen). Esc, a
 * click outside and the header's X dismiss it (Nuxt UI's default), and
 * `useConfirm` normalises every dismissal to `false`. When the action is
 * refused with a `409 in_use`, `inUse` lists what still references the
 * record (empty when the backend sent no details, as it does today): there
 * is nothing left to confirm, so only "Close" stays.
 */
defineProps<{
  title: string
  description: string
  confirmLabel: string
  danger?: boolean
  inUse?: InUseDetail[]
}>()

const emit = defineEmits<{ close: [confirmed: boolean] }>()
</script>

<template>
  <UModal
    :title="title"
    :description="description"
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <UAlert v-if="inUse?.length" color="error" title="Still in use">
        <template #description>
          {{ inUseText(inUse) }}
        </template>
      </UAlert>
    </template>

    <template #footer>
      <UButton
        v-if="inUse !== undefined"
        label="Close"
        color="neutral"
        variant="outline"
        @click="emit('close', false)"
      />
      <template v-else>
        <UButton
          label="Cancel"
          color="neutral"
          variant="outline"
          @click="emit('close', false)"
        />
        <UButton
          :label="confirmLabel"
          :color="danger ? 'error' : 'primary'"
          @click="emit('close', true)"
        />
      </template>
    </template>
  </UModal>
</template>
