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
import { z } from 'zod'

import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import { DEFAULT_GROUP } from '../constants'
import type { ApiKey, ApiKeyFormData } from '../types'

// ============================================================================
// Form Schema
// ============================================================================

export function getApiKeyFormSchema(
  t: TFunction,
  maxAutoGroups = 5,
  inheritedAutoGroupCount?: number
) {
  const autoGroupLimit =
    Number.isInteger(maxAutoGroups) && maxAutoGroups > 0 ? maxAutoGroups : 5

  return z
    .object({
      name: z.string().min(1, t('Please enter a name')),
      remain_quota_dollars: z.number().optional(),
      expired_time: z.date().nullable(),
      unlimited_quota: z.boolean(),
      charge_guard_disabled: z.boolean(),
      charge_guard_cost_disabled: z.boolean(),
      charge_guard_window: z.number({
        error: t('Please enter a valid number'),
      }),
      charge_guard_max: z.number({ error: t('Please enter a valid number') }),
      charge_guard_threshold_dollars: z.number({
        error: t('Please enter a valid number'),
      }),
      charge_guard_cache_enabled: z.boolean(),
      charge_guard_cache_window: z.number({
        error: t('Please enter a valid number'),
      }),
      charge_guard_cache_max: z.number({
        error: t('Please enter a valid number'),
      }),
      charge_guard_cache_threshold: z.number({
        error: t('Please enter a valid number'),
      }),
      model_limits: z.array(z.string()),
      allow_ips: z.string().optional(),
      allow_user_quota_query: z.boolean(),
      group: z.string().optional(),
      auto_groups_mode: z.enum(['inherit', 'custom']),
      auto_groups: z.array(z.string()),
      auto_group_timeout_seconds: z.number(),
      auto_group_affinity_seconds: z.number(),
      cross_group_retry: z.boolean().optional(),
      tokenCount: z.number().min(1).optional(),
    })
    .superRefine((data, ctx) => {
      if (
        !Number.isInteger(data.charge_guard_window) ||
        data.charge_guard_window < 1 ||
        data.charge_guard_window > 1000
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['charge_guard_window'],
          message: t(
            'Request window must be a whole number between 1 and 1000'
          ),
        })
      }
      if (
        !Number.isInteger(data.charge_guard_max) ||
        data.charge_guard_max < 0 ||
        data.charge_guard_max >= data.charge_guard_window
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['charge_guard_max'],
          message: t(
            'Allowed expensive requests must be a whole number from 0 to n minus 1'
          ),
        })
      }
      const threshold = parseQuotaFromDollars(
        data.charge_guard_threshold_dollars
      )
      if (
        data.charge_guard_threshold_dollars <= 0 ||
        !Number.isSafeInteger(threshold) ||
        threshold < 1 ||
        threshold > 2147483647
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['charge_guard_threshold_dollars'],
          message: t(
            'Charge threshold must convert to between 1 and 2147483647 quota units'
          ),
        })
      }
      if (
        !Number.isInteger(data.charge_guard_cache_window) ||
        data.charge_guard_cache_window < 1 ||
        data.charge_guard_cache_window > 1000
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['charge_guard_cache_window'],
          message: t(
            'Cache request window must be a whole number between 1 and 1000'
          ),
        })
      }
      if (
        !Number.isInteger(data.charge_guard_cache_max) ||
        data.charge_guard_cache_max < 0 ||
        data.charge_guard_cache_max >= data.charge_guard_cache_window
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['charge_guard_cache_max'],
          message: t(
            'Allowed low-cache requests must be a whole number from 0 to n minus 1'
          ),
        })
      }
      if (
        !Number.isFinite(data.charge_guard_cache_threshold) ||
        data.charge_guard_cache_threshold < 0 ||
        data.charge_guard_cache_threshold > 100
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['charge_guard_cache_threshold'],
          message: t('Cache hit rate threshold must be between 0 and 100'),
        })
      }
      if (data.group === 'auto') {
        if (
          data.auto_groups_mode === 'inherit' &&
          inheritedAutoGroupCount === 0
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t(
              'No authorized groups are available in the global Auto order. Select a custom group.'
            ),
          })
        }

        if (
          data.auto_groups_mode === 'custom' &&
          data.auto_groups.length === 0
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t(
              'Select at least one Auto group or restore global Auto.'
            ),
          })
        }

        if (data.auto_groups.length > autoGroupLimit) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Select at most {{max}} Auto groups', {
              max: autoGroupLimit,
            }),
          })
        }

        if (new Set(data.auto_groups).size !== data.auto_groups.length) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Auto groups must not contain duplicates'),
          })
        }

        if (
          !Number.isInteger(data.auto_group_timeout_seconds) ||
          data.auto_group_timeout_seconds < 1 ||
          data.auto_group_timeout_seconds > 3600
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_group_timeout_seconds'],
            message: t(
              'First response timeout must be a whole number between 1 and 3600 seconds'
            ),
          })
        }
        if (
          !Number.isInteger(data.auto_group_affinity_seconds) ||
          data.auto_group_affinity_seconds < 1 ||
          data.auto_group_affinity_seconds > 86400
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_group_affinity_seconds'],
            message: t(
              'Request association interval must be a whole number between 1 and 86400 seconds'
            ),
          })
        }
      }

      if (data.unlimited_quota) {
        return
      }

      if (
        data.remain_quota_dollars === undefined ||
        data.remain_quota_dollars < 0
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['remain_quota_dollars'],
          message: t('Quota must be zero or greater'),
        })
      }
    })
}

export type ApiKeyFormValues = z.infer<ReturnType<typeof getApiKeyFormSchema>>

// ============================================================================
// Form Defaults
// ============================================================================

