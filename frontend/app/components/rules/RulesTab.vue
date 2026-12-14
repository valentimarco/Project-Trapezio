<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { InvoiceTemplate, Rule, RuleSet, RuleType, RuleTypeInfo } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import {
  isDirty,
  moveRule,
  newRule,
  ruleFieldErrors,
  rulesToInput,
  validateRules,
} from '~/utils/rules'

/**
 * The Rules tab of a client (wireframe *Client · rules*).
 *
 * The server's `GET /clients/{id}/rules` seeds a local draft once; the draft
 * is re-seeded only after a successful save or an explicit Discard, never
 * by a background refetch. Saving sends the strict `RuleSetInput` body,
 * writes the response into the cache, invalidates the clients prefix (the
 * clients list badge and the new-clients alert) and the dashboard, and maps
 * a 400/422 `FieldError[]` back onto the block that caused it.
 */

const props = defineProps<{
  clientId: string
  clientName: string
}>()

const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

const LONG_STALE = 5 * 60 * 1000

const {
  data: ruleSet,
  error: rulesError,
  isPending: rulesPending,
} = useQuery<RuleSet, ApiError>({
  key: () => qk.clients.rules(props.clientId),
  query: () => unwrap(billing.GET('/clients/{id}/rules', { params: { path: { id: props.clientId } } })),
})

const { data: ruleTypesData, isPending: typesPending } = useQuery<{ items: RuleTypeInfo[] }>({
  key: ['rule-types'],
  staleTime: LONG_STALE,
  query: () => unwrap(billing.GET('/rule-types')),
})

const {
  data: templatesData,
  isPending: templatesPending,
} = useQuery<{ items: InvoiceTemplate[]; total: number }>({
  key: ['invoice-templates', 'options'],
  staleTime: LONG_STALE,
  query: () => unwrap(billing.GET('/invoice-templates', { params: { query: { limit: 200 } } })),
})

const ruleTypes = computed<RuleTypeInfo[]>(() => ruleTypesData.value?.items ?? [])
const typeInfoMap = computed(() => new Map(ruleTypes.value.map(info => [info.type, info])))
const templates = computed<InvoiceTemplate[]>(() => templatesData.value?.items ?? [])

const templatesHint = computed(() => {
  if (templatesPending.value) return undefined
  if (templates.value.length === 0) return 'No templates available; the default template is used.'
  return undefined
})

const rules = ref<Rule[]>([])
const templateId = ref<string | null>(null)
const baselineRules = ref<Rule[]>([])
const baselineTemplateId = ref<string | null>(null)
const seededFor = ref<string | null>(null)
const serverErrors = ref<Record<number, Record<string, string>>>({})

function cloneRules(list: Rule[]): Rule[] {
  return JSON.parse(JSON.stringify(list)) as Rule[]
}

function seedFrom(set: RuleSet): void {
  rules.value = cloneRules(set.rules)
  templateId.value = set.template_id
  baselineRules.value = cloneRules(set.rules)
  baselineTemplateId.value = set.template_id
  serverErrors.value = {}
  seededFor.value = props.clientId
}

// Seed the draft once per client; a background refetch of the rules query
// (or the invalidation after a save) never overwrites local edits. After a
// save the explicit seedFrom(response) takes over.
watch([() => props.clientId, () => ruleSet.value], ([clientId, set]) => {
  if (seededFor.value !== null && seededFor.value !== clientId) {
    rules.value = []
    templateId.value = null
    baselineRules.value = []
    baselineTemplateId.value = null
    serverErrors.value = {}
    seededFor.value = null
  }
  if (!set || set.client_id !== clientId) return
  if (seededFor.value === clientId) return
  seedFrom(set)
}, { immediate: true })

const configured = computed(() => ruleSet.value?.configured ?? true)
const unconfigured = computed(() => configured.value === false)

const dirty = computed(() => isDirty(
  rules.value,
  templateId.value,
  baselineRules.value,
  baselineTemplateId.value,
))

const validationErrors = computed(() => validateRules(rules.value))
const hasValidationErrors = computed(() => Object.keys(validationErrors.value).length > 0)

const saving = ref(false)
const canSave = computed(() =>
  !saving.value && !hasValidationErrors.value && (dirty.value || unconfigured.value),
)
const saveLabel = computed(() => (rules.value.length === 0 ? 'Save (no rules)' : 'Save rules'))

const topError = computed(() => serverErrors.value[-1]?._ ?? '')

function errorsFor(index: number): Record<string, string> | undefined {
  const local = validationErrors.value[index]
  const server = serverErrors.value[index]
  if (!local && !server) return undefined
  return { ...(local ?? {}), ...(server ?? {}) }
}

function infoFor(type: RuleType): RuleTypeInfo | undefined {
  return typeInfoMap.value.get(type)
}

const { dragging, dragStart, dragOver, drop, dragEnd } = useRuleDnd(rules)
const root = ref<HTMLFormElement | null>(null)

