<script setup lang="ts">
import type { TabsItem } from '@nuxt/ui'

/**
 * Data: the agency's usual read-only queries and the relationship
 * explorer, one tab each. The tab lives in `?tab=` (default `active`) and
 * only the open tab's component is mounted, so no other report loads its
 * data. Each tab keeps its own filters and paging in the route too.
 */

const TAB_VALUES = ['active', 'engineers', 'fees', 'subscriptions', 'chase', 'relationships'] as const
type DataTab = typeof TAB_VALUES[number]

const route = useRoute()
const router = useRouter()

const tab = computed<DataTab>(() =>
  TAB_VALUES.includes(route.query.tab as DataTab) ? route.query.tab as DataTab : 'active',
)

const activeTab = computed<string>({
  get: () => tab.value,
  set: (value: string | number) => {
    const next = TAB_VALUES.includes(value as DataTab) ? value as DataTab : 'active'
    void router.replace({
      query: {
        ...route.query,
        tab: next === 'active' ? undefined : next,
        page: undefined,
      },
    })
  },
})

const tabs: TabsItem[] = [
  { label: 'Active placements', value: 'active' },
  { label: 'Engineers at a client', value: 'engineers' },
  { label: 'Fees due', value: 'fees' },
  { label: 'Subscriptions due', value: 'subscriptions' },
  { label: 'Chase list', value: 'chase' },
  { label: 'Relationships', value: 'relationships' },
]
</script>

<template>
  <UDashboardPanel id="data">
    <template #header>
      <PageHeader title="Reports" />
      <ListToolbar>
        <template #left>
          <UTabs v-model="activeTab" :items="tabs" :content="false" />
        </template>
      </ListToolbar>
    </template>

    <template #body>
      <ActivePlacementsReport v-if="tab === 'active'" />
      <EngineersReport v-else-if="tab === 'engineers'" />
      <FeesDueReport v-else-if="tab === 'fees'" />
      <SubscriptionsDueReport v-else-if="tab === 'subscriptions'" />
      <ChaseListReport v-else-if="tab === 'chase'" />
      <RelationshipsExplorer v-else />
    </template>
  </UDashboardPanel>
</template>
