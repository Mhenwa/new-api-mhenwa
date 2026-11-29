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
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StrictMode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ImagePlayground } from '../components/image-playground'

vi.mock('@/lib/api', () => ({ api: { post: vi.fn() } }))

const url = 'https://draw.mhenwa.cc/?apiKey=old-secret#old-secret'

function renderPlayground(strict = false) {
  const queryClient = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  const element = (
    <QueryClientProvider client={queryClient}>
      <ImagePlayground
        url={url}
        serverAddress='https://api.mhenwa.cc'
        title='GPT生图站'
      />
    </QueryClientProvider>
  )
  return render(strict ? <StrictMode>{element}</StrictMode> : element)
}

function childMessage(
  frame: HTMLIFrameElement,
  type: string,
  overrides: Partial<MessageEventInit> = {}
) {
  const nonce = new URL(frame.src).searchParams.get('embed_nonce')
  act(() =>
    window.dispatchEvent(
      new MessageEvent('message', {
        origin: 'https://draw.mhenwa.cc',
        source: frame.contentWindow,
        data: { type, version: 1, nonce },
        ...overrides,
      })
    )
  )
}

describe('image playground integration', () => {
  beforeEach(() => {
    useAuthStore.setState((state) => ({
      auth: { ...state.auth, user: { id: 8, username: 'image-user', role: 1 } },
    }))
    vi.mocked(api.post).mockResolvedValue({
      data: { success: true, data: { id: 21, key: 'sk-embed-test-only' } },
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    useAuthStore.setState((state) => ({ auth: { ...state.auth, user: null } }))
    window.localStorage.clear()
  })

  it('waits for the child and acknowledges configuration before showing the iframe', async () => {
    renderPlayground()
    const frame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    const postMessage = vi.spyOn(frame.contentWindow as Window, 'postMessage')
    expect(frame.src).not.toContain('secret')
    expect(frame.src).not.toContain('sk-')
    expect(frame).not.toBeVisible()
    expect(frame).toHaveAttribute('referrerpolicy', 'no-referrer')
    expect(api.post).not.toHaveBeenCalled()

    childMessage(frame, 'newapi-playground:ready')
    await waitFor(() =>
      expect(postMessage).toHaveBeenCalledWith(
        {
          type: 'newapi-playground:configure',
          version: 1,
          nonce: new URL(frame.src).searchParams.get('embed_nonce'),
          apiKey: 'sk-embed-test-only',
          baseUrl: 'https://api.mhenwa.cc/v1',
          userId: '8',
        },
        'https://draw.mhenwa.cc'
      )
    )
    expect(frame).not.toBeVisible()
    childMessage(frame, 'newapi-playground:configured')
    expect(frame).toBeVisible()
    expect(
      screen.queryByText('Preparing image playground…')
    ).not.toBeInTheDocument()
    expect(window.localStorage.length).toBe(0)
    fireEvent.load(frame)
    expect(frame).toBeVisible()
    expect(api.post).toHaveBeenCalledTimes(1)
  })

  it.each([
    {
      name: 'a different origin',
      event: { origin: 'https://draw.mhenwa.cc.attacker.test' },
    },
    { name: 'a different window', event: { source: window } },
    {
      name: 'a wrong nonce',
      event: {
        data: { type: 'newapi-playground:ready', version: 1, nonce: 'wrong' },
      },
    },
    {
      name: 'a wrong protocol version',
      event: { data: { type: 'newapi-playground:ready', version: 2 } },
    },
  ])('ignores ready messages from $name', ({ event }) => {
    renderPlayground()
    const frame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    childMessage(frame, 'newapi-playground:ready', event)
    expect(api.post).not.toHaveBeenCalled()
    childMessage(frame, 'newapi-playground:configured')
    expect(frame).not.toBeVisible()
  })

  it('coalesces duplicate ready messages while preparing the dedicated key', async () => {
    let resolveRequest!: (value: unknown) => void
    vi.mocked(api.post).mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveRequest = resolve
        })
    )
    renderPlayground()
    const frame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    childMessage(frame, 'newapi-playground:ready')
    childMessage(frame, 'newapi-playground:ready')
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    await act(async () =>
      resolveRequest({
        data: { success: true, data: { id: 21, key: 'sk-embed-test-only' } },
      })
    )
    childMessage(frame, 'newapi-playground:ready')
    expect(api.post).toHaveBeenCalledTimes(1)
  })

  it('restarts the handshake when the frame reloads during a pending key request', async () => {
    const requests: Array<(value: unknown) => void> = []
    vi.mocked(api.post).mockImplementation(
      () =>
        new Promise((resolve) => {
          requests.push(resolve)
        })
    )
    renderPlayground()
    const frame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    const postMessage = vi.spyOn(frame.contentWindow as Window, 'postMessage')
    fireEvent.load(frame)
    childMessage(frame, 'newapi-playground:ready')
    await waitFor(() => expect(requests).toHaveLength(1))
    const firstSignal = vi.mocked(api.post).mock.calls[0][2]?.signal
    fireEvent.load(frame)
    expect(firstSignal?.aborted).toBe(true)
    childMessage(frame, 'newapi-playground:ready')
    await waitFor(() => expect(requests).toHaveLength(2))
    const response = {
      data: { success: true, data: { id: 21, key: 'sk-embed-test-only' } },
    }
    await act(async () => requests[0](response))
    expect(
      postMessage.mock.calls.filter(
        ([message]) => message.type === 'newapi-playground:configure'
      )
    ).toHaveLength(0)
    await act(async () => requests[1](response))
    childMessage(frame, 'newapi-playground:configured')
    expect(frame).toBeVisible()
  })

  it('completes the handshake under StrictMode effect replay', async () => {
    renderPlayground(true)
    const frame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    const postMessage = vi.spyOn(frame.contentWindow as Window, 'postMessage')
    childMessage(frame, 'newapi-playground:ready')
    await waitFor(() =>
      expect(postMessage).toHaveBeenCalledWith(
        expect.objectContaining({ type: 'newapi-playground:configure' }),
        'https://draw.mhenwa.cc'
      )
    )
    childMessage(frame, 'newapi-playground:configured')
    expect(frame).toBeVisible()
  })

  it('shows the server failure and retries with a new iframe handshake', async () => {
    vi.mocked(api.post).mockResolvedValueOnce({
      data: {
        success: false,
        message:
          'The image playground API key is disabled, expired, or exhausted. Update it in API keys to continue.',
      },
    })
    renderPlayground()
    const frame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    childMessage(frame, 'newapi-playground:ready')
    expect(
      await screen.findByText(
        'The image playground API key is disabled, expired, or exhausted. Update it in API keys to continue.'
      )
    ).toBeInTheDocument()
    expect(screen.queryByTitle('GPT生图站')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    const retryFrame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    expect(retryFrame).not.toBe(frame)
    expect(retryFrame.src).not.toBe(frame.src)
    childMessage(retryFrame, 'newapi-playground:ready')
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2))
    childMessage(retryFrame, 'newapi-playground:configured')
    expect(retryFrame).toBeVisible()
  })

  it('times out an unresponsive or outdated child without creating a key', async () => {
    vi.useFakeTimers()
    renderPlayground()
    await act(async () => vi.advanceTimersByTime(15000))
    expect(
      screen.getByText(
        'The image playground did not respond. Please retry or contact the administrator to update the image site.'
      )
    ).toBeInTheDocument()
    expect(screen.queryByTitle('GPT生图站')).not.toBeInTheDocument()
    expect(api.post).not.toHaveBeenCalled()
  })

  it('destroys the old frame on account changes and removes it on sign-out', () => {
    renderPlayground()
    const firstFrame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    act(() =>
      useAuthStore.setState((state) => ({
        auth: {
          ...state.auth,
          user: { id: 9, username: 'other-image-user', role: 1 },
        },
      }))
    )
    const secondFrame = screen.getByTitle('GPT生图站') as HTMLIFrameElement
    expect(secondFrame).not.toBe(firstFrame)
    expect(secondFrame.src).not.toBe(firstFrame.src)
    act(() =>
      useAuthStore.setState((state) => ({
        auth: { ...state.auth, user: null },
      }))
    )
    expect(screen.queryByTitle('GPT生图站')).not.toBeInTheDocument()
  })
})
