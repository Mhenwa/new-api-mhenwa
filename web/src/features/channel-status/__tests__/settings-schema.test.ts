import { describe, expect, it } from 'vitest'

import { createMonitorFormSchema, monitorDataSchema } from '../lib/admin-schema'

const legacyTarget = {
  group: 'standard',
  model: 'chat',
  probe_token_id: 21,
  interval_seconds: 300,
  timeout_seconds: 30,
}
const metadata = {
  targets: [legacyTarget],
  groups: ['standard'],
  models_by_group: { standard: ['chat'] },
  probe_tokens: [{ id: 21, group: 'standard', models: ['chat'] }],
}

describe('monitor protocol and output settings', () => {
  it('loads legacy targets with their existing Chat and eight-token behavior', () => {
    expect(monitorDataSchema.parse(metadata).targets[0]).toEqual({
      ...legacyTarget,
      probe_protocol: 'chat_completions',
      max_output_tokens: 8,
    })
  })

  it('preserves a Responses protocol and a larger output budget when loading saved settings', () => {
    const target = {
      ...legacyTarget,
      probe_protocol: 'responses',
      max_output_tokens: 64,
    }
    expect(
      monitorDataSchema.parse({ ...metadata, targets: [target] }).targets[0]
    ).toEqual(target)
  })

  it.each([0, -1, 4097, 1.5, Number.NaN])(
    'rejects output budget %s before submitting settings',
    (maxOutputTokens) => {
      const target = {
        ...legacyTarget,
        probe_protocol: 'chat_completions',
        max_output_tokens: maxOutputTokens,
      }
      expect(
        createMonitorFormSchema(
          monitorDataSchema.parse(metadata),
          (key) => key
        ).safeParse({ targets: [target] }).success
      ).toBe(false)
    }
  )

  it('rejects unsupported protocols instead of silently changing the selected request format', () => {
    expect(
      monitorDataSchema.safeParse({
        ...metadata,
        targets: [{ ...legacyTarget, probe_protocol: 'invalid' }],
      }).success
    ).toBe(false)
  })
})
