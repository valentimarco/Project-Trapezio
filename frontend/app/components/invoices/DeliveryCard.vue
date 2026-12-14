<script setup lang="ts">
import type { Delivery } from '~/types'
import { formatDateTime } from '~/utils/format'
import { statusColor } from '~/utils/statusColor'

/**
 * Delivery card: the backend's delivery state (status badge, recipient,
 * courtesy copies, attempted/sent times and error). A response without a
 * delivery object degrades to dashes instead of crashing.
 */
const props = defineProps<{
  delivery?: Delivery | null
}>()

const DELIVERY_LABEL: Record<string, string> = {
  not_sent: 'not sent',
  queued: 'queued',
  sent: 'sent',
  failed: 'failed',
}

const statusLabel = computed(() => {
  const status = props.delivery?.status
  if (!status) return '—'
  return DELIVERY_LABEL[status] ?? status
})

const ccText = computed(() => {
  const cc = props.delivery?.cc ?? []
  return cc.length > 0 ? cc.join(', ') : '—'
})
</script>

<template>
  <UCard title="Delivery">
    <div class="flex flex-col gap-4">
      <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
        <dt class="text-muted">
          Status
        </dt>
        <dd>
          <UBadge
            v-if="delivery?.status"
            :color="statusColor('delivery', delivery.status)"
            variant="subtle"
            :label="statusLabel"
          />
          <span v-else>—</span>
        </dd>

        <dt class="text-muted">
          To
        </dt>
        <dd>
          {{ delivery?.to ?? '—' }}
        </dd>

        <dt class="text-muted">
          CC
        </dt>
        <dd>
          {{ ccText }}
        </dd>

        <dt class="text-muted">
          Attempted
        </dt>
        <dd>
          {{ formatDateTime(delivery?.attempted_at) }}
        </dd>

        <dt class="text-muted">
          Sent
        </dt>
        <dd>
          {{ formatDateTime(delivery?.sent_at) }}
        </dd>
      </dl>

      <UAlert
        v-if="delivery?.error"
        color="error"
        icon="i-lucide-circle-alert"
        :description="delivery.error"
      />
    </div>
  </UCard>
</template>
