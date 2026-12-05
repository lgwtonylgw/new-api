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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Pencil, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { handleServerError } from '@/lib/handle-server-error'

import {
  deleteChannelDirectory,
  moveChannelsToDirectory,
  saveChannelDirectory,
} from '../../api'
import {
  channelDirectoriesQueryKey,
  useChannelDirectories,
} from '../../hooks/use-channel-directories'
import { channelsQueryKeys } from '../../lib'
import type { ChannelDirectory } from '../../types'

export function ChannelDirectoryManager(props: {
  onClose: () => void
  onDeleted: (id: number) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const directories = useChannelDirectories()
  const [editing, setEditing] = useState<ChannelDirectory>()
  const [name, setName] = useState('')
  const [deleting, setDeleting] = useState<ChannelDirectory>()
  const resetForm = () => {
    setEditing(undefined)
    setName('')
  }
  const save = useMutation({
    mutationFn: () => saveChannelDirectory(name.trim(), editing?.id),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: channelDirectoriesQueryKey,
      })
      resetForm()
    },
    onError: (error) =>
      handleServerError(error, t('Could not save channel directory')),
  })
  const remove = useMutation({
    mutationFn: deleteChannelDirectory,
    onSuccess: async (_, id) => {
      if (editing?.id === id) resetForm()
      setDeleting(undefined)
      props.onDeleted(id)
      await queryClient.invalidateQueries({ queryKey: channelsQueryKeys.all })
    },
    onError: (error) =>
      handleServerError(error, t('Could not delete channel directory')),
  })
  const busy = save.isPending || remove.isPending

  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !busy) props.onClose()
        }}
        title={t('Manage channel directories')}
        footer={
          <Button variant='outline' disabled={busy} onClick={props.onClose}>
            {t('Close')}
          </Button>
        }
      >
        <form
          className='space-y-2'
          onSubmit={(event) => {
            event.preventDefault()
            if (name.trim() && !busy) save.mutate()
          }}
        >
          <Label htmlFor='channel-directory-name'>{t('Directory name')}</Label>
          <div className='flex flex-wrap gap-2'>
            <Input
              id='channel-directory-name'
              className='min-w-32 flex-1'
              maxLength={100}
              value={name}
              placeholder={t('Enter directory name')}
              disabled={busy}
              onChange={(event) => setName(event.target.value)}
            />
            <Button type='submit' disabled={!name.trim() || busy}>
              {editing ? t('Save') : t('Create directory')}
            </Button>
            {editing && (
              <Button
                type='button'
                variant='outline'
                disabled={busy}
                onClick={resetForm}
              >
                {t('Cancel')}
              </Button>
            )}
          </div>
        </form>
        {directories.isError && (
          <p role='alert' className='text-destructive mt-3 text-sm'>
            {t('Could not load channel directories')}
          </p>
        )}
        {!!directories.data?.length && (
          <ul className='mt-4 max-h-72 divide-y overflow-auto rounded-lg border'>
            {directories.data.map((item) => (
              <li key={item.id} className='flex items-center gap-1 px-3 py-1.5'>
                <span className='min-w-0 flex-1 truncate' title={item.name}>
                  {item.name}
                </span>
                <Button
                  type='button'
                  size='icon'
                  variant='ghost'
                  aria-label={t('Rename directory {{name}}', {
                    name: item.name,
                  })}
                  disabled={busy}
                  onClick={() => {
                    setEditing(item)
                    setName(item.name)
                  }}
                >
                  <Pencil className='size-4' />
                </Button>
                <Button
                  type='button'
                  size='icon'
                  variant='ghost'
                  aria-label={t('Delete directory {{name}}', {
                    name: item.name,
                  })}
                  disabled={busy}
                  onClick={() => setDeleting(item)}
                >
                  <Trash2 className='size-4' />
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Dialog>
      {deleting && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !remove.isPending) setDeleting(undefined)
          }}
          title={t('Delete directory {{name}}', { name: deleting.name })}
          desc={t('Channels in this directory will move to Unfiled channels.')}
          confirmText={t('Delete')}
          destructive
          isLoading={remove.isPending}
          handleConfirm={() => remove.mutate(deleting.id)}
        />
      )}
    </>
  )
}

export function MoveChannelsDirectoryDialog(props: {
  ids: number[]
  initialDirectoryId?: number | null
  onClose: () => void
  onMoved?: () => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const directories = useChannelDirectories()
  const [target, setTarget] = useState(props.initialDirectoryId ?? 0)
  const move = useMutation({
    mutationFn: () => moveChannelsToDirectory(props.ids, target),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: channelsQueryKeys.all })
      props.onMoved?.()
      props.onClose()
    },
    onError: (error) =>
      handleServerError(error, t('Could not move selected channels')),
  })
  const targetValid =
    target === 0 || directories.data?.some((item) => item.id === target)

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !move.isPending) props.onClose()
      }}
      title={t('Move to directory')}
      description={t('Select a directory for {{count}} channel(s).', {
        count: props.ids.length,
      })}
      footer={
        <>
          <Button
            variant='outline'
            disabled={move.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button
            disabled={!targetValid || props.ids.length === 0 || move.isPending}
            onClick={() => move.mutate()}
          >
            {t('Move')}
          </Button>
        </>
      }
    >
      <div className='space-y-2'>
        <Label htmlFor='channel-directory-destination'>
          {t('Channel directory')}
        </Label>
        <Select
          value={String(target)}
          disabled={move.isPending}
          onValueChange={(value) => {
            if (value != null) setTarget(Number(value))
          }}
        >
          <SelectTrigger id='channel-directory-destination' className='w-full'>
            <SelectValue>
              {target === 0
                ? t('Unfiled channels')
                : directories.data?.find((item) => item.id === target)?.name}
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            <SelectItem value='0'>{t('Unfiled channels')}</SelectItem>
            {directories.data?.map((item) => (
              <SelectItem key={item.id} value={String(item.id)}>
                {item.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {directories.isError && (
          <p role='alert' className='text-destructive text-sm'>
            {t('Could not load channel directories')}
          </p>
        )}
      </div>
    </Dialog>
  )
}
