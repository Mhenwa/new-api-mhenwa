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
export interface NotificationAnnouncement {
  id?: number | string
  title?: string
  content?: string
  extra?: string
  publishDate?: string
  type?: string
}

export interface NotificationItem extends NotificationAnnouncement {
  key: string
  source: 'notice' | 'announcements'
}

/** Include content even when an ID exists so editing a published item is unread. */
export function getAnnouncementKey(item: NotificationAnnouncement): string {
  return `announcement:${JSON.stringify({
    id: item.id ?? null,
    title: item.title?.trim() ?? '',
    content: item.content?.trim() ?? '',
    extra: item.extra?.trim() ?? '',
    publishDate: item.publishDate ?? '',
    type: item.type ?? '',
  })}`
}

export function notificationScope(userId: number | undefined): string {
  return userId === undefined ? 'guest' : `user:${userId}`
}
