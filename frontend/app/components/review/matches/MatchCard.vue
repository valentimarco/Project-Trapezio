<script setup lang="ts">
import type { Match, MatchSuggestion } from '~/types'
import type { MatchChoice } from '~/utils/matches'
import { suggestionLabel } from '~/utils/matches'

/**
 * One match of Review 2 (wireframe *Review 2*: "UCard · match"): the display
 * name and its spelling variants, the row count, the current decision, the
 * server's suggestions, and the three actions.
 *
 * Link takes an existing-entity suggestion or a searched client / candidate
 * / account manager; Create opens the attribute form; Merge takes an in-file
 * suggestion or another match of the same entity. Every action emits one
 * decision, and the card only displays the parent's pending state and error.
 */

export interface MatchCardError {
  message?: string
  list: string[]
  fields: Record<string, string>
}

const props = defineProps<{
  importId: string
  match: Match
  mergeOptions?: Match[]
  matchName?: (id: string) => string | undefined
  pending?: boolean
  pendingAction?: MatchChoice['kind']
  error?: MatchCardError
}>()

const emit = defineEmits<{
  decide: [choice: MatchChoice, confirmLeaveCreated: boolean]
}>()

const DECISION_COLORS: Record<string, 'warning' | 'success' | 'info' | 'neutral'> = {
  pending: 'warning',
  link: 'success',
  create: 'info',
  merge: 'neutral',
}

const ENTITY_LABEL: Record<string, string> = {
  client: 'client',
  candidate: 'candidate',
  account_manager: 'account manager',
}

const { api, unwrap } = useApi()
const onActionError = useActionError(() => props.importId)
const confirm = useConfirm()

const creating = ref(false)

// -- Suggestions ---------------------------------------------------------
const selectedSuggestion = ref('')

function suggestionKey(s: MatchSuggestion): string {
  return s.id ? `existing:${s.id}` : `file:${s.in_file_match_id ?? s.name}`
}

const suggestionItems = computed(() => props.match.suggestions.map(s => ({
  label: suggestionLabel(s, id => props.matchName?.(id)),
  value: suggestionKey(s),
})))

const chosen = computed(() => props.match.suggestions.find(s => suggestionKey(s) === selectedSuggestion.value))
const linkFromSuggestion = computed(() => chosen.value?.id ?? undefined)
const mergeFromSuggestion = computed(() => chosen.value?.in_file_match_id ?? undefined)

// -- Link search ---------------------------------------------------------
const linkItems = ref<{ label: string; value: string }[]>([])
const linkId = ref<string | undefined>()
const linkSearch = ref('')
const linkLoading = ref(false)
let linkTimer: ReturnType<typeof setTimeout> | undefined

async function searchEntities(q: string): Promise<void> {
  linkLoading.value = true
  try {
    if (props.match.entity === 'client') {
      const page = await unwrap(api.GET('/clients', { params: { query: { q, limit: 20 } } }))
      linkItems.value = page.items.map(client => ({ label: client.name, value: client.id }))
    } else if (props.match.entity === 'candidate') {
      const page = await unwrap(api.GET('/candidates', { params: { query: { q, limit: 20 } } }))
      linkItems.value = page.items.map(candidate => ({
        label: `${candidate.first_name} ${candidate.last_name}`,
        value: candidate.id,
      }))
    } else {
      const page = await unwrap(api.GET('/account-managers', { params: { query: { q, limit: 20 } } }))
      linkItems.value = page.items.map(manager => ({ label: manager.name, value: manager.id }))
    }
  } catch (e) {
    onActionError(e)
  } finally {
    linkLoading.value = false
  }
}

watch(linkSearch, (q) => {
  if (linkTimer) clearTimeout(linkTimer)
  linkTimer = setTimeout(() => { void searchEntities(q) }, 300)
}, { immediate: true })

onBeforeUnmount(() => {
  if (linkTimer) clearTimeout(linkTimer)
})

const linkTargetId = computed(() => linkId.value ?? linkFromSuggestion.value)

// -- Merge ---------------------------------------------------------------
const mergeId = ref<string | undefined>()
const mergeItems = computed(() => (props.mergeOptions ?? [])
  .filter(match => match.id !== props.match.id && match.decision !== 'merge')
  .map(match => ({ label: match.source_display, value: match.id })))
const mergeTargetId = computed(() => mergeId.value ?? mergeFromSuggestion.value)

// One target at a time: a picked search result clears the suggestion and the
// other picker, and a chosen suggestion clears both searches.
watch(selectedSuggestion, (value) => {
  if (!value) return
  linkId.value = undefined
  mergeId.value = undefined
})

