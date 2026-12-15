<script setup lang="ts">
import { useQuery } from '@pinia/colada'
import type { Match, MatchSuggestion } from '~/types'
import { useEntitySearch } from '~/composables/useEntitySearch'
import { useMatchDraft } from '~/composables/useMatchDraft'
import {
  MATCH_DRAFT_VERSION,
  type MatchDraft,
  type MatchDraftMode,
  type MatchDraftTarget,
  type MatchDraftValue,
} from '~/utils/matchDraft'
import {
  candidateAttributeLabels,
  decisionTargetLabel,
  missingCandidateAttributes,
  prefilledCreateAttributes,
  suggestionLabel,
  type MatchChoice,
} from '~/utils/matches'

/**
 * One match of Review 2 (wireframe *Review 2*: "UCard · match"): the display
 * name and its spelling variants, the row count, the current decision, the
 * server's suggestions, and the three actions.
 *
 * Three panels, one open at a time (`mode`): Link takes an existing-entity
 * suggestion or a searched client / candidate / account manager; Create is
 * the attribute form; Merge takes an in-file suggestion or another match of
 * the same entity. Each panel has its own action. Every action emits one
 * decision, and the card only displays the parent's pending state and error.
 *
 * The open panel, selections and create-form values live in the
 * `matchDrafts` store, which writes them to localStorage as they change
 * (typing debounced) and restores them on mount; a saved decision clears the
 * draft because the server now holds it.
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
  decide: [choice: MatchChoice, confirmLeaveCreated: boolean, done: (result: { ok: boolean }) => void]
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
const confirm = useConfirm()

const savedDraft = useMatchDraft(props.importId, props.match.id)
const restored = savedDraft.draft.value

const mode = ref<MatchDraftMode>(restored?.mode ?? (restored?.create?.open ? 'create' : 'link'))
const creating = computed(() => mode.value === 'create')
const modeItems = [
  { label: 'Link existing', value: 'link', icon: 'i-lucide-link' },
  { label: 'Create new', value: 'create', icon: 'i-lucide-plus' },
  { label: 'Merge into another', value: 'merge', icon: 'i-lucide-merge' },
]
const modeTab = computed({
  get: () => mode.value,
  set: (value: string | number) => { mode.value = value as MatchDraftMode },
})
const createValues = ref<Record<string, MatchDraftValue> | undefined>(
  restored?.create?.values ? { ...restored.create.values } : undefined,
)

// The Create form opens with the match's own attributes; a candidate whose
// names were not split out gets a suggestion from source_display (never role).
// Once the user edits, `createValues` holds their input and the draft keeps it.
const createStartAttributes = computed(() => prefilledCreateAttributes(props.match))

const missingAttributes = computed(() => missingCandidateAttributes(props.match))
const missingAttributesLabel = computed(() => {
  if (!missingAttributes.value.length) return ''
  return `Missing: ${candidateAttributeLabels(missingAttributes.value).join(', ')}`
})

// -- Suggestions ---------------------------------------------------------
const selectedSuggestion = ref(restored?.suggestion ?? '')

function suggestionKey(s: MatchSuggestion): string {
  return s.id ? `existing:${s.id}` : `file:${s.in_file_match_id ?? s.name}`
}

const suggestionItems = computed(() => props.match.suggestions.map(s => ({
  label: suggestionLabel(s, id => props.matchName?.(id)),
  value: suggestionKey(s),
})))

const linkSuggestionItems = computed(() => suggestionItems.value.filter(item => item.value.startsWith('existing:')))
const mergeSuggestionItems = computed(() => suggestionItems.value.filter(item => item.value.startsWith('file:')))

/** The radio of each panel only shows its own kind of suggestion. */
const linkSuggestion = computed({
  get: () => selectedSuggestion.value.startsWith('existing:') ? selectedSuggestion.value : '',
  set: (value: string) => { selectedSuggestion.value = value },
})
const mergeSuggestion = computed({
  get: () => selectedSuggestion.value.startsWith('file:') ? selectedSuggestion.value : '',
  set: (value: string) => { selectedSuggestion.value = value },
})

