<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { Settings } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import {
  logoError,
  settingsForm,
  settingsInput,
  type SettingsForm,
} from '~/utils/settings'

/**
 * Agency settings (wireframe *Settings*): the local-authority draft is
 * seeded once from `GET /settings`, so a background refetch never
 * overwrites what the user typed. Save sends the strict five-key
 * `SettingsInput` (`PUT /settings`), maps the server's FieldErrors onto
 * the fields, updates the cache and re-baselines the form. The warning
 * alert follows the SAVED `agency_email`, not the draft.
 */
const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

const {
  data: settings,
  error: loadError,
  isPending,
} = useQuery<Settings, ApiError>({
  key: qk.settings,
  query: () => unwrap(billing.GET('/settings')),
})

const form = reactive<SettingsForm>(settingsForm(null))
const baseline = ref<SettingsForm>(settingsForm(null))
const seeded = ref(false)
const serverErrors = ref<Record<string, string>>({})
const logoFileError = ref('')
const picked = ref<File | undefined>(undefined)
const saving = ref(false)

function seedFrom(source: Settings): void {
  const next = settingsForm(source)
  form.agency_name = next.agency_name
  form.agency_email = next.agency_email
  form.agency_address = next.agency_address
  form.agency_vat_number = next.agency_vat_number
  form.logo_data_url = next.logo_data_url
  baseline.value = next
  serverErrors.value = {}
  logoFileError.value = ''
  picked.value = undefined
  seeded.value = true
}

// Seed once: a background refetch never overwrites local edits.
watch(settings, (source) => {
  if (!source || seeded.value) return
  seedFrom(source)
}, { immediate: true })

watch(form, () => {
  if (Object.keys(serverErrors.value).length > 0) serverErrors.value = {}
})

const FORM_KEYS: (keyof SettingsForm)[] = [
  'agency_name',
  'agency_email',
  'agency_address',
  'agency_vat_number',
  'logo_data_url',
]

function sameForm(a: SettingsForm, b: SettingsForm): boolean {
  return FORM_KEYS.every(key => a[key] === b[key])
}

const dirty = computed(() => !sameForm(form, baseline.value))

const clientErrors = computed<Record<string, string>>(() => {
  const errors = { ...(settingsInput(form).errors ?? {}) }
  if (logoFileError.value !== '') errors.logo_data_url = logoFileError.value
  return errors
})

const fieldErrors = computed<Record<string, string>>(() => ({
  ...clientErrors.value,
  ...serverErrors.value,
}))

const canSave = computed(() =>
  dirty.value && !saving.value && Object.keys(clientErrors.value).length === 0,
)

const savedEmailEmpty = computed(() => {
  const source = settings.value
  if (!source) return false
  return typeof source.agency_email !== 'string' || source.agency_email.trim() === ''
})

function onLogo(value: unknown): void {
  picked.value = undefined
  const file = Array.isArray(value) ? value[0] : value
  if (!(file instanceof File)) return
  const err = logoError(file)
  if (err) {
    logoFileError.value = err
    return
  }
  logoFileError.value = ''
  const reader = new FileReader()
  reader.onload = () => {
    const result = typeof reader.result === 'string' ? reader.result : ''
    if (result === '') {
      logoFileError.value = 'The logo could not be read'
      return
    }
    form.logo_data_url = result
    serverErrors.value = {}
  }
  reader.onerror = () => {
    logoFileError.value = 'The logo could not be read'
  }
  reader.readAsDataURL(file)
}

function onLogoReject(files: File[]): void {
  picked.value = undefined
  const file = files[0]
  const err = file ? logoError(file) : null
  logoFileError.value = err ?? 'Use a PNG, JPEG or SVG image'
}

function removeLogo(): void {
  form.logo_data_url = ''
  logoFileError.value = ''
  picked.value = undefined
  serverErrors.value = {}
}

