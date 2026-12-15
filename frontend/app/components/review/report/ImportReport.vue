<script setup lang="ts">
import { h, resolveComponent } from 'vue'
import type { TableColumn } from '@nuxt/ui'
import type { ImportJob } from '~/types'
import { plural } from '~/utils/format'
import { entityLinks, hasReport, importReport, reasonCode, reportTotals } from '~/utils/report'

/**
 * The done report (wireframe *Import · done report*, design "Imports →
 * Done"): the outcome alert, the backend's counts, the records that were
 * not imported, the entities the commit created, and the two failure
 * tables — shown only when the report carries them.
 *
 * A failed import has already shown the page's stopped-step alert with
 * the backend's error, so the report adds no second one: for `failed` only
 * the counts and tables appear (or the empty state when nothing was
 * recorded). The new-clients prompt is the page's, above this component.
 */

const props = defineProps<{
  job: ImportJob
}>()

const UBadge = resolveComponent('UBadge')

const report = computed(() => importReport(props.job))
const recorded = computed(() => hasReport(report.value))
const totals = computed(() => reportTotals(report.value))

const TOP_ICONS: Record<string, string> = {
  completed: 'i-lucide-circle-check',
  cancelled: 'i-lucide-ban',
}

const topAlert = computed(() => {
  switch (props.job.status) {
    case 'completed': {
      const written = report.value.counts?.committed_records ?? props.job.committed_records
      return {
        color: 'success' as const,
        icon: TOP_ICONS.completed,
        title: 'Import completed',
        description: `${plural(written, 'record')} written`,
      }
    }
    case 'cancelled': {
      const parts: string[] = []
      const kept = report.value.counts?.committed_records
      const dropped = report.value.counts?.dropped_records
      if (kept !== undefined) parts.push(`${plural(kept, 'record')} kept`)
      if (dropped !== undefined) parts.push(`${plural(dropped, 'record')} dropped`)
      return {
        color: 'neutral' as const,
        icon: TOP_ICONS.cancelled,
        title: 'Import cancelled',
        description: parts.length ? parts.join(', ') : 'The import was cancelled.',
      }
    }
    default:
      return null
  }
})

const COUNT_ICONS: Record<string, string> = {
  committed: 'i-lucide-database',
  blocked: 'i-lucide-circle-slash',
  dropped: 'i-lucide-trash-2',
  'needs review': 'i-lucide-eye',
  error: 'i-lucide-circle-alert',
  skipped: 'i-lucide-skip-forward',
}

interface NotImportedRow {
  seq: number
  kind: string
  code: string
  text: string
}

const notImported = computed<NotImportedRow[]>(() =>
  (report.value.not_imported ?? []).map((item) => {
    const { code, text } = reasonCode(item.reason ?? '')
    return { seq: item.seq ?? 0, kind: item.kind ?? '—', code, text }
  }),
)

const notImportedColumns: TableColumn<NotImportedRow>[] = [
  { accessorKey: 'seq', header: 'Seq' },
  { accessorKey: 'kind', header: 'Kind' },
  {
    id: 'code',
    header: 'Reason',
    cell: ({ row }) => row.original.code
      ? h(UBadge, { color: 'warning', variant: 'subtle', label: row.original.code })
      : '—',
  },
  { accessorKey: 'text', header: 'Details' },
]

const ENTITY_KINDS = [
  { kind: 'clients', singular: 'client', plural: 'clients', title: 'Client', moreTo: '/clients' },
  { kind: 'candidates', singular: 'candidate', plural: 'candidates', title: 'Candidate', moreTo: '/candidates' },
  { kind: 'account_managers', singular: 'account manager', plural: 'account managers', title: 'Account manager', moreTo: undefined },
] as const

interface EntityLine {
  kind: string
  count: number
  singular: string
  plural: string
  links: { id: string; label: string; to: string }[]
  hidden: number
  moreTo: string | undefined
}

