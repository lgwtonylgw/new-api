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
import { getRouteApi } from '@tanstack/react-router'
import { FolderCog, Folders } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { hasPermission } from '@/lib/admin-permissions'
import { useAuthStore } from '@/stores/auth-store'

import { useChannelDirectories } from '../hooks/use-channel-directories'
import { ChannelDirectoryManager } from './dialogs/channel-directory-dialogs'

const route = getRouteApi('/_authenticated/channels/')

export function ChannelDirectoryControls() {
  const { t } = useTranslation()
  const { directory } = route.useSearch()
  const navigate = route.useNavigate()
  const [showManager, setShowManager] = useState(false)
  const user = useAuthStore((s) => s.auth.user)
  const { data: directories = [], isError } = useChannelDirectories()
  const canManage = hasPermission(user, 'channel', 'write')

  function selectDirectory(id?: number) {
    void navigate({
      search: (previous) => ({ ...previous, page: 1, directory: id }),
      replace: true,
    })
  }

  let name = t('All directories')
  if (directory === 0) {
    name = t('Unfiled channels')
  } else if (directory != null) {
    name =
      directories.find((item) => item.id === directory)?.name ??
      t('Channel directory')
  }

  return (
    <div className='flex min-w-0 items-center gap-1'>
      <Select
        value={directory == null ? 'all' : String(directory)}
        onValueChange={(value) => {
          if (value) {
            selectDirectory(value === 'all' ? undefined : Number(value))
          }
        }}
      >
        <SelectTrigger aria-label={t('Channel directory')} className='max-w-48'>
          <Folders className='size-4 shrink-0' />
          <SelectValue>{name}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          <SelectItem value='all'>{t('All directories')}</SelectItem>
          <SelectItem value='0'>{t('Unfiled channels')}</SelectItem>
          {directories.map((item) => (
            <SelectItem key={item.id} value={String(item.id)}>
              {item.name}
            </SelectItem>
          ))}
          {isError && (
            <p className='text-muted-foreground px-2 py-1.5 text-xs'>
              {t('Could not load channel directories')}
            </p>
          )}
        </SelectContent>
      </Select>
      {canManage && (
        <Button
          variant='outline'
          size='icon'
          title={t('Manage channel directories')}
          aria-label={t('Manage channel directories')}
          onClick={() => setShowManager(true)}
        >
          <FolderCog className='size-4' />
        </Button>
      )}
      {canManage && showManager && (
        <ChannelDirectoryManager
          onClose={() => setShowManager(false)}
          onDeleted={(id) => {
            if (directory === id) selectDirectory()
          }}
        />
      )}
    </div>
  )
}
