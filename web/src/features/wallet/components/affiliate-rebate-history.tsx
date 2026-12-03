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
import { ChevronLeft, ChevronRight, Gift } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { handleServerError } from '@/lib/handle-server-error'
import { formatQuota } from '@/lib/format'

import { getAffiliateRebateLogs, isApiSuccess } from '../api'
import type { AffiliateRebateLog } from '../types'

const PAGE_SIZE = 10

export function AffiliateRebateHistory() {
  const { t } = useTranslation()
  const [records, setRecords] = useState<AffiliateRebateLog[]>([])
  const [total, setTotal] = useState(0)
  const [page, setPage] = useState(1)
  const [loading, setLoading] = useState(true)
  const requestIdRef = useRef(0)
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE))

  const fetchRecords = useCallback(async () => {
    const requestId = ++requestIdRef.current
    setLoading(true)
    try {
      const response = await getAffiliateRebateLogs(page, PAGE_SIZE)
      if (requestId !== requestIdRef.current) return

      if (isApiSuccess(response) && response.data) {
        setRecords(response.data.items ?? [])
        setTotal(response.data.total ?? 0)
      } else {
        handleServerError(response, t('Failed to load cashback history'))
        setRecords([])
        setTotal(0)
      }
    } catch (error) {
      if (requestId !== requestIdRef.current) return
      handleServerError(error, t('Failed to load cashback history'))
      setRecords([])
      setTotal(0)
    } finally {
      if (requestId === requestIdRef.current) setLoading(false)
    }
  }, [page, t])

  useEffect(() => {
    void fetchRecords()
    return () => {
      requestIdRef.current += 1
    }
  }, [fetchRecords])

  const formatDate = (timestamp: number) =>
    new Date(timestamp * 1000).toLocaleString()

  return (
    <Card data-card-hover='false' className='bg-muted/20 gap-0 py-0'>
      <CardHeader className='border-b py-3 sm:py-4'>
        <div className='flex items-center gap-2.5'>
          <div className='bg-chart-3/10 text-chart-3 flex size-9 shrink-0 items-center justify-center rounded-lg'>
            <Gift className='size-4' />
          </div>
          <div className='min-w-0'>
            <CardTitle>{t('Cashback History')}</CardTitle>
            <p className='text-muted-foreground mt-0.5 text-xs'>
              {t('New cashback records will appear here')}
            </p>
          </div>
        </div>
      </CardHeader>
      <CardContent className='px-0'>
        {loading ? (
          <div className='space-y-3 p-4'>
            {['one', 'two', 'three'].map((key) => (
              <Skeleton key={key} className='h-10 w-full' />
            ))}
          </div>
        ) : records.length === 0 ? (
          <div className='text-muted-foreground flex min-h-32 items-center justify-center px-4 py-8 text-center text-sm'>
            {t('No cashback records yet')}
          </div>
        ) : (
          <>
            <div className='overflow-x-auto'>
              <table className='w-full min-w-[760px] text-left text-sm'>
                <thead className='text-muted-foreground bg-muted/30 text-xs'>
                  <tr>
                    <th className='px-4 py-3 font-medium'>{t('Date')}</th>
                    <th className='px-4 py-3 font-medium'>
                      {t('Referred User')}
                    </th>
                    <th className='px-4 py-3 text-right font-medium'>
                      {t('Recharge Amount')}
                    </th>
                    <th className='px-4 py-3 text-right font-medium'>
                      {t('Cashback')}
                    </th>
                    <th className='px-4 py-3 text-right font-semibold'>
                      {t('Balance Before → After')}
                    </th>
                  </tr>
                </thead>
                <tbody className='divide-y'>
                  {records.map((record) => (
                    <tr key={record.id} className='hover:bg-muted/20'>
                      <td className='text-muted-foreground whitespace-nowrap px-4 py-3 text-xs'>
                        {formatDate(record.created_at)}
                      </td>
                      <td className='px-4 py-3'>
                        <div className='font-medium'>
                          {record.redeemer_username}
                        </div>
                        <div className='text-muted-foreground text-xs'>
                          #{record.redeemer_id}
                        </div>
                      </td>
                      <td className='whitespace-nowrap px-4 py-3 text-right tabular-nums'>
                        {formatQuota(record.source_quota)}
                      </td>
                      <td className='text-success whitespace-nowrap px-4 py-3 text-right font-semibold tabular-nums'>
                        +{formatQuota(record.rebate_quota)}
                      </td>
                      <td className='whitespace-nowrap px-4 py-3 text-right font-medium tabular-nums'>
                        <span>{formatQuota(record.balance_before_quota)}</span>
                        <span className='text-muted-foreground mx-2'>→</span>
                        <span className='text-success'>
                          {formatQuota(record.balance_after_quota)}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <div className='flex items-center justify-between border-t px-4 py-3'>
              <span className='text-muted-foreground text-xs'>
                {t('Page {{page}} of {{total}}', {
                  page,
                  total: totalPages,
                })}
              </span>
              <div className='flex items-center gap-1'>
                <Button
                  variant='outline'
                  size='icon-sm'
                  aria-label={t('Previous page')}
                  disabled={page <= 1}
                  onClick={() => setPage((current) => Math.max(1, current - 1))}
                >
                  <ChevronLeft />
                </Button>
                <Button
                  variant='outline'
                  size='icon-sm'
                  aria-label={t('Next page')}
                  disabled={page >= totalPages}
                  onClick={() =>
                    setPage((current) => Math.min(totalPages, current + 1))
                  }
                >
                  <ChevronRight />
                </Button>
              </div>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  )
}
