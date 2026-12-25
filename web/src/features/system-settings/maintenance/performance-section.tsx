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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Progress } from '@/components/ui/progress'
import { Separator } from '@/components/ui/separator'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { updatePerformanceOptions } from '../api'
import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { safeNumberFieldProps } from '../utils/numeric-field'

/**
 * IMPORTANT: react-hook-form 7 interprets dotted `name` strings as nested
 * paths. If we declare the schema with literal flat keys like
 * `'performance_setting.disk_cache_enabled'`, the form state diverges from
 * what zod validates and saves silently turn into no-ops. So we model the
 * form internally with proper nested objects and only flatten back to the
 * server-side key format right before persisting.
 */
const poolSchema = z.object({
  opened: z.boolean().default(false),
  recovered: z.boolean().default(false),
  empty: z.boolean().default(false),
  single: z.boolean().default(false),
  success: z.boolean().default(false),
  latency: z.boolean().default(false),
  low_margin: z.boolean().default(false),
  loss: z.boolean().default(false),
  success_pct: z.number().int().min(1).max(100).default(95),
  first_ms: z.number().int().min(1).max(600000).default(5000),
  total_ms: z.number().int().min(1).max(600000).default(30000),
  margin_pct: z.number().int().min(1).max(100).default(10),
  min_samples: z.number().int().min(5).max(64).default(20),
  cooldown: z.number().int().min(1).max(1440).default(15),
  sources: z.string().max(32768).default(''),
})

function poolDefaults(raw?: string) {
  if (!raw) return poolSchema.parse({})
  try {
    return poolSchema.parse(JSON.parse(raw))
  } catch {
    return poolSchema.parse({})
  }
}

const perfSchema = z.object({
  performance_setting: z.object({
    disk_cache_enabled: z.boolean(),
    disk_cache_threshold_mb: z.coerce.number().min(1),
    disk_cache_max_size_mb: z.coerce.number().min(100),
    disk_cache_path: z.string(),
    monitor_enabled: z.boolean(),
    monitor_cpu_threshold: z.coerce.number().min(0).max(100),
    monitor_memory_threshold: z.coerce.number().min(0).max(100),
    monitor_disk_threshold: z.coerce.number().min(0).max(100),
    monitor_alert_enabled: z.boolean(),
    channel_alert_enabled: z.boolean(),
    pool_alerts: poolSchema,
    monitor_telegram_bot_token: z.string(),
    monitor_telegram_chat_id: z.string(),
  }),
})

type PerfFormInput = z.input<typeof perfSchema>
type PerfFormValues = z.output<typeof perfSchema>

type FlatPerfDefaults = {
  'performance_setting.disk_cache_enabled': boolean
  'performance_setting.disk_cache_threshold_mb': number
  'performance_setting.disk_cache_max_size_mb': number
  'performance_setting.disk_cache_path': string
  'performance_setting.monitor_enabled': boolean
  'performance_setting.monitor_cpu_threshold': number
  'performance_setting.monitor_memory_threshold': number
  'performance_setting.monitor_disk_threshold': number
  'performance_setting.monitor_alert_enabled': boolean
  'performance_setting.channel_alert_enabled': boolean
  'performance_setting.pool_alerts'?: string
  'performance_setting.monitor_telegram_bot_token': string
  'performance_setting.monitor_telegram_chat_id': string
}

const buildFormDefaults = (defaults: FlatPerfDefaults): PerfFormInput => ({
  performance_setting: {
    disk_cache_enabled: defaults['performance_setting.disk_cache_enabled'],
    disk_cache_threshold_mb:
      defaults['performance_setting.disk_cache_threshold_mb'],
    disk_cache_max_size_mb:
      defaults['performance_setting.disk_cache_max_size_mb'],
    disk_cache_path: defaults['performance_setting.disk_cache_path'] ?? '',
    monitor_enabled: defaults['performance_setting.monitor_enabled'],
    monitor_cpu_threshold:
      defaults['performance_setting.monitor_cpu_threshold'],
    monitor_memory_threshold:
      defaults['performance_setting.monitor_memory_threshold'],
    monitor_disk_threshold:
      defaults['performance_setting.monitor_disk_threshold'],
    monitor_alert_enabled:
      defaults['performance_setting.monitor_alert_enabled'],
    channel_alert_enabled:
      defaults['performance_setting.channel_alert_enabled'],
    pool_alerts: poolDefaults(defaults['performance_setting.pool_alerts']),
    monitor_telegram_bot_token:
      defaults['performance_setting.monitor_telegram_bot_token'] ?? '',
    monitor_telegram_chat_id:
      defaults['performance_setting.monitor_telegram_chat_id'] ?? '',
  },
})

