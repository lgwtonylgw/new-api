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
import { describe, expect, it } from 'vitest'

import { sortModels } from '../lib/filters'
import type { PricingModel } from '../types'

const models: PricingModel[] = [
  {
    id: 1,
    model_name: 'zeta',
    quota_type: 0,
    model_ratio: 2,
    completion_ratio: 1,
    enable_groups: ['default'],
  },
  {
    id: 2,
    model_name: 'alpha',
    quota_type: 0,
    model_ratio: 3,
    completion_ratio: 1,
    enable_groups: ['default'],
  },
  {
    id: 3,
    model_name: 'beta',
    quota_type: 1,
    model_price: 1,
    model_ratio: 0,
    completion_ratio: 0,
    enable_groups: ['default'],
  },
]

describe('model square sorting', () => {
  it.each([
    ['recommended', ['beta', 'alpha', 'zeta']],
    ['requests', ['zeta', 'alpha', 'beta']],
    ['tokens', ['alpha', 'beta', 'zeta']],
  ])(
    'follows the server order for %s and sorts the rest by name',
    (sortBy, expected) => {
      const order = {
        recommended: ['beta', 'unlisted'],
        requests: ['zeta'],
        tokens: ['alpha'],
      }
      expect(
        sortModels(models, sortBy, order).map((model) => model.model_name)
      ).toEqual(expected)
    }
  )

  it('falls back to names if the server has no order', () => {
    expect(
      sortModels(models, 'recommended').map((model) => model.model_name)
    ).toEqual(['alpha', 'beta', 'zeta'])
  })

  it('sorts comparable prices and puts unrelated rates last in both directions', () => {
    const candidates = models.map((model) =>
      model.id === 1 ? { ...model, completion_ratio: 5 } : model
    )
    const order = (sort: string) =>
      sortModels(candidates, sort).map((model) => model.model_name)
    expect(order('input-price-low')).toEqual(['zeta', 'alpha', 'beta'])
    expect(order('input-price-high')).toEqual(['alpha', 'zeta', 'beta'])
    expect(order('output-price-low')).toEqual(['alpha', 'zeta', 'beta'])
    expect(order('request-price-low')).toEqual(['beta', 'alpha', 'zeta'])
  })

  it('orders expression and ordinary prices by their selected-group sale price', () => {
    const groupedModels = models.map((model): PricingModel => {
      const group_ratio = { default: 1, premium: 3 }
      const groupPricing = {
        ...model,
        group_ratio,
        enable_groups: ['default', 'premium'],
      }
      if (model.id === 1) {
        return {
          ...groupPricing,
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 1 + c * 1)',
        }
      }
      return { ...groupPricing, model_ratio: 0.35 }
    })
    const order = (sort: string) =>
      sortModels(groupedModels, sort, undefined, 'premium').map(
        (model) => model.model_name
      )
    expect(order('input-price-low')).toEqual(['alpha', 'zeta', 'beta'])
    expect(order('output-price-low')).toEqual(['alpha', 'zeta', 'beta'])

    const requestModels = groupedModels.map((model): PricingModel => {
      if (model.id === 1) {
        return { ...model, billing_expr: 'tier("base", fixed(1))' }
      }
      return model.id === 3 ? { ...model, model_price: 0.7 } : model
    })
    expect(
      sortModels(requestModels, 'request-price-low', undefined, 'premium').map(
        (model) => model.model_name
      )
    ).toEqual(['beta', 'zeta', 'alpha'])
  })

  it('uses the lowest visible channel credit price in the selected group', () => {
    const candidates = models.map((model) => {
      if (model.id === 1) {
        return {
          ...model,
          upstream_credit_prices: {
            default: { min_usd: 0.05, max_usd: 0.06 },
            premium: { min_usd: 0.01, max_usd: 0.02 },
          },
        }
      }
      if (model.id === 2) {
        return {
          ...model,
          upstream_credit_prices: { default: { min_usd: 0.03, max_usd: 0.04 } },
        }
      }
      return model
    })
    const order = (group: string) =>
      sortModels(candidates, 'credit-price-low', undefined, group).map(
        (model) => model.model_name
      )
    expect(order('all')).toEqual(['zeta', 'alpha', 'beta'])
    expect(order('default')).toEqual(['alpha', 'zeta', 'beta'])
  })

  it('only compares videos with the same duration and resolution without reference media', () => {
    const schema = {
      seconds: { type: 'number' as const, unit: 'second' as const },
      resolution: { enum: ['768P', '1080P'] },
    }
    const candidates = models.map<PricingModel>((model) => ({
      ...model,
      billing_mode: 'tiered_expr',
      billing_expr: `tier("base", u("seconds") * ${model.id})`,
      billing_usage_schema: schema,
      billing_usage_examples: [
        {
          label: 'Unrelated',
          facts: { seconds: 4, resolution: '768P', input_images: 0 },
        },
        {
          label: 'Reference image',
          facts: { seconds: 5, resolution: '768P', input_images: 1 },
        },
        {
          label: 'Comparison',
          facts: {
            seconds: 5,
            resolution: model.id === 1 ? '1080P' : '768P',
            input_images: 0,
          },
        },
      ],
    }))
    expect(
      sortModels(candidates, 'video-price-low').map((model) => model.model_name)
    ).toEqual(['alpha', 'beta', 'zeta'])
  })

  it('simulates one 1024×1024 image for size-based prices', () => {
    const candidates = models.map<PricingModel>((model) => ({
      ...model,
      supported_endpoint_types: ['image-generation'],
      billing_mode: 'tiered_expr',
      billing_expr: `param("size") == "1024x1024" ? tier("standard", fixed(${
        4 - model.id
      })) * image_count : tier("large", fixed(${model.id})) * image_count`,
    }))
    expect(
      sortModels(candidates, 'image-price-low').map((model) => model.model_name)
    ).toEqual(['beta', 'alpha', 'zeta'])
  })
})
