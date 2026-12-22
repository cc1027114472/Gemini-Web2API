import { ChevronLeft, ChevronRight, RefreshCw, Trash2, User } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'

import { Button } from '@/components/ui/button'
import { Dialog, DialogContent } from '@/components/ui/dialog'
import { Card } from '@/components/ui/page'
import { SearchInput } from '@/components/ui/search-input'
import { Select } from '@/components/ui/select'
import { ErrorState } from '@/components/ui/states'
import { toast } from '@/components/ui/toast'
import { Tooltip } from '@/components/ui/tooltip'
import { useAccountLabel, useAccounts } from '@/features/accounts/queries'
import { useFinished, useLedgerRecord } from '@/features/requests/queries'
import type { ResponseSource } from '@/features/requests/types'
import { trafficMessages } from '@/features/traffic/messages'
import { type TrafficQuick, useClearTrafficLogs, useTrafficLogs } from '@/features/traffic/queries'
import { TrafficDetailDialog } from '@/features/traffic/TrafficDetailDialog'
import { TrafficTable } from '@/features/traffic/TrafficTable'
import type { UsageRecord } from '@/features/usage/types'
import { formatCompact, formatNumber } from '@/lib/format'
import { fill, useI18n, useMessages } from '@/lib/i18n'

// pageSizes 是每页可选的条目数
const pageSizes = [50, 100, 200, 500] as const

// TrafficSource 是来源筛选的取值
type TrafficSource = '' | ResponseSource

// allOption 是筛选下拉里“全部”的哨兵值，Radix Select 的选项值不能是空字符串
const allOption = '__all__'

// quickFilters 是快速过滤的取值与文案键
const quickFilters: { value: TrafficQuick; label: keyof (typeof trafficMessages)['zh-CN'] }[] = [
  { value: '', label: 'quickAll' },
  { value: 'error', label: 'quickError' },
  { value: 'chat', label: 'quickChat' },
  { value: 'gemini', label: 'quickGemini' },
  { value: 'claude', label: 'quickClaude' },
  { value: 'images', label: 'quickImages' },
]