watch(linkId, (value) => {
  if (value) selectedSuggestion.value = ''
})

watch(mergeId, (value) => {
  if (value) selectedSuggestion.value = ''
})

// -- Actions -------------------------------------------------------------
const alreadyCreated = computed(() => props.match.decision === 'create' && !!props.match.matched_id)

async function choose(choice: MatchChoice): Promise<void> {
  let confirmLeaveCreated = false
  if (choice.kind !== 'create' && alreadyCreated.value) {
    const ok = await confirm({
      title: 'Change this decision?',
      description: 'The entity already created stays.',
      confirmLabel: 'Change decision',
    })
    if (!ok) return
    confirmLeaveCreated = true
  }
  emit('decide', choice, confirmLeaveCreated)
}

function link(): void {
  const id = linkTargetId.value
  if (id) void choose({ kind: 'link', matchedId: id })
}

function merge(): void {
  const id = mergeTargetId.value
  if (id) void choose({ kind: 'merge', mergedInto: id })
}

function create(): void {
  creating.value = true
}

let createAwaited = false

function saveCreate(attributes: Record<string, unknown>): void {
  createAwaited = true
  emit('decide', { kind: 'create', attributes }, false)
}

watch(() => props.pending, (pending) => {
  if (!pending && createAwaited) {
    createAwaited = false
    if (!props.error) creating.value = false
  }
})

const errorLines = computed(() => {
  if (!props.error) return []
  const lines = [...props.error.list]
  for (const [field, message] of Object.entries(props.error.fields)) lines.push(`${field}: ${message}`)
  return lines
})

const errorOpen = computed(() => !!props.error && (errorLines.value.length > 0 || !!props.error.message))
</script>

<template>
  <UCard :data-match-id="match.id">
    <div class="space-y-4">
      <div class="flex flex-wrap items-center gap-2">
        <span class="font-medium">{{ match.source_display }}</span>
        <UTooltip v-if="match.variants.length > 1" :text="match.variants.join(' · ')">
          <UBadge color="neutral" variant="subtle" :label="`${match.variants.length} spellings`" />
        </UTooltip>
        <span class="text-muted text-sm">{{ match.row_count }} rows</span>
        <UBadge
          class="ms-auto"
          :color="DECISION_COLORS[match.decision] ?? 'neutral'"
          variant="subtle"
          :label="match.decision"
        />
      </div>

      <URadioGroup
        v-if="suggestionItems.length"
        v-model="selectedSuggestion"
        :items="suggestionItems"
      />

      <div class="flex flex-col gap-2 sm:flex-row">
        <USelectMenu
          v-model="linkId"
          v-model:search-term="linkSearch"
          :items="linkItems"
          value-key="value"
          ignore-filter
          :loading="linkLoading"
          :placeholder="`Search an existing ${ENTITY_LABEL[match.entity] ?? 'entity'}`"
          :aria-label="`Search an existing ${ENTITY_LABEL[match.entity] ?? 'entity'}`"
          class="w-full sm:w-72"
        />
        <USelectMenu
          v-model="mergeId"
          :items="mergeItems"
          value-key="value"
          placeholder="Merge into another match"
          aria-label="Merge into another match"
          class="w-full sm:w-64"
        />
      </div>

      <UFieldGroup>
        <UButton
          label="Link"
          :disabled="pending || !linkTargetId"
          :loading="pending && pendingAction === 'link'"
          @click="link()"
        />
        <UButton
          label="Create"
          color="neutral"
          variant="outline"
          :disabled="pending"
          @click="create()"
        />
        <UButton
          label="Merge"
          color="neutral"
          variant="outline"
          :disabled="pending || !mergeTargetId"
          :loading="pending && pendingAction === 'merge'"
          @click="merge()"
        />
      </UFieldGroup>

      <template v-if="creating">
        <USeparator />
        <CreateAttributes
          :entity="match.entity"
          :attributes="match.attributes"
          :loading="pending && pendingAction === 'create'"
          @save="saveCreate"
          @cancel="creating = false"
        />
      </template>

      <UAlert
        v-if="match.entity === 'client' && (creating || match.decision === 'create')"
        color="info"
        icon="i-lucide-info"
        title="New client: it will need billing rules after the commit"
      />

      <UAlert
        v-if="errorOpen"
        color="error"
        icon="i-lucide-circle-alert"
        :title="error?.message ?? 'The decision was not saved'"
      >
        <template v-if="errorLines.length" #description>
          <ul class="list-disc space-y-1 pl-4">
            <li v-for="line in errorLines" :key="line">
              {{ line }}
            </li>
          </ul>
        </template>
      </UAlert>
    </div>
  </UCard>
</template>
