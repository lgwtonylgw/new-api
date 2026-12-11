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
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { useAuthStore } from '@/stores/auth-store'

import { AuthLayout } from '../auth-layout'
import { OAuthRegistrationForm } from './components/oauth-registration-form'
import { SignUpForm } from './components/sign-up-form'

export function SignUp() {
  const { t } = useTranslation()
  const registration = useAuthStore(
    (state) => state.auth.pendingOAuthRegistration
  )

  return (
    <AuthLayout>
      <div className='w-full space-y-8'>
        <div className='space-y-2'>
          <h2 className='text-center text-2xl font-semibold tracking-tight'>
            {registration
              ? t('Signing you in with {{provider}}', {
                  provider: registration.challenge.provider_name,
                })
              : t('Sign up')}
          </h2>
          {registration && (
            <p className='text-muted-foreground text-center text-sm'>
              {t(
                registration.challenge.existing_user
                  ? 'Set a password to complete sign in.'
                  : 'Set a password to complete your registration.'
              )}
            </p>
          )}
        </div>

        {registration ? (
          <OAuthRegistrationForm pending={registration} />
        ) : (
          <SignUpForm />
        )}

        {!registration?.challenge.existing_user && (
          <p className='text-muted-foreground text-center text-sm'>
            {t('Already have an account?')}{' '}
            <Link
              to='/sign-in'
              onClick={() =>
                useAuthStore.getState().auth.setPendingOAuthRegistration(null)
              }
              className='hover:text-primary font-medium underline underline-offset-4'
            >
              {t('Sign in')}
            </Link>
            .
          </p>
        )}
      </div>
    </AuthLayout>
  )
}
