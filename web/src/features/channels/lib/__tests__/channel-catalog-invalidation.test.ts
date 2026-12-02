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
import { QueryClient } from '@tanstack/react-query'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  handleBatchDelete,
  handleBatchDisable,
  handleDisableChannel,
  handleDisableTagChannels,
  handleDeleteChannel,
  handleEnableChannel,
} from '../channel-actions'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('channel catalog invalidation', () => {
  it.each([
    ['enable', (client: QueryClient) => handleEnableChannel(1, client)],
    ['disable', (client: QueryClient) => handleDisableChannel(1, client)],
    ['delete', (client: QueryClient) => handleDeleteChannel(1, client)],
    ['batch disable', (client: QueryClient) => handleBatchDisable([1], client)],
    ['batch delete', (client: QueryClient) => handleBatchDelete([1], client)],
    [
      'tag disable',
      (client: QueryClient) => handleDisableTagChannels('test', client),
    ],
  ] as const)(
    'reloads cached model square prices after %s succeeds',
    async (_, changeChannel) => {
      vi.spyOn(api, 'post').mockResolvedValue({
        data: { success: true, data: 1 },
      })
      vi.spyOn(api, 'delete').mockResolvedValue({ data: { success: true } })
      const queryClient = new QueryClient()
      const queryKey = ['pricing']
      const queryFn = vi.fn().mockResolvedValue({ price: 0.08 })
      queryClient.setQueryData(queryKey, { price: 0.06 })
      expect(
        await queryClient.fetchQuery({ queryKey, queryFn, staleTime: Infinity })
      ).toEqual({ price: 0.06 })

      await changeChannel(queryClient)

      expect(
        await queryClient.fetchQuery({ queryKey, queryFn, staleTime: Infinity })
      ).toEqual({ price: 0.08 })
      expect(queryFn).toHaveBeenCalledTimes(1)
      queryClient.clear()
    }
  )
})
