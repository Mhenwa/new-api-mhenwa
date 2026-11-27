import { Reorder } from 'motion/react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { AutoGroupOrderItem } from '@/components/auto-group-order-item'

import type { MonitorFormValues } from '../lib/admin-schema'

export function MonitorGroupOrder(props: {
  disabled: boolean
  onReorder: (targets: MonitorFormValues['targets']) => void
}) {
  const { t } = useTranslation()
  const form = useFormContext<MonitorFormValues>()
  const targets = useWatch({ control: form.control, name: 'targets' })
  const groups = [...new Set(targets.map((target) => target.group))]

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
        {groups.map((group, index) => (
          <AutoGroupOrderItem
            key={group}
            group={group}
            index={index}
            count={groups.length}
            onMove={moveGroup}
            disabled={props.disabled}
          />
        ))}
      </Reorder.Group>
    </section>
  )
}
