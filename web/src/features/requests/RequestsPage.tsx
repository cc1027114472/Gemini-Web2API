import { PageHeader } from '@/components/ui/page'
import { RequestsSecondary } from '@/features/requests/RequestsSecondary'
import { trafficMessages } from '@/features/traffic/messages'
import { TrafficLogPanel } from '@/features/traffic/TrafficLogPanel'
import { useMessages } from '@/lib/i18n'

// RequestsPage 是流量日志页：展示实时请求记录与筛选分页，下方以折叠区保留活动请求取消与账号冷却管理
export function RequestsPage() {
  const m = useMessages(trafficMessages)
  return (
    <>
      <PageHeader title={m.title} description={m.description} />
      <TrafficLogPanel />
      <RequestsSecondary />
    </>
  )
}
