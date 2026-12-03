/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, test, vi } from 'vitest'

import type { ApiKey } from '../../types'

const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterContextProvider,
  RouterProvider,
} = await import('@tanstack/react-router')
const { api } = await import('@/lib/api')
const { ApiKeysProvider } = await import('../api-keys-provider')
const { ApiKeysMutateDrawer } = await import('../api-keys-mutate-drawer')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

type ApiMethod = (url: string, data?: unknown) => Promise<{ data: unknown }>
type MockableApi = {
  get: ApiMethod
  post: ApiMethod
}
type RenderedDrawer = {
  queryClient: InstanceType<typeof QueryClient>
}

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPost = apiClient.post
let renderedDrawer: RenderedDrawer | null = null

function installApiFixtures(createdPayloads: Array<Record<string, unknown>>) {
  apiClient.get = async (url) => {
    switch (url) {
      case '/api/status':
        return { data: { data: { default_use_auto_group: true } } }
      case '/api/user/models':
        return { data: { success: true, data: [] } }
      case '/api/user/self/groups':
        return {
          data: {
            success: true,
            data: {
              auto: { desc: 'Automatic routing', ratio: 'auto' },
              default: { desc: 'Standard access', ratio: 1 },
              vip: { desc: 'Priority access', ratio: 2 },
            },
          },
        }
      case '/api/token/auto-groups':
        return {
          data: {
            success: true,
            data: { groups: ['vip', 'default'], max_count: 3 },
          },
        }
      case '/api/channel-status':
        return {
          data: {
            success: true,
            data: {
              updated_at: 1,
              targets: [
                {
                  group: 'vip',
                  model: 'chat',
                  status: 'healthy',
                  source: 'probe',
                  history: {
                    observations: [
                      {
                        id: 'vip-probe',
                        source: 'probe',
                        status: 'healthy',
                        observed_at: 1,
                        order_ms: 1,
                      },
                    ],
                    real_samples: [],
                  },
                },
              ],
            },
          },
        }
      default:
        throw new Error(`Unexpected GET ${url}`)
    }
  }
  apiClient.post = async (url, data) => {
    expect(url).toBe('/api/token/')
    expect(data && typeof data === 'object').toBeTruthy()
    createdPayloads.push(data as Record<string, unknown>)
    return { data: { success: true, data: {} } }
  }
}

async function renderCreateDrawer(
  currentRow?: ApiKey,
  inheritedGroups = ['vip', 'default']
): Promise<void> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(
    ['status'],
    { default_use_auto_group: true },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-models'],
    { success: true, data: [] },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-groups'],
    {
      success: true,
      data: {
        auto: { desc: 'Automatic routing', ratio: 'auto' },
        default: { desc: 'Standard access', ratio: 1 },
        vip: { desc: 'Priority access', ratio: 2 },
      },
    },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['token-auto-groups'],
    {
      success: true,
      data: { groups: inheritedGroups, max_count: 3 },
    },
    { updatedAt: freshAt }
  )
  renderedDrawer = { queryClient }

  const rootRoute = createRootRoute()
  const keysRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/keys',
    component: () => (
      <ApiKeysProvider>
        <ApiKeysMutateDrawer
          open
          currentRow={currentRow}
          onOpenChange={() => undefined}
        />
      </ApiKeysProvider>
    ),
  })
  const statusRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/channel-status',
    component: () => <p>Group status destination</p>,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([keysRoute, statusRoute]),
    history: createMemoryHistory({ initialEntries: ['/keys'] }),
  })
  await router.load()

  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <RouterProvider router={router} />
      </I18nextProvider>
    </QueryClientProvider>
  )
  await waitFor(
    () => {
      const saveButton = findButton('Save changes', false)
      expect(saveButton).toBeEnabled()
    },
    { timeout: 1500 }
  )
}

function findButton(text: string, required: true): HTMLButtonElement
function findButton(text: string, required: false): HTMLButtonElement | null
function findButton(text: string, required = true): HTMLButtonElement | null {
  const button = screen
    .queryAllByRole<HTMLButtonElement>('button')
    .find((candidate) => candidate.textContent?.includes(text))
  if (required && !button) {
    throw new Error(`Expected button containing "${text}"`)
  }
  return button ?? null
}

