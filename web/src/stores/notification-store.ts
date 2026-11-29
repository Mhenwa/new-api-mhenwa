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
import { create } from 'zustand'
import { persist } from 'zustand/middleware'

interface NotificationState {
  readKeysByUser: Record<string, string[]>
  markRead: (scope: string, key: string) => void
}

/** Read acknowledgements are local to this browser and isolated by account. */
export const useNotificationStore = create<NotificationState>()(
  persist(
    (set) => ({
      readKeysByUser: {},
      markRead: (scope, key) => {
        set((state) => ({
          readKeysByUser: {
            ...state.readKeysByUser,
            [scope]: [
              ...new Set([...(state.readKeysByUser[scope] ?? []), key]),
            ].slice(-100),
          },
        }))
      },
    }),
    {
      name: 'notification-storage',
      version: 1,
      // Legacy global acknowledgements cannot be attributed to an account.
      migrate: () => ({ readKeysByUser: {} }),
      partialize: (state) => ({ readKeysByUser: state.readKeysByUser }),
    }
  )
)
