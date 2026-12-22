import { Inbox } from 'lucide-react'

import { CardEmpty } from '@/components/ui/page'
import { Loading } from '@/components/ui/states'
import { Table, Td, Th } from '@/components/ui/table'
import { Tooltip } from '@/components/ui/tooltip'
import { useAccountLabel } from '@/features/accounts/queries'
import {
  maskAccount,
  modelLabel,
  protocolFamily,
  protocolLabel,
  protocolToneClass,
  sourceToneClass,
  statusToneClass,
} from '@/features/traffic/display'
import { trafficMessages } from '@/features/traffic/messages'
import { useUsageFormat } from '@/features/usage/format'
import type { TrafficLogPage, UsageRecord } from '@/features/usage/types'
import { fill, useMessages } from '@/lib/i18n'

// pillClass 是表格中状态、来源与协议徽标的公共样式
const pillClass =
  'inline-flex h-5 items-center justify-center rounded-[4px] px-1.5 text-[11px] font-semibold whitespace-nowrap'

// TrafficTable 是流量日志请求表：按参考实现展示状态、来源、方法、模型、协议、账号、并发峰值、路径、Token 消耗、耗时与时间
export function TrafficTable({
  page,
  loading,
  onSelect,
}: {
  page: TrafficLogPage | undefined
  loading: boolean
  onSelect: (record: UsageRecord) => void
}) {
  const m = useMessages(trafficMessages)
  const f = useUsageFormat()
  const accountLabel = useAccountLabel()
  const items = page?.items ?? []

  const selectRow = (record: UsageRecord) => {
    onSelect(record)
  }

  return (
    <>
      <Table label={m.title} scrollClassName="max-h-[70vh] overflow-auto">
        <thead className="sticky top-0 z-10 bg-surface">
          <tr>
            <Th className="w-[60px]">{m.colStatus}</Th>
            <Th className="w-[70px]">{m.colSource}</Th>
            <Th className="w-[60px]">{m.colMethod}</Th>
            <Th className="w-[220px]">{m.colModel}</Th>
            <Th className="w-[70px]">{m.colProtocol}</Th>
            <Th className="w-[140px]">{m.colAccount}</Th>
            <Th className="w-[70px] text-center">{m.colPeak}</Th>
            <Th className="w-[170px]">{m.colPath}</Th>
            <Th className="w-[90px] text-right">{m.colTokens}</Th>
            <Th className="w-[80px] text-right">{m.colDuration}</Th>
            <Th className="w-[80px] text-right">{m.colTime}</Th>
          </tr>
        </thead>
        {items.length > 0 && (
          <tbody className="font-mono">
            {items.map((record) => {
              const fullAccount = record.account ? accountLabel(record.account) : '—'
              const family = protocolFamily(record.protocol)
              const peak =
                record.status >= 400 && record.in_flight_peak != null
                  ? String(record.in_flight_peak)
                  : '—'
              const path = record.path || '—'
              return (
                <tr
                  key={record.id}
                  className="cursor-pointer hover:bg-hover"
                  onClick={(event) => {
                    if (window.getSelection()?.toString()) return
                    if (
                      event.target instanceof Element &&
                      event.target.closest('button, a, input, [role="button"]')
                    ) {
                      return
                    }
                    selectRow(record)
                  }}
                >
                  <Td className="w-[60px]">
                    <button
                      type="button"
                      aria-label={fill(m.openDetail, { id: record.id })}
                      onClick={(event) => {
                        event.stopPropagation()
                        selectRow(record)
                      }}
                      className={pillClass + ' ' + statusToneClass(record.status)}
                    >
                      {record.status}
                    </button>
                  </Td>
                  <Td className="w-[70px]">
                    {record.response_source ? (
                      <span
                        className={
                          pillClass + ' font-semibold ' + sourceToneClass(record.response_source)
                        }
                      >
                        {record.response_source === 'remote' ? m.remote : m.local}
                      </span>
                    ) : (
                      <span className="text-foreground-subtle">—</span>
                    )}
                  </Td>
                  <Td className="w-[60px] font-semibold">{record.method || '—'}</Td>
                  <Td className="w-[220px] max-w-[220px]">
                    <Tooltip overflow label={modelLabel(record.model, record.provider_model)}>
                      <span className="block max-w-[220px] truncate text-primary">
                        {modelLabel(record.model, record.provider_model)}
                      </span>
                    </Tooltip>
                  </Td>
                  <Td className="w-[70px]">
                    <span className={pillClass + ' ' + protocolToneClass(family)}>
                      {protocolLabel(family)}
                    </span>
                  </Td>
                  <Td className="w-[140px] max-w-[140px]">
                    <span className="block max-w-[140px] truncate" title={fullAccount}>
                      {record.account ? maskAccount(fullAccount) : '—'}
                    </span>
                  </Td>
                  <Td className="w-[70px] text-center">{peak}</Td>
                  <Td className="w-[170px] max-w-[170px]">
                    <Tooltip overflow label={path}>
                      <span className="block max-w-[170px] truncate">{path}</span>
                    </Tooltip>
                  </Td>
                  <Td className="w-[90px] text-right">
                    <span className="block text-[11px] leading-tight whitespace-nowrap">
                      {m.input}: {f.compact(record.input_tokens)}
                    </span>
                    <span className="block text-[11px] leading-tight whitespace-nowrap">
                      {m.output}: {f.compact(record.reply_tokens)}
                    </span>
                  </Td>
                  <Td className="w-[80px] text-right whitespace-nowrap">{record.duration_ms}ms</Td>
                  <Td className="w-[80px] text-right whitespace-nowrap">
                    {f.clock(new Date(record.time))}
                  </Td>
                </tr>
              )
            })}
          </tbody>
        )}
      </Table>
      {items.length === 0 &&
        (loading ? (
          <Loading label={m.loading} />
        ) : (
          <CardEmpty icon={<Inbox size={20} aria-hidden />}>{m.empty}</CardEmpty>
        ))}
    </>
  )
}