function getControlByLabel(labelText: 'Name' | 'Quantity'): HTMLInputElement
function getControlByLabel(labelText: 'Fixed group'): HTMLButtonElement
function getControlByLabel(labelText: 'Auto group order'): HTMLElement
function getControlByLabel(labelText: string): HTMLElement {
  const label = [
    ...document.querySelectorAll<HTMLLabelElement>(
      'label[data-slot="form-label"]'
    ),
  ].find((candidate) => candidate.textContent?.trim() === labelText)
  if (!label) {
    throw new Error(`Expected label "${labelText}"`)
  }

  const control =
    label.control ??
    label
      .closest('[data-slot="form-item"]')
      ?.querySelector<HTMLElement>(
        '[data-slot="form-control"], input, textarea, button[role="combobox"], [role="group"]'
      )
  if (!control) {
    throw new Error(`Expected control for label "${labelText}"`)
  }
  return control
}

function changeInput(input: HTMLInputElement, value: string): void {
  fireEvent.input(input, { target: { value } })
}

function selectComboboxOption(
  trigger: HTMLButtonElement,
  optionDescription: string
): void {
  fireEvent.click(trigger)
  const option = [
    ...document.querySelectorAll<HTMLElement>('[data-slot="command-item"]'),
  ].find((candidate) => candidate.textContent?.includes(optionDescription))
  if (!option) {
    throw new Error(`Expected option containing "${optionDescription}"`)
  }
  fireEvent.click(option)
}

afterEach(() => {
  apiClient.get = originalGet
  apiClient.post = originalPost
  localStorage.clear()
  if (renderedDrawer) {
    renderedDrawer.queryClient.clear()
    renderedDrawer = null
  }
})