const chosen = computed(() => props.match.suggestions.find(s => suggestionKey(s) === selectedSuggestion.value))
const linkFromSuggestion = computed(() => chosen.value?.id ?? undefined)
const mergeFromSuggestion = computed(() => chosen.value?.in_file_match_id ?? undefined)

// -- Link search ---------------------------------------------------------
const linkPick = ref<MatchDraftTarget | undefined>(restored?.link ? { ...restored.link } : undefined)
const linkSearch = ref('')

async function fetchEntityItems(term: string): Promise<{ label: string; value: string }[]> {
  if (props.match.entity === 'client') {
    const page = await unwrap(api.GET('/clients', { params: { query: { q: term, limit: 20 } } }))
    return page.items.map(client => ({ label: client.name, value: client.id }))
  }
  if (props.match.entity === 'candidate') {
    const page = await unwrap(api.GET('/candidates', { params: { query: { q: term, limit: 20 } } }))
    return page.items.map(candidate => ({
      label: `${candidate.first_name} ${candidate.last_name}`,
      value: candidate.id,
    }))
  }
  const page = await unwrap(api.GET('/account-managers', { params: { query: { q: term, limit: 20 } } }))
  return page.items.map(manager => ({ label: manager.name, value: manager.id }))
}

const {
  items: searchItems,
  error: linkError,
  loading: linkLoading,
  onSearch: searchEntities,
  runNow: searchEntitiesNow,
  dispose: disposeSearch,
} = useEntitySearch({
  search: fetchEntityItems,
  debounceMs: 300,
  errorMessage: () => 'Cannot search right now',
})

watch(linkSearch, term => searchEntities(term))

onBeforeUnmount(disposeSearch)

/**
 * Opening the picker fetches the initial 20 immediately (an empty term lists
 * the first entities) instead of waiting for the typing debounce; typing
 * still goes through the debounced watch above.
 */
function onLinkOpen(open: boolean): void {
  if (open) void searchEntitiesNow(linkSearch.value)
}

/** Search results plus the selected target so its label never goes blank. */
const linkItems = computed(() => {
  const pick = linkPick.value
  if (!pick || searchItems.value.some(item => item.value === pick.id)) return searchItems.value
  return [{ label: pick.label, value: pick.id }, ...searchItems.value]
})

const linkId = computed<string | undefined>({
  get: () => linkPick.value?.id,
  set: (value) => {
    if (typeof value !== 'string' || value === '') {
      linkPick.value = undefined
      return
    }
    const found = linkItems.value.find(item => item.value === value)
    linkPick.value = { id: value, label: found?.label ?? linkPick.value?.label ?? value }
  },
})

const linkTargetId = computed(() => linkPick.value?.id ?? linkFromSuggestion.value)

// -- Merge ---------------------------------------------------------------
const mergePick = ref<MatchDraftTarget | undefined>(restored?.merge ? { ...restored.merge } : undefined)
const mergeItems = computed(() => {
  const base = (props.mergeOptions ?? [])
    // The API requires a merge target of the same entity that is not itself a
    // merge; pending, link and create matches are all valid targets.
    .filter(match => match.id !== props.match.id && match.decision !== 'merge')
    .map(match => ({ label: match.source_display, value: match.id }))
  const pick = mergePick.value
  if (!pick || base.some(item => item.value === pick.id)) return base
  return [{ label: pick.label, value: pick.id }, ...base]
})
const mergeId = computed<string | undefined>({
  get: () => mergePick.value?.id,
  set: (value) => {
    if (typeof value !== 'string' || value === '') {
      mergePick.value = undefined
      return
    }
    const found = mergeItems.value.find(item => item.value === value)
    mergePick.value = { id: value, label: found?.label ?? mergePick.value?.label ?? value }
  },
})
const mergeTargetId = computed(() => mergePick.value?.id ?? mergeFromSuggestion.value)

