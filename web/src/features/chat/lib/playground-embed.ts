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
import type { ChatPreset } from './chat-links'

export const IMAGE_PLAYGROUND_ORIGIN = 'https://draw.mhenwa.cc'

export function isImagePlaygroundUrl(value: string): boolean {
  try {
    const url = new URL(value)
    return (
      url.origin === IMAGE_PLAYGROUND_ORIGIN && !url.username && !url.password
    )
  } catch {
    return false
  }
}

export function withImagePlaygroundPreset(presets: ChatPreset[]): ChatPreset[] {
  if (
    presets.some(
      (preset) => preset.type === 'web' && isImagePlaygroundUrl(preset.url)
    )
  ) {
    return presets
  }
  return [
    ...presets,
    {
      id: String(
        Math.max(-1, ...presets.map((preset) => Number(preset.id))) + 1
      ),
      name: 'GPT生图站',
      url: `${IMAGE_PLAYGROUND_ORIGIN}/`,
      type: 'web',
    },
  ]
}

export function buildPlaygroundEmbedUrl(
  value: string,
  parentOrigin: string,
  nonce: string
): string {
  if (!isImagePlaygroundUrl(value)) {
    throw new Error('Invalid image playground URL')
  }
  const url = new URL(value)
  // Existing import links may contain credentials; the embed URL carries only handshake metadata.
  url.search = ''
  url.hash = ''
  url.searchParams.set('newapi_embed', '1')
  url.searchParams.set('parent_origin', parentOrigin)
  url.searchParams.set('embed_nonce', nonce)
  return url.toString()
}

export function normalizePlaygroundApiBaseUrl(value: string): string {
  let url: URL
  try {
    url = new URL(value)
  } catch {
    throw new Error('Invalid image playground API address')
  }
  const isLocal = ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)
  if (
    (url.protocol !== 'https:' && !(url.protocol === 'http:' && isLocal)) ||
    url.username ||
    url.password ||
    url.search ||
    url.hash
  ) {
    throw new Error('Invalid image playground API address')
  }
  const path = url.pathname.replace(/\/+$/, '')
  url.pathname = path.endsWith('/v1') ? path : `${path}/v1`
  return url.toString().replace(/\/$/, '')
}
