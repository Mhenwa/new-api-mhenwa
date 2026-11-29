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
import { describe, expect, it } from 'vitest'

import { parseChatConfig } from '../lib/chat-links'
import {
  buildPlaygroundEmbedUrl,
  isImagePlaygroundUrl,
  normalizePlaygroundApiBaseUrl,
  withImagePlaygroundPreset,
} from '../lib/playground-embed'

describe('image playground URLs and presets', () => {
  it('recognizes only the exact HTTPS image site origin', () => {
    expect(isImagePlaygroundUrl('https://draw.mhenwa.cc/')).toBe(true)
    for (const value of [
      'https://draw.mhenwa.cc.evil.test/',
      'http://draw.mhenwa.cc/',
      'https://draw.mhenwa.cc:444/',
      'https://user:password@draw.mhenwa.cc/',
      'invalid',
    ]) {
      expect(isImagePlaygroundUrl(value)).toBe(false)
    }
  })

  it('includes only non-secret handshake parameters in the iframe URL', () => {
    const result = new URL(
      buildPlaygroundEmbedUrl(
        'https://draw.mhenwa.cc/?apiKey=secret#secret',
        'https://api.mhenwa.cc',
        'nonce'
      )
    )
    expect([...result.searchParams.keys()]).toEqual([
      'newapi_embed',
      'parent_origin',
      'embed_nonce',
    ])
    expect(result.searchParams.get('parent_origin')).toBe(
      'https://api.mhenwa.cc'
    )
    expect(result.hash).toBe('')
  })

  it('appends the image site without reordering existing links or duplicating an existing image preset', () => {
    const presets = parseChatConfig([
      { First: 'https://first.test' },
      { Second: 'https://second.test' },
    ])
    expect(
      withImagePlaygroundPreset(presets).map((preset) => preset.name)
    ).toEqual(['First', 'Second', 'GPT生图站'])
    const existing = parseChatConfig([
      { First: 'https://first.test' },
      { Drawing: 'https://draw.mhenwa.cc/' },
    ])
    expect(withImagePlaygroundPreset(existing)).toEqual(existing)
  })

  it('normalizes an HTTPS API base and rejects credentials, insecure remote hosts, and URL payloads', () => {
    expect(normalizePlaygroundApiBaseUrl('https://api.mhenwa.cc/')).toBe(
      'https://api.mhenwa.cc/v1'
    )
    expect(normalizePlaygroundApiBaseUrl('https://api.mhenwa.cc/v1/')).toBe(
      'https://api.mhenwa.cc/v1'
    )
    expect(normalizePlaygroundApiBaseUrl('http://localhost:3000/')).toBe(
      'http://localhost:3000/v1'
    )
    for (const value of [
      'http://api.mhenwa.cc',
      'https://user:key@api.mhenwa.cc',
      'https://api.mhenwa.cc/?key=secret',
      'javascript:alert(1)',
      'https://api.mhenwa.cc/#secret',
    ]) {
      expect(() => normalizePlaygroundApiBaseUrl(value)).toThrow()
    }
  })
})
