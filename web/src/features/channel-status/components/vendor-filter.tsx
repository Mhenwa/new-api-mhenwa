/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { Building2, Check, FolderOpen, LayoutGrid } from 'lucide-react'
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { IconBadge } from '@/components/ui/icon-badge'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { getLobeIcon, getLobeIconNames } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'

const brandNames = new Map(
  getLobeIconNames().map((name) => [name.toLowerCase(), name])
)

function VendorIcons(props: { vendor?: string }) {
  if (props.vendor === undefined) {
    return (
      <IconBadge size='lg' tone='primary'>
        <LayoutGrid />
      </IconBadge>
    )
  }
  if (!props.vendor) {
    return (
      <IconBadge size='lg'>
        <FolderOpen />
      </IconBadge>
    )
  }

  const name = props.vendor.trim().toLowerCase()
  let brands: string[]
  switch (name) {
    case 'anthropic':
    case 'claude':
      brands = ['Claude.Color']
      break
    case 'openai':
      brands = ['OpenAI']
      break
    case '国产模型':
    case '國產模型':
      brands = ['DeepSeek.Color', 'Kimi.Color']
      break
    case '其他':
    case '其它':
    case 'other':
      brands = ['Gemini.Color', 'Grok']
      break
    default: {
      const brand = brandNames.get(`${name}.color`) ?? brandNames.get(name)
      if (!brand) {
        return (
          <IconBadge size='lg'>
            <Building2 />
          </IconBadge>
        )
      }
      brands = [brand]
    }
  }

  return brands.map((brand) => (
    <IconBadge
      key={brand}
      size='lg'
      className={cn(
        'bg-muted/70 text-foreground [&>svg]:size-6',
        brand === 'OpenAI' &&
          'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
        brand === 'Kimi.Color' && 'bg-slate-800'
      )}
    >
      {getLobeIcon(brand, 24)}
    </IconBadge>
  ))
}

export function VendorFilter(props: {
  vendors: string[]
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const groupId = useId()

  return (
    <div className='space-y-2'>
      <p id={groupId} className='text-sm font-medium'>
        {t('Group vendor')}
      </p>
      <RadioGroup
        value={props.value}
        onValueChange={props.onChange}
        aria-labelledby={groupId}
        className='grid-cols-2 gap-2 sm:flex sm:flex-wrap'
      >
        {[undefined, ...props.vendors].map((vendor, index) => {
          const value = vendor === undefined ? '' : `vendor:${vendor}`
          const label =
            vendor === undefined
              ? t('All vendors')
              : vendor || t('Unassigned vendor')
          const id = `${groupId}-${index}`
          return (
            <Label
              key={value}
              htmlFor={id}
              className='bg-card has-focus-visible:outline-ring relative h-22 min-w-0 cursor-pointer flex-col justify-center gap-2 rounded-2xl border px-2 text-center transition-colors hover:border-teal-500/60 has-focus-visible:outline-2 has-focus-visible:outline-offset-3 has-data-checked:border-teal-600 has-data-checked:bg-teal-500/5 has-data-checked:ring-1 has-data-checked:ring-teal-600 sm:h-[108px] sm:grow sm:basis-[138px] dark:has-data-checked:border-teal-400 dark:has-data-checked:ring-teal-400'
            >
              <RadioGroupItem id={id} value={value} className='sr-only' />
              <span
                className='flex items-center justify-center gap-1.5'
                aria-hidden='true'
              >
                <VendorIcons vendor={vendor} />
              </span>
              <span
                className='max-w-full truncate text-sm leading-5 font-bold sm:text-base'
                title={label}
              >
                {label}
              </span>
              {value === props.value && (
                <span
                  aria-hidden='true'
                  className='absolute end-2 top-2 flex size-[18px] items-center justify-center rounded-full bg-teal-600 text-white dark:bg-teal-400 dark:text-teal-950'
                >
                  <Check className='size-3.5' strokeWidth={2.5} />
                </span>
              )}
            </Label>
          )
        })}
      </RadioGroup>
    </div>
  )
}
