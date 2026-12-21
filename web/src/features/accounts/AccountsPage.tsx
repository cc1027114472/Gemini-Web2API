import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  ArrowDown,
  ArrowUp,
  Ban,
  Check,
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  Globe,
  KeyRound,
  LayoutGrid,
  List,
  Lock,
  Power,
  PowerOff,
  RefreshCw,
  ShieldCheck,
  Snowflake,
  Trash2,
  Users,
} from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'

import { appMessages } from '@/app/messages'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent } from '@/components/ui/dialog'
import { Meter } from '@/components/ui/meter'
import { Card, CardEmpty, PageHeader } from '@/components/ui/page'
import { SearchInput } from '@/components/ui/search-input'
import { Select } from '@/components/ui/select'
import { EmptyState, ErrorState, PagePlaceholder } from '@/components/ui/states'
import { Table, Td, Th } from '@/components/ui/table'
import { toast } from '@/components/ui/toast'
import { Tooltip } from '@/components/ui/tooltip'
import { AbuseBadge } from '@/features/accounts/AbuseBadge'
import { AccountCard } from '@/features/accounts/AccountCard'
import { AccountTasks } from '@/features/accounts/AccountTasks'
import { runBatch } from '@/features/accounts/batch'
import { InlineConcurrency } from '@/features/accounts/InlineConcurrency'
import { InlineLabel } from '@/features/accounts/InlineLabel'
import {
  accountQueryParams,
  accountStates,
  filterAccounts,
  pageSize as defaultPageSize,
  pageSizeOptions,
  parseAccountQuery,
  type SortKey,
  type TierFilter,
  tierLabel,
} from '@/features/accounts/list'
import {
  accountsMessages,
  accountStateMessages,
  cooldownReason,
  cooldownReasonMessages,
} from '@/features/accounts/messages'
import { ProxyDialog } from '@/features/accounts/ProxyDialog'
import { ProxyValue } from '@/features/accounts/ProxyValue'
import {
  accountsKey,
  exportAccountState,
  refreshAccountsUsage,
  reorderAccounts,
  runAccountAction,
  useAccounts,
  useDeleteAccounts,
} from '@/features/accounts/queries'
import { SelectAllCheckbox } from '@/features/accounts/SelectAllCheckbox'
import type { Account, AccountState } from '@/features/accounts/types'
import { UpdateCookieDialog } from '@/features/accounts/UpdateCookieDialog'
import { stateTone, windowTone } from '@/features/accounts/usage'
import { WarmupDialog } from '@/features/accounts/WarmupDialog'
import { formatDateTime, formatPercent } from '@/lib/format'
import { fill, type Language, plural, serverText, useI18n, useMessages } from '@/lib/i18n'
import { useElapsed, useNow } from '@/lib/time'

const batchLimit = 3
const VIEW_MODE_KEY = 'gemini-web2api:accounts-view'
const SHOW_QUOTAS_KEY = 'gemini-web2api:accounts-show-quotas'
const PAGE_SIZE_KEY = 'gemini-web2api:accounts-page-size'

type BatchAction = 'proxy' | 'enable' | 'disable' | 'verify' | 'usage'
type ViewMode = 'list' | 'grid'

interface BatchRequest {
  action: BatchAction
  accounts: Account[]
  proxy?: string
}

const errorStates: ReadonlySet<AccountState> = new Set(['auth_required', 'unavailable'])

function readStorage(key: string): string | null {
  try {
    return window.localStorage.getItem(key)
  } catch {
    return null
  }
}

function writeStorage(key: string, value: string) {
  try {
    window.localStorage.setItem(key, value)
  } catch {
    // 忽略隐私模式或存储配额错误
  }
}

function activeCooldown(
  account: Account,
  now: Date,
  reasons: Record<string, string>,
  language: Language,
) {
  if (!account.cooldown_until) return undefined
  const until = new Date(account.cooldown_until)
  if (until <= now) return undefined
  return {
    reason: cooldownReason(reasons, account.cooldown_reason ?? ''),
    until: formatDateTime(until, now, language),
  }
}

function isForbidden(account: Account): boolean {
  return Boolean(account.forbidden || account.abuse?.restricted)
}

function normalizedTier(account: Account): 'pro' | 'ultra' | 'plus' | 'free' {
  const raw = (account.tier ?? 'free').toLowerCase()
  if (raw === 'pro' || raw === 'ultra' || raw === 'plus') return raw
  return 'free'
}

function tierBadgeClass(tier: 'pro' | 'ultra' | 'plus' | 'free'): string {
  switch (tier) {
    case 'ultra':
      return 'bg-purple-600/15 text-purple-700 border-purple-500/30 dark:text-purple-300'
    case 'pro':
      return 'bg-blue-600/15 text-blue-700 border-blue-500/30 dark:text-blue-300'
    case 'plus':
      return 'bg-amber-600/15 text-amber-700 border-amber-500/30 dark:text-amber-300'
    default:
      return 'bg-hover text-foreground-muted border-border'
  }
}

