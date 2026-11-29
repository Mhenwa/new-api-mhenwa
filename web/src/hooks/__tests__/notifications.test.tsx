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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

import { useNotifications } from '../use-notifications'

function notificationsFor() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], { announcements_enabled: false })
  client.setQueryData(['notice'], { success: true, data: 'Platform notice' })
  function Wrapper(props: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>
        {props.children}
      </QueryClientProvider>
    )
  }
  return {
    ...renderHook(() => useNotifications(), { wrapper: Wrapper }),
    client,
  }
}

beforeEach(() => {
  localStorage.clear()
  useAuthStore.getState().auth.setUser({ id: 10, username: 'reader', role: 1 })
  useNotificationStore.setState(useNotificationStore.getInitialState(), true)
})

afterEach(() => {
  useAuthStore.getState().auth.reset()
})

describe('notification read acknowledgement', () => {
  it('opening and closing the notification center leaves the notice unread', () => {
    const { result } = notificationsFor()
    expect(result.current.unreadNoticeCount).toBe(1)
    act(() => result.current.openPopover('notice'))
    act(() => result.current.closePopover())
    expect(result.current.unreadNoticeCount).toBe(1)
  })

  it('explicit acknowledgement clears the unread badge and survives store rehydration', async () => {
    const { result } = notificationsFor()
    act(() => result.current.markItemRead(result.current.items[0]?.key ?? ''))
    expect(result.current.unreadCount).toBe(0)
    const persisted = localStorage.getItem('notification-storage') ?? ''
    // Rehydration reads the persisted account record, as after a page reload.
    act(() => useNotificationStore.setState({ readKeysByUser: {} }))
    expect(result.current.unreadCount).toBe(1)
    localStorage.setItem('notification-storage', persisted)
    await act(async () => useNotificationStore.persist.rehydrate())
    expect(result.current.unreadCount).toBe(0)
  })

  it('another account does not inherit an acknowledgement and returning restores it', () => {
    const { result } = notificationsFor()
    act(() => result.current.markItemRead(result.current.items[0]?.key ?? ''))
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 11, username: 'other', role: 1 })
    )
    expect(result.current.unreadNoticeCount).toBe(1)
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 10, username: 'reader', role: 1 })
    )
    expect(result.current.unreadNoticeCount).toBe(0)
  })

  it('editing an announcement with the same backend ID makes the edited version unread', async () => {
    const { result, client } = notificationsFor()
    act(() =>
      client.setQueryData(['status'], {
        announcements_enabled: true,
        announcements: [{ id: 7, content: 'Version one' }],
      })
    )
    await waitFor(() => expect(result.current.unreadAnnouncementsCount).toBe(1))
    act(() =>
      result.current.markItemRead(
        result.current.items.find((item) => item.source === 'announcements')
          ?.key ?? ''
      )
    )
    expect(result.current.unreadAnnouncementsCount).toBe(0)
    act(() =>
      client.setQueryData(['status'], {
        announcements_enabled: true,
        announcements: [{ id: 7, content: 'Version two' }],
      })
    )
    await waitFor(() => expect(result.current.unreadAnnouncementsCount).toBe(1))
  })

  it('switching to the timeline does not acknowledge any announcements', async () => {
    const { result, client } = notificationsFor()
    act(() =>
      client.setQueryData(['status'], {
        announcements_enabled: true,
        announcements: [{ id: 7, content: 'Timeline entry' }],
      })
    )
    await waitFor(() => expect(result.current.unreadAnnouncementsCount).toBe(1))
    act(() => result.current.openPopover('announcements'))
    expect(result.current.unreadAnnouncementsCount).toBe(1)
  })

  it('changing the notice text makes the new notice unread', async () => {
    const { result, client } = notificationsFor()
    act(() => result.current.markItemRead(result.current.items[0]?.key ?? ''))
    act(() =>
      client.setQueryData(['notice'], {
        success: true,
        data: 'Updated platform notice',
      })
    )
    await waitFor(() => expect(result.current.unreadNoticeCount).toBe(1))
  })
})
