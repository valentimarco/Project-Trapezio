<script setup lang="ts">
import { useQuery } from '@pinia/colada'
import type { ConflictWithOwner, Row } from '~/types'
import { useActionError } from '~/composables/useActionError'
import { useRowLookup } from '~/composables/useRowLookup'
import { ApiError } from '~/utils/apiError'
import { conflictLabel, displayValue } from '~/utils/conflicts'

/**
 * One `db_vs_file` conflict (wireframe *Review 3*: owner label, database and
 * file values side by side, Take file / Keep database).
 *
 * `decision` is the server's or the just-sent one; `null` shows Take file
 * (the server's pre-selection) but nothing is sent until the user clicks.
 * A record-owned conflict without the billing `owner` expands to load the
 * row's client and candidate names (`useRowLookup`), and says so when the
 * row was skipped.
 */

const props = defineProps<{
  importId: string
  conflict: ConflictWithOwner
  decision: 'take_file' | 'keep_db' | null
  matchName: (id: string) => string | undefined
  sheetName: (index: number) => string | undefined
  pending?: boolean
  error?: { message?: string; list: string[]; fields: Record<string, string> }
}>()

const emit = defineEmits<{
  decide: [decision: 'take_file' | 'keep_db']
}>()

const lookup = useRowLookup(props.importId)
const onActionError = useActionError(() => props.importId)
const { api, unwrap } = useApi()

const decisions = [
  { label: 'Take file', value: 'take_file' },
  { label: 'Keep database', value: 'keep_db' },
]

const selected = computed(() => props.decision ?? 'take_file')

/**
 * A db_vs_file `account_manager` value is asymmetric: the database side is
 * the existing manager's id (`GET /account-managers/{id}`), the file side is
 * an import match id. Only rows that actually render one ask; the query
 * cache dedupes them and an error silently falls back to the id.
 */
const dbAccountManagerId = computed(() =>
  props.conflict.field === 'account_manager' && props.conflict.kind === 'db_vs_file'
    ? props.conflict.db_value
    : null,
)

const { data: dbAccountManagerName } = useQuery<string, ApiError>({
  key: () => ['entities', 'account_manager', dbAccountManagerId.value],
  query: async () => {
    const manager = await unwrap(api.GET('/account-managers/{id}', {
      params: { path: { id: dbAccountManagerId.value! } },
    }))
    return manager.name
  },
  enabled: () => dbAccountManagerId.value !== null,
  staleTime: 60 * 60 * 1000,
})

const dbValue = computed(() => displayValue(props.conflict.field, props.conflict.db_value, props.matchName,
  dbAccountManagerId.value !== null
    ? { side: 'db', entityName: () => dbAccountManagerName.value ?? undefined }
    : undefined,
))

const fileValue = computed(() => displayValue(props.conflict.field, props.conflict.file_value, props.matchName,
  dbAccountManagerId.value !== null ? { side: 'file' } : undefined,
))

const namesOpen = ref(false)
const row = ref<Row | null | undefined>(undefined)
const loading = ref(false)
const failed = ref(false)

const canShowNames = computed(() => !props.conflict.owner && props.conflict.record_seq !== null)

const label = computed(() => conflictLabel(props.conflict, {
  matchName: props.matchName,
  sheetName: props.sheetName,
  row: row.value ?? undefined,
}))

watch(namesOpen, async (open) => {
  if (!open || row.value !== undefined || loading.value) return
  loading.value = true
  failed.value = false
  try {
    row.value = await lookup.find(props.conflict.source_rows[0] ?? 0, props.conflict.source_rows[1] ?? 0)
  } catch (e) {
    failed.value = true
    onActionError(e)
  } finally {
    loading.value = false
  }
})

function pick(value: unknown): void {
  if (props.pending) return
  if (value === 'take_file' || value === 'keep_db') emit('decide', value)
}

/**
 * A null `decision` is drawn as Take file; clicking that already-selected
 * button emits no ToggleGroup update, so the click itself sends the
 * pre-selected choice (the user has now decided).
 */
function onToggleClick(event: MouseEvent): void {
  if (props.pending || props.decision !== null) return
  const text = (event.target as HTMLElement | null)?.closest('button')?.textContent?.trim()
  if (text === 'Take file') emit('decide', 'take_file')
}
</script>

<template>
  <div class="space-y-2" :data-conflict-id="conflict.id">
    <div class="flex flex-wrap items-center gap-2">
      <span class="text-sm font-medium">{{ label }}</span>
      <UBadge color="neutral" variant="subtle" label="db vs file" />
      <span v-if="pending" class="text-muted text-xs">Saving…</span>

      <UCollapsible v-if="canShowNames" v-model:open="namesOpen" class="ms-auto">
        <UButton
          color="neutral"
          variant="ghost"
          size="xs"
          label="Show names"
          trailing-icon="i-lucide-chevron-down"
        />
        <template #content>
          <div class="bg-elevated mt-2 rounded-md p-3 text-sm">
            <p v-if="loading" class="text-muted">
              Loading the row…
            </p>
            <p v-else-if="failed" class="text-muted">
              Could not load the row.
            </p>
            <p v-else-if="row === null" class="text-muted">
              Row not found (it may have been skipped)
            </p>
            <p v-else>
              {{ label }}
            </p>
          </div>
        </template>
      </UCollapsible>
    </div>

    <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-[1fr_1fr_auto] lg:items-center">
      <div>
        <p class="text-muted text-xs">
          Database
        </p>
        <p class="text-sm">
          {{ dbValue }}
        </p>
      </div>
      <div>
        <p class="text-muted text-xs">
          File
        </p>
        <p class="text-sm">
          {{ fileValue }}
        </p>
      </div>
      <div @click.capture="onToggleClick">
        <UToggleGroup
          :model-value="selected"
          :items="decisions"
          :disabled="pending"
          @update:model-value="pick"
        />
      </div>
    </div>

    <UAlert
      v-if="error"
      color="error"
      icon="i-lucide-circle-alert"
      :title="error.message ?? 'The decision was refused'"
    >
      <template v-if="error.list.length || Object.keys(error.fields).length" #description>
        <ul class="list-disc space-y-1 pl-4">
          <li v-for="message in error.list" :key="message">
            {{ message }}
          </li>
          <li v-for="(message, field) in error.fields" :key="field">
            {{ field }}: {{ message }}
          </li>
        </ul>
      </template>
    </UAlert>
  </div>
</template>
