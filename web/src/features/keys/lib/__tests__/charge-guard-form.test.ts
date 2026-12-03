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
import type { TFunction } from 'i18next'
import { afterEach, describe, expect, test } from 'vitest'

import { useSystemConfigStore } from '@/stores/system-config-store'

import { apiKeySchema } from '../../types'
import {
  getApiKeyFormDefaultValues,
  getApiKeyFormSchema,
  transformApiKeyToFormDefaults,
  transformFormDataToPayload,
} from '../api-key-form'

const t = ((key: string) => key) as TFunction
const originalConfig = useSystemConfigStore.getState().config

afterEach(() => {
  useSystemConfigStore.getState().setConfig(originalConfig)
  localStorage.clear()
})

describe('API key abnormal charge monitoring form', () => {
  test('defaults to cache-only monitoring with a 10-request window and 50 percent threshold', () => {
    const defaults = getApiKeyFormDefaultValues(false)
    expect(defaults).toMatchObject({
      charge_guard_disabled: false,
      charge_guard_cost_disabled: true,
      charge_guard_window: 10,
      charge_guard_max: 4,
      charge_guard_threshold_dollars: 1.5,
      charge_guard_cache_enabled: true,
      charge_guard_cache_window: 10,
      charge_guard_cache_max: 4,
      charge_guard_cache_threshold: 50,
    })
    expect(transformFormDataToPayload(defaults)).toMatchObject({
      charge_guard_disabled: false,
      charge_guard_cost_disabled: true,
      charge_guard_window: 10,
      charge_guard_max: 4,
      charge_guard_threshold: 750000,
      charge_guard_cache_enabled: true,
      charge_guard_cache_window: 10,
      charge_guard_cache_max: 4,
      charge_guard_cache_threshold: 50,
    })
  })

  test('preserves omitted branch settings for legacy keys and round-trips saved policies', () => {
    const legacy = apiKeySchema.parse({
      id: 1,
      name: 'key',
      key: '',
      status: 1,
      remain_quota: 0,
      used_quota: 0,
      unlimited_quota: true,
      expired_time: -1,
      created_time: 1,
      accessed_time: 0,
      model_limits_enabled: false,
    })
    expect(transformApiKeyToFormDefaults(legacy)).toMatchObject({
      charge_guard_disabled: false,
      charge_guard_cost_disabled: false,
      charge_guard_cache_enabled: false,
      charge_guard_window: 10,
      charge_guard_max: 4,
      charge_guard_threshold_dollars: 1.5,
    })

    useSystemConfigStore.getState().setConfig({
      currency: {
        ...originalConfig.currency,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 7,
      },
    })
    expect(
      getApiKeyFormDefaultValues(false).charge_guard_threshold_dollars
    ).toBe(10.5)
    expect(
      transformApiKeyToFormDefaults(legacy).charge_guard_threshold_dollars
    ).toBe(10.5)
    const defaults = transformApiKeyToFormDefaults({
      ...legacy,
      charge_guard_disabled: true,
      charge_guard_window: 20,
      charge_guard_max: 0,
      charge_guard_threshold: 250000,
    })
    expect(defaults.charge_guard_threshold_dollars).toBe(3.5)
    expect(transformFormDataToPayload(defaults)).toMatchObject({
      charge_guard_disabled: true,
      charge_guard_window: 20,
      charge_guard_max: 0,
      charge_guard_threshold: 250000,
    })
  })

  test('uses raw quota units for token-only display without changing the stored threshold', () => {
    useSystemConfigStore.getState().setConfig({
      currency: { ...originalConfig.currency, quotaDisplayType: 'TOKENS' },
    })
    const defaults = getApiKeyFormDefaultValues(false)
    expect(defaults.charge_guard_threshold_dollars).toBe(750000)
    expect(transformFormDataToPayload(defaults).charge_guard_threshold).toBe(
      750000
    )
  })

  test('round-trips an independent cache rule with an explicit zero threshold', () => {
    const key = apiKeySchema.parse({
      id: 1,
      name: 'cache-only',
      key: '',
      status: 1,
      remain_quota: 0,
      used_quota: 0,
      unlimited_quota: true,
      expired_time: -1,
      created_time: 1,
      accessed_time: 0,
      model_limits_enabled: false,
      charge_guard_cost_disabled: true,
      charge_guard_cache_enabled: true,
      charge_guard_cache_window: 20,
      charge_guard_cache_max: 0,
      charge_guard_cache_threshold: 0,
    })
    const defaults = transformApiKeyToFormDefaults(key)
    expect(getApiKeyFormSchema(t).safeParse(defaults).success).toBe(true)
    expect(transformFormDataToPayload(defaults)).toMatchObject({
      charge_guard_cost_disabled: true,
      charge_guard_cache_enabled: true,
      charge_guard_cache_window: 20,
      charge_guard_cache_max: 0,
      charge_guard_cache_threshold: 0,
    })
  })

  test('accepts decimal cache percentages without currency conversion', () => {
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...originalConfig.currency,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 7,
      },
    })
    const defaults = {
      ...getApiKeyFormDefaultValues(false),
      name: 'decimal-cache',
      charge_guard_cache_enabled: true,
      charge_guard_cache_threshold: 96.9,
    }
    expect(getApiKeyFormSchema(t).safeParse(defaults).success).toBe(true)
    expect(
      transformFormDataToPayload(defaults).charge_guard_cache_threshold
    ).toBe(96.9)
  })

  test.each([
    ['charge_guard_window', 0],
    ['charge_guard_window', 1001],
    ['charge_guard_window', 2.5],
    ['charge_guard_max', -1],
    ['charge_guard_max', 10],
    ['charge_guard_max', 1.5],
    ['charge_guard_threshold_dollars', 0],
    ['charge_guard_threshold_dollars', -1],
    ['charge_guard_threshold_dollars', 0.0000001],
    ['charge_guard_threshold_dollars', 5000],
    ['charge_guard_threshold_dollars', Number.NaN],
    ['charge_guard_threshold_dollars', Number.POSITIVE_INFINITY],
    ['charge_guard_cache_window', 0],
    ['charge_guard_cache_window', 1001],
    ['charge_guard_cache_window', 2.5],
    ['charge_guard_cache_max', -1],
    ['charge_guard_cache_max', 10],
    ['charge_guard_cache_max', 1.5],
    ['charge_guard_cache_threshold', -0.1],
    ['charge_guard_cache_threshold', 100.1],
    ['charge_guard_cache_threshold', Number.NaN],
    ['charge_guard_cache_threshold', Number.POSITIVE_INFINITY],
  ])(
    'rejects invalid %s value %s even with unlimited quota',
    (field, value) => {
      const result = getApiKeyFormSchema(t).safeParse({
        ...getApiKeyFormDefaultValues(false),
        name: 'guarded key',
        [field]: value,
      })
      expect(result.success).toBe(false)
      if (result.success) return
      expect(result.error.issues.some((issue) => issue.path[0] === field)).toBe(
        true
      )
    }
  )
})
