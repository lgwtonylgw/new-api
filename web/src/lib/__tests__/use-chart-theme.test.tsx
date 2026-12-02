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
import { renderHook, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import { useChartTheme } from '../use-chart-theme'

const { resolveThemeManager, setCurrentTheme } = vi.hoisted(() => ({
  resolveThemeManager: vi.fn(),
  setCurrentTheme: vi.fn(),
}))

vi.mock('@/context/theme-provider', () => ({
  useTheme: () => ({ resolvedTheme: 'dark' }),
}))

vi.mock('@visactor/vchart', () => ({
  get ThemeManager() {
    return resolveThemeManager()
  },
}))

it('renders after a failed theme load and retries on the next mount', async () => {
  resolveThemeManager
    .mockImplementationOnce(() => {
      throw new Error('Theme chunk unavailable')
    })
    .mockReturnValue({ setCurrentTheme })

  const first = renderHook(() => useChartTheme())
  await waitFor(() => expect(first.result.current.themeReady).toBe(true))
  expect(setCurrentTheme).not.toHaveBeenCalled()
  first.unmount()

  const second = renderHook(() => useChartTheme())
  await waitFor(() => expect(second.result.current.themeReady).toBe(true))
  expect(resolveThemeManager).toHaveBeenCalledTimes(2)
  expect(setCurrentTheme).toHaveBeenCalledWith('dark')
})
