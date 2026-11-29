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
import { useMutation } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import type { ApiResponse } from '@/features/keys/types'
import { api } from '@/lib/api'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  buildPlaygroundEmbedUrl,
  IMAGE_PLAYGROUND_ORIGIN,
  normalizePlaygroundApiBaseUrl,
} from '../lib/playground-embed'

interface ImagePlaygroundProps {
  url: string
  serverAddress: string
  title: string
}

interface PlaygroundFrameProps extends ImagePlaygroundProps {
  userId: number
  onRetry: () => void
}

type HandshakePhase = 'waiting' | 'preparing' | 'sent' | 'configured' | 'error'

// Only the allow-listed cross-origin image site receives this policy. Keeping its
// real origin is required for verified messages and its isolated IndexedDB.
const PLAYGROUND_SANDBOX =
  'allow-scripts allow-same-origin allow-forms allow-modals allow-downloads allow-popups allow-popups-to-escape-sandbox'

function PlaygroundFrame(props: PlaygroundFrameProps) {
  const { t } = useTranslation()
  const frameRef = useRef<HTMLIFrameElement>(null)
  const phaseRef = useRef<HandshakePhase>('waiting')
  const controllerRef = useRef<AbortController | null>(null)
  const timerRef = useRef<number | undefined>(undefined)
  const loadedRef = useRef(false)
  const [nonce] = useState(() => crypto.randomUUID())
  const [configured, setConfigured] = useState(false)
  const [failure, setFailure] = useState('')
  const src = buildPlaygroundEmbedUrl(props.url, window.location.origin, nonce)
  const handleTimeout = useCallback(() => {
    phaseRef.current = 'error'
    controllerRef.current?.abort()
    setFailure(
      'The image playground did not respond. Please retry or contact the administrator to update the image site.'
    )
  }, [])
  const prepare = useMutation({
    gcTime: 0,
    retry: false,
    meta: { errorToast: false },
    mutationFn: async (request: { frame: Window; signal: AbortSignal }) => {
      const baseUrl = normalizePlaygroundApiBaseUrl(props.serverAddress)
      const response = await api.post<ApiResponse<{ id: number; key: string }>>(
        '/api/token/playground',
        undefined,
        { signal: request.signal }
      )
      const result = requireServerSuccess(response.data)
      if (
        request.signal.aborted ||
        useAuthStore.getState().auth.user?.id !== props.userId
      ) {
        return
      }
      if (
        typeof result?.data?.key !== 'string' ||
        !result.data.key.startsWith('sk-') ||
        result.data.key.length <= 3
      ) {
        throw new Error('Failed to prepare image playground API key')
      }
      phaseRef.current = 'sent'
      request.frame.postMessage(
        {
          type: 'newapi-playground:configure',
          version: 1,
          nonce,
          apiKey: result.data.key,
          baseUrl,
          userId: String(props.userId),
        },
        IMAGE_PLAYGROUND_ORIGIN
      )
      // Do not return credentials to the mutation cache.
    },
    onError: (error, request) => {
      if (request.signal.aborted) return
      phaseRef.current = 'error'
      window.clearTimeout(timerRef.current)
      setFailure(
        getServerErrorMessage(
          error,
          t('Failed to prepare image playground API key')
        )
      )
    },
  })
  const mutate = prepare.mutate

  useEffect(() => {
    const controller = new AbortController()
    controllerRef.current = controller
    const handleMessage = (event: MessageEvent<unknown>) => {
      if (
        event.origin !== IMAGE_PLAYGROUND_ORIGIN ||
        !frameRef.current?.contentWindow ||
        event.source !== frameRef.current.contentWindow
      ) {
        return
      }
      if (
        !event.data ||
        typeof event.data !== 'object' ||
        Array.isArray(event.data)
      ) {
        return
      }
      const data = event.data as Record<string, unknown>
      if (data.version !== 1 || data.nonce !== nonce) return
      if (
        data.type === 'newapi-playground:ready' &&
        phaseRef.current === 'waiting'
      ) {
        phaseRef.current = 'preparing'
        const signal = controllerRef.current?.signal
        if (signal) mutate({ frame: frameRef.current.contentWindow, signal })
      }
      if (
        data.type === 'newapi-playground:configured' &&
        phaseRef.current === 'sent'
      ) {
        phaseRef.current = 'configured'
        window.clearTimeout(timerRef.current)
        setConfigured(true)
      }
    }
    window.addEventListener('message', handleMessage)
    timerRef.current = window.setTimeout(handleTimeout, 15000)
    return () => {
      controllerRef.current?.abort()
      window.clearTimeout(timerRef.current)
      window.removeEventListener('message', handleMessage)
    }
  }, [handleTimeout, mutate, nonce])

  if (failure) {
    return (
      <ErrorState
        title={t('Unable to open image playground')}
        description={t(failure, { skipInterpolation: true })}
        onRetry={props.onRetry}
      />
    )
  }

  return (
    <div className='relative h-full min-h-0 w-full' aria-busy={!configured}>
      {!configured && (
        <div
          className='bg-background absolute inset-0 z-10 flex items-center justify-center'
          role='status'
        >
          <LoadingState message={t('Preparing image playground…')} />
        </div>
      )}
      <iframe
        ref={frameRef}
        src={src}
        className='h-full w-full border-0'
        hidden={!configured}
        tabIndex={configured ? 0 : -1}
        aria-hidden={!configured}
        sandbox={PLAYGROUND_SANDBOX}
        referrerPolicy='no-referrer'
        title={props.title}
        onLoad={() => {
          if (loadedRef.current && phaseRef.current !== 'error') {
            controllerRef.current?.abort()
            controllerRef.current = new AbortController()
            phaseRef.current = 'waiting'
            setConfigured(false)
            window.clearTimeout(timerRef.current)
            timerRef.current = window.setTimeout(handleTimeout, 15000)
          }
          loadedRef.current = true
          frameRef.current?.contentWindow?.postMessage(
            { type: 'newapi-playground:hello', version: 1, nonce },
            IMAGE_PLAYGROUND_ORIGIN
          )
        }}
      />
    </div>
  )
}

export function ImagePlayground(props: ImagePlaygroundProps) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [attempt, setAttempt] = useState(0)
  if (!userId) return null
  return (
    <PlaygroundFrame
      key={`${userId}:${props.url}:${props.serverAddress}:${attempt}`}
      {...props}
      userId={userId}
      onRetry={() => setAttempt((value) => value + 1)}
    />
  )
}
