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
import { act, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { AuthenticatedLayout } from '@/components/layout/components/authenticated-layout'
import { DirectionProvider } from '@/context/direction-provider'
import { FontProvider } from '@/context/font-provider'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

vi.mock('@/lib/api', async (importOriginal) => {
  const original = await importOriginal<typeof import('@/lib/api')>()
  return {
    ...original,
    api: { ...original.api, get: vi.fn(), post: vi.fn() },
    getNotice: vi.fn(async () => ({ success: true, data: '' })),
  }
})

const status = {
  chats: [{ 'GPT image': 'https://draw.mhenwa.cc/' }],
  server_address: 'https://api.mhenwa.cc',
  announcements_enabled: false,
}

async function renderLayout(path: string) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  })
  client.setQueryData(['status'], status)
  const root = createRootRoute({ component: AuthenticatedLayout })
  const image = createRoute({
    getParentRoute: () => root,
    path: '/image-playground',
    component: () => null,
  })
  const logs = createRoute({
    getParentRoute: () => root,
    path: '/usage-logs/common',
    component: () => <p>Log page content</p>,
  })
  const dashboard = createRoute({
    getParentRoute: () => root,
    path: '/dashboard/overview',
    component: () => <p>Dashboard content</p>,
  })
  const router = createRouter({
    routeTree: root.addChildren([image, logs, dashboard]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  await router.load()
  const view = render(
    <QueryClientProvider client={client}>
      <FontProvider>
        <DirectionProvider>
          <RouterProvider router={router} />
        </DirectionProvider>
      </FontProvider>
    </QueryClientProvider>
  )
  return { ...view, router, client }
}

function sendFrameMessage(frame: HTMLIFrameElement, type: string) {
  act(() =>
    window.dispatchEvent(
      new MessageEvent('message', {
        origin: 'https://draw.mhenwa.cc',
        source: frame.contentWindow,
        data: {
          type,
          version: 1,
          nonce: new URL(frame.src).searchParams.get('embed_nonce'),
        },
      })
    )
  )
}

describe('authenticated image playground lifetime', () => {
  beforeEach(() => {
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        user: { id: 8, username: 'image-user', role: 1 },
        accessToken: 'access-test-only',
        session: {
          sid: 'session-a',
          current: true,
          login_method: 'password',
          ip: '',
          user_agent: '',
          created_at: 1,
          last_active_at: 1,
          expires_at: 9999999999,
        },
      },
    }))
    vi.mocked(api.get).mockResolvedValue({ data: { success: true, data: [] } })
    vi.mocked(api.post).mockResolvedValue({
      data: { success: true, data: { id: 21, key: 'sk-embed-test-only' } },
    })
  })

  afterEach(() => {
    useAuthStore.getState().auth.reset()
    window.localStorage.clear()
    vi.restoreAllMocks()
  })

  it('does not mount the image site or prepare a key before the first visit', async () => {
    await renderLayout('/dashboard/overview')
    expect(await screen.findByText('Dashboard content')).toBeVisible()
    expect(screen.queryByTitle('GPT Image Playground')).not.toBeInTheDocument()
    expect(api.post).not.toHaveBeenCalled()
  })

  it('keeps the same configured frame and request alive while visiting logs and returning', async () => {
    const { router } = await renderLayout('/image-playground')
    const frame = (await screen.findByTitle(
      'GPT Image Playground'
    )) as HTMLIFrameElement
    const src = frame.src
    sendFrameMessage(frame, 'newapi-playground:ready')
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    sendFrameMessage(frame, 'newapi-playground:configured')
    expect(frame).toBeVisible()
    const signal = vi.mocked(api.post).mock.calls[0][2]?.signal

    await act(() =>
      router.navigate({
        to: '/usage-logs/$section',
        params: { section: 'common' },
      })
    )
    expect(await screen.findByText('Log page content')).toBeVisible()
    expect(frame).toBeInTheDocument()
    expect(frame).not.toBeVisible()
    expect(frame.closest('section')).toHaveAttribute('inert')
    expect(signal?.aborted).toBe(false)

    await act(() => router.navigate({ to: '/image-playground' }))
    expect(screen.getByTitle('GPT Image Playground')).toBe(frame)
    expect(frame).toBeVisible()
    expect(frame.src).toBe(src)
    expect(api.post).toHaveBeenCalledTimes(1)
  })

  it('preserves the frame across token refresh and discards it when the login session changes', async () => {
    await renderLayout('/image-playground')
    const frame = await screen.findByTitle('GPT Image Playground')
    act(() =>
      useAuthStore.setState((state) => ({
        auth: { ...state.auth, accessToken: 'refreshed-test-only' },
      }))
    )
    expect(screen.getByTitle('GPT Image Playground')).toBe(frame)
    act(() =>
      useAuthStore.setState((state) => ({
        auth: {
          ...state.auth,
          session: state.auth.session
            ? { ...state.auth.session, sid: 'session-b' }
            : null,
        },
      }))
    )
    await waitFor(() =>
      expect(screen.getByTitle('GPT Image Playground')).not.toBe(frame)
    )
    act(() => useAuthStore.getState().auth.reset())
    expect(screen.queryByTitle('GPT Image Playground')).not.toBeInTheDocument()
  })

  it('clears a hidden frame on account changes and waits until the new user visits', async () => {
    const { router } = await renderLayout('/image-playground')
    const frame = await screen.findByTitle('GPT Image Playground')
    await act(() =>
      router.navigate({
        to: '/usage-logs/$section',
        params: { section: 'common' },
      })
    )
    act(() =>
      useAuthStore.setState((state) => ({
        auth: {
          ...state.auth,
          user: { id: 9, username: 'second-user', role: 1 },
        },
      }))
    )
    expect(frame).not.toBeInTheDocument()
    expect(screen.queryByTitle('GPT Image Playground')).not.toBeInTheDocument()
    await act(() => router.navigate({ to: '/image-playground' }))
    expect(await screen.findByTitle('GPT Image Playground')).not.toBe(frame)
  })

  it('aborts a pending key preparation on sign-out and never delivers its late result', async () => {
    let finishRequest: ((value: unknown) => void) | undefined
    vi.mocked(api.post).mockImplementation(
      () =>
        new Promise((resolve) => {
          finishRequest = resolve
        })
    )
    await renderLayout('/image-playground')
    const frame = (await screen.findByTitle(
      'GPT Image Playground'
    )) as HTMLIFrameElement
    const childWindow = frame.contentWindow
    if (!childWindow) throw new Error('The image frame must have a window')
    const postMessage = vi.spyOn(childWindow, 'postMessage')
    sendFrameMessage(frame, 'newapi-playground:ready')
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    const signal = vi.mocked(api.post).mock.calls[0][2]?.signal
    act(() => useAuthStore.getState().auth.reset())
    expect(signal?.aborted).toBe(true)
    expect(frame).not.toBeInTheDocument()
    await act(async () =>
      finishRequest?.({
        data: {
          success: true,
          data: { id: 21, key: 'sk-late-result-test-only' },
        },
      })
    )
    expect(postMessage).not.toHaveBeenCalledWith(
      expect.objectContaining({ type: 'newapi-playground:configure' }),
      expect.anything()
    )
  })
})