describe('API keys mutate drawer abnormal charge monitoring', () => {
  test('keeps the cache rule independent and saves its zero percentage threshold', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderCreateDrawer()
    changeInput(getControlByLabel('Name'), 'cache-only')
    const costRule = screen.getByRole('switch', { name: 'Usage charge rule' })
    const cacheRule = screen.getByRole('switch', {
      name: 'Cache hit rate rule',
    })
    const costWindow = screen.getByRole('spinbutton', {
      name: 'Recent requests (n)',
    })
    const cacheWindow = screen.getByRole('spinbutton', {
      name: 'Cache requests (n)',
    })
    const cacheThreshold = screen.getByRole('spinbutton', {
      name: 'Cache hit rate threshold (%)',
    })
    expect(costRule).not.toBeChecked()
    expect(cacheRule).toBeChecked()
    expect(costWindow).toBeDisabled()
    expect(cacheWindow).toBeEnabled()
    fireEvent.click(costRule)
    expect(costWindow).toBeEnabled()
    expect(cacheWindow).toBeEnabled()
    fireEvent.click(costRule)
    expect(costWindow).toBeDisabled()
    expect(cacheWindow).toBeEnabled()
    expect(
      screen.getByText(
        'When both rules are enabled, both must trigger to disable the key. If only one rule is enabled, only that rule is used. If both are off, neither rule disables the key.',
        { exact: false }
      )
    ).toBeVisible()
    fireEvent.change(cacheThreshold, { target: { value: '0' } })
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0]).toMatchObject({
      charge_guard_disabled: false,
      charge_guard_cost_disabled: true,
      charge_guard_cache_enabled: true,
      charge_guard_cache_window: 10,
      charge_guard_cache_max: 4,
      charge_guard_cache_threshold: 0,
    })
  })

  test('places monitoring below unlimited quota and keeps its default values when toggled off and on', async () => {
    installApiFixtures([])
    await renderCreateDrawer()
    const unlimited = screen.getByRole('switch', { name: 'Unlimited Quota' })
    const monitor = screen.getByRole('switch', {
      name: 'Abnormal charge monitoring',
    })
    expect(monitor).toBeChecked()
    expect(
      unlimited.compareDocumentPosition(monitor) &
        Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
    const window = screen.getByRole('spinbutton', {
      name: 'Recent requests (n)',
    })
    const maximum = screen.getByRole('spinbutton', {
      name: 'Allowed expensive requests (k)',
    })
    const threshold = screen.getByRole('spinbutton', {
      name: 'Single-request charge threshold (USD)',
    })
    const costRule = screen.getByRole('switch', { name: 'Usage charge rule' })
    const cacheRule = screen.getByRole('switch', {
      name: 'Cache hit rate rule',
    })
    const cacheWindow = screen.getByRole('spinbutton', {
      name: 'Cache requests (n)',
    })
    const cacheMaximum = screen.getByRole('spinbutton', {
      name: 'Allowed low-cache requests (k)',
    })
    const cacheThreshold = screen.getByRole('spinbutton', {
      name: 'Cache hit rate threshold (%)',
    })
    expect(costRule).not.toBeChecked()
    expect(cacheRule).toBeChecked()
    expect(window).toBeDisabled()
    expect(threshold).toBeDisabled()
    expect(cacheWindow).toBeEnabled()
    expect(cacheWindow).toHaveValue(10)
    expect(cacheMaximum).toHaveValue(4)
    expect(cacheThreshold).toHaveValue(50)
    expect(window).toHaveValue(10)
    expect(maximum).toHaveValue(4)
    expect(threshold).toHaveValue(1.5)
    expect(
      screen.getByText(
        'Disable this key when more than 4 of its latest 10 requests each cost more than 1.5 USD.',
        { exact: false }
      )
    ).toBeVisible()
    fireEvent.click(monitor)
    expect(monitor).not.toBeChecked()
    expect(window).toBeDisabled()
    expect(maximum).toBeDisabled()
    expect(threshold).toBeDisabled()
    expect(cacheWindow).toBeDisabled()
    fireEvent.click(monitor)
    expect(threshold).toBeDisabled()
    expect(cacheWindow).toBeEnabled()
    expect(threshold).toHaveValue(1.5)
  })

  test('submits edited monitoring limits and the disabled setting with unlimited quota', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderCreateDrawer()
    changeInput(getControlByLabel('Name'), 'guarded key')
    fireEvent.change(
      screen.getByRole('spinbutton', { name: 'Recent requests (n)' }),
      { target: { value: '20' } }
    )
    fireEvent.change(
      screen.getByRole('spinbutton', {
        name: 'Allowed expensive requests (k)',
      }),
      { target: { value: '2' } }
    )
    fireEvent.change(
      screen.getByRole('spinbutton', {
        name: 'Single-request charge threshold (USD)',
      }),
      { target: { value: '2.5' } }
    )
    fireEvent.click(
      screen.getByRole('switch', { name: 'Abnormal charge monitoring' })
    )
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0]).toMatchObject({
      unlimited_quota: true,
      charge_guard_disabled: true,
      charge_guard_window: 20,
      charge_guard_max: 2,
      charge_guard_threshold: 1250000,
    })
  })

  test('prevents saving an impossible expensive-request limit and marks the control invalid', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderCreateDrawer()
    changeInput(getControlByLabel('Name'), 'invalid guard')
    const maximum = screen.getByRole('spinbutton', {
      name: 'Allowed expensive requests (k)',
    })
    fireEvent.change(maximum, { target: { value: '10' } })
    fireEvent.click(findButton('Save changes', true))
    expect(
      await screen.findByText(
        'Allowed expensive requests must be a whole number from 0 to n minus 1'
      )
    ).toBeVisible()
    expect(maximum).toHaveAttribute('aria-invalid', 'true')
    expect(payloads).toHaveLength(0)
  })
})