// One target per panel: a suggestion and a searched pick of the same panel
// replace each other (the Link and Merge panels do not touch each other).
watch(selectedSuggestion, (value) => {
  if (!value) return
  if (value.startsWith('existing:')) linkPick.value = undefined
  else mergePick.value = undefined
})

watch(linkPick, (value) => {
  if (value && selectedSuggestion.value.startsWith('existing:')) selectedSuggestion.value = ''
})

watch(mergePick, (value) => {
  if (value && selectedSuggestion.value.startsWith('file:')) selectedSuggestion.value = ''
})

// -- Persisted draft -----------------------------------------------------
const CREATE_DEBOUNCE_MS = 300

function cloneValues(values: Record<string, MatchDraftValue>): Record<string, MatchDraftValue> {
  const out: Record<string, MatchDraftValue> = {}
  for (const [key, value] of Object.entries(values)) {
    out[key] = Array.isArray(value) ? [...value] : value
  }
  return out
}

function snapshotDraft(): MatchDraft | null {
  const draft: MatchDraft = { version: MATCH_DRAFT_VERSION }
  let hasValue = false
  if (mode.value !== 'link') {
    draft.mode = mode.value
    hasValue = true
  }
  if (selectedSuggestion.value) {
    draft.suggestion = selectedSuggestion.value
    hasValue = true
  }
  if (linkPick.value) {
    draft.link = { ...linkPick.value }
    hasValue = true
  }
  if (mergePick.value) {
    draft.merge = { ...mergePick.value }
    hasValue = true
  }
  if (creating.value || createValues.value) {
    draft.create = { open: creating.value }
    if (createValues.value) draft.create.values = cloneValues(createValues.value)
    hasValue = true
  }
  return hasValue ? draft : null
}

function persistNow(): void {
  const draft = snapshotDraft()
  if (draft) savedDraft.save(draft)
  else savedDraft.clear()
}

function persistLater(): void {
  const draft = snapshotDraft()
  if (draft) savedDraft.save(draft, CREATE_DEBOUNCE_MS)
  else savedDraft.clear()
}

watch([selectedSuggestion, linkPick, mergePick, mode], persistNow, { flush: 'sync' })
watch(createValues, persistLater, { flush: 'sync' })

function onCreateValues(values: Record<string, MatchDraftValue>): void {
  createValues.value = { ...values }
}

// -- Actions -------------------------------------------------------------
const alreadyCreated = computed(() => props.match.decision === 'create' && !!props.match.matched_id)

function requestDecision(choice: MatchChoice, confirmLeaveCreated: boolean): Promise<{ ok: boolean }> {
  return new Promise(resolve => emit('decide', choice, confirmLeaveCreated, resolve))
}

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
  const result = await requestDecision(choice, confirmLeaveCreated)
  if (result.ok) savedDraft.clear()
}

function link(): void {
  const id = linkTargetId.value
  if (id) void choose({ kind: 'link', matchedId: id })
}

function merge(): void {
  const id = mergeTargetId.value
  if (id) void choose({ kind: 'merge', mergedInto: id })
}

/** The form closes only when the parent reports the create saved. */
async function saveCreate(attributes: Record<string, unknown>): Promise<void> {
  const result = await requestDecision({ kind: 'create', attributes }, false)
  if (result.ok) {
    mode.value = 'link'
    // Setting `mode` writes once through the sync watcher; clear last so
    // the saved decision leaves no draft behind.
    savedDraft.clear()
  }
}

const linkMatchedId = computed(() =>
  props.match.decision === 'link' ? props.match.matched_id ?? undefined : undefined,
)

