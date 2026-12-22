import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import type { ResponseSource } from '@/features/requests/types'
import type { TrafficLogPage } from '@/features/usage/types'
import { api } from '@/lib/api'

// TrafficQuick 是快速过滤的取值，error 对应仅错误，其余与后端的分类过滤一致
export type TrafficQuick = '' | 'error' | 'chat' | 'gemini' | 'claude' | 'images'

// TrafficLogParams 是流量日志查询的筛选、分页与实时版本
export interface TrafficLogParams {
  search: string
  account: string
  source: '' | ResponseSource
  quick: TrafficQuick
  page: number
  pageSize: number
  revision: string
}

// trafficLogsKey 是流量日志查询的键前缀，清空后按前缀失效全部筛选与分页
export const trafficLogsKey = ['traffic-logs'] as const

// trafficLogsQueryKey 把筛选、分页与实时版本组成缓存键，版本变化时重新读取最新一页
function trafficLogsQueryKey(params: TrafficLogParams) {
  const search = params.search.trim()
  return [...trafficLogsKey, { ...params, search }] as const
}

// useTrafficLogs 读取一页流量日志，筛选或分页变化时保留上一页直到新数据返回
export function useTrafficLogs(params: TrafficLogParams) {
  return useQuery({
    queryKey: trafficLogsQueryKey(params),
    queryFn: async ({ signal }) => {
      const query = new URLSearchParams()
      const search = params.search.trim()
      if (search !== '') query.set('q', search)
      if (params.account !== '') query.set('account', params.account)
      if (params.source !== '') query.set('source', params.source)
      if (params.quick === 'error') query.set('errors', '1')
      else if (params.quick !== '') query.set('quick', params.quick)
      query.set('page', String(params.page))
      query.set('size', String(params.pageSize))
      return await api<TrafficLogPage>('/api/traffic-logs?' + query.toString(), { signal })
    },
    placeholderData: keepPreviousData,
  })
}

// useClearTrafficLogs 清除全部流量日志，成功后重新读取当前查询
export function useClearTrafficLogs() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: () => api<{ cleared: boolean }>('/api/traffic-logs', { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: trafficLogsKey }),
  })
}
