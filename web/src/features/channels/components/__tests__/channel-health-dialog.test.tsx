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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import type { ChannelHealthRow } from '../../api'
import { ChannelHealthDialog } from '../dialogs/channel-health-dialog'

test('health loads on demand, filters attempts, and hides channel identity', async () => {
  const user = userEvent.setup()
  const row: ChannelHealthRow = {
    channel_id: 33,
    first_output_p95_ms: 321,
    first_output_count: 7,
    circuit: 'open',
    routing_active: true,
    settled: 8,
    matched: 4,
    charged_usd: 1.5,
    matched_usd: 1,
    cost_usd: 1.2,
    channel_name: 'Primary station',
    group: 'default',
    model: 'chat-alpha',
    upstream_model: 'mapped-alpha',
    protocol: 'openai',
    stream: true,
    attempts: 10,
    failures: 2,
    recovered: 1,
    average_ms: 420,
    success_average_ms: 500,
    failure_average_ms: 100,
    first_data_p95_ms: 0,
    first_data_count: 8,
    last_seen: 1800000000,
    last_status: 200,
    last_failed: true,
  }
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        enabled: true,
        truncated: true,
        as_of: 1800000001,
        rows: [
          row,
          {
            ...row,
            channel_id: 34,
            circuit: 'learning',
            matched: 0,
            matched_usd: 0,
            cost_usd: 0,
            first_output_p95_ms: null,
            last_failed: false,
            channel_name: 'Second station',
            model: 'chat-beta',
            upstream_model: 'chat-beta',
            failures: 0,
            success_average_ms: 420,
            failure_average_ms: null,
            first_data_p95_ms: null,
            first_data_count: 0,
          },
        ],
      },
    },
  })
  const client = new QueryClient()
  const view = (visible: boolean) => (
    <QueryClientProvider client={client}>
      <ChannelHealthDialog sensitiveVisible={visible} />
    </QueryClientProvider>
  )
  const { rerender } = render(view(true))
  expect(get).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Channel health' }))
  expect(await screen.findByText(/Primary station/)).toBeTruthy()
  expect(screen.getByText('80%')).toBeTruthy()
  expect(screen.getByText('100%')).toBeTruthy()
  expect(screen.getByText('500 ms')).toBeTruthy()
  expect(screen.getByText('100 ms')).toBeTruthy()
  expect(screen.getByText('420 ms')).toBeTruthy()
  expect(screen.queryByText('0 ms')).toBeNull()
  expect(screen.getAllByText('HTTP 200')).toHaveLength(2)
  expect(screen.getByText('Success')).toBeTruthy()
  expect(screen.getAllByText('Failed')).toHaveLength(2)
  expect(screen.getByText('0 ms (8)')).toBeTruthy()
  expect(screen.getByText(/window is incomplete/)).toBeTruthy()
  expect(screen.getByText('Circuit open')).toBeTruthy()
  expect(screen.getByText('321 ms (7)')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Group' }))
  expect(screen.getByText('4 / 16')).toBeTruthy()
  expect(screen.getByText(/-20%/)).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Model' }))
  expect(screen.getByText('0 / 8')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Route health' }))
  await user.type(screen.getByRole('searchbox'), 'beta')
  expect(screen.queryByText(/Primary station/)).toBeNull()
  expect(screen.getByText(/Second station/)).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '1 hour' }))
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/channel/health',
      expect.objectContaining({ params: { minutes: 60 } })
    )
  )
  rerender(view(false))
  expect(await screen.findByText('••••')).toBeTruthy()
  expect(screen.queryByText(/-20%/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Group' })).toBeNull()
  expect(screen.queryByText(/Second station/)).toBeNull()
  await user.clear(screen.getByRole('searchbox'))
  await user.type(screen.getByRole('searchbox'), 'station')
  expect(screen.getByText('No data available')).toBeTruthy()
})
