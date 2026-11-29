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
import { useEffect, useState } from 'react'

import { NotificationPopover } from '@/components/notification-popover'
import { AnnouncementDetailModal } from '@/features/dashboard/components/overview/announcement-detail-dialog'
import { useNotifications } from '@/hooks/use-notifications'

export function NotificationCenter() {
  const notifications = useNotifications()
  const [selection, setSelection] = useState<{
    scope: string
    key: string
  } | null>(null)
  const [dismissedVersion, setDismissedVersion] = useState('')
  const unreadVersion = `${notifications.scope}:${JSON.stringify(notifications.unreadItems.map((item) => item.key))}`
  const selectedItem =
    selection?.scope === notifications.scope
      ? notifications.items.find((item) => item.key === selection.key)
      : undefined

  useEffect(() => {
    if (
      notifications.userId === undefined ||
      notifications.loading ||
      notifications.popoverOpen ||
      selectedItem ||
      dismissedVersion === unreadVersion
    ) {
      return
    }
    const firstUnread = notifications.unreadItems[0]
    if (firstUnread) {
      setSelection({ scope: notifications.scope, key: firstUnread.key })
    }
  }, [
    notifications.userId,
    notifications.loading,
    notifications.popoverOpen,
    notifications.scope,
    notifications.unreadItems,
    selectedItem,
    dismissedVersion,
    unreadVersion,
  ])

  function openItem(key: string): void {
    notifications.closePopover()
    setSelection({ scope: notifications.scope, key })
  }

  function closeDetails(): void {
    setDismissedVersion(unreadVersion)
    setSelection(null)
  }

  return (
    <>
      <NotificationPopover
        open={notifications.popoverOpen}
        onOpenChange={notifications.setPopoverOpen}
        unreadCount={notifications.unreadCount}
        activeTab={notifications.activeTab}
        onTabChange={notifications.setActiveTab}
        notice={notifications.notice}
        announcements={notifications.announcements}
        loading={notifications.loading}
        noticeRead={notifications.unreadNoticeCount === 0}
        readKeys={notifications.readKeys}
        onViewNotice={() => {
          const notice = notifications.items.find(
            (item) => item.source === 'notice'
          )
          if (notice) openItem(notice.key)
        }}
        onViewAnnouncement={openItem}
      />
      <AnnouncementDetailModal
        open={!!selectedItem}
        onOpenChange={(open) => {
          if (!open) closeDetails()
        }}
        announcement={selectedItem ?? null}
        read={
          selectedItem
            ? notifications.readKeys.includes(selectedItem.key)
            : false
        }
        onMarkRead={() => {
          if (selectedItem) notifications.markItemRead(selectedItem.key)
          closeDetails()
        }}
      />
    </>
  )
}
