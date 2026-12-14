<script setup lang="ts">
import type { ConflictSummary } from '~/utils/conflicts'

/**
 * The commit confirmation (wireframe *Review 3*: `UModal` with the
 * summary). It repeats the backend's numbers and, when records are
 * blocked, says how many will be skipped and why. Confirming resolves
 * `close(true)`; every dismissal is `false`.
 */

const props = defineProps<{
  summary: ConflictSummary
}>()

const emit = defineEmits<{ close: [confirmed: boolean] }>()

const blockedTotal = computed(() =>
  props.summary.blocked.reduce((total, reason) => total + reason.count, 0),
)

const rows = computed(() => [
  { label: 'To create', value: props.summary.to_create },
  { label: 'To update', value: props.summary.to_update },
  { label: 'Not imported', value: props.summary.not_imported },
  { label: 'Already invoiced', value: props.summary.already_invoiced },
  { label: 'Blocked', value: blockedTotal.value },
])
</script>

<template>
  <UModal
    title="Commit this import"
    description="This writes the new and updated records."
    :ui="{ footer: 'justify-end' }"
  >
    <template #body>
      <div class="space-y-4">
        <dl class="grid grid-cols-2 gap-x-4 gap-y-2 text-sm">
          <template v-for="row in rows" :key="row.label">
            <dt class="text-muted">
              {{ row.label }}
            </dt>
            <dd class="text-end font-medium">
              {{ row.value }}
            </dd>
          </template>
        </dl>

        <UAlert
          v-if="blockedTotal > 0"
          color="warning"
          icon="i-lucide-circle-slash"
          :title="`${blockedTotal} ${blockedTotal === 1 ? 'record is' : 'records are'} blocked and will be skipped`"
        >
          <template #description>
            <ul class="list-disc space-y-1 pl-4">
              <li v-for="reason in summary.blocked" :key="reason.reason">
                {{ reason.reason }}: {{ reason.count }}
              </li>
            </ul>
          </template>
        </UAlert>
      </div>
    </template>

    <template #footer>
      <UButton
        label="Cancel"
        color="neutral"
        variant="outline"
        @click="emit('close', false)"
      />
      <UButton
        label="Commit"
        @click="emit('close', true)"
      />
    </template>
  </UModal>
</template>
