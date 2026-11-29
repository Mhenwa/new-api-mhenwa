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
import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'

import { useStatus } from '@/hooks/use-status'
import { getNotice } from '@/lib/api'
import {
  getAnnouncementKey,
  notificationScope,
  type NotificationAnnouncement,
  type NotificationItem,
} from '@/lib/notifications'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

const EMPTY_READ_KEYS: string[] = []

export function useNotifications() {
  const [popoverOpen, setPopoverOpen] = useState(false)
  const [activeTab, setActiveTab] = useState<'notice' | 'announcements'>(
    'notice'
  )
  const userId = useAuthStore((state) => state.auth.user?.id)
  const scope = notificationScope(userId)
  const readKeys = useNotificationStore(
    (state) => state.readKeysByUser[scope] ?? EMPTY_READ_KEYS
  )
  const markRead = useNotificationStore((state) => state.markRead)
  const {
    data: noticeResponse,
    isLoading: noticeLoading,
    refetch: refetchNotice,
  } = useQuery({
    queryKey: ['notice'],
    queryFn: async () => requireServerSuccess(await getNotice()),
    staleTime: 1000 * 60 * 5,
  })
  const { status, loading: statusLoading } = useStatus()
  const noticeContent = noticeResponse?.success
    ? (noticeResponse.data || '').trim()
    : ''
  const announcements = useMemo<NotificationAnnouncement[]>(() => {
    if (
      !status?.announcements_enabled ||
      !Array.isArray(status.announcements)
    ) {
      return []
    }
    return (status.announcements as NotificationAnnouncement[]).slice(0, 20)
  }, [status?.announcements_enabled, status?.announcements])
  const items = useMemo<NotificationItem[]>(() => {
    const entries: NotificationItem[] = announcements.map((item) => ({
      ...item,
      key: getAnnouncementKey(item),
      source: 'announcements',
    }))
    if (noticeContent) {
      entries.unshift({
        key: `notice:${noticeContent}`,
        content: noticeContent,
        source: 'notice',
      })
    }
    return entries
  }, [announcements, noticeContent])
  const unreadItems = useMemo(
    () => items.filter((item) => !readKeys.includes(item.key)),
    [items, readKeys]
  )
  const unreadNoticeCount = unreadItems.filter(
    (item) => item.source === 'notice'
  ).length

  return {
    scope,
    userId,
    notice: noticeContent,
    announcements,
    items,
    unreadItems,
    readKeys,
    loading: noticeLoading || statusLoading,
    unreadCount: unreadItems.length,
    unreadNoticeCount,
    unreadAnnouncementsCount: unreadItems.length - unreadNoticeCount,
    popoverOpen,
    setPopoverOpen,
    activeTab,
    setActiveTab,
    openPopover: (tab?: 'notice' | 'announcements') => {
      if (tab) setActiveTab(tab)
      setPopoverOpen(true)
    },
    closePopover: () => setPopoverOpen(false),
    markItemRead: (key: string) => markRead(scope, key),
    refetchNotice,
  }
}
