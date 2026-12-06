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
  it('trims vendor names and validates the 64-character limit by Unicode code points', () => {
    const data = monitorDataSchema.parse(metadata)
    const form = createMonitorFormSchema(data, (key) => key)
    const vendor = '🌟'.repeat(64)
    const target = { ...data.targets[0], vendor: ` ${vendor} ` }
    expect(form.parse({ targets: [target] }).targets[0].vendor).toBe(vendor)
    for (const invalid of [`${vendor}x`, 'vendor\t']) {
      expect(
        form.safeParse({ targets: [{ ...target, vendor: invalid }] }).error
          ?.issues[0].path
      ).toEqual(['targets', 0, 'vendor'])
    }
  })

  it('loads legacy targets with their existing Chat and eight-token behavior', () => {
    expect(monitorDataSchema.parse(metadata).targets[0]).toEqual({
      ...legacyTarget,
      probe_protocol: 'chat_completions',
      probe_client: 'default',
      max_output_tokens: 8,
    })
  })

  it.each(['codex', 'dsh', 'availability_check'])(
    'preserves a Responses protocol, the %s simulated client and a larger output budget when loading saved settings',
    (probeClient) => {
      const target = {
        ...legacyTarget,
        probe_protocol: 'responses',
        probe_client: probeClient,
        max_output_tokens: 64,
      }
      const loaded = monitorDataSchema.parse({ ...metadata, targets: [target] })
      expect(loaded.targets[0]).toEqual(target)
      expect(
        createMonitorFormSchema(loaded, (key) => key).parse({
          targets: loaded.targets,
        }).targets[0]
      ).toEqual(target)
    }
  )

  it.each([0, -1, 4097, 1.5, Number.NaN])(
    'rejects output budget %s before submitting settings',
    (maxOutputTokens) => {
      const data = monitorDataSchema.parse(metadata)
      const target = {
        ...data.targets[0],
        max_output_tokens: maxOutputTokens,
      }
      const result = createMonitorFormSchema(data, (key) => key).safeParse({
        targets: [target],
      })
      expect(result.success).toBe(false)
      expect(result.error?.issues.map((issue) => issue.path)).toEqual([
        ['targets', 0, 'max_output_tokens'],
      ])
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

  it('rejects unsupported simulated clients when loading and submitting settings', () => {
    const target = {
      ...monitorDataSchema.parse(metadata).targets[0],
      probe_client: 'unsupported',
    }
    expect(
      monitorDataSchema.safeParse({ ...metadata, targets: [target] }).success
    ).toBe(false)
    expect(
      createMonitorFormSchema(
        monitorDataSchema.parse(metadata),
        (key) => key
      ).safeParse({ targets: [target] }).success
    ).toBe(false)
  })
})
