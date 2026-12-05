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

import { Badge } from '@/components/ui/badge'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { toIntlLocale } from '@/i18n/languages'
import { formatFixedUSD } from '@/lib/currency'
import { formatNumber } from '@/lib/format'

import type { ChannelCostComparisonTask, ChannelCostSample } from '../../types'

function summarize(samples: ChannelCostSample[], expected: number) {
  const priced = samples.filter((sample) => sample.cost_usd != null)
  const verified = samples.filter((sample) => sample.verified).length
  const total = priced.reduce((sum, sample) => sum + (sample.cost_usd ?? 0), 0)
  const complete = priced.length === expected && samples.length === expected
  return { total, priced: priced.length, verified, complete }
}

export function ChannelCostComparisonReport({
  task,
}: {
  task: ChannelCostComparisonTask
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const money = (value?: number) =>
    formatFixedUSD(value, {
      locale,
      digitsSmall: 8,
      digitsLarge: 6,
      abbreviate: false,
    })
  const number = (value: number) => formatNumber(value, locale)

  if (task.status === 'pending' || task.status === 'running') {
    return (
      <p role='status' className='rounded-lg border p-3 text-sm'>
        {task.status === 'pending'
          ? t('Cost comparison queued')
          : t('Comparing channels ({{processed}} / {{total}} requests)', {
              processed: task.state?.processed ?? 0,
              total: task.state?.total ?? task.payload.rounds * 8,
            })}
      </p>
    )
  }

  const result = task.result
  if (!result) {
    return (
      <p role='alert' className='text-destructive text-sm'>
        {t(task.error || 'Cost comparison failed')}
      </p>
    )
  }

  const stopReasons = {
    usage_unavailable: t(
      'A test key does not report cumulative actual cost. No test requests were sent.'
    ),
    usage_changed: t(
      'Upstream usage changed unexpectedly. The last charge could not be attributed to this test.'
    ),
    usage_pending: t(
      'The last charge did not appear in upstream usage before the wait expired.'
    ),
    credits_unavailable: t(
      'The last response did not provide a usable credit total.'
    ),
    estimate_unavailable: t(
      'The last request did not provide enough token usage for a group ratio estimate.'
    ),
    credentials_changed: t(
      'The request was blocked because a header override changes the upstream billing identity.'
    ),
    request_unbounded: t(
      'The channel could not send a text request within the comparison output limit.'
    ),
    request_uses_tools: t(
      'The channel request enables tools or web search. Cost comparison requires a text-only request.'
    ),
    time_limit: t('The comparison reached its time limit.'),
    cost_limit: t('The comparison reached the cost threshold.'),
  }
  const requestErrors = {
    timeout: t('Timed out'),
    request_failed: t('Request failed'),
    incomplete: t('Incomplete response'),
  }
  const scenarioLabels = {
    short: t('Short request'),
    cold: t('Long context, first request'),
    warm: t('Long context, follow-ups'),
    conversation: t('Full long conversation'),
  }
  const estimated = task.payload.channels.map(
    (side) => side.source === 'group_ratio'
  )
  const includesEstimate = estimated.some(Boolean)
  const summaries = (['short', 'cold', 'warm', 'conversation'] as const).map(
    (scenario) => {
      const expected =
        task.payload.rounds *
        { short: 1, cold: 1, warm: 2, conversation: 3 }[scenario]
      const channels = task.payload.channels.map(({ channel_id }) =>
        result.samples.filter(
          (sample) =>
            sample.channel_id === channel_id &&
            (scenario === 'conversation'
              ? sample.scenario !== 'short'
              : sample.scenario === scenario)
        )
      )
      const [a, b] = channels.map((samples) => summarize(samples, expected))
      const effectiveModel = (sample: ChannelCostSample) =>
        (sample.returned_model || sample.mapped_model)?.toLowerCase()
      const sameModels = channels[0].every((sample, index) => {
        const other = channels[1][index]
        return (
          other &&
          effectiveModel(sample) != null &&
          effectiveModel(sample) === effectiveModel(other)
        )
      })
      const requestPairs = channels[0].map((sample, index) => [
        sample.request_fingerprint,
        channels[1][index]?.request_fingerprint,
      ])
      const sameRequests = requestPairs.every(
        ([left, right]) => left && left === right
      )
      const differentRequests = requestPairs.some(
        ([left, right]) => left && right && left !== right
      )
      let verdict = differentRequests
        ? t('Effective requests differ')
        : t('Insufficient comparable results')
      if (
        a.complete &&
        b.complete &&
        a.verified === expected &&
        b.verified === expected &&
        sameModels &&
        sameRequests
      ) {
        verdict = includesEstimate
          ? t('Estimated costs are close')
          : t('Costs are close')
        if (Math.abs(a.total - b.total) > Math.max(a.total, b.total) * 0.05) {
          const channel = result.channels[a.total < b.total ? 0 : 1]
          verdict = includesEstimate
            ? t('{{channel}} is cheaper by estimate', { channel })
            : t('{{channel}} costs less', { channel })
        }
      }
      return { scenario, a, b, verdict }
    }
  )
  const markedCost = (amount: number | undefined, isEstimate: boolean) =>
    isEstimate && amount != null ? `≈ ${money(amount)}` : money(amount)
  const summaryCell = (
    side: ReturnType<typeof summarize>,
    isEstimate: boolean
  ) => (
    <>
      <div>{markedCost(side.priced ? side.total : undefined, isEstimate)}</div>
      <div className='text-muted-foreground text-xs'>
        {t('{{count}} verified', { count: side.verified })}
      </div>
    </>
  )
  return (
    <section
      className='space-y-3 border-t pt-4'
      aria-label={t('Cost comparison results')}
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='text-sm font-semibold'>
          {t('Cost comparison results')}
        </h3>
        <span className='text-muted-foreground text-xs'>
          {task.payload.model} ·{' '}
          {new Intl.DateTimeFormat(locale, {
            dateStyle: 'medium',
            timeStyle: 'short',
          }).format(task.created_at * 1000)}
        </span>
      </div>
      {result.stop_reason && (
        <p role='status' className='rounded-lg border p-2.5 text-sm'>
          {stopReasons[result.stop_reason]}
        </p>
      )}
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{t('Scenario')}</TableHead>
            <TableHead>{result.channels[0]}</TableHead>
            <TableHead>{result.channels[1]}</TableHead>
            <TableHead>{t('Comparison')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {summaries.map(({ scenario, a, b, verdict }) => (
            <TableRow key={scenario}>
              <TableCell>{scenarioLabels[scenario]}</TableCell>
              <TableCell className='tabular-nums'>
                {summaryCell(a, estimated[0])}
              </TableCell>
              <TableCell className='tabular-nums'>
                {summaryCell(b, estimated[1])}
              </TableCell>
              <TableCell>
                <Badge variant='outline'>{verdict}</Badge>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Costs within 5% are treated as close. Only completed and verified comparisons receive a cost verdict.'
        )}
      </p>
      <div className='grid gap-2 sm:grid-cols-2'>
        {task.payload.channels.map((side, index) => {
          const samples = result.samples.filter(
            (sample) => sample.channel_id === side.channel_id
          )
          const summary = summarize(samples, result.planned / 2)
          const isEstimate = side.source === 'group_ratio'
          let costSource = t('Upstream billed amount × {{factor}}', {
            factor: number(side.usd_per_unit),
          })
          if (side.source === 'credits') {
            costSource = t('Credits at {{price}} per credit', {
              price: money(side.usd_per_unit),
            })
          } else if (side.group_rates?.ratio != null && isEstimate) {
            costSource = t('Group ratio estimate × {{factor}}', {
              factor: number(side.group_rates.ratio),
            })
          }
          return (
            <div
              key={side.channel_id}
              className='space-y-1 rounded-lg border p-3 text-sm'
            >
              <div className='font-medium'>{result.channels[index]}</div>
              <div className='text-muted-foreground'>{costSource}</div>
              <div className='tabular-nums'>
                {isEstimate ? t('Estimated spend') : t('Measured spend')}{' '}
                <strong>
                  {markedCost(
                    summary.priced ? summary.total : undefined,
                    isEstimate
                  )}
                </strong>
                {' · '}
                {t('{{verified}} / {{attempted}} verified', {
                  verified: summary.verified,
                  attempted: samples.length,
                })}
              </div>
              {summary.complete && summary.verified > 0 && (
                <div className='text-muted-foreground'>
                  {t('Cost per verified request')}{' '}
                  {markedCost(summary.total / summary.verified, isEstimate)}
                </div>
              )}
            </div>
          )
        })}
      </div>
      {result.samples.length > 0 && (
        <details className='rounded-lg border p-3'>
          <summary className='cursor-pointer text-sm font-medium'>
            {t('Request details')} ({number(result.samples.length)})
          </summary>
          <Table className='mt-2'>
            <TableHeader>
              <TableRow>
                <TableHead>{t('Channel')}</TableHead>
                <TableHead>{t('Scenario')}</TableHead>
                <TableHead>{t('Result')}</TableHead>
                <TableHead>{t('Returned model')}</TableHead>
                <TableHead>{t('Effective request')}</TableHead>
                <TableHead>{t('Input / output')}</TableHead>
                <TableHead>{t('Cache read / write')}</TableHead>
                <TableHead>{t('First response / total (ms)')}</TableHead>
                <TableHead>{t('Cost ($)')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {result.samples.map((sample) => {
                const sideIndex = task.payload.channels.findIndex(
                  (side) => side.channel_id === sample.channel_id
                )
                const side = task.payload.channels[sideIndex]
                let outcome = sample.verified
                  ? t('Verified')
                  : t('Unexpected answer')
                if (sample.error) outcome = requestErrors[sample.error]
                return (
                  <TableRow
                    key={`${sample.channel_id}-${sample.round}-${sample.turn}`}
                    className='tabular-nums'
                  >
                    <TableCell>{result.channels[sideIndex]}</TableCell>
                    <TableCell>
                      {scenarioLabels[sample.scenario]} · {number(sample.round)}
                    </TableCell>
                    <TableCell>
                      {outcome}
                      {sample.status && sample.status !== 200
                        ? ` · ${sample.status}`
                        : ''}
                    </TableCell>
                    <TableCell>{sample.returned_model || '—'}</TableCell>
                    <TableCell>
                      {sample.request_profile ? (
                        <>
                          <div>{sample.request_profile.endpoint}</div>
                          <div className='text-muted-foreground text-xs'>
                            {t('Output limit {{tokens}}', {
                              tokens: number(sample.request_profile.max_output),
                            })}
                            {sample.request_profile.reasoning && (
                              <>
                                {' '}
                                · {t('Reasoning Effort')}{' '}
                                {sample.request_profile.reasoning}
                              </>
                            )}
                            {sample.request_profile.service_tier && (
                              <>
                                {' '}
                                · {t('Service Tier')}{' '}
                                {sample.request_profile.service_tier}
                              </>
                            )}
                          </div>
                        </>
                      ) : (
                        '—'
                      )}
                    </TableCell>
                    <TableCell>
                      {number(sample.input_tokens)} /{' '}
                      {number(sample.output_tokens)}
                    </TableCell>
                    <TableCell>
                      {number(sample.cache_read_tokens)} /{' '}
                      {number(sample.cache_write_tokens)}
                    </TableCell>
                    <TableCell>
                      {sample.first_response_ms == null
                        ? '—'
                        : number(sample.first_response_ms)}{' '}
                      / {number(sample.duration_ms)}
                    </TableCell>
                    <TableCell>
                      {markedCost(
                        sample.cost_usd,
                        side.source === 'group_ratio'
                      )}
                      {side.source === 'credits' &&
                        sample.raw_units != null && (
                          <div className='text-muted-foreground text-xs'>
                            {t('{{count}} upstream credits', {
                              count: sample.raw_units,
                            })}
                          </div>
                        )}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </details>
      )}
    </section>
  )
}