export const API_KEY_FORM_DEFAULT_VALUES: ApiKeyFormValues = {
  name: '',
  remain_quota_dollars: 10,
  expired_time: null,
  unlimited_quota: true,
  charge_guard_disabled: false,
  charge_guard_cost_disabled: true,
  charge_guard_window: 10,
  charge_guard_max: 4,
  charge_guard_threshold_dollars: 1.5,
  charge_guard_cache_enabled: true,
  charge_guard_cache_window: 10,
  charge_guard_cache_max: 4,
  charge_guard_cache_threshold: 50,
  model_limits: [],
  allow_ips: '',
  allow_user_quota_query: true,
  group: DEFAULT_GROUP,
  auto_groups_mode: 'inherit',
  auto_groups: [],
  auto_group_timeout_seconds: 60,
  auto_group_affinity_seconds: 300,
  cross_group_retry: true,
  tokenCount: 1,
}

export function getApiKeyFormDefaultValues(
  defaultUseAutoGroup: boolean
): ApiKeyFormValues {
  return {
    ...API_KEY_FORM_DEFAULT_VALUES,
    group: defaultUseAutoGroup ? 'auto' : DEFAULT_GROUP,
    auto_groups_mode: 'inherit',
    auto_groups: [],
    charge_guard_threshold_dollars: quotaUnitsToDollars(750000),
    cross_group_retry: defaultUseAutoGroup,
  }
}

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Transform form data to API payload
 */
export function transformFormDataToPayload(
  data: ApiKeyFormValues
): ApiKeyFormData {
  return {
    name: data.name,
    remain_quota: data.unlimited_quota
      ? 0
      : parseQuotaFromDollars(data.remain_quota_dollars || 0),
    expired_time: data.expired_time
      ? Math.floor(data.expired_time.getTime() / 1000)
      : -1,
    unlimited_quota: data.unlimited_quota,
    charge_guard_disabled: data.charge_guard_disabled,
    charge_guard_cost_disabled: data.charge_guard_cost_disabled,
    charge_guard_window: data.charge_guard_window,
    charge_guard_max: data.charge_guard_max,
    charge_guard_threshold: parseQuotaFromDollars(
      data.charge_guard_threshold_dollars
    ),
    charge_guard_cache_enabled: data.charge_guard_cache_enabled,
    charge_guard_cache_window: data.charge_guard_cache_window,
    charge_guard_cache_max: data.charge_guard_cache_max,
    charge_guard_cache_threshold: data.charge_guard_cache_threshold,
    model_limits_enabled: data.model_limits.length > 0,
    model_limits: data.model_limits.join(','),
    allow_ips: data.allow_ips || '',
    allow_user_quota_query: data.allow_user_quota_query,
    group: data.group || '',
    auto_groups:
      data.group === 'auto' && data.auto_groups_mode === 'custom'
        ? data.auto_groups
        : [],
    cross_group_retry: data.group === 'auto',
    auto_group_timeout_seconds:
      data.group === 'auto' ? data.auto_group_timeout_seconds : 0,
    auto_group_affinity_seconds:
      data.group === 'auto' ? data.auto_group_affinity_seconds : 0,
  }
}

/**
 * Transform API key data to form defaults
 */
export function transformApiKeyToFormDefaults(
  apiKey: ApiKey,
  availableAutoGroups: string[] = [],
  maxAutoGroups = 5
): ApiKeyFormValues {
  const availableSet = new Set(availableAutoGroups)
  const storedAutoGroups = apiKey.auto_groups ?? []
  const autoGroups = storedAutoGroups
    .filter((group) => availableSet.has(group))
    .slice(0, Math.max(0, maxAutoGroups))
  const autoGroupsMode = storedAutoGroups.length > 0 ? 'custom' : 'inherit'

  return {
    name: apiKey.name,
    remain_quota_dollars: apiKey.unlimited_quota
      ? 0
      : quotaUnitsToDollars(apiKey.remain_quota),
    expired_time:
      apiKey.expired_time > 0 ? new Date(apiKey.expired_time * 1000) : null,
    unlimited_quota: apiKey.unlimited_quota,
    charge_guard_disabled: apiKey.charge_guard_disabled ?? false,
    // An older server may omit the new fields; keep that legacy key's policy
    // unchanged instead of silently enabling a new monitor during an edit.
    charge_guard_cost_disabled: apiKey.charge_guard_cost_disabled ?? false,
    charge_guard_window: apiKey.charge_guard_window ?? 10,
    charge_guard_max: apiKey.charge_guard_max ?? 4,
    charge_guard_threshold_dollars:
      apiKey.charge_guard_threshold === undefined
        ? quotaUnitsToDollars(750000)
        : quotaUnitsToDollars(apiKey.charge_guard_threshold),
    charge_guard_cache_enabled: apiKey.charge_guard_cache_enabled ?? false,
    charge_guard_cache_window: apiKey.charge_guard_cache_window ?? 10,
    charge_guard_cache_max: apiKey.charge_guard_cache_max ?? 4,
    charge_guard_cache_threshold: apiKey.charge_guard_cache_threshold ?? 50,
    model_limits: apiKey.model_limits
      ? apiKey.model_limits.split(',').filter(Boolean)
      : [],
    allow_ips: apiKey.allow_ips || '',
    allow_user_quota_query: !!apiKey.allow_user_quota_query,
    group: apiKey.group || DEFAULT_GROUP,
    auto_groups_mode: autoGroupsMode,
    auto_groups: autoGroups,
    auto_group_timeout_seconds: apiKey.auto_group_timeout_seconds || 60,
    auto_group_affinity_seconds: apiKey.auto_group_affinity_seconds || 300,
    cross_group_retry: !!apiKey.cross_group_retry,
    tokenCount: 1,
  }
}
