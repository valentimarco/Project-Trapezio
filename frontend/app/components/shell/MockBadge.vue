<script setup lang="ts">
/**
 * The "Mock billing" badge of the sidebar footer: visible only while
 * the mock flag is on, it names the one piece of mock state the user
 * can act on — "Reset mock data" puts the seeded fixtures back and
 * reloads, so the scripted scenarios replay from their start.
 *
 * `app/mocks/db` is imported on demand (only on that click): with the
 * flag off nothing from `app/mocks` ships or executes.
 */
const enabled = String(useRuntimeConfig().public.mockBilling) === 'true'

async function resetMockData() {
  const { resetDb } = await import('~/mocks/db')
  resetDb()
  location.reload()
}

const items = [[
  {
    label: 'Reset mock data',
    icon: 'i-lucide-rotate-ccw',
    onSelect: () => {
      void resetMockData()
    },
  },
]]
</script>

<template>
  <UDropdownMenu v-if="enabled" :items="items">
    <UBadge color="warning" variant="subtle" icon="i-lucide-flask-conical" class="cursor-pointer">
      Mock billing
    </UBadge>
  </UDropdownMenu>
</template>
