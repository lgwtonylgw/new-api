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
import { FILTER_ALL } from '../constants'
import type { PricingCreditRange, PricingModel } from '../types'

export type CreditPrice = PricingCreditRange & {
  min_usd: number
  max_usd: number
}

export function hasCreditPrice(
  range?: PricingCreditRange
): range is CreditPrice {
  return range?.min_usd !== undefined && range.max_usd !== undefined
}

export function formatCreditRange(range: CreditPrice, locale?: string) {
  const low = range.min_usd
  const high = range.max_usd
  // The channel unit price is always in USD and may have more than two decimals.
  const format = new Intl.NumberFormat(locale, {
    maximumSignificantDigits: 17,
    notation: low < 0.000001 || high >= 1e12 ? 'scientific' : 'standard',
  })
  const minimum = `$${format.format(low)}`
  return low === high ? minimum : `${minimum}–$${format.format(high)}`
}

export function summarizeCreditPrices(
  model: PricingModel,
  selectedGroup?: string
) {
  const prices = model.upstream_credit_prices
  if (!prices) return undefined
  if (selectedGroup && selectedGroup !== FILTER_ALL) {
    return Object.hasOwn(prices, selectedGroup)
      ? prices[selectedGroup]
      : undefined
  }

  let minimum = Infinity
  let maximum = 0
  let hasModelPricing = false
  for (const price of Object.values(prices)) {
    hasModelPricing ||= price.has_model_pricing === true
    if (!hasCreditPrice(price)) continue
    minimum = Math.min(minimum, price.min_usd)
    maximum = Math.max(maximum, price.max_usd)
  }
  if (maximum === 0) return undefined
  return {
    min_usd: minimum,
    max_usd: maximum,
    has_model_pricing: hasModelPricing,
  }
}
