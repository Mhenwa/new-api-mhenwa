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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { sideDrawerSwitchItemClassName } from '@/components/drawer-layout'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { toIntlLocale } from '@/i18n/languages'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { formatNumber } from '@/lib/format'

import type { ApiKeyFormValues } from '../lib'

export function ApiKeyChargeGuardFields() {
  const { t, i18n } = useTranslation()
  const form = useFormContext<ApiKeyFormValues>()
  const disabled = useWatch({
    control: form.control,
    name: 'charge_guard_disabled',
  })
  const requestWindow = useWatch({
    control: form.control,
    name: 'charge_guard_window',
  })
  const maximum = useWatch({ control: form.control, name: 'charge_guard_max' })
  const threshold = useWatch({
    control: form.control,
    name: 'charge_guard_threshold_dollars',
  })
  const currency = getCurrencyLabel()
  const { meta } = getCurrencyDisplay()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  // Thresholds may be below a cent; preserve the configured amount in the rule.
  const formattedThreshold = Intl.NumberFormat(locale, {
    maximumFractionDigits: 8,
  }).format(threshold)

  return (
    <>
      <FormField
        control={form.control}
        name='charge_guard_disabled'
        render={({ field }) => (
          <FormItem className={sideDrawerSwitchItemClassName()}>
            <div className='flex flex-col gap-0.5'>
              <FormLabel className='text-sm'>
                {t('Abnormal charge monitoring')}
              </FormLabel>
              <FormDescription className='text-xs'>
                {t(
                  'Automatically disable this key when repeated high charges are detected, including with unlimited quota.'
                )}
              </FormDescription>
            </div>
            <FormControl>
              <Switch
                checked={!field.value}
                onCheckedChange={(checked) => field.onChange(!checked)}
              />
            </FormControl>
          </FormItem>
        )}
      />
      <div
        role='group'
        aria-label={t('Abnormal charge monitoring settings')}
        className='grid gap-4 sm:grid-cols-2'
      >
        <FormField
          control={form.control}
          name='charge_guard_window'
          render={({ field }) => (
            <FormItem data-disabled={disabled || undefined}>
              <FormLabel>{t('Recent requests (n)')}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  type='number'
                  min={1}
                  max={1000}
                  step={1}
                  disabled={disabled}
                  onChange={(event) =>
                    field.onChange(Number(event.target.value))
                  }
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={form.control}
          name='charge_guard_max'
          render={({ field }) => (
            <FormItem data-disabled={disabled || undefined}>
              <FormLabel>{t('Allowed expensive requests (k)')}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  type='number'
                  min={0}
                  max={requestWindow - 1}
                  step={1}
                  disabled={disabled}
                  onChange={(event) =>
                    field.onChange(Number(event.target.value))
                  }
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={form.control}
          name='charge_guard_threshold_dollars'
          render={({ field }) => (
            <FormItem
              className='sm:col-span-2'
              data-disabled={disabled || undefined}
            >
              <FormLabel>
                {t('Single-request charge threshold ({{currency}})', {
                  currency,
                })}
              </FormLabel>
              <FormControl>
                <Input
                  {...field}
                  type='number'
                  min={0}
                  step={meta.kind === 'tokens' ? 1 : 'any'}
                  disabled={disabled}
                  onChange={(event) =>
                    field.onChange(Number(event.target.value))
                  }
                />
              </FormControl>
              <FormDescription>
                {t(
                  'Disable this key when more than {{k}} of its latest {{n}} requests each cost more than {{s}} {{currency}}.',
                  {
                    k: formatNumber(maximum, locale),
                    n: formatNumber(requestWindow, locale),
                    s: formattedThreshold,
                    currency,
                  }
                )}{' '}
                {t(
                  'Charges equal to the threshold do not count. You can re-enable this key or turn monitoring off on the API keys page.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      </div>
    </>
  )
}
