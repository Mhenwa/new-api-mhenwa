import { Controller, useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Field, FieldError, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { TableCell } from '@/components/ui/table'
import { useMediaQuery } from '@/hooks/use-media-query'

import type { MonitorFormValues } from '../lib/admin-schema'

export function MonitorProbeFields(props: {
  index: number
  disabled: boolean
}) {
  const { t } = useTranslation()
  const form = useFormContext<MonitorFormValues>()
  const isMobile = useMediaQuery('(max-width: 640px)')
  const errors = form.formState.errors.targets?.[props.index]
  const protocolId = `monitor-protocol-${props.index}`
  const clientId = `monitor-client-${props.index}`
  const outputId = `monitor-output-${props.index}`
  const clientOptions = [
    { value: 'default', label: t('Default (no simulation)') },
    { value: 'codex', label: 'Codex CLI (Codex prompt)' },
    { value: 'claude_code', label: 'Claude Code' },
    { value: 'opencode', label: 'OpenCode' },
    { value: 'dsh', label: 'DeepSeek Harness' },
    { value: 'availability_check', label: 'NewAPI-AvailabilityCheck/1.0' },
  ]

  return (
    <>
      <TableCell className='align-top'>
        <Field
          data-invalid={Boolean(errors?.probe_protocol)}
          data-disabled={props.disabled}
        >
          <FieldLabel className='sr-only' htmlFor={protocolId}>
            {t('Probe protocol')} {props.index + 1}
          </FieldLabel>
          <Controller
            control={form.control}
            name={`targets.${props.index}.probe_protocol`}
            render={({ field }) =>
              isMobile ? (
                <NativeSelect
                  id={protocolId}
                  value={field.value}
                  onBlur={field.onBlur}
                  disabled={props.disabled}
                  aria-invalid={Boolean(errors?.probe_protocol)}
                  className='w-full'
                  onChange={field.onChange}
                >
                  <NativeSelectOption value='chat_completions'>
                    Chat Completions
                  </NativeSelectOption>
                  <NativeSelectOption value='responses'>
                    Responses
                  </NativeSelectOption>
                </NativeSelect>
              ) : (
                <Select
                  value={field.value}
                  disabled={props.disabled}
                  onValueChange={(value) => {
                    if (value !== null) field.onChange(value)
                  }}
                >
                  <SelectTrigger
                    id={protocolId}
                    onBlur={field.onBlur}
                    aria-invalid={Boolean(errors?.probe_protocol)}
                    className='w-full'
                  >
                    <SelectValue>
                      {field.value === 'responses'
                        ? 'Responses'
                        : 'Chat Completions'}
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem value='chat_completions'>
                        Chat Completions
                      </SelectItem>
                      <SelectItem value='responses'>Responses</SelectItem>
                    </SelectGroup>
                  </SelectContent>
                </Select>
              )
            }
          />
          <FieldError>{errors?.probe_protocol?.message}</FieldError>
        </Field>
      </TableCell>
      <TableCell className='align-top'>
        <Field
          data-invalid={Boolean(errors?.probe_client)}
          data-disabled={props.disabled}
        >
          <FieldLabel className='sr-only' htmlFor={clientId}>
            {t('Simulated request client')} {props.index + 1}
          </FieldLabel>
          <Controller
            control={form.control}
            name={`targets.${props.index}.probe_client`}
            render={({ field }) =>
              isMobile ? (
                <NativeSelect
                  id={clientId}
                  value={field.value}
                  onBlur={field.onBlur}
                  onChange={field.onChange}
                  disabled={props.disabled}
                  aria-invalid={Boolean(errors?.probe_client)}
                  className='w-full'
                >
                  {clientOptions.map((option) => (
                    <NativeSelectOption key={option.value} value={option.value}>
                      {option.label}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              ) : (
                <Select
                  value={field.value}
                  disabled={props.disabled}
                  onValueChange={(value) => {
                    if (value !== null) field.onChange(value)
                  }}
                >
                  <SelectTrigger
                    id={clientId}
                    onBlur={field.onBlur}
                    aria-invalid={Boolean(errors?.probe_client)}
                    className='w-full'
                  >
                    <SelectValue>
                      {
                        clientOptions.find(
                          (option) => option.value === field.value
                        )?.label
                      }
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {clientOptions.map((option) => (
                        <SelectItem key={option.value} value={option.value}>
                          {option.label}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              )
            }
          />
          <FieldError>{errors?.probe_client?.message}</FieldError>
        </Field>
      </TableCell>
      <TableCell className='align-top'>
        <Field
          data-invalid={Boolean(errors?.max_output_tokens)}
          data-disabled={props.disabled}
        >
          <FieldLabel className='sr-only' htmlFor={outputId}>
            {t('Maximum output tokens')} {props.index + 1}
          </FieldLabel>
          <Input
            id={outputId}
            type='number'
            min={1}
            max={4096}
            step={1}
            disabled={props.disabled}
            aria-invalid={Boolean(errors?.max_output_tokens)}
            {...form.register(`targets.${props.index}.max_output_tokens`, {
              setValueAs: (value: string) => (value === '' ? 0 : Number(value)),
            })}
          />
          <FieldError>{errors?.max_output_tokens?.message}</FieldError>
        </Field>
      </TableCell>
    </>
  )
}
