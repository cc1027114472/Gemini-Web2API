import type { ReactNode } from 'react'

import { ClampText } from '@/components/ui/clamp'
import { CopyButton } from '@/components/ui/copy-button'
import { Dialog, DialogContent } from '@/components/ui/dialog'
import { useAccountLabel } from '@/features/accounts/queries'
import { DetailSection, RequestBodyView } from '@/features/requests/RequestParts'
import {
  protocolFamily,
  protocolLabel,
  protocolToneClass,
  sourceToneClass,
  statusToneClass,
} from '@/features/traffic/display'
import { trafficMessages } from '@/features/traffic/messages'
import { useUsageFormat } from '@/features/usage/format'
import type { UsageRecord } from '@/features/usage/types'
import { serverText, useMessages } from '@/lib/i18n'

// pillClass 是详情中状态、来源与协议徽标的公共样式
const pillClass =
  'inline-flex h-5 items-center justify-center rounded-[4px] px-1.5 text-[11px] font-semibold whitespace-nowrap'

// MetaField 是详情元数据网格中的一项：小标签在上，取值在下，wide 横跨整行
function MetaField({
  label,
  children,
  wide = false,
}: {
  label: string
  children: ReactNode
  wide?: boolean
}) {
  return (
    <div className={'flex min-w-0 flex-col gap-1 ' + (wide ? 'sm:col-span-2 lg:col-span-3' : '')}>
      <dt className="text-[11px] font-semibold tracking-wide text-foreground-muted uppercase">
        {label}
      </dt>
      <dd className="min-w-0 text-sm break-words">{children}</dd>
    </div>
  )
}

// TrafficDetailDialog 是流量日志的请求详情：状态/方法/路径头部、元数据、来源说明、错误和请求/响应报文
export function TrafficDetailDialog({
  record,
  onClose,
}: {
  record: UsageRecord | null
  onClose: () => void
}) {
  const m = useMessages(trafficMessages)
  const f = useUsageFormat()
  const accountLabel = useAccountLabel()
  if (!record) return null

  const family = protocolFamily(record.protocol)
  const source = record.response_source
  const sourceLabel = source === 'remote' ? m.remoteFull : source === 'local' ? m.localFull : '—'
  const sourceDescription =
    source === 'remote' ? m.sourceRemoteDesc : source === 'local' ? m.sourceLocalDesc : ''
  const account = record.account ? accountLabel(record.account) : '—'
  const mapped = record.provider_model !== '' && record.provider_model !== record.model
  const showPeak = record.status >= 400 && record.in_flight_peak != null

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
    >
      <DialogContent
        wide
        focusContent
        closeLabel={m.close}
        title={
          <span className="flex min-w-0 flex-wrap items-center gap-2">
            <span className={pillClass + ' ' + statusToneClass(record.status)}>
              {record.status}
            </span>
            <code className="font-semibold">{record.method || '—'}</code>
            <span className="min-w-0 font-mono text-sm font-normal break-all text-foreground-muted">
              {record.path || '—'}
            </span>
          </span>
        }
        description={
          <span className="flex flex-wrap items-center gap-2">
            <span>{m.detailTitle}</span>
            <code className="font-mono text-foreground">{record.id}</code>
            <CopyButton value={record.id} label={m.copyId} copiedLabel={m.copied} />
          </span>
        }
      >
        <div className="flex flex-col gap-6">
          <dl className="grid grid-cols-1 gap-x-6 gap-y-4 sm:grid-cols-2 lg:grid-cols-3">
            <MetaField label={m.detailTime}>{f.dateTime(record.time, true)}</MetaField>
            <MetaField label={m.detailDuration}>{record.duration_ms}ms</MetaField>
            <MetaField label={m.detailTokens}>
              <span className="flex flex-wrap gap-x-3 gap-y-1 font-mono tabular-nums">
                <span>
                  {m.input}: {f.compact(record.input_tokens)}
                </span>
                <span>
                  {m.output}: {f.compact(record.reply_tokens)}
                </span>
              </span>
            </MetaField>

            <MetaField label={m.detailSource} wide>
              <span className="flex flex-wrap items-start gap-x-2 gap-y-1">
                {source ? (
                  <span className={pillClass + ' ' + sourceToneClass(source)}>{sourceLabel}</span>
                ) : (
                  <span className="text-foreground-subtle">—</span>
                )}
                {sourceDescription !== '' && (
                  <span className="text-xs break-words text-foreground-muted">
                    {sourceDescription}
                  </span>
                )}
              </span>
            </MetaField>

            <MetaField label={m.detailProtocol}>
              <span className={pillClass + ' ' + protocolToneClass(family)}>
                {protocolLabel(family)}
              </span>
            </MetaField>
            <MetaField label={m.detailModel}>
              <span className="font-mono break-all text-primary">{record.model || '—'}</span>
            </MetaField>
            {mapped && (
              <MetaField label={m.detailMappedModel}>
                <span className="font-mono break-all text-primary">{record.provider_model}</span>
              </MetaField>
            )}
            <MetaField label={m.detailAccount}>
              <span className="font-mono break-all">{account}</span>
            </MetaField>
            {showPeak && (
              <MetaField label={m.detailPeak}>
                <span className="font-mono tabular-nums">{record.in_flight_peak}</span>
              </MetaField>
            )}
            <MetaField label={m.detailId}>
              <code className="font-mono break-all">{record.id}</code>
            </MetaField>
          </dl>

          {record.error && (
            <DetailSection title={m.detailError}>
              <div className="rounded-sm bg-error-soft p-3">
                <ClampText className="font-mono text-xs break-words whitespace-pre-wrap text-error-text">
                  {serverText(record.error)}
                </ClampText>
              </div>
            </DetailSection>
          )}

          <div className="border-t border-border pt-5">
            <RequestBodyView
              id={record.id}
              requestLabel={m.requestPayload}
              responseLabel={m.responsePayload}
            />
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}
