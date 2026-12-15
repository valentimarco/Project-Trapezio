<script setup lang="ts">
import { useQueryCache, type EntryKey } from '@pinia/colada'
import { CalendarDate } from '@internationalized/date'
import { shallowRef } from 'vue'
import type { Candidate } from '~/types'
import { ApiError } from '~/utils/apiError'
import { candidateInput, fromIsoDate } from '~/utils/entities'
import { deleteWithConfirm } from '~/utils/inUse'
import { qk } from '~/utils/queryKeys'

/**
 * Edit a candidate in a slideover (wireframe *Candidates*): the list stays
 * in view, the form edits the same fields the PUT replaces, blank optional
 * text becomes `null`, and the birth date is the calendar day the picker
 * shows. Delete is a danger action with the shared in-use explanation.
 */

const props = defineProps<{
  candidate: Candidate | null
  loading?: boolean
}>()

const emit = defineEmits<{
  saved: [candidate: Candidate]
  deleted: [id: string]
}>()

const open = defineModel<boolean>('open', { default: false })

const { api, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()
const confirm = useConfirm()

const form = reactive({ first_name: '', last_name: '', nationality: '', main_role: '' })
const birthDate = shallowRef<CalendarDate | null>(null)
const errors = ref<Record<string, string>>({})
const saving = ref(false)
const deleting = ref(false)

function seed(): void {
  const candidate = props.candidate
  form.first_name = candidate?.first_name ?? ''
  form.last_name = candidate?.last_name ?? ''
  form.nationality = candidate?.nationality ?? ''
  form.main_role = candidate?.main_role ?? ''
  birthDate.value = fromIsoDate(candidate?.birth_date)
  errors.value = {}
}

watch([() => open.value, () => props.candidate?.id], ([isOpen]) => {
  if (isOpen) seed()
}, { immediate: true })

const title = computed(() => {
  const candidate = props.candidate
  return candidate ? `Edit ${candidate.first_name} ${candidate.last_name}` : 'Edit candidate'
})

function close(): void {
  open.value = false
}

function validate(): boolean {
  errors.value = {}

  const firstName = form.first_name.trim()
  const lastName = form.last_name.trim()
  if (firstName === '') errors.value.first_name = 'Required'
  else if (firstName.length > 200) errors.value.first_name = 'At most 200 characters'
  if (lastName === '') errors.value.last_name = 'Required'
  else if (lastName.length > 200) errors.value.last_name = 'At most 200 characters'

  if (form.nationality.trim().length > 100) errors.value.nationality = 'At most 100 characters'
  if (form.main_role.trim().length > 200) errors.value.main_role = 'At most 200 characters'

  return Object.keys(errors.value).length === 0
}

async function save(): Promise<void> {
  if (saving.value) return
  const candidate = props.candidate
  if (!candidate || !validate()) return

  saving.value = true
  try {
    const updated = await unwrap(api.PUT('/candidates/{id}', {
      params: { path: { id: candidate.id } },
      body: candidateInput({
        first_name: form.first_name,
        last_name: form.last_name,
        birth_date: birthDate.value,
        nationality: form.nationality,
        main_role: form.main_role,
      }),
    }))
    queryCache.invalidateQueries({ key: qk.candidates.all as EntryKey })
    toast.add({ title: 'Saved', color: 'success' })
    emit('saved', updated)
    close()
  } catch (error) {
    if (error instanceof ApiError) {
      if (Object.keys(error.ui.fields).length > 0) errors.value = { ...error.ui.fields }
      else toast.add({ title: error.ui.message, color: 'error' })
    } else {
      toast.add({ title: 'The request failed', color: 'error' })
    }
  } finally {
    saving.value = false
  }
}

async function remove(): Promise<void> {
  const candidate = props.candidate
  if (!candidate) return

  deleting.value = true
  try {
    const deleted = await deleteWithConfirm(confirm, {
      title: `Delete “${candidate.first_name} ${candidate.last_name}”?`,
      description: 'The candidate is removed. Placements that reference them must not exist.',
      run: async () => {
        await unwrap(api.DELETE('/candidates/{id}', { params: { path: { id: candidate.id } } }))
        queryCache.invalidateQueries({ key: qk.candidates.all as EntryKey })
        toast.add({ title: 'Candidate deleted', color: 'success' })
      },
    })
    if (deleted) {
      emit('deleted', candidate.id)
      close()
    }
  } catch (error) {
    toast.add({
      title: error instanceof ApiError ? error.ui.message : 'The request failed',
      color: 'error',
    })
  } finally {
    deleting.value = false
  }
}
</script>

<template>
  <USlideover
    v-model:open="open"
    :title="title"
    description="Edit the candidate's data. The list stays in view."
    :ui="{ footer: 'justify-between' }"
  >
    <template #body>
      <USkeleton v-if="loading || !candidate" class="h-48 w-full" />

      <UForm v-else :state="form" class="flex flex-col gap-4" @submit="save">
        <div class="grid grid-cols-2 gap-3">
          <UFormField label="First name" name="first_name" required :error="errors.first_name">
            <UInput v-model="form.first_name" maxlength="200" class="w-full" />
          </UFormField>
          <UFormField label="Last name" name="last_name" required :error="errors.last_name">
            <UInput v-model="form.last_name" maxlength="200" class="w-full" />
          </UFormField>
        </div>

        <UFormField label="Birth date" name="birth_date" :error="errors.birth_date">
          <UInputDate v-model="birthDate" class="w-full" />
        </UFormField>

        <div class="grid grid-cols-2 gap-3">
          <UFormField label="Nationality" name="nationality" :error="errors.nationality">
            <UInput v-model="form.nationality" maxlength="100" class="w-full" />
          </UFormField>
          <UFormField label="Main role" name="main_role" :error="errors.main_role">
            <UInput v-model="form.main_role" maxlength="200" class="w-full" />
          </UFormField>
        </div>
      </UForm>
    </template>

    <template #footer>
      <UButton
        color="error"
        variant="outline"
        icon="i-lucide-trash-2"
        label="Delete"
        :loading="deleting"
        :disabled="loading || !candidate"
        @click="remove"
      />
      <div class="flex items-center gap-2">
        <UButton color="neutral" variant="outline" label="Cancel" @click="close" />
        <UButton label="Save" :loading="saving" :disabled="loading || !candidate" @click="save" />
      </div>
    </template>
  </USlideover>
</template>
