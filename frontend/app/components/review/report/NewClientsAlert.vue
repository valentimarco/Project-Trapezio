<script setup lang="ts">
import { useQuery } from '@pinia/colada'
import type { Client } from '~/types'
import { needsRules, newClientsNeedingRules } from '~/utils/report'
import { qk } from '~/utils/queryKeys'

/**
 * The one-time "new clients need billing rules" prompt (design, "New
 * clients: one-time rules setup").
 *
 * The ids come from the import's `clients_created` notification (or its
 * report). Each created client is loaded through the billing client, so
 * the mock's `rules_configured` decoration decides whether it still needs
 * the setup: a client whose rules are saved disappears from the alert when
 * the saved-rules mutation invalidates `qk.clients.*`. A client that cannot
 * be loaded is not listed — its name is unknown, so there is nothing to
 * offer.
 */

const props = defineProps<{
  clientIds: string[]
}>()

/** How many created clients one alert loads and the page ever shows. */
const MAX_FETCH = 50
const MAX_BUTTONS = 5

const { billing, unwrap } = useApi()

const ids = computed(() => [...new Set(props.clientIds)].slice(0, MAX_FETCH))

const { data: clients, isPending } = useQuery<Client[]>({
  // A prefix of `qk.clients.all`: the events plugin invalidates it on
  // `clients_created`, and a rules save invalidates the clients queries.
  key: () => [...qk.clients.all, 'created', ...ids.value],
  enabled: () => ids.value.length > 0,
  query: async () => {
    const results = await Promise.allSettled(
      ids.value.map(id => unwrap(billing.GET('/clients/{id}', { params: { path: { id } } }))),
    )
    return results.flatMap(result => (result.status === 'fulfilled' ? [result.value] : []))
  },
})

const needing = computed(() => newClientsNeedingRules(ids.value, (clients.value ?? []).filter(needsRules)))
/** Created ids beyond MAX_FETCH: they were not loaded, but they are new too. */
const unfetched = computed(() => Math.max(0, props.clientIds.length - ids.value.length))
const total = computed(() => needing.value.length + unfetched.value)
const shown = computed(() => needing.value.slice(0, MAX_BUTTONS))
const hidden = computed(() => Math.max(0, total.value - shown.value.length))

const title = computed(() =>
  total.value === 1 ? '1 new client needs billing rules' : `${total.value} new clients need billing rules`,
)
</script>

<template>
  <UAlert
    v-if="!isPending && total > 0"
    color="info"
    icon="i-lucide-user-plus"
    :title="title"
    description="Their invoices stay blocked until the rules are saved. An empty set of rules is valid."
  >
    <template #actions>
      <UButton
        v-for="client in shown"
        :key="client.id"
        :to="`/clients/${client.id}?tab=rules`"
        color="neutral"
        variant="outline"
        size="xs"
        :label="client.name"
      />
      <UButton
        v-if="hidden > 0"
        to="/clients?rules_missing=true"
        color="neutral"
        variant="ghost"
        size="xs"
        :label="`and ${hidden} more`"
      />
    </template>
  </UAlert>
</template>
