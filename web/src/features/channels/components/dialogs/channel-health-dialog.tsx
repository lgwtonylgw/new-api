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
import { useQuery } from '@tanstack/react-query'
import { Activity, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { getChannelHealth, type ChannelHealthRow } from '../../api'

export function ChannelHealthDialog(props: { sensitiveVisible: boolean }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const number = (value: number) => formatNumber(value, locale)
  const [open, setOpen] = useState(false)
  const [minutes, setMinutes] = useState(15)
  const [search, setSearch] = useState('')
  const [page, setPage] = useState(0)
  const query = useQuery({
    queryKey: ['channel-health', minutes],
    queryFn: ({ signal }) => getChannelHealth(minutes, signal),
    enabled: open,
    refetchInterval: open ? 30000 : false,
    retry: false,
    gcTime: 0,
  })
  const data = query.data
  const term = search.trim().toLowerCase()
  const rows = (data?.rows ?? []).filter((row) => {
    const fields = [row.model, row.upstream_model, row.group, row.protocol]
    if (props.sensitiveVisible) {
      fields.push(row.channel_name, String(row.channel_id))
    }
    return fields.some((value) => value.toLowerCase().includes(term))
  })
  const size = 30
  const lastPage = Math.max(0, Math.ceil(rows.length / size) - 1)
  const current = Math.min(page, lastPage)
  const date = new Intl.DateTimeFormat(locale, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
  const columns: StaticDataTableColumn<ChannelHealthRow>[] = [
    {
      id: 'channel',
      header: t('Channel'),
      cell: (row) =>
        props.sensitiveVisible
          ? `#${row.channel_id} ${row.channel_name}`
          : '••••',
    },
    {
      id: 'model',
      header: t('Model'),
      cell: (row) => (
        <div>
          {row.model}
          {row.upstream_model && row.upstream_model !== row.model && (
            <div className='text-muted-foreground text-xs'>
              → {row.upstream_model}
            </div>
          )}
        </div>
      ),
    },
    { id: 'group', header: t('Group'), cell: (row) => row.group },
    {
      id: 'protocol',
      header: t('Protocol'),
      cell: (row) => (
        <div>
          {row.protocol}
          <div className='text-muted-foreground text-xs'>
            {row.stream ? t('Stream') : t('Non-stream')}
          </div>
        </div>
      ),
    },
    {
      id: 'attempts',
      header: t('Upstream attempts'),
      cell: (row) => number(row.attempts),
    },
    {
      id: 'failures',
      header: t('Failed'),
      cell: (row) => number(row.failures),
    },
    {
      id: 'recovered',
      header: t('Recovered requests'),
      cell: (row) => number(row.recovered),
    },
    {
      id: 'rate',
      header: t('Success rate'),
      cell: (row) => (
        <div className='flex flex-col items-start gap-1'>
          <Badge variant={row.failures ? 'warning' : 'secondary'}>
            {number((100 * (row.attempts - row.failures)) / row.attempts)}%
          </Badge>
          {row.attempts < 30 && (
            <span className='text-muted-foreground text-xs'>
              {t('Fewer than 30 samples')}
            </span>
          )}
        </div>
      ),
    },
    {
      id: 'success-average',
      header: t('Average latency (successful)'),
      cell: (row) =>
        row.success_average_ms == null
          ? '—'
          : `${number(row.success_average_ms)} ms`,
    },
    {
      id: 'failure-average',
      header: t('Average latency (failed)'),
      cell: (row) =>
        row.failure_average_ms == null
          ? '—'
          : `${number(row.failure_average_ms)} ms`,
    },
    {
      id: 'p95',
      header: t('First data P95 (successful)'),
      cell: (row) =>
        row.first_data_p95_ms === null
          ? '—'
          : `${number(row.first_data_p95_ms)} ms (${number(row.first_data_count)})`,
    },
    {
      id: 'last',
      header: t('Last Seen'),
      cell: (row) => (
        <div>
          <div className='flex items-center gap-1'>
            <Badge variant={row.last_failed ? 'destructive' : 'secondary'}>
              {row.last_failed ? t('Failed') : t('Success')}
            </Badge>
            {date.format(row.last_seen * 1000)}
          </div>
          <div className='text-muted-foreground text-xs'>
            {row.last_status
              ? `HTTP ${row.last_status}`
              : t('No HTTP response')}
          </div>
        </div>
      ),
    },
  ]
  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      title={t('Channel health')}
      description={t(
        'Text HTTP attempts on this instance since startup. Excludes probes and cancellations. Each retry counts separately.'
      )}
      contentClassName='sm:max-w-[min(96vw,88rem)]'
      trigger={
        <Button variant='outline' aria-label={t('Channel health')}>
          <Activity />
          <span className='max-sm:hidden'>{t('Channel health')}</span>
        </Button>
      }
      bodyClassName='space-y-4'
    >
      <div className='flex flex-wrap items-center gap-2'>
        <div role='group' aria-label={t('Time range')} className='flex gap-1'>
          {[
            [15, `${number(15)} ${t('minutes')}`],
            [60, t('1 hour')],
            [1440, t('24 Hours')],
          ].map(([value, label]) => (
            <Button
              key={value}
              size='sm'
              variant={minutes === value ? 'default' : 'outline'}
              aria-pressed={minutes === value}
              onClick={() => {
                setMinutes(Number(value))
                setPage(0)
              }}
            >
              {label}
            </Button>
          ))}
        </div>
        <Input
          type='search'
          className='w-full sm:w-64'
          aria-label={t('Search')}
          placeholder={t('Search')}
          value={search}
          onChange={(e) => {
            setSearch(e.target.value)
            setPage(0)
          }}
        />
        <Button
          size='sm'
          variant='outline'
          className='ms-auto'
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          <RefreshCw />
          {t('Refresh')}
        </Button>
      </div>
      {query.isPending && <LoadingState />}
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.isSuccess && data && !data.enabled && (
        <EmptyState title={t('Performance metrics are disabled')} />
      )}
      {query.isSuccess && data?.enabled && (
        <>
          {data.truncated && (
            <p role='status' className='text-warning text-sm'>
              {t(
                'Only the latest 32,768 attempts are retained. This window is incomplete.'
              )}
            </p>
          )}
          <StaticDataTable
            columns={columns}
            data={rows.slice(current * size, (current + 1) * size)}
            emptyContent={t('No data available')}
            className='overflow-x-auto'
            tableClassName='whitespace-nowrap'
          />
          <div className='text-muted-foreground flex flex-wrap items-center gap-2 text-xs'>
            <span>
              {t('Last updated')} · {date.format(data.as_of * 1000)}
            </span>
            <span>
              {t('Total')} · {number(rows.length)}
            </span>
            {lastPage > 0 && (
              <div className='ms-auto flex items-center gap-2'>
                <Button
                  size='sm'
                  variant='outline'
                  disabled={!current}
                  onClick={() => setPage(current - 1)}
                >
                  {t('Previous')}
                </Button>
                {number(current + 1)} / {number(lastPage + 1)}
                <Button
                  size='sm'
                  variant='outline'
                  disabled={current === lastPage}
                  onClick={() => setPage(current + 1)}
                >
                  {t('Next')}
                </Button>
              </div>
            )}
          </div>
        </>
      )}
    </Dialog>
  )
}