/** The first 20 links per kind; the rest is an "and N more" link to the list. */
const LINK_LIMIT = 20

const entityLines = computed<EntityLine[]>(() =>
  ENTITY_KINDS.flatMap((def) => {
    const ids = report.value.created_entities?.[def.kind] ?? []
    if (ids.length === 0) return []
    const links = ids.slice(0, LINK_LIMIT).flatMap((id) => {
      const to = entityLinks(def.kind, id)
      return to ? [{ id, to, label: `${def.title} ${id.slice(0, 8)}` }] : []
    })
    return [{
      kind: def.kind,
      count: ids.length,
      singular: def.singular,
      plural: def.plural,
      links,
      hidden: links.length ? ids.length - links.length : 0,
      moreTo: def.moreTo,
    }]
  }),
)

const invoicedUnknown = computed(() => report.value.invoiced_amount_unknown ?? [])

interface FailedRow {
  entity: string
  error: string
  matchId: string
}

const createdFailed = computed<FailedRow[]>(() =>
  (report.value.created_failed ?? []).map(item => ({
    entity: item.entity ?? '—',
    error: item.error ?? '—',
    matchId: item.match_id ?? '—',
  })),
)

const failedColumns: TableColumn<FailedRow>[] = [
  { accessorKey: 'entity', header: 'Entity' },
  { accessorKey: 'error', header: 'Error' },
  {
    id: 'matchId',
    header: 'Match',
    cell: ({ row }) => row.original.matchId === '—' ? '—' : row.original.matchId.slice(0, 8),
  },
]
</script>

<template>
  <div class="space-y-4">
    <UAlert
      v-if="topAlert"
      :color="topAlert.color"
      :icon="topAlert.icon"
      :title="topAlert.title"
      :description="topAlert.description"
    />

    <template v-if="recorded">
      <UPageGrid v-if="totals.length" class="sm:grid-cols-2 lg:grid-cols-3">
        <UPageCard
          v-for="card in totals"
          :key="card.label"
          :title="String(card.value)"
          :description="card.label"
          :icon="COUNT_ICONS[card.label] ?? 'i-lucide-hash'"
          variant="soft"
          highlight
          :highlight-color="card.tone"
        />
      </UPageGrid>

      <UCard v-if="notImported.length" title="Not imported">
        <UTable :data="notImported" :columns="notImportedColumns" />
      </UCard>

      <UCard v-if="entityLines.length" title="Created entities">
        <div class="space-y-3">
          <div v-for="line in entityLines" :key="line.kind" class="space-y-1">
            <p class="text-sm font-medium">
              {{ plural(line.count, line.singular, line.plural) }}
            </p>
            <div v-if="line.links.length" class="flex flex-wrap gap-x-4 gap-y-1">
              <ULink
                v-for="link in line.links"
                :key="link.id"
                :to="link.to"
                class="text-sm"
              >
                {{ link.label }}
              </ULink>
              <ULink v-if="line.hidden > 0 && line.moreTo" :to="line.moreTo" class="text-sm">
                and {{ line.hidden }} more
              </ULink>
            </div>
          </div>
        </div>
      </UCard>

      <UCard
        v-if="invoicedUnknown.length"
        title="Fees recorded as already invoiced with unknown amount"
      >
        <div class="flex flex-wrap gap-2">
          <UBadge
            v-for="seq in invoicedUnknown"
            :key="seq"
            color="neutral"
            variant="subtle"
            :label="`#${seq}`"
          />
        </div>
      </UCard>

      <UCard v-if="createdFailed.length" title="Entities that failed to create">
        <UAlert
          color="warning"
          icon="i-lucide-triangle-alert"
          title="The import still completed"
          description="These entities could not be created; everything else in the import was written."
          class="mb-4"
        />
        <UTable :data="createdFailed" :columns="failedColumns" />
      </UCard>
    </template>

    <UEmpty
      v-else
      icon="i-lucide-file-question"
      title="No report was recorded for this import"
    />
  </div>
</template>
