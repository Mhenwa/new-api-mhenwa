import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { getChannelStatus } from '../api'

const sample = {
  id: 'real-1',
  source: 'real',
  status: 'healthy',
  observed_at: 1_797_498_001,
  order_ms: 1_797_498_001_001,
  ttft_ms: 420,
  latency_ms: 1820,
}

afterEach(() => vi.restoreAllMocks())

describe('individual channel observation response', () => {
  it('preserves recorded error details for failed probes and real requests', async () => {
    const detail = {
      code: 'INVALID_API_KEY',
      message: 'Invalid API key',
      status_code: 401,
    }
    const failedReal = {
      ...sample,
      status: 'error',
      error_detail: detail,
    }
    const failedProbe = {
      ...failedReal,
      id: 'probe-1',
      source: 'probe',
      order_ms: sample.order_ms + 1,
    }
    vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          targets: [
            {
              group: 'standard',
              model: 'chat',
              history: {
                observations: [failedReal, failedProbe],
                real_samples: [failedReal],
              },
            },
          ],
        },
      },
    } as never)

    const response = await getChannelStatus(undefined, 'group')
    const history = response.data?.targets[0].history

    expect(history?.observations).toHaveLength(2)
    expect(history?.observations[0].error_detail).toEqual(detail)
    expect(history?.observations[1].error_detail).toEqual(detail)
    expect(history?.real_samples[0].error_detail).toEqual(detail)
  })

  it('keeps observations with missing or malformed error details', async () => {
    const invalidDetails = [
      undefined,
      null,
      'invalid error',
      [],
      {},
      { code: 401, message: 'Invalid API key' },
      { code: 'INVALID_API_KEY', message: false },
      { code: ' ', message: 'Invalid API key' },
      { code: 'INVALID_API_KEY', message: '' },
    ]
    vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          targets: [
            {
              group: 'standard',
              model: 'chat',
              history: {
                observations: invalidDetails.map((detail, index) => ({
                  ...sample,
                  id: `failure-${index}`,
                  status: 'error',
                  error_detail: detail,
                })),
                real_samples: [],
              },
            },
          ],
        },
      },
    } as never)

    const response = await getChannelStatus()
    const observations = response.data?.targets[0].history?.observations

    expect(observations).toHaveLength(invalidDetails.length)
    for (const observation of observations ?? []) {
      expect(observation.status).toBe('error')
      expect(observation.error_detail).toBeUndefined()
    }
  })

  it('retains valid diagnostics when the optional HTTP status is invalid or absent', async () => {
    const message = `Stream failed\n${'详细信息 '.repeat(100)}`
    const invalidStatuses = [undefined, null, '502', 0, 399, 600, 502.5]
    vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          targets: [
            {
              group: 'standard',
              model: 'chat',
              history: {
                observations: invalidStatuses.map((status, index) => ({
                  ...sample,
                  id: `failure-${index}`,
                  status: 'error',
                  error_detail: {
                    code: 'STREAM_RESPONSE_FAILED',
                    message,
                    status_code: status,
                    extra_field: 'discard this field',
                  },
                })),
                real_samples: [],
              },
            },
          ],
        },
      },
    } as never)

    const response = await getChannelStatus()
    const observations = response.data?.targets[0].history?.observations

    expect(observations).toHaveLength(invalidStatuses.length)
    for (const observation of observations ?? []) {
      expect(observation.error_detail).toEqual({
        code: 'STREAM_RESPONSE_FAILED',
        message,
        status_code: undefined,
      })
    }
  })

  it('sorts and deduplicates bounded mixed observations and preserves independent real samples', async () => {
    const probes = Array.from({ length: 65 }, (_, index) => ({
      ...sample,
      id: `probe-${index}`,
      source: 'probe',
      order_ms: sample.order_ms + index + 1,
    }))
    const realSamples = Array.from({ length: 35 }, (_, index) => ({
      ...sample,
      id: `real-${index}`,
      order_ms: sample.order_ms - index,
    }))
    vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          updated_at: sample.observed_at,
          targets: [
            {
              group: 'standard',
              model: 'chat',
              status: 'healthy',
              source: 'probe',
              history: {
                observations: [...probes, probes[64]],
                real_samples: [probes[64], ...realSamples, realSamples[0]],
                sample_count: 999,
                success_rate: 0,
              },
            },
          ],
        },
      },
    } as never)
    const response = await getChannelStatus()
    const history = response.data?.targets[0].history
    expect(history?.observations).toHaveLength(60)
    expect(history?.observations[0].id).toBe('probe-64')
    expect(history?.observations[59].id).toBe('probe-5')
    expect(history?.real_samples).toHaveLength(30)
    expect(history?.real_samples[0].id).toBe('real-0')
    expect(history?.real_samples[29].id).toBe('real-29')
  })

  it('ignores invalid samples without converting legacy minute buckets into requests', async () => {
    vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          updated_at: sample.observed_at,
          targets: [
            {
              group: 'standard',
              model: 'chat',
              status: 'healthy',
              source: 'real',
              history: { buckets: [{ sample_count: 20 }], sample_count: 20 },
            },
            {
              group: 'premium',
              model: 'chat',
              status: 'error',
              source: 'real',
              history: {
                observations: [
                  { ...sample, id: 'bad-status', status: 'unknown' },
                  { ...sample, id: 'bad-time', order_ms: -1 },
                  { ...sample, id: 'bad-source', source: 'none' },
                  { ...sample, id: '', status: 'error' },
                  {
                    ...sample,
                    status: 'error',
                    ttft_ms: -10,
                    output_tokens: 0,
                  },
                ],
                real_samples: [],
              },
            },
          ],
        },
      },
    } as never)
    const response = await getChannelStatus()
    expect(response.data?.targets[0].history).toBeUndefined()
    expect(response.data?.targets[0].status).toBe('healthy')
    const observations = response.data?.targets[1].history?.observations
    expect(observations).toHaveLength(1)
    expect(observations?.[0]).toMatchObject({
      status: 'error',
      output_tokens: 0,
    })
    expect(observations?.[0].ttft_ms).toBeUndefined()
  })
})