const normalizeFormValues = (values: PerfFormValues): FlatPerfDefaults => ({
  'performance_setting.disk_cache_enabled':
    values.performance_setting.disk_cache_enabled,
  'performance_setting.disk_cache_threshold_mb':
    values.performance_setting.disk_cache_threshold_mb,
  'performance_setting.disk_cache_max_size_mb':
    values.performance_setting.disk_cache_max_size_mb,
  'performance_setting.disk_cache_path':
    values.performance_setting.disk_cache_path ?? '',
  'performance_setting.monitor_enabled':
    values.performance_setting.monitor_enabled,
  'performance_setting.monitor_cpu_threshold':
    values.performance_setting.monitor_cpu_threshold,
  'performance_setting.monitor_memory_threshold':
    values.performance_setting.monitor_memory_threshold,
  'performance_setting.monitor_disk_threshold':
    values.performance_setting.monitor_disk_threshold,
  'performance_setting.monitor_alert_enabled':
    values.performance_setting.monitor_alert_enabled,
  'performance_setting.channel_alert_enabled':
    values.performance_setting.channel_alert_enabled,
  'performance_setting.pool_alerts': JSON.stringify(
    values.performance_setting.pool_alerts
  ),
  'performance_setting.monitor_telegram_bot_token':
    values.performance_setting.monitor_telegram_bot_token.trim(),
  'performance_setting.monitor_telegram_chat_id':
    values.performance_setting.monitor_telegram_chat_id.trim(),
})

function formatBytes(bytes: number, decimals = 2): string {
  if (!bytes || Number.isNaN(bytes)) return '0 Bytes'
  if (bytes === 0) return '0 Bytes'
  if (bytes < 0) return `-${formatBytes(-bytes, decimals)}`
  const k = 1024
  const sizes = ['Bytes', 'KB', 'MB', 'GB', 'TB']
  const i = Math.floor(Math.log(Math.abs(bytes)) / Math.log(k))
  if (i < 0 || i >= sizes.length) return `${bytes} Bytes`
  return `${Number.parseFloat((bytes / Math.pow(k, i)).toFixed(decimals))} ${
    sizes[i]
  }`
}

interface Props {
  defaultValues: FlatPerfDefaults
}

type PerformanceStats = {
  cache_stats?: {
    current_disk_usage_bytes: number
    disk_cache_max_bytes: number
    active_disk_files: number
    disk_cache_hits: number
    current_memory_usage_bytes: number
    active_memory_buffers: number
    memory_cache_hits: number
  }
  disk_space_info?: {
    total: number
    free: number
    used: number
    used_percent: number
  }
  memory_stats?: {
    alloc: number
    total_alloc: number
    sys: number
    num_gc: number
    num_goroutine: number
  }
  disk_cache_info?: {
    path: string
    file_count: number
    total_size: number
  }
  config?: {
    is_running_in_container: boolean
  }
}

