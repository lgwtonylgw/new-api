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
import { SORT_OPTIONS, type SortOption } from '../constants'
import type { PricingModel } from '../types'
import { evaluateBillingExpression } from './billing-expression/runtime'
import { summarizeCreditPrices } from './credit-price'
import {
  getDynamicGroupRatios,
  getDynamicPricingSummary,
  hasTaskUsageSchema,
} from './dynamic-price'
import {
  getDisplayGroupRatio,
  isTokenBasedModel,
  supportsImagePricing,
} from './model-helpers'
import { withPluginPricing } from './plugin-pricing'
import { calculateTokenPrice } from './price'
import { evaluateTaskUsageExamples, getVideoUsageDimension } from './task-expr'

type PriceKind = 'input' | 'output' | 'request' | 'credit' | 'image' | 'video'

export const PRICE_SORTS: Partial<
  Record<SortOption, { kind: PriceKind; direction: number }>
> = {
  [SORT_OPTIONS.INPUT_PRICE_LOW]: { kind: 'input', direction: 1 },
  [SORT_OPTIONS.INPUT_PRICE_HIGH]: { kind: 'input', direction: -1 },
  [SORT_OPTIONS.OUTPUT_PRICE_LOW]: { kind: 'output', direction: 1 },
  [SORT_OPTIONS.OUTPUT_PRICE_HIGH]: { kind: 'output', direction: -1 },
  [SORT_OPTIONS.REQUEST_PRICE_LOW]: { kind: 'request', direction: 1 },
  [SORT_OPTIONS.REQUEST_PRICE_HIGH]: { kind: 'request', direction: -1 },
  [SORT_OPTIONS.CREDIT_PRICE_LOW]: { kind: 'credit', direction: 1 },
  [SORT_OPTIONS.CREDIT_PRICE_HIGH]: { kind: 'credit', direction: -1 },
  [SORT_OPTIONS.IMAGE_PRICE_LOW]: { kind: 'image', direction: 1 },
  [SORT_OPTIONS.IMAGE_PRICE_HIGH]: { kind: 'image', direction: -1 },
  [SORT_OPTIONS.VIDEO_PRICE_LOW]: { kind: 'video', direction: 1 },
  [SORT_OPTIONS.VIDEO_PRICE_HIGH]: { kind: 'video', direction: -1 },
}

export function getSortPrice(
  model: PricingModel,
  kind: PriceKind,
  group?: string
): number | undefined {
  if (kind === 'credit') return summarizeCreditPrices(model, group)?.min_usd
  if (kind === 'image' || kind === 'video') {
    return getTaskComparisonPrice(model, kind, group)
  }
  if (hasTaskUsageSchema(model)) return undefined

  const groupRatios = getDynamicGroupRatios(model, group)
  const ratio = groupRatios.groupRatioMultiplier
  const summary = getDynamicPricingSummary(model, {
    tokenUnit: 'M',
    ...groupRatios,
  })
  if (summary) {
    if (summary.isSpecialExpression || summary.isMixedBilling) return undefined
    const field = kind === 'input' ? 'inputPrice' : 'outputPrice'
    const entry = summary.entries.find((entry) => {
      if (kind === 'request') {
        return (
          entry.unit === 'request' &&
          (entry.field === 'fixedPrice' || entry.field === 'modelPrice')
        )
      }
      return entry.field === field && entry.unit === 'token'
    })
    return entry === undefined ? undefined : entry.value * ratio
  }
  if (model.billing_mode === 'tiered_expr' && model.billing_expr) {
    return undefined
  }
  if (kind === 'request') {
    if (isTokenBasedModel(model) || model.model_price == null) return undefined
    return model.model_price * ratio
  }
  return isTokenBasedModel(model)
    ? calculateTokenPrice(model, kind, ratio)
    : undefined
}

function getTaskComparisonPrice(
  model: PricingModel,
  kind: 'image' | 'video',
  group?: string
): number | undefined {
  const variants = model.billing_plugin_variants ?? []
  // With multiple providers there is no single configured quote for the task.
  if (variants.length > 1) return undefined
  if (variants.length === 1) model = withPluginPricing(model, variants[0])
  if (model.billing_mode !== 'tiered_expr' || !model.billing_expr) {
    return undefined
  }
  const schema = model.billing_usage_schema
  const ratio = getDisplayGroupRatio(model, group, kind === 'image')
  if (kind === 'video') {
    const dimension = getVideoUsageDimension(schema)
    if (!dimension) return undefined
    const example = model.billing_usage_examples?.find(
      ({ facts }) =>
        facts.seconds === 5 &&
        String(facts[dimension]).toLowerCase() === '768p' &&
        (facts.input_images ?? 0) === 0 &&
        (facts.input_video_seconds ?? 0) === 0
    )
    const [quote] = evaluateTaskUsageExamples(
      model.billing_expr,
      schema,
      example ? [example] : []
    )
    return quote && quote.total * ratio
  }
  if (!supportsImagePricing(model)) return undefined
  if (schema && hasTaskUsageSchema(model)) {
    if (schema.image_count?.type !== 'number') return undefined
    const example = model.billing_usage_examples?.find(
      ({ facts }) => facts.image_count === 1 && facts.size === '1024x1024'
    )
    const examples = example ? [example] : []
    if (
      !schema.size &&
      !schema.resolution &&
      Object.keys(schema).length === 1
    ) {
      examples.push({ label: '1024x1024', facts: { image_count: 1 } })
    }
    const [quote] = evaluateTaskUsageExamples(
      model.billing_expr,
      schema,
      examples
    )
    return quote && quote.total * ratio
  }
  const quote = evaluateBillingExpression(model.billing_expr, {
    imageCount: 1,
    request: { body: { n: 1, size: '1024x1024' } },
  })
  if (quote.status === 'success' && quote.billingUnit === 'request') {
    return quote.cost * ratio
  }
}
