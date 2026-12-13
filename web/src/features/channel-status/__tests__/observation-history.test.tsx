import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { getChannelStatus } from '../api'
import { RouteHistory } from '../components/route-history'
import { formatTimestamp } from '../lib/format'
import type { ChannelHistory } from '../types'

const oldest = {
  id: 'real-oldest',
  source: 'real',
  status: 'healthy',
  observed_at: 1_797_498_001,
  order_ms: 1_797_498_001_001,
  ttft_ms: 420,
  latency_ms: 1820,
  output_tokens: 50,
} as const
const next = {
  ...oldest,
  id: 'real-next',
  observed_at: oldest.observed_at + 10,
  order_ms: oldest.order_ms + 10_000,
  ttft_ms: 510,
}
const probe = {
  ...oldest,
  id: 'probe-newest',
  source: 'probe' as const,
  observed_at: oldest.observed_at + 600,
  order_ms: oldest.order_ms + 600_000,
  ttft_ms: 250,
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('individual observation history', () => {
  it('draws adjacent completed observations with left padding and independent real samples', () => {
    render(
      <RouteHistory
        locale='en'
        history={
          {
            observation_limit: 60,
            real_sample_limit: 30,
            observations: [probe, next, oldest],
            real_samples: [next, oldest],
          } as ChannelHistory
        }
      />
    )
    const status = screen.getByRole('group', { name: 'Status history' })
    const real = screen.getByRole('group', {
      name: 'Real request first-token history',
    })
    const statusBars = within(status).getAllByRole('button')
    const realBars = within(real).getAllByRole('button')
    expect(status).toHaveClass('h-8')
    expect(real).toHaveClass('h-8')
    expect(statusBars).toHaveLength(60)
    expect(realBars).toHaveLength(30)
    expect(
      statusBars.slice(0, 57).every((bar) => bar.dataset.status === 'no_data')
    ).toBe(true)
    expect(statusBars.slice(57).map((bar) => bar.dataset.status)).toEqual([
      'healthy',
      'healthy',
      'healthy',
    ])
    expect(statusBars[57]).toHaveAccessibleName(
      expect.stringContaining('420 ms')
    )
    expect(statusBars[58]).toHaveAccessibleName(
      expect.stringContaining('510 ms')
    )
    expect(statusBars[59]).toHaveAccessibleName(
      expect.stringContaining('Probe')
    )
    expect(realBars[28]).toHaveAccessibleName(expect.stringContaining('420 ms'))
    expect(realBars[29]).toHaveAccessibleName(expect.stringContaining('510 ms'))
    expect(screen.getByText('Latest 60 observations')).toBeVisible()
    expect(screen.getByText('Latest 30 real requests')).toBeVisible()
    expect(screen.getByText('100%')).toBeVisible()
  })

  it('keeps an error red without a measured first token and excludes placeholders from success rate', async () => {
    const failed = {
      ...next,
      model: 'mhenwa-reasoner',
      status: 'error' as const,
      ttft_ms: undefined,
    }
    const user = userEvent.setup()
    render(
      <RouteHistory
        locale='en'
        history={
          {
            observation_limit: 60,
            real_sample_limit: 30,
            observations: [failed, probe],
            real_samples: [failed],
          } as ChannelHistory
        }
      />
    )
    const firstTokenBars = within(
      screen.getByRole('group', {
        name: 'Real request first-token history',
      })
    ).getAllByRole('button')
    const statusBars = within(
      screen.getByRole('group', {
        name: 'Status history',
      })
    ).getAllByRole('button')
    expect(firstTokenBars[29]).toHaveAttribute('data-status', 'error')
    expect(statusBars[59]).toHaveAttribute('data-status', 'error')
    expect(screen.getByText('50%')).toBeVisible()
    firstTokenBars[0].focus()
    await user.keyboard('{End}')
    expect(firstTokenBars[29]).toHaveFocus()
    expect(await screen.findByRole('tooltip')).toHaveTextContent(
      /Error.*Model: mhenwa-reasoner/
    )
  })

  it('shows no success percentage for an empty raw history', () => {
    render(
      <RouteHistory
        locale='en'
        history={
          {
            observation_limit: 60,
            real_sample_limit: 30,
            observations: [],
            real_samples: [],
          } as ChannelHistory
        }
      />
    )
    expect(screen.getByText('No observations yet.')).toBeVisible()
    expect(screen.queryByText('100%')).not.toBeInTheDocument()
    expect(screen.getByText('0 observations')).toBeVisible()
  })

  it.each([
    {
      source: 'probe' as const,
      row: 'Status history',
      label: 'Probe',
      model: 'gpt-probe',
    },
    {
      source: 'real' as const,
      row: 'Real request first-token history',
      label: 'Real request',
      model: 'gpt-real',
    },
  ])(
    'shows API error details when the $source bar is clicked',
    async (test) => {
      const failed = {
        ...probe,
        source: test.source,
        status: 'error' as const,
        model: test.model,
        ttft_ms: undefined,
        latency_ms: 1280,
        error_detail: {
          status_code: 401,
          code: 'INVALID_API_KEY',
          message: 'Invalid API key',
        },
      }
      vi.spyOn(api, 'get').mockResolvedValueOnce({
        data: {
          success: true,
          data: {
            targets: [
              {
                group: 'standard',
                model: test.model,
                status: 'error',
                source: test.source,
                history: {
                  observations: [failed, oldest],
                  real_samples:
                    test.source === 'real' ? [failed, oldest] : [oldest],
                },
              },
            ],
          },
        },
      } as never)
      const response = await getChannelStatus(undefined, 'group')
      const user = userEvent.setup()
      render(
        <RouteHistory locale='en' history={response.data?.targets[0].history} />
      )
      const history = within(screen.getByRole('group', { name: test.row }))
      await user.click(
        history.getByRole('button', { name: /Real request.*Healthy/ })
      )
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()

      const failedBar = history.getByRole('button', { name: /Error/ })
      await user.click(failedBar)
      const details = within(
        await screen.findByRole('dialog', { name: 'Error details' })
      )
      expect(details.getByText('HTTP 401 · Invalid API key')).toBeVisible()
      expect(details.getByText('INVALID_API_KEY')).toBeVisible()
      expect(
        details.getByText(formatTimestamp(failed.observed_at, 'en'))
      ).toBeVisible()
      expect(details.getByText(test.label)).toBeVisible()
      expect(details.getByText(test.model)).toBeVisible()
      expect(details.getByText('1.28 s')).toBeVisible()
      expect(failedBar).toHaveAttribute('aria-expanded', 'true')
    }
  )

  it('opens a historical error from the first-token row with the keyboard', async () => {
    const failed = { ...oldest, status: 'error' as const }
    const user = userEvent.setup()
    render(
      <RouteHistory
        locale='en'
        history={{
          observation_limit: 60,
          real_sample_limit: 30,
          observations: [failed],
          real_samples: [failed],
        }}
      />
    )
    const firstTokenHistory = within(
      screen.getByRole('group', { name: 'Real request first-token history' })
    )
    const failedBar = firstTokenHistory.getByRole('button', {
      name: /Real request.*Error/,
    })
    failedBar.focus()
    await user.keyboard('{Enter}')
    const details = within(
      await screen.findByRole('dialog', { name: 'Error details' })
    )
    expect(
      details.getByText('No error details were recorded for this observation.')
    ).toBeVisible()
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(failedBar).toHaveFocus()
  })
})
