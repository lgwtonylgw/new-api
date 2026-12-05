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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { ComboboxInput } from '@/components/ui/combobox-input'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getChannelCostComparison,
  getChannels,
  startChannelCostComparison,
} from '../../api'
import type {
  Channel,
  ChannelCostComparisonConfig,
  ChannelCostEndpoint,
  ChannelCostGroupRates,
  ChannelCostSide,
  ChannelCostSource,
} from '../../types'
import { ChannelCostComparisonReport } from './channel-cost-comparison-report'

const initialSide: ChannelCostSide = {
  channel_id: 0,
  source: 'usage',
  usd_per_unit: 1,
}
const initialConfig: ChannelCostComparisonConfig = {
  channels: [initialSide, initialSide],
  model: '',
  endpoint: 'openai-response',
  stream: true,
  reasoning: '',
  rounds: 3,
  stop_at_usd: 1,
  dedicated_keys: false,
}

async function loadComparisonChannels() {
  const items: Channel[] = []
  for (let p = 1; ; p++) {
    const data = requireServerSuccess(
      await getChannels({ p, page_size: 100, id_sort: true })
    ).data
    if (!data?.items.length) break
    items.push(...data.items)
    if (items.length >= data.total) break
  }
  return items.filter(
    (channel) => channel.models && !channel.channel_info?.is_multi_key
  )
}

