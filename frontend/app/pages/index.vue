<template>
  <UDashboardPanel id="home">
    <template #header>
      <PageHeader title="Home" />
    </template>

    <template #body>
      <div class="flex flex-col gap-6">
        <StatCards />

        <div class="grid items-start gap-6 lg:grid-cols-[2fr_1fr]">
          <NeedsYouCard />
          <div class="flex flex-col gap-6">
            <LastRunCard />
            <SinceLastVisit />
          </div>
        </div>
      </div>
    </template>
  </UDashboardPanel>
</template>