const needsEntityName = computed(() =>
  !!linkMatchedId.value && !props.match.suggestions.some(s => s.id === linkMatchedId.value),
)

const ENTITY_NAME_STALE = 5 * 60 * 1000

const { data: linkedEntity } = useQuery<{ name: string }>({
  // Entity names live under their own prefix and stay fresh: a match
  // decision invalidates the matches queries, not every resolved name.
  key: () => ['entities', props.match.entity, linkMatchedId.value ?? 'none'],
  staleTime: ENTITY_NAME_STALE,
  enabled: () => needsEntityName.value,
  query: async () => {
    const id = linkMatchedId.value!
    if (props.match.entity === 'client') {
      const entity = await unwrap(api.GET('/clients/{id}', { params: { path: { id } } }))
      return { name: entity.name }
    }
    if (props.match.entity === 'candidate') {
      const entity = await unwrap(api.GET('/candidates/{id}', { params: { path: { id } } }))
      return { name: `${entity.first_name} ${entity.last_name}` }
    }
    const entity = await unwrap(api.GET('/account-managers/{id}', { params: { path: { id } } }))
    return { name: entity.name }
  },
})

const decisionTarget = computed(() => decisionTargetLabel(props.match, {
  matchName: id => props.matchName?.(id),
  suggestions: props.match.suggestions,
  entityName: id => id === linkMatchedId.value ? linkedEntity.value?.name : undefined,
}))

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
          v-if="missingAttributes.length"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :label="missingAttributesLabel"
        />
        <UBadge
          class="ms-auto"
          :color="DECISION_COLORS[match.decision] ?? 'neutral'"
          variant="subtle"
          :label="match.decision"
        />
        <span v-if="decisionTarget" class="text-muted text-sm">
          {{ match.decision === 'merge' ? 'merges into' : 'links to' }} {{ decisionTarget }}
        </span>
      </div>

      <UTabs v-model="modeTab" :items="modeItems" size="sm" :content="false" />

      <div v-if="mode === 'link'" class="space-y-3">
        <URadioGroup
          v-if="linkSuggestionItems.length"
          v-model="linkSuggestion"
          legend="Suggested matches"
          :items="linkSuggestionItems"
        />
        <div class="w-full sm:w-72">
          <USelectMenu
            v-model="linkId"
            v-model:search-term="linkSearch"
            :items="linkItems"
            value-key="value"
            ignore-filter
            :loading="linkLoading"
            :placeholder="`Search an existing ${ENTITY_LABEL[match.entity] ?? 'entity'}`"
            :aria-label="`Search an existing ${ENTITY_LABEL[match.entity] ?? 'entity'}`"
            class="w-full"
            @update:open="onLinkOpen"
          />
          <p v-if="linkError" class="text-error mt-1 text-xs">
            {{ linkError }}
          </p>
        </div>
        <UButton
          label="Link"
          :disabled="pending || !linkTargetId"
          :loading="pending && pendingAction === 'link'"
          @click="link()"
        />
      </div>

      <div v-else-if="mode === 'merge'" class="space-y-3">
        <URadioGroup
          v-if="mergeSuggestionItems.length"
          v-model="mergeSuggestion"
          legend="Same name found in this file"
          :items="mergeSuggestionItems"
        />
        <USelectMenu
          v-model="mergeId"
          :items="mergeItems"
          value-key="value"
          placeholder="Merge into another match"
          aria-label="Merge into another match"
          class="w-full sm:w-72"
        />
        <UButton
          label="Merge"
          :disabled="pending || !mergeTargetId"
          :loading="pending && pendingAction === 'merge'"
          @click="merge()"
        />
      </div>

      <CreateAttributes
        v-else
        :entity="match.entity"
        :attributes="createValues ?? createStartAttributes"
        :loading="pending && pendingAction === 'create'"
        @update:values="onCreateValues"
        @save="saveCreate"
        @cancel="mode = 'link'"
      />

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