export function ChannelCostComparisonDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const sourceLabels: Record<ChannelCostSource, string> = {
    usage: t('Upstream usage'),
    credits: t('Upstream credits'),
    group_ratio: t('Group ratio estimate'),
  }
  const rateFields = [
    { key: 'ratio', label: t('Upstream group ratio'), max: 1000 },
    { key: 'input', label: t('Base input price'), max: 1000000 },
    { key: 'output', label: t('Base output price'), max: 1000000 },
    { key: 'cache_read', label: t('Base cache-read price'), max: 1000000 },
    { key: 'cache_write', label: t('Base cache-write price'), max: 1000000 },
  ] as const
  const queryClient = useQueryClient()
  const [config, setConfig] = useState(initialConfig)
  const [taskId, setTaskId] = useState<string>()
  const channels = useQuery({
    queryKey: ['channel-cost-comparison-options'],
    queryFn: loadComparisonChannels,
    enabled: props.open,
  })
  const report = useQuery({
    queryKey: ['channel-cost-comparison', taskId],
    queryFn: ({ signal }) => getChannelCostComparison(taskId, signal),
    enabled: props.open,
    refetchInterval: (query) => {
      const status = query.state.data?.status
      return status === 'pending' || status === 'running' ? 1500 : false
    },
  })
  const start = useMutation({
    mutationFn: startChannelCostComparison,
    onSuccess: (task) => {
      queryClient.setQueryData(['channel-cost-comparison', task.task_id], task)
      setTaskId(task.task_id)
    },
    onError: (error) =>
      handleServerError(error, t('Could not start cost comparison')),
  })

  const selected = config.channels.map((side) =>
    channels.data?.find((channel) => channel.id === side.channel_id)
  )
  const models = (selected[0]?.models ?? '')
    .split(',')
    .map((name) => name.trim())
    .filter(Boolean)
  const otherModels = new Set(
    (selected[1]?.models ?? '').split(',').map((name) => name.trim())
  )
  const commonModels = [...new Set(models)]
    .filter((model) => otherModels.has(model))
    .sort()
  const running =
    report.data?.status === 'pending' || report.data?.status === 'running'
  const busy = start.isPending || running
  const hasEstimate = config.channels.some(
    (side) => side.source === 'group_ratio'
  )
  const valid =
    config.dedicated_keys &&
    commonModels.includes(config.model) &&
    config.channels[0].channel_id !== config.channels[1].channel_id &&
    config.channels.every((side) => {
      if (side.source !== 'group_ratio') {
        return side.usd_per_unit > 0 && side.usd_per_unit <= 1000
      }
      const rates = side.group_rates
      return rateFields.every(({ key, max }) => {
        const value = rates?.[key]
        if (value == null) return key === 'cache_read' || key === 'cache_write'
        return value >= 0 && value <= max
      })
    }) &&
    Number.isInteger(config.rounds) &&
    config.rounds >= 1 &&
    config.rounds <= 5 &&
    config.stop_at_usd > 0 &&
    config.stop_at_usd <= 100

  function updateSide(index: number, update: Partial<ChannelCostSide>) {
    setConfig((current) => {
      const sides: [ChannelCostSide, ChannelCostSide] = [...current.channels]
      sides[index] = { ...sides[index], ...update }
      return {
        ...current,
        channels: sides,
        ...(update.channel_id === undefined
          ? {}
          : { model: '', dedicated_keys: false }),
      }
    })
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Upstream cost comparison')}
      description={t(
        'Compare charges for the same short request and long conversation on two channels.'
      )}
      contentClassName='sm:max-w-5xl'
      footer={
        <>
          <Button variant='outline' onClick={() => props.onOpenChange(false)}>
            {t('Close')}
          </Button>
          <Button
            disabled={!valid || busy || channels.isPending || report.isPending}
            onClick={() => start.mutate(config)}
          >
            {t('Start cost comparison')}
          </Button>
        </>
      }
    >
      <div className='space-y-4'>
        {channels.isError && (
          <div role='alert' className='text-destructive text-sm'>
            {t('Could not load channels')}
            <Button variant='link' onClick={() => void channels.refetch()}>
              {t('Retry')}
            </Button>
          </div>
        )}
        <div className='grid gap-3 sm:grid-cols-2'>
          {config.channels.map((side, index) => {
            const channelLabel = index === 0 ? t('Channel A') : t('Channel B')
            const otherId = config.channels[1 - index].channel_id
            return (
              <fieldset
                key={channelLabel}
                className='space-y-3 rounded-lg border p-3'
              >
                <legend className='px-1 text-sm font-medium'>
                  {channelLabel}
                </legend>
                <ComboboxInput
                  aria-label={channelLabel}
                  placeholder={t('Select channel')}
                  value={side.channel_id ? String(side.channel_id) : ''}
                  options={(channels.data ?? [])
                    .filter((channel) => channel.id !== otherId)
                    .map((channel) => ({
                      value: String(channel.id),
                      label: `${channel.name} (#${channel.id})`,
                      description: channel.group,
                    }))}
                  onValueChange={(value) =>
                    updateSide(index, { channel_id: Number(value) })
                  }
                  disabled={busy}
                />
                <div className='grid grid-cols-2 gap-2'>
                  <div className='space-y-1'>
                    <Label htmlFor={`cost-source-${index}`}>
                      {t('Cost source')}
                    </Label>
                    <Select
                      value={side.source}
                      onValueChange={(source) => {
                        if (source) {
                          updateSide(index, {
                            source: source as ChannelCostSource,
                            usd_per_unit: source === 'usage' ? 1 : 0,
                            group_rates:
                              source === 'group_ratio'
                                ? { ratio: 1 }
                                : undefined,
                          })
                        }
                      }}
                      disabled={busy}
                    >
                      <SelectTrigger
                        id={`cost-source-${index}`}
                        className='w-full'
                      >
                        <SelectValue>{sourceLabels[side.source]}</SelectValue>
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value='usage'>
                          {t('Upstream usage')}
                        </SelectItem>
                        <SelectItem value='credits'>
                          {t('Upstream credits')}
                        </SelectItem>
                        <SelectItem value='group_ratio'>
                          {t('Group ratio estimate')}
                        </SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  {side.source !== 'group_ratio' && (
                    <div className='space-y-1'>
                      <Label htmlFor={`cost-unit-${index}`}>
                        {side.source === 'credits'
                          ? t('Purchase cost ($/credit)')
                          : t('Cost per $1 billed')}
                      </Label>
                      <Input
                        id={`cost-unit-${index}`}
                        type='number'
                        min='0'
                        max='1000'
                        step='any'
                        value={side.usd_per_unit || ''}
                        onChange={(event) =>
                          updateSide(index, {
                            usd_per_unit: Number(event.target.value),
                          })
                        }
                        disabled={busy}
                      />
                    </div>
                  )}
                </div>
                {side.source === 'group_ratio' && (
                  <div className='space-y-2 border-t pt-2'>
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'Enter the upstream base prices before the group ratio ($/1M tokens). Blank cache prices use the base input price.'
                      )}
                    </p>
                    <div className='grid grid-cols-2 gap-2'>
                      {rateFields.map(({ key, label, max }) => (
                        <div className='space-y-1' key={key}>
                          <Label htmlFor={`cost-rate-${index}-${key}`}>
                            {label}
                          </Label>
                          <Input
                            id={`cost-rate-${index}-${key}`}
                            type='number'
                            min={0}
                            max={max}
                            step='any'
                            value={side.group_rates?.[key] ?? ''}
                            onChange={(event) => {
                              const value = event.target.value
                              const rates: ChannelCostGroupRates = {
                                ...side.group_rates,
                                [key]: value === '' ? undefined : Number(value),
                              }
                              updateSide(index, { group_rates: rates })
                            }}
                            disabled={busy}
                          />
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </fieldset>
            )
          })}
        </div>
        <div className='grid gap-3 sm:grid-cols-3'>
          <div className='space-y-1'>
            <Label htmlFor='cost-model'>{t('Model')}</Label>
            <ComboboxInput
              id='cost-model'
              value={config.model}
              options={commonModels.map((model) => ({
                value: model,
                label: model,
              }))}
              onValueChange={(model) => setConfig({ ...config, model })}
              emptyText={t('No shared models')}
              disabled={busy || selected.some((channel) => !channel)}
            />
          </div>
          <div className='space-y-1'>
            <Label htmlFor='cost-endpoint'>{t('Endpoint')}</Label>
            <Select
              value={config.endpoint}
              onValueChange={(value) => {
                if (value) {
                  setConfig({
                    ...config,
                    endpoint: value as ChannelCostEndpoint,
                    reasoning: '',
                  })
                }
              }}
              disabled={busy}
            >
              <SelectTrigger id='cost-endpoint' className='w-full'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='openai-response'>/v1/responses</SelectItem>
                <SelectItem value='openai'>/v1/chat/completions</SelectItem>
                <SelectItem value='anthropic'>/v1/messages</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className='space-y-1'>
            <Label htmlFor='cost-reasoning'>{t('Reasoning Effort')}</Label>
            <Select
              value={config.reasoning || 'default'}
              onValueChange={(value) => {
                if (value) {
                  setConfig({
                    ...config,
                    reasoning:
                      value === 'default'
                        ? ''
                        : (value as ChannelCostComparisonConfig['reasoning']),
                  })
                }
              }}
              disabled={busy || config.endpoint === 'anthropic'}
            >
              <SelectTrigger id='cost-reasoning' className='w-full'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='default'>{t('Default')}</SelectItem>
                <SelectItem value='low'>{t('Low')}</SelectItem>
                <SelectItem value='medium'>{t('Medium')}</SelectItem>
                <SelectItem value='high'>{t('High')}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className='space-y-1'>
            <Label htmlFor='cost-rounds'>{t('Rounds')}</Label>
            <Input
              id='cost-rounds'
              type='number'
              min={1}
              max={5}
              value={config.rounds || ''}
              onChange={(event) =>
                setConfig({ ...config, rounds: Number(event.target.value) })
              }
              disabled={busy}
            />
          </div>
          <div className='space-y-1'>
            <Label htmlFor='cost-stop'>{t('Stop at cost threshold ($)')}</Label>
            <Input
              id='cost-stop'
              type='number'
              min='0.01'
              step='any'
              max={100}
              value={config.stop_at_usd || ''}
              onChange={(event) =>
                setConfig({
                  ...config,
                  stop_at_usd: Number(event.target.value),
                })
              }
              disabled={busy}
            />
          </div>
          <div className='flex items-center gap-2 sm:self-end sm:pb-1.5'>
            <Switch
              id='cost-stream'
              checked={config.stream}
              onCheckedChange={(stream) => setConfig({ ...config, stream })}
              disabled={busy}
            />
            <Label htmlFor='cost-stream'>{t('Streaming')}</Label>
          </div>
        </div>
        <div className='space-y-2 rounded-lg border p-3'>
          <div className='flex items-start gap-2'>
            <Checkbox
              id='cost-keys'
              checked={config.dedicated_keys}
              disabled={busy}
              onCheckedChange={(checked) =>
                setConfig({ ...config, dedicated_keys: checked === true })
              }
            />
            <Label htmlFor='cost-keys' className='leading-5'>
              {t(
                'Both upstream keys are dedicated to this test and use the intended billing groups.'
              )}
            </Label>
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Each round can send 8 billable requests. The stop threshold is checked after each request.'
            )}
          </p>
          {hasEstimate && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'The stop threshold uses estimated costs for group-ratio channels.'
              )}
            </p>
          )}
        </div>
        {report.isError && (
          <div role='alert' className='text-destructive text-sm'>
            {t('Could not load the cost comparison')}
            <Button variant='link' onClick={() => void report.refetch()}>
              {t('Retry')}
            </Button>
          </div>
        )}
        {report.data && <ChannelCostComparisonReport task={report.data} />}
      </div>
    </Dialog>
  )
}
