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
import { formatPercent } from '@/lib/format'
import { cn } from '@/lib/utils'

type CacheHitRateDisplayProps = {
  value?: number
  className?: string
  compact?: boolean
}

function cacheHitRateColor(percent: number | null) {
  if (percent === null) return 'text-muted-foreground/40'
  if (percent >= 90) return 'text-emerald-500'
  if (percent >= 70) return 'text-amber-500'
  return 'text-red-500'
}

/** A compact ring and percentage used by desktop and mobile usage-log views. */
export function CacheHitRateDisplay(props: CacheHitRateDisplayProps) {
  const percent =
    typeof props.value === 'number' && Number.isFinite(props.value)
      ? Math.max(0, Math.min(100, props.value))
      : null
  const size = props.compact ? 18 : 22
  const stroke = 2.5
  const radius = (size - stroke) / 2
  const circumference = 2 * Math.PI * radius
  const offset =
    percent === null
      ? circumference
      : circumference - (percent / 100) * circumference
  const formatted =
    percent === null ? '—' : formatPercent(Math.round(percent * 10) / 10)

  return (
    <span
      className={cn(
        'inline-flex min-w-0 items-center gap-1.5',
        props.className
      )}
      data-slot='cache-hit-rate'
      aria-label={formatted}
    >
      <svg
        width={size}
        height={size}
        viewBox={`0 0 ${size} ${size}`}
        className='shrink-0 -rotate-90'
        aria-hidden='true'
      >
        <circle
          cx={size / 2}
          cy={size / 2}
          r={radius}
          fill='none'
          strokeWidth={stroke}
          stroke='currentColor'
          className='text-muted'
        />
        <circle
          cx={size / 2}
          cy={size / 2}
          r={radius}
          fill='none'
          strokeWidth={stroke}
          strokeLinecap='round'
          stroke='currentColor'
          strokeDasharray={circumference}
          strokeDashoffset={offset}
          className={cn(
            'transition-[stroke-dashoffset] duration-500',
            cacheHitRateColor(percent)
          )}
        />
      </svg>
      <span className='font-mono text-xs font-semibold tabular-nums'>
        {formatted}
      </span>
    </span>
  )
}