async function save(): Promise<void> {
  if (saving.value || !canSave.value) return
  const result = settingsInput(form)
  if (result.errors || !result.value) return

  saving.value = true
  serverErrors.value = {}
  try {
    const response = await unwrap(billing.PUT('/settings', { body: result.value }))
    queryCache.setQueryData(qk.settings as EntryKey, response)
    toast.add({ title: 'Settings saved', color: 'success' })
    seedFrom(response)
  } catch (err) {
    if (err instanceof ApiError) {
      if ((err.status === 400 || err.status === 422) && Object.keys(err.ui.fields).length > 0) {
        serverErrors.value = { ...err.ui.fields }
      } else {
        toast.add({ title: err.ui.message, color: 'error' })
      }
    } else {
      toast.add({ title: 'The request failed', color: 'error' })
    }
  } finally {
    saving.value = false
  }
}

function retry(): void {
  void queryCache.invalidateQueries({ key: qk.settings as EntryKey })
  seeded.value = false
}
</script>

<template>
  <UDashboardPanel id="settings">
    <template #header>
      <PageHeader title="Settings" />
    </template>

    <template #body>
      <div class="flex max-w-[560px] flex-col gap-4">
        <USkeleton v-if="isPending && !settings && !loadError" class="h-96 w-full" />

        <UAlert
          v-else-if="loadError && !settings"
          color="error"
          icon="i-lucide-circle-alert"
          title="Cannot load the settings"
          :description="loadError.ui.message"
        >
          <template #actions>
            <UButton
              color="neutral"
              variant="outline"
              size="xs"
              icon="i-lucide-refresh-cw"
              label="Retry"
              @click="retry()"
            />
          </template>
        </UAlert>

        <template v-else-if="settings">
          <UPageCard>
            <UForm :state="form" class="flex flex-col gap-4" @submit="save">
              <UFormField
                label="Agency name"
                name="agency_name"
                required
                :error="fieldErrors.agency_name"
              >
                <UInput
                  v-model="form.agency_name"
                  maxlength="200"
                  :disabled="saving"
                  class="w-full"
                />
              </UFormField>

              <UFormField
                label="Agency email"
                name="agency_email"
                required
                help="Invoices are sent here"
                :error="fieldErrors.agency_email"
              >
                <UInput
                  v-model="form.agency_email"
                  type="email"
                  maxlength="254"
                  :disabled="saving"
                  class="w-full"
                />
              </UFormField>

              <UFormField
                label="Address"
                name="agency_address"
                :error="fieldErrors.agency_address"
              >
                <UTextarea
                  v-model="form.agency_address"
                  maxlength="1000"
                  :rows="3"
                  :disabled="saving"
                  class="w-full"
                />
              </UFormField>

              <UFormField
                label="VAT number"
                name="agency_vat_number"
                :error="fieldErrors.agency_vat_number"
              >
                <UInput
                  v-model="form.agency_vat_number"
                  maxlength="50"
                  :disabled="saving"
                  class="w-full"
                />
              </UFormField>

              <UFormField
                label="Logo"
                name="logo_data_url"
                help="PNG, JPEG or SVG, up to 1 MB"
                :error="fieldErrors.logo_data_url"
              >
                <div class="flex flex-col gap-3">
                  <div v-if="form.logo_data_url" class="flex items-center gap-3">
                    <UAvatar :src="form.logo_data_url" alt="Logo preview" size="3xl" />
                    <UButton
                      type="button"
                      color="neutral"
                      variant="outline"
                      label="Remove logo"
                      :disabled="saving"
                      @click="removeLogo()"
                    />
                  </div>
                  <UFileUpload
                    :model-value="picked"
                    accept="image/png,image/jpeg,image/svg+xml"
                    icon="i-lucide-image"
                    label="Drop an image or click to choose"
                    description="PNG, JPEG or SVG · up to 1 MB"
                    reset
                    class="min-h-28"
                    @update:model-value="onLogo"
                    @reject="onLogoReject"
                  />
                </div>
              </UFormField>

              <div class="flex justify-end">
                <UButton
                  type="submit"
                  label="Save"
                  :loading="saving"
                  :disabled="!canSave || saving"
                />
              </div>
            </UForm>
          </UPageCard>

          <UAlert
            v-if="savedEmailEmpty"
            color="warning"
            icon="i-lucide-mail-warning"
            title="Invoices can't be sent until the agency email is set."
          />
        </template>
      </div>
    </template>
  </UDashboardPanel>
</template>
