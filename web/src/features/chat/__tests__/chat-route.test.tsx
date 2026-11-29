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
import { render, screen } from '@testing-library/react'
import type { ComponentType } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { Route } from '@/routes/_authenticated/chat/$chatId'
import { useAuthStore } from '@/stores/auth-store'

const fixtures = vi.hoisted(() => ({
  presets: [
    {
      id: '0',
      name: 'Legacy Chat',
      url: 'https://legacy.test/?key={key}',
      type: 'web',
    },
  ],
}))

vi.mock('@tanstack/react-router', () => ({
  createFileRoute: () => (options: unknown) => ({
    options,
    useParams: () => ({ chatId: '0' }),
  }),
  redirect: vi.fn(),
  Link: () => null,
}))
vi.mock('@/features/chat/hooks/use-chat-presets', () => ({
  useChatPresets: () => ({
    chatPresets: fixtures.presets,
    serverAddress: 'https://api.mhenwa.cc',
  }),
}))
vi.mock('@/features/chat/hooks/use-active-chat-key', () => ({
  useActiveChatKey: () => ({
    data: 'sk-legacy-test-only',
    isPending: false,
    isError: false,
    error: null,
  }),
}))
vi.mock('@/lib/api', () => ({ api: { post: vi.fn() } }))

describe('chat route integration selection', () => {
  beforeEach(() => {
    useAuthStore.setState((state) => ({
      auth: { ...state.auth, user: { id: 8, username: 'route-user', role: 1 } },
    }))
  })

  it('preserves existing chat key placeholder links', () => {
    fixtures.presets = [
      {
        id: '0',
        name: 'Legacy Chat',
        url: 'https://legacy.test/?key={key}',
        type: 'web',
      },
    ]
    const Component = Route.options.component as ComponentType
    render(<Component />)
    expect(screen.getByTitle('Chat preset: Legacy Chat')).toHaveAttribute(
      'src',
      'https://legacy.test/?key=sk-legacy-test-only'
    )
    expect(api.post).not.toHaveBeenCalled()
  })

  it('routes the image site through the dedicated handshake instead of using the first existing key', () => {
    fixtures.presets = [
      {
        id: '0',
        name: 'GPT生图站',
        url: 'https://draw.mhenwa.cc/',
        type: 'web',
      },
    ]
    const Component = Route.options.component as ComponentType
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Component />
      </QueryClientProvider>
    )
    const frame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    expect(frame.src).toContain('newapi_embed=1')
    expect(frame.src).not.toContain('sk-legacy-test-only')
    expect(frame).not.toBeVisible()
    expect(api.post).not.toHaveBeenCalled()
  })
})
