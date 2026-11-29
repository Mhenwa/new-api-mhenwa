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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { SidebarProvider } from '@/components/ui/sidebar'

import { ChatPresetsItem } from '../chat-presets-item'

async function renderChatMenu(
  chats: Record<string, string>[],
  defaultOpen = true
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], { chats })
  const root = createRootRoute({
    component: () => (
      <SidebarProvider defaultOpen={defaultOpen}>
        <ChatPresetsItem item={{ title: 'Chat', type: 'chat-presets' }} />
      </SidebarProvider>
    ),
  })
  const chatRoute = createRoute({
    getParentRoute: () => root,
    path: '/chat/$chatId',
    component: () => null,
  })
  const router = createRouter({
    routeTree: root.addChildren([chatRoute]),
    history: createMemoryHistory({ initialEntries: ['/chat/0'] }),
  })
  await router.load()
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

describe('promoted image playground chat entry', () => {
  it('removes only the dedicated image site and preserves the original IDs of other chat links', async () => {
    await renderChatMenu([
      { 'Original chat': 'https://chat.example.com/' },
      { 'GPT image site': 'https://draw.mhenwa.cc/' },
      { 'Later chat': 'https://other.example.com/' },
      { 'Hidden fluent': 'fluent-reader://open' },
    ])

    expect(
      await screen.findByRole('link', { name: 'Original chat' })
    ).toHaveAttribute('href', '/chat/0')
    expect(screen.getByRole('link', { name: 'Later chat' })).toHaveAttribute(
      'href',
      '/chat/2'
    )
    expect(
      screen.queryByRole('link', { name: 'GPT image site' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Hidden fluent')).not.toBeInTheDocument()
  })

  it.each([true, false])(
    'hides an empty Chat menu when its only preset is the promoted image site (expanded=%s)',
    async (expanded) => {
      const { container } = await renderChatMenu(
        [{ 'GPT image site': 'https://draw.mhenwa.cc/' }],
        expanded
      )

      expect(
        screen.queryByRole('button', { name: 'Chat' })
      ).not.toBeInTheDocument()
      expect(
        container.querySelector('[data-slot="sidebar-menu-item"]')
      ).toBeNull()
    }
  )
})