function triggerJsonDownload(filename: string, payload: unknown) {
  const blob = new Blob([JSON.stringify(payload, null, 2)], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  document.body.append(link)
  link.click()
  link.remove()
  URL.revokeObjectURL(url)
}

function SortHeader({
  column,
  label,
  sort,
  desc,
  onSort,
  className,
}: {
  column: SortKey
  label: string
  sort: SortKey
  desc: boolean
  onSort: (column: SortKey) => void
  className?: string
}) {
  const m = useMessages(accountsMessages)
  const active = sort === column
  const Arrow = desc ? ArrowDown : ArrowUp
  return (
    <Th
      aria-sort={active ? (desc ? 'descending' : 'ascending') : 'none'}
      {...(className ? { className } : {})}
    >
      <button
        type="button"
        aria-label={fill(m.sortBy, { column: label })}
        className="inline-flex items-center gap-1 rounded-sm hover:text-foreground"
        onClick={() => {
          onSort(column)
        }}
      >
        {label}
        {active && <Arrow size={12} aria-hidden />}
      </button>
    </Th>
  )
}

function CopyEmailButton({ value }: { value: string }) {
  const m = useMessages(accountsMessages)
  const [copied, setCopied] = useState(false)
  return (
    <Tooltip label={m.copyEmail}>
      <button
        type="button"
        aria-label={m.copyEmail}
        className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-foreground-muted hover:bg-hover hover:text-foreground"
        onClick={() => {
          void navigator.clipboard.writeText(value).then(() => {
            setCopied(true)
            toast({ tone: 'success', title: fill(m.copiedEmail, { email: value }) })
            window.setTimeout(() => {
              setCopied(false)
            }, 1500)
          })
        }}
      >
        {copied ? <Check size={12} aria-hidden /> : <Copy size={12} aria-hidden />}
      </button>
    </Tooltip>
  )
}

export function AccountsPage() {
  const m = useMessages(accountsMessages)
  const app = useMessages(appMessages)
  const sm = useMessages(accountStateMessages)
  const rm = useMessages(cooldownReasonMessages)
  const { language } = useI18n()
  const now = useNow(30_000)
  const client = useQueryClient()
  const accounts = useAccounts()
  const remove = useDeleteAccounts()
  const [params, setParams] = useSearchParams()
  const query = parseAccountQuery(params)
  const [selection, setSelection] = useState<ReadonlySet<string>>(new Set())
  const [proxyOpen, setProxyOpen] = useState(false)
  const [cookieTarget, setCookieTarget] = useState<Account | null>(null)
  const [reasonTarget, setReasonTarget] = useState<Account | null>(null)
  const [viewMode, setViewMode] = useState<ViewMode>(() =>
    readStorage(VIEW_MODE_KEY) === 'grid' ? 'grid' : 'list',
  )
  const [showAllQuotas, setShowAllQuotas] = useState<boolean>(() => {
    const raw = readStorage(SHOW_QUOTAS_KEY)
    return raw === null ? true : raw !== 'false'
  })
  const [pageSize, setPageSize] = useState<number>(() => {
    const raw = Number(readStorage(PAGE_SIZE_KEY))
    return (pageSizeOptions as readonly number[]).includes(raw) ? raw : defaultPageSize
  })
  const [exporting, setExporting] = useState(false)
  const [refreshingAll, setRefreshingAll] = useState(false)

  const batch = useMutation({
    mutationFn: async ({ action, accounts: targets, proxy = '' }: BatchRequest) => {
      if (action === 'usage') {
        const result = await refreshAccountsUsage(targets.map((account) => account.account_id))
        return result.accounts.flatMap((item) =>
          item.error ? [{ id: item.account_id, message: item.error }] : [],
        )
      }
      const proxies = new Map(targets.map((item) => [item.account_id, item.fixed_proxy ?? '']))
      return runBatch(
        targets.map((account) => account.account_id),
        batchLimit,
        (id) =>
          runAccountAction(
            id,
            action === 'verify'
              ? { kind: 'verify' }
              : action === 'proxy'
                ? { kind: 'proxy', proxy, current: proxies.get(id) ?? '' }
                : { kind: 'enabled', enabled: action === 'enable' },
          ),
      )
    },
    onSuccess: (failures, request) => {
      const labels: Record<BatchAction, string> = {
        proxy: m.setProxy,
        enable: m.enable,
        disable: m.disable,
        verify: m.verify,
        usage: m.refreshUsage,
      }
      const action = labels[request.action]
      toast(
        failures.length === 0
          ? {
              tone: 'success',
              title: fill(m.batchResult, {
                action,
                succeeded: request.accounts.length,
                failed: 0,
              }),
            }
          : {
              tone: 'error',
              title: fill(m.batchFailed, { action, failed: failures.length }),
              detail: failures.map((failure) => ({
                label: failure.id,
                message: serverText(failure.message),
              })),
            },
      )
    },
    onSettled: () => {
      setProxyOpen(false)
      setRefreshingAll(false)
      void client.invalidateQueries({ queryKey: accountsKey })
    },
  })

  const reorderMutation = useMutation({
    mutationFn: (ids: string[]) => reorderAccounts(ids),
    onSuccess: (data) => {
      client.setQueryData(accountsKey, data)
      toast({ tone: 'success', title: m.reordered })
    },
    onError: (error) => {
      toast({
        tone: 'error',
        title: fill(app.actionFailed, { action: m.sortLabel }),
        detail: error.message,
      })
    },
  })

  if (accounts.isPending) {
    return <PagePlaceholder title={m.title} description={m.description} label={m.title} />
  }
  if (accounts.isError) {
    return (
      <ErrorState
        title={m.title}
        error={accounts.error}
        retryLabel={app.retry}
        onRetry={() => void accounts.refetch()}
      />
    )
  }

  const rows = accounts.data.accounts
  const stateCounts = new Map<AccountState, number>()
  const tierCounts: Record<'pro' | 'ultra' | 'plus' | 'free', number> = {
    pro: 0,
    ultra: 0,
    plus: 0,
    free: 0,
  }
  for (const account of rows) {
    stateCounts.set(account.state, (stateCounts.get(account.state) ?? 0) + 1)
    tierCounts[normalizedTier(account)] += 1
  }

  const matched = filterAccounts(rows, query)
  const pages = Math.max(1, Math.ceil(matched.length / pageSize))
  const page = Math.min(query.page, pages)
  const visible = matched.slice((page - 1) * pageSize, page * pageSize)
  const selected = rows.filter((account) => selection.has(account.account_id))
  const visibleSelected = visible.filter((account) => selection.has(account.account_id))
  const running = batch.isPending ? batch.variables.action : undefined
  const canReorder = query.sort === 'default' && !query.desc && !query.q && !query.state && query.tier === 'all'

  const update = (change: Partial<typeof query>) => {
    setParams(accountQueryParams({ ...query, page: 1, ...change }), { replace: true })
  }
  const sortBy = (column: SortKey) => {
    update({ sort: column, desc: query.sort === column && !query.desc })
  }
  const toggle = (id: string) => {
    const next = new Set(selection)
    if (!next.delete(id)) next.add(id)
    setSelection(next)
  }
  const deleteAccounts = (targets: Account[]) => {
    const ids = new Set(targets.map((account) => account.account_id))
    setSelection(new Set([...selection].filter((id) => !ids.has(id))))
    remove(targets)
  }
  const start = (action: BatchAction) => {
    batch.mutate({ action, accounts: selected })
  }
  const toggleAllVisible = (checked: boolean) => {
    const next = new Set(selection)
    for (const account of visible) {
      if (checked) next.add(account.account_id)
      else next.delete(account.account_id)
    }
    setSelection(next)
  }
  const handleViewMode = (mode: ViewMode) => {
    setViewMode(mode)
    writeStorage(VIEW_MODE_KEY, mode)
  }
  const handleShowQuotas = (next: boolean) => {
    setShowAllQuotas(next)
    writeStorage(SHOW_QUOTAS_KEY, String(next))
  }
  const handlePageSize = (next: number) => {
    setPageSize(next)
    writeStorage(PAGE_SIZE_KEY, String(next))
    setParams(accountQueryParams({ ...query, page: 1 }), { replace: true })
  }
  const handleRefreshAll = () => {
    const enabled = rows.filter((account) => account.enabled && !isForbidden(account))
    if (enabled.length === 0) return
    setRefreshingAll(true)
    batch.mutate({ action: 'usage', accounts: enabled })
  }
  const handleMove = (accountId: string, direction: 'up' | 'down') => {
    const ids = rows.map((item) => item.account_id)
    const index = ids.indexOf(accountId)
    if (index === -1) return
    const targetIndex = direction === 'up' ? index - 1 : index + 1
    if (targetIndex < 0 || targetIndex >= ids.length) return
    const currentId = ids[index]
    const targetId = ids[targetIndex]
    if (!currentId || !targetId) return
    ids[index] = targetId
    ids[targetIndex] = currentId
    reorderMutation.mutate(ids)
  }
  const handleExport = async (targets: Account[]) => {
    if (targets.length === 0) return
    setExporting(true)
    try {
      const items = await Promise.all(
        targets.map(async (account) => {
          const state = await exportAccountState(account.account_id)
          return { account_id: account.account_id, email: account.email, state }
        }),
      )
      const filename =
        targets.length === 1 && targets[0]
          ? `account-${targets[0].account_id}.json`
          : `accounts-export-${targets.length}.json`
      triggerJsonDownload(filename, targets.length === 1 ? items[0]?.state : items)
      toast({ tone: 'success', title: fill(m.exportedCount, { count: targets.length }) })
    } catch (error) {
      toast({
        tone: 'error',
        title: fill(app.actionFailed, { action: m.exportAccounts }),
        detail: error instanceof Error ? error.message : String(error),
      })
    } finally {
      setExporting(false)
    }
  }

  const tierTabs: { value: TierFilter; label: string; count: number }[] = [
    { value: 'all', label: m.allTiersShort, count: rows.length },
    { value: 'pro', label: 'PRO', count: tierCounts.pro },
    { value: 'ultra', label: 'ULTRA', count: tierCounts.ultra },
    { value: 'free', label: 'FREE', count: tierCounts.free },
  ]
  if (tierCounts.plus > 0) {
    tierTabs.splice(3, 0, { value: 'plus', label: 'PLUS', count: tierCounts.plus })
  }

  const sortProps = { sort: query.sort, desc: query.desc, onSort: sortBy }
  return (
    <>
      <PageHeader
        title={m.title}
        description={m.description}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <WarmupDialog
              accounts={rows}
              selected={selected.map((account) => account.account_id)}
            />
            <Button
              variant="secondary"
              loading={refreshingAll}
              disabled={batch.isPending || rows.every((account) => !account.enabled)}
              onClick={handleRefreshAll}
            >
              <RefreshCw size={15} aria-hidden />
              {m.refreshAllUsage}
            </Button>
            <Button asChild>
              <Link to="/accounts/import">{m.import}</Link>
            </Button>
          </div>
        }
      />
      <AccountTasks />
      {rows.length === 0 ? (
        <EmptyState
          icon={<Users size={20} aria-hidden />}
          title={m.empty}
          description={m.emptyHint}
          action={
            <Button asChild>
              <Link to="/accounts/import">{m.import}</Link>
            </Button>
          }
        />
      ) : (
        <Card>
          {selected.length === 0 ? (
            <div className="flex min-h-[60px] flex-wrap items-center gap-2 border-b border-border px-5 py-3">
              <div className="flex flex-wrap items-center gap-1 rounded-md border border-border bg-surface p-0.5">
                {tierTabs.map((tab) => {
                  const active = query.tier === tab.value
                  return (
                    <button
                      key={tab.value}
                      type="button"
                      className={
                        'inline-flex items-center gap-1.5 rounded-sm px-2.5 py-1 text-xs font-medium transition-colors ' +
                        (active
                          ? 'bg-primary-soft text-primary'
                          : 'text-foreground-muted hover:bg-hover hover:text-foreground')
                      }
                      onClick={() => {
                        update({ tier: tab.value })
                      }}
                    >
                      <span>{tab.label}</span>
                      <span className="tabular-nums opacity-75">{tab.count}</span>
                    </button>
                  )
                })}
              </div>
              <div className="ml-auto flex w-full flex-wrap items-center gap-2 sm:w-auto">
                <SearchInput
                  aria-label={m.search}
                  placeholder={m.search}
                  className="w-full sm:w-[200px]"
                  value={query.q}
                  onChange={(event) => {
                    update({ q: event.target.value })
                  }}
                />
                <Select<AccountState | 'all'>
                  label={m.state}
                  size="sm"
                  value={query.state || 'all'}
                  onValueChange={(value) => {
                    update({ state: value === 'all' ? '' : value })
                  }}
                  options={[
                    { value: 'all', label: m.allStates + ' ' + String(rows.length) },
                    ...accountStates.map((state) => ({
                      value: state,
                      label: sm[state] + ' ' + String(stateCounts.get(state) ?? 0),
                    })),
                  ]}
                />
                <Select<SortKey>
                  label={m.sortLabel}
                  size="sm"
                  value={query.sort}
                  onValueChange={(value) => {
                    update({ sort: value, desc: value === 'health' || value === 'quota' })
                  }}
                  options={[
                    { value: 'default', label: m.sortDefault },
                    { value: 'health', label: m.sortHealth },
                    { value: 'quota', label: m.sortQuota },
                    { value: 'state', label: m.state },
                    { value: 'models', label: m.models },
                    { value: 'window5h', label: m.window5h },
                    { value: 'lastUsed', label: m.lastUsed },
                  ]}
                />
                <label className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border border-border bg-surface px-2.5 py-1 text-xs text-foreground-muted select-none hover:text-foreground">
                  <input
                    type="checkbox"
                    className="size-3.5 accent-primary"
                    checked={showAllQuotas}
                    onChange={(event) => {
                      handleShowQuotas(event.target.checked)
                    }}
                  />
                  <span>{m.showAllQuotas}</span>
                </label>
                <div className="inline-flex items-center rounded-md border border-border bg-surface p-0.5">
                  <Tooltip label={m.viewList}>
                    <button
                      type="button"
                      aria-label={m.viewList}
                      className={
                        'inline-flex size-7 items-center justify-center rounded-sm transition-colors ' +
                        (viewMode === 'list'
                          ? 'bg-primary-soft text-primary'
                          : 'text-foreground-muted hover:bg-hover hover:text-foreground')
                      }
                      onClick={() => {
                        handleViewMode('list')
                      }}
                    >
                      <List size={15} aria-hidden />
                    </button>
                  </Tooltip>
                  <Tooltip label={m.viewGrid}>
                    <button
                      type="button"
                      aria-label={m.viewGrid}
                      className={
                        'inline-flex size-7 items-center justify-center rounded-sm transition-colors ' +
                        (viewMode === 'grid'
                          ? 'bg-primary-soft text-primary'
                          : 'text-foreground-muted hover:bg-hover hover:text-foreground')
                      }
                      onClick={() => {
                        handleViewMode('grid')
                      }}
                    >
                      <LayoutGrid size={15} aria-hidden />
                    </button>
                  </Tooltip>
                </div>
              </div>
            </div>
          ) : (
            <div
              role="toolbar"
              aria-label={m.batchActions}
              className="flex min-h-[60px] flex-wrap items-center gap-2 border-b border-border bg-primary-soft px-5 py-3"
            >
              <span className="mr-auto text-sm font-medium tabular-nums">
                {fill(plural(language, selected.length, m.selectedCountOne, m.selectedCount), {
                  count: selected.length,
                })}
              </span>
              <Button
                size="sm"
                loading={running === 'usage' && !refreshingAll}
                disabled={batch.isPending}
                onClick={() => {
                  start('usage')
                }}
              >
                <RefreshCw size={15} aria-hidden />
                {m.batchRefreshUsage}
              </Button>
              <Button
                size="sm"
                loading={running === 'proxy'}
                disabled={batch.isPending}
                onClick={() => {
                  setProxyOpen(true)
                }}
              >
                <Globe size={15} aria-hidden />
                {m.setProxy}
              </Button>
              <Button
                size="sm"
                loading={running === 'enable'}
                disabled={batch.isPending}
                onClick={() => {
                  start('enable')
                }}
              >
                <Power size={15} aria-hidden />
                {m.enable}
              </Button>
              <Button
                size="sm"
                loading={running === 'disable'}
                disabled={batch.isPending}
                onClick={() => {
                  start('disable')
                }}
              >
                <PowerOff size={15} aria-hidden />
                {m.disable}
              </Button>
              <Tooltip label={m.verifyHint}>
                <Button
                  size="sm"
                  loading={running === 'verify'}
                  disabled={batch.isPending}
                  onClick={() => {
                    start('verify')
                  }}
                >
                  <ShieldCheck size={15} aria-hidden />
                  {m.verify}
                </Button>
              </Tooltip>
              <Button
                size="sm"
                loading={exporting}
                disabled={batch.isPending || exporting}
                onClick={() => {
                  void handleExport(selected)
                }}
              >
                <Download size={15} aria-hidden />
                {m.exportAccounts}
              </Button>
              <Button
                size="sm"
                variant="destructive"
                disabled={batch.isPending}
                onClick={() => {
                  deleteAccounts(selected)
                }}
              >
                <Trash2 size={15} aria-hidden />
                {m.delete}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={batch.isPending}
                onClick={() => {
                  setSelection(new Set())
                }}
              >
                {m.clearSelection}
              </Button>
            </div>
          )}
          {matched.length === 0 ? (
            <CardEmpty icon={<Users size={20} aria-hidden />}>
              <span className="flex flex-col items-center gap-2">
                {m.noMatch}
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    update({ q: '', state: '', tier: 'all' })
                  }}
                >
                  {m.clearFilters}
                </Button>
              </span>
            </CardEmpty>
          ) : viewMode === 'grid' ? (
            <div className="p-4">
              <div className="mb-3 flex items-center gap-2 text-sm text-foreground-muted">
                <SelectAllCheckbox
                  label={m.selectAll}
                  selected={visibleSelected.length}
                  total={visible.length}
                  onToggle={toggleAllVisible}
                />
                <span>{m.selectAll}</span>
              </div>
              <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
                {visible.map((account) => {
                  const rowIndex = rows.findIndex((item) => item.account_id === account.account_id)
                  const failure =
                    errorStates.has(account.state) && account.last_error
                      ? serverText(account.last_error)
                      : undefined
                  const cooldown = activeCooldown(account, now, rm, language)
                  const statusTip =
                    failure ??
                    (cooldown
                      ? fill(m.accountCooldown, { time: cooldown.until, reason: cooldown.reason })
                      : undefined)
                  return (
                    <AccountCardWrapper
                      key={account.account_id}
                      account={account}
                      selected={selection.has(account.account_id)}
                      now={now}
                      canReorder={canReorder}
                      isFirst={rowIndex <= 0}
                      isLast={rowIndex === -1 || rowIndex >= rows.length - 1}
                      {...(statusTip ? { statusTip } : {})}
                      onToggleSelect={() => {
                        toggle(account.account_id)
                      }}
                      onUpdateCookie={() => {
                        setCookieTarget(account)
                      }}
                      onExport={() => {
                        void handleExport([account])
                      }}
                      onDelete={() => {
                        deleteAccounts([account])
                      }}
                      onMove={(direction) => {
                        handleMove(account.account_id, direction)
                      }}
                    />
                  )
                })}
              </div>
            </div>
          ) : (
            <div className="@container">
              <div className="flex items-center gap-2 border-b border-border px-5 py-3 @min-[480px]:hidden">
                <SelectAllCheckbox
                  label={m.selectAll}
                  selected={visibleSelected.length}
                  total={visible.length}
                  onToggle={toggleAllVisible}
                />
                <span className="text-sm text-foreground-muted">{m.selectAll}</span>
              </div>
              <Table label={m.title}>
                <thead>
                  <tr>
                    <Th className="w-[40px] first:pr-0">
                      <SelectAllCheckbox
                        label={m.selectAll}
                        selected={visibleSelected.length}
                        total={visible.length}
                        onToggle={toggleAllVisible}
                      />
                    </Th>
                    <SortHeader column="account" label={m.account} {...sortProps} />
                    <SortHeader column="window5h" label={m.quotaColumn} {...sortProps} />
                    <Th className="text-right">{m.maxConcurrency}</Th>
                    <SortHeader column="lastUsed" label={m.lastUsed} {...sortProps} />
                    <Th className="sticky right-0 bg-surface text-right shadow-[-6px_0_6px_-6px_rgb(0_0_0/0.25)]">
                      {m.actions}
                    </Th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((account) => {
                    const label = account.email ?? account.account_id
                    const tierKey = normalizedTier(account)
                    const failure =
                      errorStates.has(account.state) && account.last_error
                        ? serverText(account.last_error)
                        : undefined
                    const cooldown = activeCooldown(account, now, rm, language)
                    const statusTip =
                      failure ??
                      (cooldown
                        ? fill(m.accountCooldown, { time: cooldown.until, reason: cooldown.reason })
                        : undefined)
                    const is403 = isForbidden(account)
                    const showPermissionBanner = is403
                    const proxyDisabled = account.proxy_disabled ?? !account.enabled
                    const rowIndex = rows.findIndex((item) => item.account_id === account.account_id)
                    return (
                      <tr
                        key={account.account_id}
                        className={
                          'bg-(--row) ' +
                          (selection.has(account.account_id)
                            ? '[--row:var(--color-primary-soft)]'
                            : 'hover:[--row:var(--color-hover)]')
                        }
                      >
                        <Td className="w-[40px] first:pr-0">
                          <input
                            type="checkbox"
                            className="size-4 align-middle accent-primary"
                            aria-label={fill(m.selectAccount, { id: label })}
                            checked={selection.has(account.account_id)}
                            onChange={() => {
                              toggle(account.account_id)
                            }}
                          />
                        </Td>
                        <Td className="min-w-[260px]">
                          <div className="flex flex-col gap-1.5">
                            <div className="flex items-center gap-1.5">
                              <Tooltip overflow label={label}>
                                <Link
                                  to={'/accounts/' + encodeURIComponent(account.account_id)}
                                  className="max-w-[320px] truncate font-medium text-primary hover:underline"
                                >
                                  {label}
                                </Link>
                              </Tooltip>
                              <CopyEmailButton value={label} />
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5">
                              <Tooltip overflow label={account.proxy}>
                                <span className="inline-flex max-w-[160px] items-center rounded-sm border border-emerald-500/30 bg-emerald-500/10 px-1.5 py-0.5 font-mono text-[11px] text-emerald-700 dark:text-emerald-300">
                                  <span className="truncate">
                                    <ProxyValue account={account} />
                                  </span>
                                </span>
                              </Tooltip>
                              {proxyDisabled && (
                                <span className="inline-flex items-center gap-1 rounded-sm border border-rose-500/30 bg-rose-500/10 px-1.5 py-0.5 text-[11px] text-rose-700 dark:text-rose-300">
                                  <Ban size={10} aria-hidden />
                                  {m.proxyDisabled}
                                </span>
                              )}
                              {account.capacity_tier === 'Tier1Cold' && (
                                <Tooltip label={m.coldProtection}>
                                  <span className="inline-flex items-center gap-1 rounded-sm border border-sky-500/30 bg-sky-500/10 px-1.5 py-0.5 text-[11px] text-sky-700 dark:text-sky-300">
                                    <Snowflake size={10} aria-hidden />
                                    {m.coldProtection}
                                  </span>
                                </Tooltip>
                              )}
                              {is403 && (
                                <span className="inline-flex items-center gap-1 rounded-sm border border-rose-500/30 bg-rose-500/10 px-1.5 py-0.5 text-[11px] font-medium text-rose-700 tabular-nums dark:text-rose-300">
                                  <Lock size={10} aria-hidden />
                                  403
                                </span>
                              )}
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
                              <span
                                className={
                                  'inline-flex items-center rounded-sm border px-1.5 py-0.5 text-[11px] font-medium uppercase ' +
                                  tierBadgeClass(tierKey)
                                }
                              >
                                {account.tier ? tierLabel(account.tier, m.tierFree) : m.tierFree}
                              </span>
                              <RowInlineLabel account={account} />
                            </div>
                          </div>
                        </Td>
                        <Td className="min-w-[240px]">
                          {showPermissionBanner ? (
                            <div className="flex items-center justify-between gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-1.5 text-xs text-amber-800 dark:text-amber-200">
                              <span className="flex min-w-0 items-center gap-1.5 truncate">
                                <Lock size={12} className="shrink-0" aria-hidden />
                                <span className="truncate">{m.noPermissionSkipped}</span>
                              </span>
                              <button
                                type="button"
                                className="shrink-0 font-medium text-primary underline-offset-2 hover:underline"
                                onClick={() => {
                                  setReasonTarget(account)
                                }}
                              >
                                {m.viewReason}
                              </button>
                            </div>
                          ) : !showAllQuotas ? (
                            <span className="text-xs text-foreground-muted">
                              {account.models.length} {m.models}
                            </span>
                          ) : account.usage?.current || account.usage?.weekly ? (
                            <div className="flex w-[220px] flex-col gap-1.5">
                              {(
                                [
                                  [m.window5h, account.usage.current],
                                  [m.windowWeekly, account.usage.weekly],
                                ] as const
                              ).map(
                                ([name, window]) =>
                                  window && (
                                    <Tooltip
                                      key={name}
                                      label={
                                        name +
                                        ' · ' +
                                        fill(m.usedPercent, {
                                          percent: formatPercent(window.used_ratio, language),
                                        })
                                      }
                                    >
                                      <div className="flex items-center gap-2">
                                        <span className="w-[52px] shrink-0 truncate text-xs text-foreground-muted">
                                          {name}
                                        </span>
                                        <Meter
                                          value={window.used_ratio}
                                          tone={windowTone(window.used_ratio)}
                                          label={name}
                                        />
                                        <span className="w-[38px] shrink-0 text-right text-xs tabular-nums">
                                          {formatPercent(window.used_ratio, language)}
                                        </span>
                                      </div>
                                    </Tooltip>
                                  ),
                              )}
                            </div>
                          ) : (
                            <span className="text-xs text-foreground-muted">{m.none}</span>
                          )}
                        </Td>
                        <Td className="text-right whitespace-nowrap">
                          <RowInlineConcurrency account={account} />
                        </Td>
                        <Td className="whitespace-nowrap text-xs text-foreground-muted tabular-nums">
                          {account.last_used
                            ? formatDateTime(new Date(account.last_used), now, language)
                            : m.never}
                        </Td>
                        <Td className="sticky right-0 bg-surface bg-[linear-gradient(var(--row),var(--row))] text-right whitespace-nowrap shadow-[-6px_0_6px_-6px_rgb(0_0_0/0.25)]">
                          <RowActions
                            account={account}
                            canReorder={canReorder}
                            isFirst={rowIndex <= 0}
                            isLast={rowIndex === -1 || rowIndex >= rows.length - 1}
                            onDelete={deleteAccounts}
                            onUpdateCookie={setCookieTarget}
                            onExport={(target) => {
                              void handleExport([target])
                            }}
                            onMove={(direction) => {
                              handleMove(account.account_id, direction)
                            }}
                          />
                        </Td>
                      </tr>
                    )
                  })}
                </tbody>
              </Table>
            </div>
          )}
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border px-5 py-3 text-sm text-foreground-muted">
            <div className="flex items-center gap-2">
              <Select<string>
                label={m.pageSizeLabel.replace('{count}', String(pageSize))}
                size="sm"
                value={String(pageSize)}
                onValueChange={(value) => {
                  handlePageSize(Number(value))
                }}
                options={pageSizeOptions.map((size) => ({
                  value: String(size),
                  label: fill(m.pageSizeLabel, { count: size }),
                }))}
              />
            </div>
            <div className="flex items-center gap-2">
              <span className="mr-2 tabular-nums">
                {fill(m.pageStatus, { page, pages, count: matched.length })}
              </span>
              <Button
                size="icon"
                variant="ghost"
                aria-label={m.previousPage}
                disabled={page <= 1}
                onClick={() => {
                  setParams(accountQueryParams({ ...query, page: page - 1 }), { replace: true })
                }}
              >
                <ChevronLeft size={16} aria-hidden />
              </Button>
              <Button
                size="icon"
                variant="ghost"
                aria-label={m.nextPage}
                disabled={page >= pages}
                onClick={() => {
                  setParams(accountQueryParams({ ...query, page: page + 1 }), { replace: true })
                }}
              >
                <ChevronRight size={16} aria-hidden />
              </Button>
            </div>
          </div>
        </Card>
      )}
      {proxyOpen && (
        <ProxyDialog
          title={fill(plural(language, selected.length, m.batchProxyTitleOne, m.batchProxyTitle), {
            count: selected.length,
          })}
          initial=""
          pending={running === 'proxy'}
          onSave={(proxy) => {
            batch.mutate({ action: 'proxy', accounts: selected, proxy })
          }}
          onClose={() => {
            setProxyOpen(false)
          }}
        />
      )}
      {cookieTarget && (
        <UpdateCookieDialog
          key={cookieTarget.account_id}
          account={cookieTarget}
          onClose={() => {
            setCookieTarget((current) =>
              current?.account_id === cookieTarget.account_id ? null : current,
            )
          }}
        />
      )}
      {reasonTarget && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setReasonTarget(null)
          }}
        >
          <DialogContent title={m.reasonTitle} closeLabel={m.close}>
            <div className="space-y-3 text-sm">
              <div className="font-medium text-foreground">
                {reasonTarget.email ?? reasonTarget.account_id}
              </div>
              {reasonTarget.abuse?.restricted && (
                <div className="rounded-md border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-700 dark:text-rose-300">
                  {m.abuseDetail}
                  {reasonTarget.abuse.code ? ` (${fill(m.abuseCode, { code: reasonTarget.abuse.code })})` : ''}
                </div>
              )}
              {reasonTarget.forbidden_reason && (
                <div className="rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-800 dark:text-amber-200">
                  {serverText(reasonTarget.forbidden_reason)}
                </div>
              )}
              <div className="rounded-md border border-border bg-surface p-3 font-mono text-xs break-all text-foreground-muted">
                {reasonTarget.last_error ? serverText(reasonTarget.last_error) : m.noReasonDetail}
              </div>
              <div className="flex justify-end">
                <Button
                  size="sm"
                  onClick={() => {
                    setReasonTarget(null)
                  }}
                >
                  {m.close}
                </Button>
              </div>
            </div>
          </DialogContent>
        </Dialog>
      )}
    </>
  )
}

