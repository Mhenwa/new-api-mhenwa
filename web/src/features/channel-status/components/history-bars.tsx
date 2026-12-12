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
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Popover,
  PopoverContent,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import { formatDuration, formatTimestamp } from '../lib/format'
import type { ChannelObservation } from '../types'

export interface HistoryBar {
  key: string
  label: string
  status: 'healthy' | 'degraded' | 'error' | 'mixed' | 'no_data'
  height: 'high' | 'medium' | 'low' | 'empty'
  error?: ChannelObservation
}

/** Shared renderer for real first-token samples and completed observations. */
export function HistoryBars(props: {
  label: string
  bars: HistoryBar[]
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const [focused, setFocused] = useState(0)
  const buttons = useRef<(HTMLButtonElement | null)[]>([])
  return (
    <div
      className='flex h-8 w-full min-w-0 items-end gap-0.5'
      role='group'
      aria-label={props.label}
    >
      {props.bars.map((bar, index) => {
        const label = bar.label || t('No observation')
        const button = (
          <button
            type='button'
            data-status={bar.status}
            ref={(element) => {
              buttons.current[index] = element
            }}
            tabIndex={
              index === Math.min(focused, props.bars.length - 1) ? 0 : -1
            }
            onFocus={() => setFocused(index)}
            onKeyDown={(event) => {
              let next = index
              if (event.key === 'ArrowRight') {
                next = Math.min(index + 1, props.bars.length - 1)
              } else if (event.key === 'ArrowLeft') {
                next = Math.max(index - 1, 0)
              } else if (event.key === 'Home') next = 0
              else if (event.key === 'End') next = props.bars.length - 1
              else return
              event.preventDefault()
              setFocused(next)
              buttons.current[next]?.focus()
            }}
            className={cn(
              'focus-visible:ring-ring min-w-0 flex-1 rounded-sm outline-offset-2 transition-opacity hover:opacity-75 focus-visible:ring-2',
              bar.error && 'cursor-pointer',
              bar.status === 'healthy' && 'bg-emerald-500 dark:bg-emerald-400',
              bar.status === 'mixed' && 'bg-amber-400 dark:bg-amber-300',
              bar.status === 'degraded' && 'bg-amber-400 dark:bg-amber-300',
              bar.status === 'error' && 'bg-red-500 dark:bg-red-400',
              bar.status === 'no_data' && 'bg-muted-foreground/25',
              bar.height === 'high' && 'h-full',
              bar.height === 'medium' && 'h-3/4',
              bar.height === 'low' && 'h-2/5',
              bar.height === 'empty' && 'h-1/5'
            )}
            aria-label={label}
          />
        )
        const tooltip = (
          <Tooltip key={bar.key}>
            <TooltipTrigger
              render={bar.error ? <PopoverTrigger render={button} /> : button}
            />
            <TooltipContent
              role='tooltip'
              className='max-w-64 wrap-anywhere whitespace-pre-line'
            >
              {label}
            </TooltipContent>
          </Tooltip>
        )
        if (!bar.error) return tooltip

        return (
          <Popover key={bar.key}>
            {tooltip}
            <PopoverContent
              side='top'
              sideOffset={8}
              collisionPadding={8}
              className='max-h-[var(--available-height)] w-[min(22rem,calc(100vw-1rem))] overflow-y-auto p-3'
            >
              <ObservationErrorDetails
                sample={bar.error}
                locale={props.locale}
              />
            </PopoverContent>
          </Popover>
        )
      })}
    </div>
  )
}

function ObservationErrorDetails(props: {
  sample: ChannelObservation
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const sample = props.sample
  const detail = sample.error_detail
  const fields = [
    [t('Date'), formatTimestamp(sample.observed_at, props.locale)],
    [
      t('Request source'),
      sample.source === 'probe' ? t('Probe') : t('Real request'),
    ],
    [t('Model'), sample.model],
    [t('First token'), formatDuration(sample.ttft_ms)],
    [t('Total time'), formatDuration(sample.latency_ms)],
  ]

  return (
    <>
      <PopoverHeader>
        <PopoverTitle>{t('Error details')}</PopoverTitle>
      </PopoverHeader>
      <dl className='grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs'>
        {fields.map(([label, value]) =>
          value ? (
            <div key={label} className='contents'>
              <dt className='text-muted-foreground'>{label}</dt>
              <dd className='wrap-anywhere tabular-nums'>{value}</dd>
            </div>
          ) : null
        )}
      </dl>
      {detail ? (
        <div className='bg-muted/60 space-y-1 rounded-md p-2 text-xs'>
          <p className='text-destructive wrap-anywhere'>
            {detail.status_code ? `HTTP ${detail.status_code} · ` : ''}
            {detail.message}
          </p>
          <code className='text-muted-foreground wrap-anywhere'>
            {detail.code}
          </code>
        </div>
      ) : (
        <p className='text-muted-foreground text-xs'>
          {t('No error details were recorded for this observation.')}
        </p>
      )}
    </>
  )
}