describe('API keys mutate drawer Auto group integration', () => {
  test('supports keyboard mode selection and exposes its selected state', async () => {
    installApiFixtures([])
    await renderCreateDrawer()
    const fixed = screen.getByRole('radio', { name: 'Fixed group' })
    fireEvent.click(fixed)
    expect(fixed).toBeChecked()
    fixed.focus()
    await userEvent.keyboard('{ArrowRight}')
    expect(
      screen.getByRole('radio', { name: 'Automatic groups' })
    ).toBeChecked()
    expect(
      screen.getByRole('radiogroup', { name: 'Grouping method' })
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('combobox', { name: 'Fixed group' })
    ).not.toBeInTheDocument()
  })

  test('disables automatic routing and falls back to a fixed group when Auto permission is revoked', async () => {
    installApiFixtures([])
    await renderCreateDrawer()
    act(() =>
      renderedDrawer?.queryClient.setQueryData(['user-groups'], {
        success: true,
        data: { default: { desc: 'Standard access', ratio: 1 } },
      })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('radio', { name: 'Automatic groups' })
      ).toHaveAttribute('aria-disabled', 'true')
    )
    fireEvent.click(screen.getByRole('radio', { name: 'Automatic groups' }))
    expect(screen.getByRole('radio', { name: 'Fixed group' })).toBeChecked()
    expect(getControlByLabel('Fixed group')).toHaveTextContent('default')
  })

  test('blocks saving inherited automatic routing with no authorized global group and accepts a custom group', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    const getFixture = apiClient.get
    apiClient.get = async (url) =>
      url === '/api/token/auto-groups'
        ? { data: { success: true, data: { groups: [], max_count: 3 } } }
        : getFixture(url)
    await renderCreateDrawer(undefined, [])
    changeInput(getControlByLabel('Name'), 'custom-required')
    fireEvent.click(findButton('Save changes', true))
    expect(
      await screen.findByText(
        'No authorized groups are available in the global Auto order. Select a custom group.'
      )
    ).toBeVisible()
    expect(payloads).toHaveLength(0)
    const addGroup = getControlByLabel(
      'Auto group order'
    ).querySelector<HTMLButtonElement>('button[role="combobox"]')
    if (!addGroup) throw new Error('Expected custom group picker')
    selectComboboxOption(addGroup, 'Priority access')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0]?.auto_groups).toEqual(['vip'])
  })

  test('shows numeric errors beside their controls and saves after valid values are entered', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderCreateDrawer()
    changeInput(getControlByLabel('Name'), 'validated-key')
    const timeout = screen.getByRole('spinbutton', {
      name: 'First response timeout (seconds)',
    })
    const interval = screen.getByRole('spinbutton', {
      name: 'Request association interval (seconds)',
    })
    fireEvent.change(timeout, { target: { value: '0' } })
    fireEvent.change(interval, { target: { value: '86401' } })
    fireEvent.click(findButton('Save changes', true))
    expect(
      await screen.findByText(
        'First response timeout must be a whole number between 1 and 3600 seconds'
      )
    ).toBeVisible()
    expect(
      screen.getByText(
        'Request association interval must be a whole number between 1 and 86400 seconds'
      )
    ).toBeVisible()
    expect(timeout).toHaveAttribute('aria-invalid', 'true')
    expect(interval).toHaveAttribute('aria-invalid', 'true')
    expect(payloads).toHaveLength(0)
    fireEvent.change(timeout, { target: { value: '1' } })
    fireEvent.change(interval, { target: { value: '86400' } })
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
  })

  test('shows legacy compatibility without updating until the user saves the new automatic settings', async () => {
    installApiFixtures([])
    const legacy: ApiKey = {
      id: 1,
      name: 'legacy-auto',
      key: '',
      status: 1,
      remain_quota: 0,
      used_quota: 0,
      unlimited_quota: true,
      expired_time: -1,
      created_time: 1,
      accessed_time: 0,
      group: 'auto',
      auto_groups: [],
      cross_group_retry: false,
      model_limits_enabled: false,
      model_limits: '',
      allow_ips: '',
      allow_user_quota_query: true,
    }
    const getFixture = apiClient.get
    apiClient.get = async (url) =>
      url === '/api/token/1'
        ? { data: { success: true, data: legacy } }
        : getFixture(url)
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    await renderCreateDrawer(legacy)
    expect(screen.getByRole('status')).toHaveTextContent(
      'This key keeps its legacy Auto behavior until you save.'
    )
    expect(
      screen.getByRole('spinbutton', {
        name: 'First response timeout (seconds)',
      })
    ).toHaveValue(60)
    expect(
      screen.getByRole('spinbutton', {
        name: 'Request association interval (seconds)',
      })
    ).toHaveValue(300)
    expect(put).not.toHaveBeenCalled()
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/token/',
        expect.objectContaining({
          id: 1,
          auto_group_timeout_seconds: 60,
          auto_group_affinity_seconds: 300,
          cross_group_retry: true,
        })
      )
    )
  })

  test('shows automatic routing defaults, saves changed seconds, and provides no retry opt-out', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderCreateDrawer()

    expect(
      screen.getByRole('radio', { name: 'Automatic groups' })
    ).toBeChecked()
    expect(
      screen.getByRole('spinbutton', {
        name: 'First response timeout (seconds)',
      })
    ).toHaveValue(60)
    expect(
      screen.getByRole('spinbutton', {
        name: 'Request association interval (seconds)',
      })
    ).toHaveValue(300)
    expect(
      screen.getByText(
        'Automatic switching stops after output starts. Stateful WebSocket sessions and accepted asynchronous tasks are not replayed.'
      )
    ).toBeVisible()
    expect(
      screen.queryByRole('switch', { name: 'Cross-group retry' })
    ).not.toBeInTheDocument()
    fireEvent.change(
      screen.getByRole('spinbutton', {
        name: 'First response timeout (seconds)',
      }),
      { target: { value: '90' } }
    )
    fireEvent.change(
      screen.getByRole('spinbutton', {
        name: 'Request association interval (seconds)',
      }),
      { target: { value: '600' } }
    )
    changeInput(getControlByLabel('Name'), 'timed-key')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0]).toMatchObject({
      auto_group_timeout_seconds: 90,
      auto_group_affinity_seconds: 600,
      cross_group_retry: true,
    })
  })

  test('clears automatic fields when the fixed mode is saved and retains the fixed choice between mode switches', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderCreateDrawer()
    fireEvent.click(screen.getByRole('radio', { name: 'Fixed group' }))
    selectComboboxOption(getControlByLabel('Fixed group'), 'Priority access')
    fireEvent.click(screen.getByRole('radio', { name: 'Automatic groups' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Fixed group' }))
    expect(getControlByLabel('Fixed group')).toHaveTextContent('vip')
    expect(
      screen.queryByRole('spinbutton', {
        name: 'First response timeout (seconds)',
      })
    ).not.toBeInTheDocument()
    changeInput(getControlByLabel('Name'), 'fixed-key')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0]).toMatchObject({
      group: 'vip',
      auto_groups: [],
      auto_group_timeout_seconds: 0,
      auto_group_affinity_seconds: 0,
      cross_group_retry: false,
    })
  })

  test('shows monitored group status and opens the group status page', async () => {
    installApiFixtures([])
    await renderCreateDrawer()

    fireEvent.click(screen.getByRole('radio', { name: 'Fixed group' }))
    selectComboboxOption(getControlByLabel('Fixed group'), 'Priority access')
    expect(await screen.findByText('Healthy')).toBeInTheDocument()
    expect(
      await screen.findByText('Observed success rate: 100%')
    ).toBeInTheDocument()

    const statusLink = screen.getByRole('link', { name: 'View group status' })
    expect(statusLink).toHaveAttribute('href', '/channel-status')
    fireEvent.click(statusLink)
    expect(
      await screen.findByText('Group status destination')
    ).toBeInTheDocument()
  })

  test('inherits the root Auto order and sends an empty override for every batch-created key', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    expect(
      screen.getByRole('radio', { name: 'Automatic groups' })
    ).toBeChecked()
    expect(
      document.body.textContent?.includes(
        'Using the complete global Auto order (2 groups)'
      )
    ).toBe(true)
    expect(
      [
        ...document.querySelectorAll('[data-slot="global-auto-order-name"]'),
      ].map((item) => item.textContent)
    ).toEqual(['vip', 'default'])
    expect(findButton('Restore global Auto', true).disabled).toBe(true)

    changeInput(getControlByLabel('Name'), 'batch')
    changeInput(getControlByLabel('Quantity'), '2')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(2))

    expect(createdPayloads.length).toBe(2)
    expect(createdPayloads[0]?.name).toBe('batch')
    for (const payload of createdPayloads) {
      expect(payload.group).toBe('auto')
      expect(payload.auto_groups).toEqual([])
      expect(payload.cross_group_retry).toBe(true)
      expect(payload.auto_group_timeout_seconds).toBe(60)
      expect(payload.auto_group_affinity_seconds).toBe(300)
    }
  })

  test('preserves an unsaved custom order and mode after Auto to ordinary to Auto changes', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    const autoOrderControl = getControlByLabel('Auto group order')
    const addGroupTrigger = autoOrderControl.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    if (!addGroupTrigger) {
      throw new Error('Expected Auto group order combobox')
    }
    selectComboboxOption(addGroupTrigger, 'Priority access')

    expect(
      document.querySelector('button[aria-label="Remove vip"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    fireEvent.click(screen.getByRole('radio', { name: 'Fixed group' }))
    selectComboboxOption(getControlByLabel('Fixed group'), 'Standard access')
    expect(document.querySelector('button[aria-label="Remove vip"]')).toBe(null)
    fireEvent.click(screen.getByRole('radio', { name: 'Automatic groups' }))

    expect(
      document.querySelector('button[aria-label="Remove vip"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    changeInput(getControlByLabel('Name'), 'custom')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.auto_groups).toEqual(['vip'])
  })
})

describe('API key expiry across editing sessions', () => {
  test.each(['close', 'save'] as const)(
    'keeps an uncached key non-expiring after %s of a key with an expiry',
    async (finish) => {
      installApiFixtures([])
      const first: ApiKey = {
        id: 1,
        name: 'expiring',
        key: '',
        status: 1,
        remain_quota: 0,
        used_quota: 0,
        unlimited_quota: true,
        expired_time: 2000000000,
        created_time: 1,
        accessed_time: 0,
        group: 'default',
        auto_groups: [],
        cross_group_retry: false,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
        allow_user_quota_query: true,
      }
      const second = { ...first, id: 2, name: 'non-expiring', expired_time: -1 }
      let resolveDetail!: (value: { data: unknown }) => void
      const detail = new Promise<{ data: unknown }>((resolve) => {
        resolveDetail = resolve
      })
      const getFixture = apiClient.get
      const get = vi.spyOn(apiClient, 'get').mockImplementation((url) => {
        if (url === '/api/token/1') {
          return Promise.resolve({ data: { success: true, data: first } })
        }
        if (url === '/api/token/2') return detail
        return getFixture(url)
      })
      const put = vi
        .spyOn(api, 'put')
        .mockResolvedValue({ data: { success: true } })
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
      renderedDrawer = { queryClient }
      const close = vi.fn()
      const rootRoute = createRootRoute()
      const router = createRouter({
        routeTree: rootRoute.addChildren([
          createRoute({
            getParentRoute: () => rootRoute,
            path: '/keys',
          }),
          createRoute({
            getParentRoute: () => rootRoute,
            path: '/channel-status',
          }),
        ]),
        history: createMemoryHistory({ initialEntries: ['/keys'] }),
      })
      await router.load()
      const tree = (currentRow: ApiKey, open: boolean) => (
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <RouterContextProvider router={router}>
              <ApiKeysProvider>
                <ApiKeysMutateDrawer
                  open={open}
                  currentRow={currentRow}
                  onOpenChange={close}
                />
              </ApiKeysProvider>
            </RouterContextProvider>
          </I18nextProvider>
        </QueryClientProvider>
      )
      const view = render(tree(first, true))
      await waitFor(() =>
        expect(findButton('Save changes', true)).toBeEnabled()
      )
      await waitFor(() => expect(screen.getByLabelText('Time')).toBeEnabled())

      if (finish === 'save') {
        fireEvent.click(findButton('Save changes', true))
        await waitFor(() => expect(put).toHaveBeenCalled())
        expect(put.mock.calls[0][1]).toMatchObject({
          id: 1,
          expired_time: 2000000000,
        })
      } else {
        fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0])
      }
      await waitFor(() => expect(close.mock.calls[0]?.[0]).toBe(false))
      view.rerender(tree(first, false))
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
      view.rerender(tree(second, true))
      await waitFor(() => expect(get).toHaveBeenCalledWith('/api/token/2'))
      expect(findButton('Save changes', true)).toBeDisabled()
      await act(async () =>
        resolveDetail({ data: { success: true, data: second } })
      )
      await waitFor(() =>
        expect(findButton('Save changes', true)).toBeEnabled()
      )
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() =>
        expect(put).toHaveBeenLastCalledWith(
          '/api/token/',
          expect.objectContaining({ id: 2, expired_time: -1 })
        )
      )
    }
  )

  test.each(['Never', 'Clear'])(
    'submits a non-expiring key when its date is cleared with %s',
    async (action) => {
      const payloads: Array<Record<string, unknown>> = []
      installApiFixtures(payloads)
      await renderCreateDrawer()
      changeInput(getControlByLabel('Name'), 'no-expiry')
      fireEvent.click(screen.getByRole('button', { name: '1 Month' }))
      expect(screen.getByLabelText('Time')).toBeEnabled()
      fireEvent.click(screen.getByRole('button', { name: action }))
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() => expect(payloads).toHaveLength(1))
      expect(payloads[0]?.expired_time).toBe(-1)
    }
  )
})

describe('API keys mutate drawer user quota query switch', () => {
  test('sends false for a new key after the switch, which starts on, is turned off', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    fireEvent.click(findButton('Advanced Settings', true))
    const quotaQuerySwitch = await screen.findByRole('switch', {
      name: 'Allow querying user quota',
    })
    expect(quotaQuerySwitch).toBeChecked()
    fireEvent.click(quotaQuerySwitch)
    expect(quotaQuerySwitch).not.toBeChecked()

    changeInput(getControlByLabel('Name'), 'no-user-quota')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.allow_user_quota_query).toBe(false)
  })
})