export function PerformanceSection(props: Props) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [stats, setStats] = useState<PerformanceStats | null>(null)
  const [isSaving, setIsSaving] = useState(false)
  const [isTestingAlert, setIsTestingAlert] = useState(false)

  const formDefaults = useMemo(
    () => buildFormDefaults(props.defaultValues),
    [props.defaultValues]
  )

  const form = useForm<PerfFormInput, unknown, PerfFormValues>({
    resolver: zodResolver(perfSchema),
    defaultValues: formDefaults,
  })

  const baselineRef = useRef<FlatPerfDefaults>(props.defaultValues)
  const baselineSerializedRef = useRef<string>(
    JSON.stringify(props.defaultValues)
  )

  useEffect(() => {
    const serialized = JSON.stringify(props.defaultValues)
    if (serialized === baselineSerializedRef.current) return
    baselineRef.current = props.defaultValues
    baselineSerializedRef.current = serialized
    form.reset(buildFormDefaults(props.defaultValues))
  }, [props.defaultValues, form])

  const fetchStats = useCallback(async () => {
    try {
      const res = await api.get('/api/performance/stats')
      if (res.data.success) {
        setStats(res.data.data)
      } else {
        handleServerError(res.data)
      }
    } catch (error) {
      handleServerError(error)
    }
  }, [])

  useEffect(() => {
    fetchStats()
  }, [fetchStats])

  const onSubmit = async (values: PerfFormValues) => {
    const normalized = normalizeFormValues(values)
    const changedKeys = (
      Object.keys(normalized) as Array<keyof FlatPerfDefaults>
    ).filter((key) =>
      key === 'performance_setting.pool_alerts'
        ? normalized[key] !==
          JSON.stringify(poolDefaults(baselineRef.current[key]))
        : normalized[key] !== baselineRef.current[key]
    )

    if (changedKeys.length === 0) {
      toast.info(t('No changes to save'))
      return
    }

    setIsSaving(true)
    try {
      await requireServerSuccess(
        await updatePerformanceOptions({
          ...values.performance_setting,
          pool_alerts: changedKeys.includes('performance_setting.pool_alerts')
            ? values.performance_setting.pool_alerts
            : undefined,
          monitor_telegram_bot_token:
            normalized['performance_setting.monitor_telegram_bot_token'],
          monitor_telegram_chat_id:
            normalized['performance_setting.monitor_telegram_chat_id'],
        })
      )
      baselineRef.current = normalized
      baselineSerializedRef.current = JSON.stringify(normalized)
      form.reset(buildFormDefaults(normalized))
      queryClient.invalidateQueries({ queryKey: ['system-options'] })
      toast.success(t('Setting updated successfully'))
      fetchStats()
    } catch (error) {
      handleServerError(error, t('Failed to update setting'))
    } finally {
      setIsSaving(false)
    }
  }

  const clearDiskCache = async () => {
    try {
      const res = await api.delete('/api/performance/disk_cache')
      if (res.data.success) {
        toast.success(t('Disk cache cleared'))
        fetchStats()
      } else {
        handleServerError(res.data)
      }
    } catch (error) {
      handleServerError(error, t('Cleanup failed'))
    }
  }

  const resetStats = async () => {
    try {
      const res = await api.post('/api/performance/reset_stats')
      if (res.data.success) {
        toast.success(t('Statistics reset'))
        fetchStats()
      } else {
        handleServerError(res.data)
      }
    } catch (error) {
      handleServerError(error, t('Reset failed'))
    }
  }

  const forceGC = async () => {
    try {
      const res = await api.post('/api/performance/gc')
      if (res.data.success) {
        toast.success(t('GC executed'))
        fetchStats()
      } else {
        handleServerError(res.data)
      }
    } catch (error) {
      handleServerError(error, t('GC execution failed'))
    }
  }

  const testTelegramAlert = async () => {
    const botToken = form
      .getValues('performance_setting.monitor_telegram_bot_token')
      .trim()
    const chatId = form
      .getValues('performance_setting.monitor_telegram_chat_id')
      .trim()
    if (!botToken) {
      toast.error(t('Enter a Telegram bot token first'))
      return
    }
    if (!chatId) {
      toast.error(t('Enter a Telegram chat ID first'))
      return
    }
    setIsTestingAlert(true)
    try {
      const res = await api.post('/api/system-info/alerts/test', {
        bot_token: botToken,
        chat_id: chatId,
      })
      if (res.data.success) {
        toast.success(t('Test alert sent'))
      } else {
        handleServerError(res.data)
      }
    } catch (error) {
      handleServerError(error, t('Test alert failed'))
    } finally {
      setIsTestingAlert(false)
    }
  }

  const diskEnabled = form.watch('performance_setting.disk_cache_enabled')
  const monitorEnabled = form.watch('performance_setting.monitor_enabled')
  const alertEnabled = form.watch('performance_setting.monitor_alert_enabled')
  const maxCacheSizeRaw = form.watch(
    'performance_setting.disk_cache_max_size_mb'
  )
  const maxCacheSizeMb =
    typeof maxCacheSizeRaw === 'number'
      ? maxCacheSizeRaw
      : Number(maxCacheSizeRaw) || 0

  const lowDiskSpace =
    diskEnabled &&
    stats?.disk_space_info &&
    stats.disk_space_info.free > 0 &&
    maxCacheSizeMb > 0 &&
    stats.disk_space_info.free < maxCacheSizeMb * 1024 * 1024

  const diskCachePercent =
    stats?.cache_stats?.disk_cache_max_bytes &&
    stats.cache_stats.disk_cache_max_bytes > 0
      ? Math.round(
          (stats.cache_stats.current_disk_usage_bytes /
            stats.cache_stats.disk_cache_max_bytes) *
            100
        )
      : 0

  return (
    <SettingsSection title={t('Performance Settings')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={isSaving}
          />
          {/* Disk Cache Settings */}
          <div>
            <h4 className='font-medium'>{t('Disk Cache Settings')}</h4>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'When enabled, large request bodies are temporarily stored on disk instead of memory, significantly reducing memory usage. SSD recommended.'
              )}
            </p>
          </div>

          <div className='grid grid-cols-1 gap-4 md:grid-cols-3'>
            <FormField
              control={form.control}
              name='performance_setting.disk_cache_enabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Enable Disk Cache')}</FormLabel>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
            <FormField
              control={form.control}
              name='performance_setting.disk_cache_threshold_mb'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Disk Cache Threshold (MB)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={1}
                      step={1}
                      {...safeNumberFieldProps(field)}
                      disabled={!diskEnabled}
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Use disk cache when request body exceeds this size')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='performance_setting.disk_cache_max_size_mb'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Max Disk Cache Size (MB)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={100}
                      step={1}
                      {...safeNumberFieldProps(field)}
                      disabled={!diskEnabled}
                    />
                  </FormControl>
                  {stats?.disk_space_info &&
                    stats.disk_space_info.total > 0 && (
                      <FormDescription>
                        {t('Free: {{free}} / Total: {{total}}', {
                          free: formatBytes(stats.disk_space_info.free),
                          total: formatBytes(stats.disk_space_info.total),
                        })}
                      </FormDescription>
                    )}
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>

          {lowDiskSpace && (
            <Alert variant='destructive'>
              <AlertDescription>
                {`${t('Warning')}: ${t('Available disk space')} (${formatBytes(stats?.disk_space_info?.free ?? 0)}) ${t('is less than the configured maximum cache size')} (${maxCacheSizeMb} MB). ${t('This may cause cache failures.')}`}
              </AlertDescription>
            </Alert>
          )}

          {!stats?.config?.is_running_in_container && (
            <FormField
              control={form.control}
              name='performance_setting.disk_cache_path'
              render={({ field }) => (
                <FormItem className='max-w-md'>
                  <FormLabel>{t('Cache Directory')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t(
                        'Leave empty to use system temp directory'
                      )}
                      value={field.value ?? ''}
                      onChange={(event) => field.onChange(event.target.value)}
                      name={field.name}
                      onBlur={field.onBlur}
                      ref={field.ref}
                      disabled={!diskEnabled}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          )}

          <Separator />

          {/* System Performance Monitor */}
          <div>
            <h4 className='font-medium'>
              {t('System Performance Monitoring')}
            </h4>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'When performance monitoring is enabled and system resource usage exceeds the set threshold, new Relay requests will be rejected.'
              )}
            </p>
          </div>

          <div className='grid grid-cols-1 gap-4 md:grid-cols-4'>
            <FormField
              control={form.control}
              name='performance_setting.monitor_enabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Enable Performance Monitoring')}</FormLabel>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
            <FormField
              control={form.control}
              name='performance_setting.monitor_cpu_threshold'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('CPU Threshold (%)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      max={100}
                      step={1}
                      {...safeNumberFieldProps(field)}
                      disabled={!monitorEnabled && !alertEnabled}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='performance_setting.monitor_memory_threshold'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Memory Threshold (%)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      max={100}
                      step={1}
                      {...safeNumberFieldProps(field)}
                      disabled={!monitorEnabled && !alertEnabled}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='performance_setting.monitor_disk_threshold'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Disk Threshold (%)')}</FormLabel>
                  <FormControl>
                    <Input
                      type='number'
                      min={0}
                      max={100}
                      step={1}
                      {...safeNumberFieldProps(field)}
                      disabled={!monitorEnabled && !alertEnabled}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>

          <div className='grid grid-cols-1 gap-4 md:grid-cols-2'>
            {(
              [
                {
                  name: 'performance_setting.monitor_alert_enabled',
                  title: t('Enable Telegram Alerts'),
                  description: t(
                    'Alert after 3 consecutive samples exceed a threshold'
                  ),
                },
                {
                  name: 'performance_setting.channel_alert_enabled',
                  title: t('Enable Telegram channel alerts'),
                  description: t(
                    'Notify the same Telegram chat when a channel is automatically disabled or restored. Root notifications stay unchanged.'
                  ),
                },
              ] as const
            ).map((option) => (
              <FormField
                control={form.control}
                name={option.name}
                key={option.name}
                render={({ field }) => (
                  <SettingsSwitchItem>
                    <SettingsSwitchContent>
                      <FormLabel>{option.title}</FormLabel>
                      <FormDescription>{option.description}</FormDescription>
                    </SettingsSwitchContent>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={(checked) => {
                          const botToken = form
                            .getValues(
                              'performance_setting.monitor_telegram_bot_token'
                            )
                            .trim()
                          const chatId = form
                            .getValues(
                              'performance_setting.monitor_telegram_chat_id'
                            )
                            .trim()
                          if (checked && !botToken) {
                            form.setError(
                              'performance_setting.monitor_telegram_bot_token',
                              {
                                message: t('Enter a Telegram bot token first'),
                              }
                            )
                            return
                          }
                          if (checked && !chatId) {
                            form.setError(
                              'performance_setting.monitor_telegram_chat_id',
                              {
                                message: t('Enter a Telegram chat ID first'),
                              }
                            )
                            return
                          }
                          form.clearErrors(
                            'performance_setting.monitor_telegram_bot_token'
                          )
                          form.clearErrors(
                            'performance_setting.monitor_telegram_chat_id'
                          )
                          field.onChange(checked)
                        }}
                      />
                    </FormControl>
                  </SettingsSwitchItem>
                )}
              />
            ))}
          </div>
          <div className='grid grid-cols-1 gap-4 md:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)_auto] md:items-end'>
            <FormField
              control={form.control}
              name='performance_setting.monitor_telegram_bot_token'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Telegram Bot Token')}</FormLabel>
                  <FormControl>
                    <Input
                      type='password'
                      autoComplete='off'
                      placeholder='123456789:AA...'
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Use a dedicated alert bot created with BotFather.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='performance_setting.monitor_telegram_chat_id'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Telegram Chat ID')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder='-1001234567890 or @channel'
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <Button
              type='button'
              variant='outline'
              onClick={testTelegramAlert}
              disabled={isTestingAlert}
            >
              {isTestingAlert ? t('Sending...') : t('Send Test Alert')}
            </Button>
          </div>
          <Separator />
          <div>
            <h4 className='font-medium'>{t('Model pool Telegram alerts')}</h4>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'Uses the Telegram destination above. Enable performance metrics first. Circuit alerts require routing for the group.'
              )}
            </p>
          </div>
          <div className='grid grid-cols-1 gap-3 md:grid-cols-2'>
            {(
              [
                ['opened', t('Model circuit opened')],
                ['recovered', t('Model circuit recovered')],
                ['empty', t('No available channel in the pool')],
                ['single', t('Only one upstream remains')],
                ['success', t('Low success rate')],
                ['latency', t('High P95 latency')],
                ['low_margin', t('Low gross margin')],
                ['loss', t('Negative gross margin')],
              ] as const
            ).map(([key, label]) => (
              <FormField
                key={key}
                control={form.control}
                name={`performance_setting.pool_alerts.${key}` as const}
                render={({ field }) => (
                  <SettingsSwitchItem>
                    <SettingsSwitchContent>
                      <FormLabel>{label}</FormLabel>
                    </SettingsSwitchContent>
                    <FormControl>
                      <Switch
                        checked={field.value ?? false}
                        onCheckedChange={(checked) => {
                          if (checked) {
                            for (const [name, message] of [
                              [
                                'performance_setting.monitor_telegram_bot_token',
                                t('Enter a Telegram bot token first'),
                              ],
                              [
                                'performance_setting.monitor_telegram_chat_id',
                                t('Enter a Telegram chat ID first'),
                              ],
                            ] as const) {
                              if (!form.getValues(name).trim()) {
                                form.setError(
                                  name,
                                  { message },
                                  { shouldFocus: true }
                                )
                                return
                              }
                              form.clearErrors(name)
                            }
                          }
                          field.onChange(checked)
                        }}
                      />
                    </FormControl>
                  </SettingsSwitchItem>
                )}
              />
            ))}
          </div>
          <div className='grid grid-cols-1 gap-4 md:grid-cols-3'>
            {(
              [
                ['success_pct', t('Success rate below (%)'), 1, 100],
                ['first_ms', t('First output P95 above (ms)'), 1, 600000],
                ['total_ms', t('Completion P95 above (ms)'), 1, 600000],
                ['margin_pct', t('Gross margin below (%)'), 1, 100],
                ['min_samples', t('Minimum quality samples'), 5, 64],
                ['cooldown', t('Cooldown per alert (minutes)'), 1, 1440],
              ] as const
            ).map(([key, label, min, max]) => (
              <FormField
                key={key}
                control={form.control}
                name={`performance_setting.pool_alerts.${key}` as const}
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{label}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={min}
                        max={max}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            ))}
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Up to 64 attempts per route in 15 minutes. Margin alerts require 5 matched costs. Thresholds only affect alerts.'
            )}
          </p>
          <FormField
            control={form.control}
            name='performance_setting.pool_alerts.sources'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Upstream channel mapping')}</FormLabel>
                <FormControl>
                  <Textarea
                    className='font-mono'
                    rows={3}
                    placeholder={'SuperGPT=1,2\nLLMHub=3,4'}
                    {...field}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'One upstream per line. Assign each channel ID once. Unmapped channels are never grouped together.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </SettingsForm>
      </Form>

      <Separator />

      {/* Performance Stats Dashboard */}
      <div className='space-y-4'>
        <div className='flex items-center gap-2'>
          <h4 className='font-medium'>{t('Performance Monitor')}</h4>
          <Button variant='outline' size='sm' onClick={fetchStats}>
            {t('Refresh Stats')}
          </Button>
          <AlertDialog>
            <AlertDialogTrigger render={<Button variant='outline' size='sm' />}>
              {t('Clean up inactive cache')}
            </AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>
                  {t('Confirm cleanup of inactive disk cache?')}
                </AlertDialogTitle>
                <AlertDialogDescription>
                  {t(
                    'This will delete temporary cache files that have not been used for more than 10 minutes'
                  )}
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>{t('Cancel')}</AlertDialogCancel>
                <AlertDialogAction
                  variant='destructive'
                  onClick={clearDiskCache}
                >
                  {t('Confirm')}
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
          <Button variant='outline' size='sm' onClick={resetStats}>
            {t('Reset Stats')}
          </Button>
          <Button variant='outline' size='sm' onClick={forceGC}>
            {t('Run GC')}
          </Button>
        </div>

        {stats && (
          <>
            <div className='grid grid-cols-1 gap-4 md:grid-cols-2'>
              <div className='space-y-2 rounded-lg border p-4'>
                <p className='text-sm font-medium'>
                  {t('Request Body Disk Cache')}
                </p>
                <Progress value={diskCachePercent} />
                <div className='text-muted-foreground flex justify-between text-xs'>
                  <span>
                    {formatBytes(
                      stats.cache_stats?.current_disk_usage_bytes ?? 0
                    )}{' '}
                    /{' '}
                    {formatBytes(stats.cache_stats?.disk_cache_max_bytes ?? 0)}
                  </span>
                  <span>
                    {t('Active Files')}:{' '}
                    {stats.cache_stats?.active_disk_files ?? 0}
                  </span>
                </div>
                <StatusBadge variant='neutral' copyable={false}>
                  {t('Disk Hits')}: {stats.cache_stats?.disk_cache_hits ?? 0}
                </StatusBadge>
              </div>
              <div className='space-y-2 rounded-lg border p-4'>
                <p className='text-sm font-medium'>
                  {t('Request Body Memory Cache')}
                </p>
                <div className='text-muted-foreground flex justify-between text-xs'>
                  <span>
                    {t('Current Cache Size')}:{' '}
                    {formatBytes(
                      stats.cache_stats?.current_memory_usage_bytes ?? 0
                    )}
                  </span>
                  <span>
                    {t('Active Cache Count')}:{' '}
                    {stats.cache_stats?.active_memory_buffers ?? 0}
                  </span>
                </div>
                <StatusBadge variant='neutral' copyable={false}>
                  {t('Memory Hits')}:{' '}
                  {stats.cache_stats?.memory_cache_hits ?? 0}
                </StatusBadge>
              </div>
            </div>

            {stats.disk_space_info && stats.disk_space_info.total > 0 && (
              <div className='rounded-lg border p-4'>
                <p className='mb-2 text-sm font-medium'>
                  {t('Cache Directory Disk Space')}
                </p>
                <Progress
                  value={Math.round(stats.disk_space_info.used_percent)}
                />
                <div className='text-muted-foreground mt-2 flex justify-between text-xs'>
                  <span>
                    {t('Used')}: {formatBytes(stats.disk_space_info.used)}
                  </span>
                  <span>
                    {t('Available')}: {formatBytes(stats.disk_space_info.free)}
                  </span>
                  <span>
                    {t('Total')}: {formatBytes(stats.disk_space_info.total)}
                  </span>
                </div>
              </div>
            )}

            {stats.memory_stats && (
              <div className='rounded-lg border p-4'>
                <p className='mb-2 text-sm font-medium'>
                  {t('System Memory Stats')}
                </p>
                <div className='grid grid-cols-2 gap-2 text-xs md:grid-cols-5'>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('Allocated Memory')}:
                    </span>{' '}
                    {formatBytes(stats.memory_stats.alloc)}
                  </div>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('Total Allocated')}:
                    </span>{' '}
                    {formatBytes(stats.memory_stats.total_alloc)}
                  </div>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('System Memory')}:
                    </span>{' '}
                    {formatBytes(stats.memory_stats.sys)}
                  </div>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('GC Count')}:
                    </span>{' '}
                    {stats.memory_stats.num_gc}
                  </div>
                  <div>
                    <span className='text-muted-foreground'>Goroutines:</span>{' '}
                    {stats.memory_stats.num_goroutine}
                  </div>
                </div>
              </div>
            )}

            {stats.disk_cache_info && (
              <div className='rounded-lg border p-4'>
                <p className='mb-2 text-sm font-medium'>
                  {t('Cache Directory Info')}
                </p>
                <div className='grid grid-cols-3 gap-2 text-xs'>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('Cache Directory')}:
                    </span>{' '}
                    <span className='font-mono'>
                      {stats.disk_cache_info.path}
                    </span>
                  </div>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('Directory File Count')}:
                    </span>{' '}
                    {stats.disk_cache_info.file_count}
                  </div>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('Directory Total Size')}:
                    </span>{' '}
                    {formatBytes(stats.disk_cache_info.total_size)}
                  </div>
                </div>
              </div>
            )}
          </>
        )}
      </div>
    </SettingsSection>
  )
}
