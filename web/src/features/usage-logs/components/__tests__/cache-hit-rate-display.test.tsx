/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/ import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { CacheHitRateDisplay } from '../cache-hit-rate-display'

describe('CacheHitRateDisplay', () => {
  it('renders a one-decimal percentage and ring for known values', () => {
    render(<CacheHitRateDisplay value={96.94} />)

    expect(screen.getByText('96.9%')).toBeVisible()
    expect(screen.getByLabelText('96.9%')).toHaveAttribute(
      'data-slot',
      'cache-hit-rate'
    )
  })

  it('renders an em dash when cache usage is unknown', () => {
    render(<CacheHitRateDisplay />)

    expect(screen.getByText('—')).toBeVisible()
  })

  it('clamps out-of-range values before drawing the ring', () => {
    render(<CacheHitRateDisplay value={120} />)

    expect(screen.getByText('100%')).toBeVisible()
  })
})