function RowInlineLabel({ account }: { account: Account }) {
  const m = useMessages(accountsMessages)
  const app = useMessages(appMessages)
  const client = useQueryClient()
  const mutation = useMutation({
    mutationFn: (label: string) =>
      runAccountAction(account.account_id, { kind: 'label', label }),
    onSuccess: () => {
      toast({ tone: 'success', title: m.labelSaved })
    },
    onError: (error) => {
      toast({
        tone: 'error',
        title: fill(app.actionFailed, { action: m.label }),
        detail: error.message,
      })
    },
    onSettled: () => void client.invalidateQueries({ queryKey: accountsKey }),
  })
  return (
    <InlineLabel
      value={account.custom_label}
      disabled={mutation.isPending}
      onSave={(next) => {
        mutation.mutate(next)
      }}
    />
  )
}

function RowInlineConcurrency({ account }: { account: Account }) {
  const m = useMessages(accountsMessages)
  const app = useMessages(appMessages)
  const client = useQueryClient()
  const mutation = useMutation({
    mutationFn: (maxConcurrency: number) =>
      runAccountAction(account.account_id, { kind: 'maxConcurrency', maxConcurrency }),
    onSuccess: () => {
      toast({ tone: 'success', title: m.maxConcurrencySaved })
    },
    onError: (error) => {
      toast({
        tone: 'error',
        title: fill(app.actionFailed, { action: m.maxConcurrency }),
        detail: error.message,
      })
    },
    onSettled: () => void client.invalidateQueries({ queryKey: accountsKey }),
  })
  return (
    <InlineConcurrency
      value={account.max_concurrency ?? 0}
      disabled={mutation.isPending}
      onSave={(next) => {
        mutation.mutate(next)
      }}
    />
  )
}

