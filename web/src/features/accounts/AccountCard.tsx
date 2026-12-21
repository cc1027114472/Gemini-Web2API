import {
  ArrowDown,
  ArrowUp,
  Check,
  Copy,
  Download,
  KeyRound,
  Lock,
  Power,
  PowerOff,
  RefreshCw,
  ShieldCheck,
  Snowflake,
  Trash2,
} from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Meter } from '@/components/ui/meter'
import { toast } from '@/components/ui/toast'
import { Tooltip } from '@/components/ui/tooltip'
import { AbuseBadge } from '@/features/accounts/AbuseBadge'
import { InlineConcurrency } from '@/features/accounts/InlineConcurrency'
import { InlineLabel } from '@/features/accounts/InlineLabel'
import { tierLabel } from '@/features/accounts/list'
import { accountsMessages, accountStateMessages } from '@/features/accounts/messages'
import { ProxyValue } from '@/features/accounts/ProxyValue'
import type { Account } from '@/features/accounts/types'
import { stateTone, windowTone } from '@/features/accounts/usage'
import { formatDateTime, formatPercent } from '@/lib/format'
import { fill, useI18n, useMessages } from '@/lib/i18n'

// AccountCard 是卡片网格视图中的单个账号卡片
export function AccountCard({
  account,
  selected,
  now,
  canReorder,
  isFirst,
  isLast,
  statusTip,
  busy,
  refreshing,
  onToggleSelect,
  onRefreshUsage,
  onToggleEnabled,
  onVerify,
  onUpdateCookie,
  onUpdateLabel,
  onUpdateMaxConcurrency,
  onExport,
  onDelete,
  onMove,
}: {
  account: Account
  selected: boolean
  now: Date
  canReorder: boolean
  isFirst: boolean
  isLast: boolean
  statusTip?: string
  busy: boolean
  refreshing: boolean
  onToggleSelect: () => void
  onRefreshUsage: () => void
  onToggleEnabled: () => void
  onVerify: () => void
  onUpdateCookie: () => void
  onUpdateLabel: (label: string) => void
  onUpdateMaxConcurrency: (maxConcurrency: number) => void
  onExport: () => void
  onDelete: () => void
  onMove: (direction: 'up' | 'down') => void
}) {
  const m = useMessages(accountsMessages)
  const sm = useMessages(accountStateMessages)
  const { language } = useI18n()
  const [copied, setCopied] = useState(false)
  const label = account.email ?? account.account_id
  const forbidden = Boolean(account.forbidden) || Boolean(account.abuse?.restricted)

  const handleCopy = () => {
    void navigator.clipboard.writeText(label).then(() => {
      setCopied(true)
      toast({ tone: 'success', title: fill(m.copiedEmail, { email: label }) })
      window.setTimeout(() => {
        setCopied(false)
      }, 1500)
    })
  }

  return (
    <div
      className={
        'flex flex-col gap-3 rounded-lg border p-3.5 shadow-raised transition-[border-color,background-color,box-shadow] ' +
        (selected
          ? 'border-primary bg-primary-soft/40 shadow-card-hover'
          : 'border-border bg-surface hover:border-border-strong hover:shadow-card-hover') +
        (!account.enabled ? ' opacity-75' : '')
      }
    >
      <div className="flex items-start gap-2">
        <input
          type="checkbox"
          className="mt-1 size-4 shrink-0 accent-primary"
          aria-label={fill(m.selectAccount, { id: label })}
          checked={selected}
          onChange={onToggleSelect}
        />
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1">
            <Tooltip overflow label={label}>
              <Link
                to={'/accounts/' + encodeURIComponent(account.account_id)}
                className="truncate text-sm font-medium text-primary hover:underline"
              >
                {label}
              </Link>
            </Tooltip>
            <Tooltip label={m.copyEmail}>
              <button
                type="button"
                aria-label={m.copyEmail}
                className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-foreground-muted hover:bg-hover hover:text-foreground"
                onClick={handleCopy}
              >
                {copied ? <Check size={12} aria-hidden /> : <Copy size={12} aria-hidden />}
              </button>
            </Tooltip>
          </div>
          <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
            {statusTip ? (
              <Tooltip label={statusTip}>
                <span>
                  <Badge tone={stateTone(account.state)}>{sm[account.state]}</Badge>
                </span>
              </Tooltip>
            ) : (
              <Badge tone={stateTone(account.state)}>{sm[account.state]}</Badge>
            )}
            <AbuseBadge abuse={account.abuse} />
            {account.capacity_tier === 'Tier1Cold' && (
              <span className="inline-flex items-center gap-1 rounded-full border border-info/30 bg-info-soft px-2 py-0.5 text-[11px] font-medium text-primary">
                <Snowflake size={10} aria-hidden />
                {m.coldProtection}
              </span>
            )}
            {forbidden && (
              <span className="inline-flex items-center gap-1 rounded-full border border-error/30 bg-error-soft px-2 py-0.5 text-[11px] font-medium text-error-text tabular-nums">
                <Lock size={10} aria-hidden />
                403
              </span>
            )}
            <span className="rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-foreground-muted">
              {account.tier ? tierLabel(account.tier, m.tierFree) : m.none}
            </span>
            <InlineLabel value={account.custom_label} disabled={busy} onSave={onUpdateLabel} />
          </div>
        </div>
      </div>

      <div className="flex flex-col gap-1 border-y border-border/60 py-2 text-xs">
        {account.usage?.current || account.usage?.weekly ? (
          (
            [
              [m.window5h, account.usage.current],
              [m.windowWeekly, account.usage.weekly],
            ] as const
          ).map(
            ([name, window]) =>
              window && (
                <div key={name} className="flex items-center gap-2">
                  <span className="w-16 shrink-0 truncate text-foreground-muted">{name}</span>
                  <Meter
                    value={window.used_ratio}
                    tone={windowTone(window.used_ratio)}
                    label={name}
                  />
                  <span className="w-10 shrink-0 text-right tabular-nums">
                    {formatPercent(window.used_ratio, language)}
                  </span>
                </div>
              ),
          )
        ) : (
          <span className="text-foreground-muted">{m.noUsage}</span>
        )}
      </div>

      <div className="grid grid-cols-2 gap-2 text-xs text-foreground-muted">
        <div className="truncate">
          <span className="mr-1">{m.models}:</span>
          <span className="font-medium text-foreground tabular-nums">{account.models.length}</span>
        </div>
        <div className="flex items-center justify-end gap-1 truncate">
          <span>{m.maxConcurrency}:</span>
          <InlineConcurrency
            value={account.max_concurrency ?? 0}
            disabled={busy}
            onSave={onUpdateMaxConcurrency}
          />
        </div>
        <div className="truncate font-mono">
          <Tooltip overflow label={account.proxy}>
            <span>
              <ProxyValue account={account} />
            </span>
          </Tooltip>
        </div>
        <div className="truncate text-right tabular-nums">
          {account.last_used ? formatDateTime(new Date(account.last_used), now, language) : m.never}
        </div>
      </div>

      <div className="flex items-center justify-between gap-1 pt-1">
        <div className="flex items-center gap-1">
          {canReorder && (
            <>
              <Tooltip label={m.moveUp}>
                <Button
                  size="icon"
                  variant="ghost"
                  aria-label={m.moveUp}
                  disabled={isFirst || busy}
                  onClick={() => {
                    onMove('up')
                  }}
                >
                  <ArrowUp size={14} aria-hidden />
                </Button>
              </Tooltip>
              <Tooltip label={m.moveDown}>
                <Button
                  size="icon"
                  variant="ghost"
                  aria-label={m.moveDown}
                  disabled={isLast || busy}
                  onClick={() => {
                    onMove('down')
                  }}
                >
                  <ArrowDown size={14} aria-hidden />
                </Button>
              </Tooltip>
            </>
          )}
        </div>
        <div className="flex items-center gap-1">
          <Tooltip label={m.refreshUsage}>
            <Button
              size="icon"
              variant="ghost"
              aria-label={m.refreshUsage}
              loading={refreshing}
              disabled={busy || !account.enabled || forbidden}
              onClick={onRefreshUsage}
            >
              <RefreshCw size={14} aria-hidden />
            </Button>
          </Tooltip>
          {account.state === 'auth_required' && (
            <Tooltip label={m.updateCookie}>
              <Button
                size="icon"
                variant="ghost"
                aria-label={m.updateCookie}
                disabled={busy}
                onClick={onUpdateCookie}
              >
                <KeyRound size={14} aria-hidden />
              </Button>
            </Tooltip>
          )}
          <Tooltip label={account.enabled ? m.disable : m.enable}>
            <Button
              size="icon"
              variant="ghost"
              aria-label={account.enabled ? m.disable : m.enable}
              disabled={busy}
              onClick={onToggleEnabled}
            >
              {account.enabled ? (
                <PowerOff size={14} aria-hidden />
              ) : (
                <Power size={14} aria-hidden />
              )}
            </Button>
          </Tooltip>
          <Tooltip label={account.enabled ? m.verifyHint : m.verifyDisabled}>
            <Button
              size="icon"
              variant="ghost"
              aria-label={m.verify}
              disabled={busy || !account.enabled}
              onClick={onVerify}
            >
              <ShieldCheck size={14} aria-hidden />
            </Button>
          </Tooltip>
          <Tooltip label={m.exportAccounts}>
            <Button
              size="icon"
              variant="ghost"
              aria-label={m.exportAccounts}
              disabled={busy}
              onClick={onExport}
            >
              <Download size={14} aria-hidden />
            </Button>
          </Tooltip>
          <Tooltip label={m.delete}>
            <Button
              size="icon"
              variant="ghost"
              aria-label={m.delete}
              disabled={busy}
              onClick={onDelete}
            >
              <Trash2 size={14} aria-hidden />
            </Button>
          </Tooltip>
        </div>
      </div>
    </div>
  )
}
