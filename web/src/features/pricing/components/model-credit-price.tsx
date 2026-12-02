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
import { useTranslation } from 'react-i18next'

import { GroupBadge } from '@/components/group-badge'
import { toIntlLocale } from '@/i18n/languages'

import {
  hasCreditPrice,
  summarizeCreditPrices,
  type CreditPrice,
} from '../lib/credit-price'
import type { PricingModel } from '../types'

function formatCreditRange(range: CreditPrice, locale: string | undefined) {
  const low = range.min_usd
  const high = range.max_usd
  // The channel unit price is always in USD and may have more than two decimals.
  const format = new Intl.NumberFormat(locale, {
    maximumSignificantDigits: 17,
    notation: low < 0.000001 || high >= 1e12 ? 'scientific' : 'standard',
  })
  const minimum = format.format(low)
  return low === high ? minimum : `${minimum}–${format.format(high)}`
}

export function ModelCreditPrice(props: {
  model: PricingModel
  selectedGroup?: string
}) {
  const { t, i18n } = useTranslation()
  const price = summarizeCreditPrices(props.model, props.selectedGroup)
  if (!hasCreditPrice(price)) return null

  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <span className='block min-w-0 space-y-0.5 text-xs'>
      <span className='text-muted-foreground block'>{t('Credit price')}</span>
      <span className='block font-mono text-sm break-words tabular-nums'>
        {t('{{price}} USD / credit', {
          price: formatCreditRange(price, locale),
        })}
      </span>
      {price.has_model_pricing && (
        <span className='text-muted-foreground block'>
          {t('Some channels use model pricing')}
        </span>
      )}
    </span>
  )
}

export function ModelCreditPricesByGroup(props: { model: PricingModel }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const pricedGroups = Object.entries(props.model.upstream_credit_prices ?? {})
    .filter((entry): entry is [string, CreditPrice] => hasCreditPrice(entry[1]))
    .sort(([left], [right]) => left.localeCompare(right, locale))
  if (!pricedGroups.length) return null

  return (
    <section className='space-y-2'>
      <h2 className='text-muted-foreground text-xs font-semibold tracking-wider uppercase'>
        {t('Credit prices by group')}
      </h2>
      <dl className='divide-y rounded-lg border'>
        {pricedGroups.map(([group, price]) => (
          <div
            key={group}
            className='flex flex-wrap items-start justify-between gap-2 px-3 py-2'
          >
            <dt>
              <GroupBadge group={group} />
            </dt>
            <dd className='min-w-0 text-end'>
              <div className='font-mono text-sm break-words tabular-nums'>
                {t('{{price}} USD / credit', {
                  price: formatCreditRange(price, locale),
                })}
              </div>
              {price.has_model_pricing && (
                <div className='text-muted-foreground text-xs'>
                  {t('Some channels use model pricing')}
                </div>
              )}
            </dd>
          </div>
        ))}
      </dl>
      <p className='text-muted-foreground text-xs'>
        {t('Requests without reported credits use model pricing.')}
      </p>
    </section>
  )
}