function AccountCardWrapper({
  account,
  selected,
  now,
  canReorder,
  isFirst,
  isLast,
  statusTip,
  onToggleSelect,
  onUpdateCookie,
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
  onToggleSelect: () => void
  onUpdateCookie: () => void
  onExport: () => void
  onDelete: () => void
  onMove: (direction: 'up' | 'down') => void
}) {
  const m = useMessages(accountsMessages)
  const app = useMessages(appMessages)
  const client = useQueryClient()
  const action = useMutation({
    mutationFn: (
      kind:
        | { type: 'toggle' }
        | { type: 'verify' }
        | { type: 'usage' }
        | { type: 'label'; label: string }
        | { type: 'maxConcurrency'; maxConcurrency: number },
    ) => {
      if (kind.type === 'verify') return runAccountAction(account.account_id, { kind: 'verify' })
      if (kind.type === 'usage') return runAccountAction(account.account_id, { kind: 'usage' })
      if (kind.type === 'label') {
        return runAccountAction(account.account_id, { kind: 'label', label: kind.label })
      }
      if (kind.type === 'maxConcurrency') {
        return runAccountAction(account.account_id, {
          kind: 'maxConcurrency',
          maxConcurrency: kind.maxConcurrency,
        })
      }
      return runAccountAction(account.account_id, { kind: 'enabled', enabled: !account.enabled })
    },
    onSuccess: (_, kind) => {
      if (kind.type === 'verify') toast({ tone: 'success', title: m.verified })
      else if (kind.type === 'usage') toast({ tone: 'success', title: m.usageRefreshed })
      else if (kind.type === 'label') toast({ tone: 'success', title: m.labelSaved })
      else if (kind.type === 'maxConcurrency') {
        toast({ tone: 'success', title: m.maxConcurrencySaved })
      }
    },
    onError: (error, kind) => {
      const label =
        kind.type === 'verify'
          ? m.verify
          : kind.type === 'usage'
            ? m.refreshUsage
            : kind.type === 'label'
              ? m.label
              : kind.type === 'maxConcurrency'
                ? m.maxConcurrency
                : account.enabled
                  ? m.disable
                  : m.enable
      toast({
        tone: 'error',
        title: fill(app.actionFailed, { action: label }),
        detail: error.message,
      })
    },
    onSettled: () => void client.invalidateQueries({ queryKey: accountsKey }),
  })
  const running = action.isPending ? action.variables.type : undefined
  return (
    <AccountCard
      account={account}
      selected={selected}
      now={now}
      canReorder={canReorder}
      isFirst={isFirst}
      isLast={isLast}
      {...(statusTip ? { statusTip } : {})}
      busy={action.isPending}
      refreshing={running === 'usage'}
      onToggleSelect={onToggleSelect}
      onRefreshUsage={() => {
        action.mutate({ type: 'usage' })
      }}
      onToggleEnabled={() => {
        action.mutate({ type: 'toggle' })
      }}
      onVerify={() => {
        action.mutate({ type: 'verify' })
      }}
      onUpdateCookie={onUpdateCookie}
      onUpdateLabel={(label) => {
        action.mutate({ type: 'label', label })
      }}
      onUpdateMaxConcurrency={(maxConcurrency) => {
        action.mutate({ type: 'maxConcurrency', maxConcurrency })
      }}
      onExport={onExport}
      onDelete={onDelete}
      onMove={onMove}
    />
  )
}

