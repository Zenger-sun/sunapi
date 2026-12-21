import { useState } from 'react'
import { isAxiosError } from 'axios'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  getCodexPool,
  updateCodexMember,
  type CodexMember,
  type CodexPoolAction,
} from '../../api'
import { channelsQueryKeys } from '../../lib'
import type { Channel, CodexOAuthCredentialData } from '../../types'
import { CodexOAuthDialog } from './codex-oauth-dialog'

type Props = { channel: Channel; onClose: () => void }

export function CodexPoolDialog({ channel, onClose }: Props) {
  const { t } = useTranslation()
  const cache = useQueryClient()
  const [busy, setBusy] = useState(false)
  const [authorize, setAuthorize] = useState<CodexMember | 'add' | null>(null)
  const [review, setReview] = useState<{
    member: CodexMember
    data: CodexOAuthCredentialData
  } | null>(null)
  const recovery = authorize && authorize !== 'add' ? authorize : null
  const newWorkspace =
    review && review.member.account_id !== review.data.account_id
  const sameEmail =
    review?.member.email &&
    review.member.email.toLowerCase() === review.data.email?.toLowerCase()
  function workspace(account: {
    email?: string
    account_id?: string
    plan?: string
  }) {
    return [
      account.email,
      account.plan,
      t('Workspace ending {{suffix}}', {
        suffix: account.account_id?.slice(-4),
      }),
    ]
      .filter(Boolean)
      .join(' · ')
  }
  const [remove, setRemove] = useState<CodexMember | null>(null)
  const [selected, setSelected] = useState<Record<string, string>>({})
  const pool = useQuery({
    queryKey: ['codex-pool', channel.id],
    queryFn: () => getCodexPool(channel.id),
    retry: false,
  })

  const data = pool.data
  async function run(
    action: CodexPoolAction,
    member?: CodexMember,
    options?: { key?: string; model?: string; ticket?: string }
  ) {
    if (busy) return
    setBusy(true)
    try {
      await updateCodexMember(channel.id, action, member, options)
      toast.success(
        action === 'test_key' ? t('Test successful') : t('Operation successful')
      )
      await cache.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
    } catch (err) {
      const message = isAxiosError(err)
        ? err.response?.data?.message
        : undefined
      toast.error(
        message
          ? t(message)
          : err instanceof Error
            ? t(err.message)
            : t('Operation failed')
      )
    } finally {
      await pool.refetch()
      setBusy(false)
      setRemove(null)
      setReview(null)
    }
  }

  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !busy) onClose()
        }}
      >
        <DialogContent className='max-h-[88vh] gap-4 overflow-y-auto sm:max-w-3xl'>
          <DialogHeader>
            <DialogTitle>
              {t('Manage Codex accounts')} · {channel.name}
            </DialogTitle>
            <DialogDescription>
              {t(
                'Usage is recorded locally. Sync limits a member to models listed by both the account and this channel. Tests consume quota.'
              )}
            </DialogDescription>
          </DialogHeader>
          <div className='flex items-center justify-between'>
            <Button
              size='sm'
              variant='outline'
              disabled={busy || pool.isFetching}
              onClick={() => void pool.refetch()}
            >
              {t('Refresh')}
            </Button>
            <Button
              size='sm'
              disabled={busy}
              onClick={() => setAuthorize('add')}
            >
              {t('Add account')}
            </Button>
          </div>
          {pool.isLoading && <p>{t('Loading...')}</p>}
          {pool.isError && (
            <p role='alert' className='text-destructive'>
              {t('Failed to load key status')}
            </p>
          )}
          {data?.members.map((member) => {
            const enabled = member.status === 1
            const active = enabled && channel.status === 1
            const usage =
              data.usage.find((u) => u.account_ref === member.account_ref) ??
              data.usage.find(
                (u) =>
                  !u.account_ref &&
                  member.email &&
                  u.account_id === member.account_id &&
                  u.account_email?.toLowerCase() === member.email.toLowerCase()
              )
            const models = member.active_models
            const chosen = selected[member.account_ref]
            const model =
              chosen && models.includes(chosen) ? chosen : (models[0] ?? '')
            return (
              <fieldset
                key={member.account_ref}
                disabled={busy}
                className='min-w-0 space-y-3 rounded-lg border p-4'
              >
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <span className='font-medium break-all'>
                    #{member.index + 1} {workspace(member)}
                  </span>
                  <span className='text-muted-foreground text-xs'>
                    {enabled ? t('Enabled') : t('Disabled')}
                  </span>
                </div>
                <div className='text-muted-foreground flex flex-wrap gap-x-5 gap-y-1 text-sm tabular-nums'>
                  <span>
                    {t('Requests')} {usage?.requests ?? 0}
                  </span>
                  <span>Tokens {(usage?.tokens ?? 0).toLocaleString()}</span>
                  <span>
                    {t('Local cost')} ${(usage?.cost ?? 0).toFixed(6)}
                  </span>
                </div>
                <div className='flex flex-wrap items-center gap-2'>
                  <select
                    className='bg-background h-8 min-w-0 flex-1 rounded-md border px-2 text-sm'
                    aria-label={t('Model')}
                    value={model}
                    disabled={!active || !model}
                    onChange={(event) =>
                      setSelected({
                        ...selected,
                        [member.account_ref]: event.target.value,
                      })
                    }
                  >
                    {!model && (
                      <option value=''>{t('No matching models')}</option>
                    )}
                    {models.map((id) => (
                      <option key={id} value={id}>
                        {id}
                      </option>
                    ))}
                  </select>
                  <Button
                    size='sm'
                    disabled={!active || !model}
                    onClick={() => void run('test_key', member, { model })}
                  >
                    {t('Test')}
                  </Button>
                  <Button
                    size='sm'
                    variant='outline'
                    disabled={!active}
                    onClick={() => void run('sync_models', member)}
                  >
                    {t('Sync account models')}
                  </Button>
                </div>
                {member.models && (
                  <details className='text-muted-foreground text-xs'>
                    <summary className='cursor-pointer'>
                      {t('Account catalog')} ({member.models.length})
                    </summary>
                    <p className='my-2 leading-5 break-words'>
                      {member.models.join(', ')}
                    </p>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => void run('clear_models', member)}
                    >
                      {t('Use channel models')}
                    </Button>
                  </details>
                )}
                <div className='flex flex-wrap items-center gap-1'>
                  <Button
                    size='sm'
                    variant='ghost'
                    onClick={() =>
                      void run(enabled ? 'disable_key' : 'enable_key', member)
                    }
                  >
                    {enabled ? t('Disable') : t('Enable')}
                  </Button>
                  <Button
                    size='sm'
                    variant='ghost'
                    disabled={!active}
                    onClick={() => void run('refresh_key', member)}
                  >
                    {t('Refresh credential')}
                  </Button>
                  <Button
                    size='sm'
                    variant='ghost'
                    onClick={() => setAuthorize(member)}
                  >
                    {t('Reauthorize')}
                  </Button>
                  <Button
                    size='sm'
                    variant='ghost'
                    className='text-destructive ms-auto'
                    disabled={data.members.length <= 1}
                    onClick={() => setRemove(member)}
                  >
                    {t('Remove account')}
                  </Button>
                </div>
              </fieldset>
            )
          })}
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={!!remove}
        onOpenChange={(open) => {
          if (!open) setRemove(null)
        }}
        title={t('Remove account')}
        desc={
          t('Remove this member from the channel and keep its usage history?') +
          ' ' +
          (remove?.email || remove?.account_id || '')
        }
        destructive
        isLoading={busy}
        handleConfirm={() => {
          if (remove) void run('delete_key', remove)
        }}
      />
      {review && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !busy) setReview(null)
          }}
          title={t('Review workspace')}
          desc={
            <div className='space-y-2 break-words'>
              <p>
                {t('Current account')} · {workspace(review.member)}
              </p>
              <p>
                {t('New authorization')} · {workspace(review.data)}
              </p>
              <p className='text-foreground'>
                {!sameEmail
                  ? t(
                      'Cannot verify the same email. Sign in again or use Add account.'
                    )
                  : newWorkspace
                    ? t(
                        'This is a different workspace. Add it as a disabled member and keep the current account unchanged.'
                      )
                    : t(
                        'Only the credential will change. Usage, status and model limits will be preserved.'
                      )}
              </p>
            </div>
          }
          isLoading={busy}
          disabled={!sameEmail}
          confirmText={newWorkspace ? t('Add workspace') : t('Reauthorize')}
          handleConfirm={() =>
            void run(
              newWorkspace ? 'add_workspace' : 'reauthorize_key',
              review.member,
              { ticket: review.data.ticket }
            )
          }
        />
      )}
      <CodexOAuthDialog
        singleAccountOnly
        recovery={
          recovery
            ? {
                target: {
                  channel_id: channel.id,
                  account_ref: recovery.account_ref,
                },
                label: workspace(recovery),
                onPreview: (data) => setReview({ member: recovery, data }),
              }
            : undefined
        }
        open={authorize !== null}
        onOpenChange={(open) => {
          if (!open) setAuthorize(null)
        }}
        onKeyGenerated={(key) => {
          if (!authorize) return
          if (authorize === 'add') void run('add_key', undefined, { key })
          else void run('reauthorize_key', authorize, { key })
        }}
      />
    </>
  )
}
