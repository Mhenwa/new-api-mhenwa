import { Reorder } from 'motion/react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { AutoGroupOrderItem } from '@/components/auto-group-order-item'
import { ComboboxInput } from '@/components/ui/combobox-input'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'

import type { MonitorFormValues } from '../lib/admin-schema'

export function MonitorGroupOrder(props: {
  disabled: boolean
  onReorder: (targets: MonitorFormValues['targets']) => void
}) {
  const { t } = useTranslation()
  const form = useFormContext<MonitorFormValues>()
  const targets = useWatch({ control: form.control, name: 'targets' })
  const groups = [...new Set(targets.map((target) => target.group))]
  const vendorNames = new Set(
    targets
      .map((target) => target.vendor?.trim())
      .filter((name): name is string => Boolean(name))
  )
  const vendorOptions = [...vendorNames].map((name) => ({
    value: name,
    label: name,
  }))
  const errors = form.formState.errors.targets

  const setGroupVendor = (group: string, vendor: string) => {
    targets.forEach((target, index) => {
      if (target.group === group) {
        form.setValue(`targets.${index}.vendor`, vendor, { shouldDirty: true })
      }
    })
    if (form.formState.isSubmitted) void form.trigger('targets')
  }

  const reorderGroups = (order: string[]) => {
    if (props.disabled) return
    props.onReorder(
      order.flatMap((group) =>
        targets.filter((target) => target.group === group)
      )
    )
  }
  const moveGroup = (index: number, direction: 'up' | 'down') => {
    const nextIndex = direction === 'up' ? index - 1 : index + 1
    if (nextIndex < 0 || nextIndex >= groups.length) return
    const order = [...groups]
    ;[order[index], order[nextIndex]] = [order[nextIndex], order[index]]
    reorderGroups(order)
  }

  if (groups.length === 0) return null
  return (
    <section className='space-y-2' aria-label={t('Service status group order')}>
      <h3 className='font-medium'>{t('Service status group order')}</h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Drag groups or use the arrow buttons. Saving applies this order to the service status page and keeps each group’s models together.'
        )}
      </p>
      <Reorder.Group
        axis='y'
        values={groups}
        onReorder={reorderGroups}
        className='flex flex-col gap-2'
      >
        {groups.map((group, index) => {
          const targetIndex = targets.findIndex(
            (target) => target.group === group
          )
          const error = errors?.[targetIndex]?.vendor?.message
          return (
            <AutoGroupOrderItem
              key={group}
              group={group}
              index={index}
              count={groups.length}
              onMove={moveGroup}
              disabled={props.disabled}
            >
              <Field
                className='w-full sm:ml-auto sm:max-w-64'
                data-invalid={Boolean(error)}
              >
                <FieldLabel htmlFor={`monitor-group-vendor-${index}`}>
                  {t('Group vendor')}
                </FieldLabel>
                <ComboboxInput
                  id={`monitor-group-vendor-${index}`}
                  aria-label={t('Vendor for {{group}}', { group })}
                  aria-invalid={Boolean(error)}
                  placeholder={t('Select or enter a vendor')}
                  value={targets[targetIndex].vendor ?? ''}
                  options={vendorOptions}
                  onValueChange={(vendor) => setGroupVendor(group, vendor)}
                  allowCustomValue
                  disabled={props.disabled}
                />
                <FieldError>{error}</FieldError>
              </Field>
            </AutoGroupOrderItem>
          )
        })}
      </Reorder.Group>
    </section>
  )
}