function RowActions({
  account,
  canReorder,
  isFirst,
  isLast,
  onDelete,
  onUpdateCookie,
  onExport,
  onMove,
}: {
  account: Account
  canReorder: boolean
  isFirst: boolean
  isLast: boolean
  onDelete: (accounts: Account[]) => void
  onUpdateCookie: (account: Account) => void
  onExport: (account: Account) => void
  onMove: (direction: 'up' | 'down') => void
}) {
  const m = useMessages(accountsMessages)
  const app = useMessages(appMessages)
  const client = useQueryClient()
  const action = useMutation({
    mutationFn: (kind: 'toggle' | 'verify' | 'usage') =>
      runAccountAction(
        account.account_id,
        kind === 'verify'
          ? { kind: 'verify' }
          : kind === 'usage'
            ? { kind: 'usage' }
            : { kind: 'enabled', enabled: !account.enabled },
      ),
    onSuccess: (_, kind) => {
      if (kind === 'verify') toast({ tone: 'success', title: m.verified })
      if (kind === 'usage') toast({ tone: 'success', title: m.usageRefreshed })
    },
    onError: (error, kind) => {
      toast({
        tone: 'error',
        title: fill(app.actionFailed, {
          action:
            kind === 'verify'
              ? m.verify
              : kind === 'usage'
                ? m.refreshUsage
                : account.enabled
                  ? m.disable
                  : m.enable,
        }),
        detail: error.message,
      })
    },
    onSettled: () => void client.invalidateQueries({ queryKey: accountsKey }),
  })
  const running = action.isPending ? action.variables : undefined
  const elapsed = useElapsed(running === 'verify')
  return (
    <span className="inline-flex items-center gap-0.5">
      {elapsed >= 1 && (
        <span role="status" className="mr-1 text-xs text-foreground-muted tabular-nums">
          {elapsed}s
        </span>
      )}
      {canReorder && (
        <>
          <Tooltip label={m.moveUp}>
            <Button
              size="icon"
              variant="ghost"
              aria-label={m.moveUp}
              disabled={action.isPending || isFirst}
              onClick={() => {
                onMove('up')
              }}
            >
              <ArrowUp size={15} aria-hidden />
            </Button>
          </Tooltip>
          <Tooltip label={m.moveDown}>
            <Button
              size="icon"
              variant="ghost"
              aria-label={m.moveDown}
              disabled={action.isPending || isLast}
              onClick={() => {
                onMove('down')
              }}
            >
              <ArrowDown size={15} aria-hidden />
            </Button>
          </Tooltip>
        </>
      )}
      <Tooltip label={m.refreshUsage}>
        <Button
          size="icon"
          variant="ghost"
          aria-label={m.refreshUsage}
          loading={running === 'usage'}
          disabled={action.isPending || !account.enabled || isForbidden(account)}
          onClick={() => {
            action.mutate('usage')
          }}
        >
          <RefreshCw size={15} aria-hidden />
        </Button>
      </Tooltip>
      {account.state === 'auth_required' && (
        <Tooltip label={m.updateCookie}>
          <Button
            size="icon"
            variant="ghost"
            aria-label={m.updateCookie}
            disabled={action.isPending}
            onClick={() => {
              onUpdateCookie(account)
            }}
          >
            <KeyRound size={15} aria-hidden />
          </Button>
        </Tooltip>
      )}
      <Tooltip label={account.enabled ? m.disable : m.enable}>
        <Button
          size="icon"
          variant="ghost"
          aria-label={account.enabled ? m.disable : m.enable}
          loading={running === 'toggle'}
          disabled={action.isPending}
          onClick={() => {
            action.mutate('toggle')
          }}
        >
          {account.enabled ? <PowerOff size={15} aria-hidden /> : <Power size={15} aria-hidden />}
        </Button>
      </Tooltip>
      <Tooltip label={account.enabled ? m.verifyHint : m.verifyDisabled}>
        <span className="inline-flex">
          <Button
            size="icon"
            variant="ghost"
            aria-label={m.verify}
            loading={running === 'verify'}
            disabled={action.isPending || !account.enabled}
            onClick={() => {
              action.mutate('verify')
            }}
          >
            <ShieldCheck size={15} aria-hidden />
          </Button>
        </span>
      </Tooltip>
      <Tooltip label={m.exportAccounts}>
        <Button
          size="icon"
          variant="ghost"
          aria-label={m.exportAccounts}
          disabled={action.isPending}
          onClick={() => {
            onExport(account)
          }}
        >
          <Download size={15} aria-hidden />
        </Button>
      </Tooltip>
      <Tooltip label={m.delete}>
        <Button
          size="icon"
          variant="ghost"
          aria-label={m.delete}
          disabled={action.isPending}
          onClick={() => {
            onDelete([account])
          }}
        >
          <Trash2 size={15} aria-hidden />
        </Button>
      </Tooltip>
    </span>
  )
}
