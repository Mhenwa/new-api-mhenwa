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
import { useRouterState } from '@tanstack/react-router'
import { lazy, Suspense, useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { LoadingState } from '@/components/loading-state'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { useChatPresets } from '../hooks/use-chat-presets'
import { isImagePlaygroundUrl } from '../lib/playground-embed'

const ImagePlayground = lazy(async () => ({
  default: (await import('./image-playground')).ImagePlayground,
}))

interface PersistentImagePlaygroundProps {
  children: ReactNode
}

function PlaygroundSession(props: PersistentImagePlaygroundProps) {
  const { t } = useTranslation()
  const active = useRouterState({
    select: (state) =>
      state.location.pathname.replace(/\/$/, '') === '/image-playground',
  })
  const [visited, setVisited] = useState(active)
  const { chatPresets, serverAddress, statusReady } = useChatPresets()
  const preset = chatPresets.find(
    (item) => item.type === 'web' && isImagePlaygroundUrl(item.url)
  )

  useEffect(() => {
    if (active) setVisited(true)
  }, [active])

  const loading = <LoadingState message={t('Preparing image playground…')} />

  return (
    <>
      {(visited || active) && (
        <section
          aria-label={t('GPT Image Playground')}
          hidden={!active}
          inert={!active}
          className={cn(
            'h-full min-h-0 w-full flex-1 flex-col',
            active && 'flex'
          )}
        >
          <Suspense fallback={loading}>
            {statusReady && preset ? (
              <ImagePlayground
                url={preset.url}
                serverAddress={serverAddress}
                title={t('GPT Image Playground')}
              />
            ) : (
              loading
            )}
          </Suspense>
        </section>
      )}
      <div
        hidden={active}
        inert={active}
        className={cn('min-h-0 flex-1 flex-col', !active && 'flex')}
      >
        {props.children}
      </div>
    </>
  )
}

/** Keep the browsing context outside route transitions for this login session. */
export function PersistentImagePlaygroundOutlet(
  props: PersistentImagePlaygroundProps
) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  if (userId === undefined) return null

  // Access tokens rotate on refresh; only a different account or login resets it.
  return (
    <PlaygroundSession key={`${userId}:${sessionId ?? ''}`}>
      {props.children}
    </PlaygroundSession>
  )
}
