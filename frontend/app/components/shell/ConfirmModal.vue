<script setup lang="ts">
import type { InUseDetail } from '~/types'

/**
 * The confirmation behind every destructive action ("Visual design": a
 * `UModal` built with `useOverlay`, stating what will happen). Esc, a
 * click outside and the header's X dismiss it (Nuxt UI's default), and
 * `useConfirm` normalises every dismissal to `false`. When the action is
 * refused with a `409 in_use`, `inUse` lists what still references the
 * record: there is nothing left to confirm, so only "Close" stays.
 * Task 14 renders the list through `inUseText`; until then each entry
 * shows as `${count} ${resource}`.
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
          <ul class="list-disc ps-5">
            <li v-for="(detail, index) in inUse" :key="index">
              {{ detail.count }} {{ detail.resource }}
            </li>
          </ul>
        </template>
      </UAlert>
    </template>

    <template #footer>
      <UButton
        v-if="inUse?.length"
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
