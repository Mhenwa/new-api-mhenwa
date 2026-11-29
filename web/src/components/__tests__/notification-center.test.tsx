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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

import { NotificationCenter } from '../notification-center'

function renderCenter(notice = 'A platform announcement') {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], { announcements_enabled: false })
  client.setQueryData(['notice'], { success: true, data: notice })
  return {
    ...render(
      <QueryClientProvider client={client}>
        <NotificationCenter />
      </QueryClientProvider>
    ),
    client,
  }
}

beforeEach(() => {
  // jsdom has no Web Animations API; the real ScrollArea uses it for cleanup.
  Object.defineProperty(Element.prototype, 'getAnimations', {
    configurable: true,
    value: vi.fn(() => []),
  })
  localStorage.clear()
  useNotificationStore.setState(useNotificationStore.getInitialState(), true)
  useAuthStore.getState().auth.setUser({ id: 10, username: 'reader', role: 1 })
})

afterEach(() => {
  useAuthStore.getState().auth.reset()
  Reflect.deleteProperty(Element.prototype, 'getAnimations')
})

describe('announcement dialog', () => {
  it('shows an unread notice automatically and acknowledges only through the explicit button', async () => {
    const user = userEvent.setup()
    renderCenter()
    const dialog = await screen.findByRole('dialog', {
      name: /Announcement Details/,
    })
    expect(within(dialog).getByText('Unread')).toBeVisible()
    expect(
      await within(dialog).findByText('A platform announcement')
    ).toBeVisible()
    await user.click(
      within(dialog).getByRole('button', { name: 'Mark as read' })
    )
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(
      screen.getByRole('button', { name: 'Notifications' })
    ).not.toHaveTextContent('1')
  })

  it('Escape closes without acknowledgement and the notification entry can reopen the same unread notice', async () => {
    const user = userEvent.setup()
    renderCenter()
    await screen.findByRole('dialog', { name: /Announcement Details/ })
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(
      screen.getByRole('button', { name: 'Notifications' })
    ).toHaveTextContent('1')
    await user.click(screen.getByRole('button', { name: 'Notifications' }))
    await user.click(
      await screen.findByRole('button', { name: 'View announcement' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: /Announcement Details/,
    })
    expect(
      within(dialog).getByRole('button', { name: 'Mark as read' })
    ).toBeEnabled()
  })

  it('acknowledged content stays closed on remount but edited content opens again', async () => {
    const user = userEvent.setup()
    const first = renderCenter()
    await user.click(
      await screen.findByRole('button', { name: 'Mark as read' })
    )
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    first.unmount()
    const second = renderCenter()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    act(() =>
      second.client.setQueryData(['notice'], {
        success: true,
        data: 'An updated announcement',
      })
    )
    const dialog = await screen.findByRole('dialog', {
      name: /Announcement Details/,
    })
    expect(
      await within(dialog).findByText('An updated announcement')
    ).toBeVisible()
  })

  it('does not interrupt visitors with an automatic dialog and never opens for empty data', async () => {
    useAuthStore.getState().auth.reset()
    const view = renderCenter()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    act(() =>
      view.client.setQueryData(['notice'], { success: true, data: ' ' })
    )
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 10, username: 'reader', role: 1 })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Notifications' })
      ).not.toHaveTextContent('1')
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})