// TrafficLogPanel 是流量日志页的主体：工具栏、请求表、分页、清除确认与请求详情；录制时随事件流刷新，暂停时冻结实时版本，筛选与分页仍会重新查询
export function TrafficLogPanel() {
  const m = useMessages(trafficMessages)
  const { language } = useI18n()
  const accounts = useAccounts().data?.accounts
  const accountLabel = useAccountLabel()
  const finished = useFinished(1)
  const latest = finished[0]?.id ?? ''
  const [recording, setRecording] = useState(true)
  const [frozen, setFrozen] = useState('')
  const revision = recording ? latest : frozen
  const [searchInput, setSearchInput] = useState('')
  const [search, setSearch] = useState('')
  const [account, setAccount] = useState('')
  const [source, setSource] = useState<TrafficSource>('')
  const [quick, setQuick] = useState<TrafficQuick>('')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(50)
  const [selected, setSelected] = useState<UsageRecord | null>(null)
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [params, setParams] = useSearchParams()
  const linkedId = params.get('id')
  const linked = useLedgerRecord(linkedId)
  const clear = useClearTrafficLogs()
  const logs = useTrafficLogs({ search, account, source, quick, page, pageSize, revision })
  const data = logs.data
  const items = data?.items

  // 搜索输入防抖 300ms，提交后回到第一页
  useEffect(() => {
    if (searchInput === search) return
    const timer = setTimeout(() => {
      setSearch(searchInput)
      setPage(1)
    }, 300)
    return () => {
      clearTimeout(timer)
    }
  }, [searchInput, search])

  // accountOptions 合并已导入账号、当前筛选值与本页日志中出现的账号，按邮箱/标签排序
  const accountOptions = useMemo(() => {
    const labels = new Map<string, string>()
    for (const item of accounts ?? []) labels.set(item.account_id, item.email ?? item.account_id)
    if (account !== '') labels.set(account, labels.get(account) ?? accountLabel(account))
    for (const record of items ?? []) {
      if (record.account !== '' && !labels.has(record.account)) {
        labels.set(record.account, accountLabel(record.account))
      }
    }
    return [...labels.entries()]
      .sort((a, b) => a[1].localeCompare(b[1]))
      .map(([value, label]) => ({ value, label }))
  }, [account, accountLabel, accounts, items])

  const total = data?.total ?? 0
  const success = data?.success_count ?? 0
  const errors = data?.error_count ?? 0
  const shownPage = data?.page ?? page
  const shownSize = data?.page_size ?? pageSize
  const totalPages = Math.max(1, data?.total_pages ?? 1)
  const pageStart = total === 0 ? 0 : (shownPage - 1) * shownSize + 1
  const pageEnd = total === 0 ? 0 : Math.min(shownPage * shownSize, total)
  const filtering =
    searchInput !== '' || search !== '' || account !== '' || source !== '' || quick !== ''
  const detailRecord = selected ?? (linkedId ? (linked.data ?? null) : null)

  const toggleRecording = () => {
    if (recording) {
      setFrozen(latest)
      setRecording(false)
      return
    }
    setRecording(true)
  }

  const resetFilters = () => {
    setSearchInput('')
    setSearch('')
    setAccount('')
    setSource('')
    setQuick('')
    setPage(1)
  }

  const confirmClear = () => {
    clear.mutate(undefined, {
      onSuccess: () => {
        setConfirmOpen(false)
        setSelected(null)
        setPage(1)
        if (linkedId) setParams({}, { replace: true })
        toast({ tone: 'success', title: m.cleared })
      },
      onError: (error) => {
        toast({ tone: 'error', title: m.clearFailed, detail: error.message })
      },
    })
  }

  const closeDetail = () => {
    setSelected(null)
    if (linkedId) setParams({}, { replace: true })
  }

  return (
    <>
      <Card className="@container">
        <div className="flex flex-col gap-3 border-b border-border bg-muted/30 px-5 py-3">
          <div className="flex flex-wrap items-center gap-3">
            <Tooltip label={recording ? m.pauseLive : m.resumeLive}>
              <Button
                size="sm"
                variant="secondary"
                aria-pressed={recording}
                aria-label={recording ? m.pauseLive : m.resumeLive}
                onClick={toggleRecording}
                className={
                  recording
                    ? 'border-destructive bg-destructive text-white enabled:hover:border-destructive-hover enabled:hover:bg-destructive-hover enabled:active:border-destructive-active enabled:active:bg-destructive-active'
                    : ''
                }
              >
                <span
                  aria-hidden
                  className={
                    'size-2.5 rounded-full ' +
                    (recording ? 'animate-pulse bg-white' : 'bg-foreground-subtle')
                  }
                />
                {recording ? m.recording : m.paused}
              </Button>
            </Tooltip>

            <SearchInput
              value={searchInput}
              aria-label={m.searchPlaceholder}
              placeholder={m.searchPlaceholder}
              onChange={(event) => {
                setSearchInput(event.target.value)
              }}
              className="min-w-[220px] flex-1"
            />

            <div className="relative">
              <User
                size={14}
                aria-hidden
                className="pointer-events-none absolute top-1/2 left-3 z-10 -translate-y-1/2 text-foreground-muted"
              />
              <Select
                label={m.byAccount}
                value={account || allOption}
                onValueChange={(value) => {
                  setAccount(value === allOption ? '' : value)
                  setPage(1)
                }}
                options={[{ value: allOption, label: m.allAccounts }, ...accountOptions]}
                size="sm"
                className="max-w-[240px] min-w-[160px] pl-8"
              />
            </div>

            <Select
              label={m.bySource}
              value={source || allOption}
              onValueChange={(value) => {
                setSource(value === allOption ? '' : value)
                setPage(1)
              }}
              options={[
                { value: allOption, label: m.allSources },
                { value: 'remote', label: m.remote },
                { value: 'local', label: m.local },
              ]}
              size="sm"
              className="min-w-[120px]"
            />

            <div className="hidden items-center gap-4 text-xs font-semibold uppercase lg:flex">
              <span className="text-primary">
                {formatCompact(total, language)} {m.statsTotal}
              </span>
              <span className="text-success-text">
                {formatCompact(success, language)} {m.statsOk}
              </span>
              <span className="text-error-text">
                {formatCompact(errors, language)} {m.statsErr}
              </span>
            </div>

            <Tooltip label={m.refresh}>
              <Button
                variant="ghost"
                size="icon"
                aria-label={m.refresh}
                loading={logs.isFetching}
                onClick={() => {
                  void logs.refetch()
                }}
              >
                <RefreshCw size={16} aria-hidden />
              </Button>
            </Tooltip>
            <Tooltip label={m.clear}>
              <Button
                variant="ghost"
                size="icon"
                aria-label={m.clear}
                onClick={() => {
                  setConfirmOpen(true)
                }}
              >
                <Trash2 size={16} aria-hidden />
              </Button>
            </Tooltip>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-semibold text-foreground-muted uppercase">
              {m.quickFilters}
            </span>
            {quickFilters.map((item) => (
              <button
                key={item.label}
                type="button"
                aria-pressed={quick === item.value}
                onClick={() => {
                  setQuick(item.value)
                  setPage(1)
                }}
                className={
                  'rounded-full border px-2.5 py-0.5 text-xs ' +
                  (quick === item.value
                    ? 'border-primary bg-primary text-primary-foreground'
                    : 'border-border bg-surface text-foreground-muted hover:bg-hover')
                }
              >
                {m[item.label]}
              </button>
            ))}
            {filtering && (
              <button
                type="button"
                onClick={resetFilters}
                className="text-xs text-primary hover:underline"
              >
                {m.reset}
              </button>
            )}
          </div>
        </div>

        {logs.isError ? (
          <ErrorState
            title={m.loadFailed}
            error={logs.error}
            retryLabel={m.retry}
            onRetry={() => {
              void logs.refetch()
            }}
          />
        ) : (
          <TrafficTable
            page={data}
            loading={logs.isPending || logs.isFetching}
            onSelect={setSelected}
          />
        )}

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border bg-muted/30 px-5 py-3 text-xs text-foreground-muted">
          <div className="flex items-center gap-2 whitespace-nowrap">
            <span>{m.perPage}</span>
            <Select
              label={m.perPage}
              value={String(pageSize)}
              onValueChange={(value) => {
                setPageSize(Number(value))
                setPage(1)
              }}
              options={pageSizes.map((size) => ({
                value: String(size),
                label: String(size),
              }))}
              size="sm"
              className="w-[80px]"
            />
          </div>

          <div className="flex items-center gap-2">
            <Button
              variant="ghost"
              size="icon"
              aria-label={m.previousPage}
              disabled={shownPage <= 1 || logs.isFetching}
              onClick={() => {
                setPage(Math.max(1, shownPage - 1))
              }}
            >
              <ChevronLeft size={16} aria-hidden />
            </Button>
            <span className="min-w-[80px] text-center tabular-nums">
              {shownPage} / {totalPages}
            </span>
            <Button
              variant="ghost"
              size="icon"
              aria-label={m.nextPage}
              disabled={shownPage >= totalPages || logs.isFetching}
              onClick={() => {
                setPage(Math.min(totalPages, shownPage + 1))
              }}
            >
              <ChevronRight size={16} aria-hidden />
            </Button>
          </div>

          <div className="tabular-nums">
            {fill(m.paginationInfo, {
              start: formatNumber(pageStart, language),
              end: formatNumber(pageEnd, language),
              total: formatNumber(total, language),
            })}
          </div>
        </div>
      </Card>

      <Dialog
        open={confirmOpen}
        onOpenChange={(open) => {
          if (!clear.isPending) setConfirmOpen(open)
        }}
      >
        <DialogContent
          title={m.clearTitle}
          description={m.clearMsg}
          closeLabel={m.close}
          footer={
            <>
              <Button
                variant="secondary"
                disabled={clear.isPending}
                onClick={() => {
                  setConfirmOpen(false)
                }}
              >
                {m.cancel}
              </Button>
              <Button variant="destructive" loading={clear.isPending} onClick={confirmClear}>
                {m.clearConfirm}
              </Button>
            </>
          }
        />
      </Dialog>

      <TrafficDetailDialog record={detailRecord} onClose={closeDetail} />
    </>
  )
}