async function addRule(type: RuleType): Promise<void> {
  rules.value = [...rules.value, newRule(type)]
  serverErrors.value = {}
  const index = rules.value.length - 1
  await nextTick()
  const element = root.value?.querySelector<HTMLElement>(`[data-rule-index="${index}"]`)
  element?.scrollIntoView({ block: 'nearest' })
  element?.focus()
}

function removeRule(index: number): void {
  rules.value = rules.value.filter((_, i) => i !== index)
  serverErrors.value = {}
}

function move(from: number, to: number): void {
  const next = moveRule(rules.value, from, to)
  if (next === rules.value) return
  rules.value = next
  serverErrors.value = {}
}

function discard(): void {
  if (ruleSet.value) seedFrom(ruleSet.value)
}

async function save(): Promise<void> {
  if (saving.value) return
  saving.value = true
  serverErrors.value = {}
  try {
    const response = await unwrap(billing.PUT('/clients/{id}/rules', {
      params: { path: { id: props.clientId } },
      body: rulesToInput(rules.value, templateId.value),
    }))
    queryCache.setQueryData(qk.clients.rules(props.clientId) as EntryKey, response)
    queryCache.invalidateQueries({ key: qk.clients.all as EntryKey })
    queryCache.invalidateQueries({ key: qk.dashboard as EntryKey })
    toast.add({ title: 'Rules saved', color: 'success' })
    seedFrom(response)
  } catch (error) {
    if (error instanceof ApiError) {
      if ((error.status === 400 || error.status === 422) && Object.keys(error.ui.fields).length > 0) {
        serverErrors.value = ruleFieldErrors(error.ui.fields)
      } else {
        toast.add({ title: error.ui.message, color: 'error' })
      }
    } else {
      toast.add({ title: 'The request failed', color: 'error' })
    }
  } finally {
    saving.value = false
  }
}

function onSubmit(): void {
  if (saving.value || (!dirty.value && !unconfigured.value)) return
  void save()
}

function retry(): void {
  void queryCache.invalidateQueries({ key: qk.clients.rules(props.clientId) as EntryKey })
}
</script>

<template>
  <USkeleton v-if="rulesPending && !seededFor" class="h-48 w-full" />

  <UAlert
    v-else-if="rulesError && !ruleSet"
    color="error"
    icon="i-lucide-circle-alert"
    title="Cannot load the rules"
    :description="rulesError.ui.message"
  >
    <template #actions>
      <UButton
        color="neutral"
        variant="outline"
        size="xs"
        icon="i-lucide-refresh-cw"
        label="Retry"
        @click="retry"
      />
    </template>
  </UAlert>

  <form
    v-else
    ref="root"
    class="flex flex-col gap-4"
    @submit.prevent="onSubmit"
  >
    <UAlert
      v-if="unconfigured"
      color="warning"
      icon="i-lucide-circle-alert"
      description="New client: its invoices stay blocked until the rules are saved. An empty set of rules is valid."
    />

    <UAlert
      v-if="topError"
      color="error"
      icon="i-lucide-circle-alert"
      :description="topError"
    />

    <div class="grid gap-4 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <div class="flex flex-col gap-3">
        <template v-if="rules.length > 0">
          <template v-for="(rule, index) in rules" :key="index">
            <USeparator v-if="index > 0" label="AND" />
            <div
              :data-rule-index="index"
              tabindex="-1"
              :class="dragging === index ? 'opacity-60' : ''"
              @dragover.prevent="dragOver(index, $event)"
              @drop="drop(index, $event)"
            >
              <RuleBlock
                :rule="rule"
                :index="index"
                :total="rules.length"
                :info="infoFor(rule.type)"
                :errors="errorsFor(index)"
                @remove="removeRule(index)"
                @move-up="move(index, index - 1)"
                @move-down="move(index, index + 1)"
                @drag-start="event => dragStart(index, event)"
                @drag-end="dragEnd"
              />
            </div>
          </template>
        </template>
        <UEmpty
          v-else
          icon="i-lucide-list-checks"
          title="No rules: invoices go Ready as soon as their data is complete"
        />
      </div>

      <div>
        <RulePalette
          :types="ruleTypes"
          :rules="rules"
          :template-id="templateId"
          :templates="templates"
          :templates-hint="templatesHint"
          :loading="typesPending"
          @add="addRule"
          @update:template-id="templateId = $event"
        />
      </div>
    </div>

    <RuleReadback :client-name="clientName" :rules="rules" />

    <!-- Enter submits the form (the server stays authoritative); the Save
         button itself is disabled by the client pre-check. -->
    <button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">
      Save rules
    </button>

    <div class="flex items-center justify-end gap-2">
      <UButton
        v-if="dirty"
        type="button"
        color="neutral"
        variant="outline"
        label="Discard changes"
        @click="discard"
      />
      <UButton
        type="button"
        :loading="saving"
        :disabled="!canSave"
        :label="saveLabel"
        @click="save"
      />
    </div>
  </form>
</template>
