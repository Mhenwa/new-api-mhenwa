import { render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { beforeEach, expect, it, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import { AffiliateRebateHistory } from '../affiliate-rebate-history'

const i18n = createInstance()

beforeEach(async () => {
  vi.restoreAllMocks()
  await i18n.use(initReactI18next).init({
    lng: 'zh',
    fallbackLng: false,
    nsSeparator: false,
    resources: { zh },
    interpolation: { escapeValue: false },
  })
})

it('shows the referral cashback details and the before/after balance column', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          {
            id: 41,
            created_at: 1790000000,
            redeemer_id: 42,
            redeemer_username: 'referred-user',
            source_quota: 15_000_000,
            rebate_quota: 1_500_000,
            balance_before_quota: 2_000_000,
            balance_after_quota: 3_500_000,
          },
        ],
        total: 1,
        page: 1,
        page_size: 10,
      },
    },
  })

  render(
    <I18nextProvider i18n={i18n}>
      <AffiliateRebateHistory />
    </I18nextProvider>
  )

  expect(await screen.findByText('referred-user')).toBeVisible()
  expect(screen.getByText('返现记录')).toBeVisible()
  expect(screen.getByText('充值金额')).toBeVisible()
  expect(screen.getByText('返现金额')).toBeVisible()
  expect(screen.getByText('返现前余额 → 返现后余额')).toBeVisible()
  expect(get).toHaveBeenCalledWith('/api/user/aff/rebate-logs?p=1&page_size=10')
})
