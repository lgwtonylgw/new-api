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
import { render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import type { SystemStatus } from '../types'
import { ForgotPassword } from './index'

let status: SystemStatus

vi.mock('@/hooks/use-status', () => ({ useStatus: () => ({ status }) }))
vi.mock('../auth-layout', () => ({
  AuthLayout: (props: { children: React.ReactNode }) => props.children,
}))
vi.mock('@tanstack/react-router', () => ({
  Link: (props: { to: string; children: React.ReactNode }) => (
    <a href={props.to}>{props.children}</a>
  ),
}))

it('offers a reset email while password login is on', () => {
  status = {}
  render(<ForgotPassword />)
  expect(screen.getByRole('button', { name: 'Send reset email' })).toBeVisible()
  expect(screen.getByRole('link')).toHaveAttribute('href', '/sign-up')
})

it('explains why no reset email is offered when password login is off', () => {
  status = { password_login_enabled: false }
  render(<ForgotPassword />)
  expect(
    screen.queryByRole('button', { name: 'Send reset email' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByText('Password login has been disabled by administrator')
  ).toBeVisible()
  expect(screen.getByRole('link')).toHaveAttribute('href', '/sign-in')
})
