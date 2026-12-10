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
import { useQuery } from '@tanstack/react-query'

import { requireServerSuccess } from '@/lib/server-error-message'

import { getChannelStatus } from '../api'

export const channelStatusQueryKey = ['channel-status'] as const

export function useChannelStatus(options?: {
  enabled?: boolean
  scope?: 'group'
}) {
  const scope = options?.scope
  return useQuery({
    queryKey: scope ? [...channelStatusQueryKey, scope] : channelStatusQueryKey,
    queryFn: async ({ signal }) => {
      const response = requireServerSuccess(
        await getChannelStatus(signal, scope)
      )
      if (!response.data) throw new Error('Missing channel status data')
      return response.data
    },
    enabled: options?.enabled ?? true,
    staleTime: 15_000,
    refetchInterval: 30_000,
  })
}
