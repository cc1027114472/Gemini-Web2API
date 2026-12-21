import type { Account, AccountState } from '@/features/accounts/types'

// pageSize 是账号列表默认每页的行数
export const pageSize = 20

// pageSizeOptions 是可选的分页大小
export const pageSizeOptions = [10, 20, 50, 100] as const

// TierFilter 是按订阅层级的筛选选项
export type TierFilter = 'all' | 'free' | 'plus' | 'pro' | 'ultra'

// tierFilters 是全部层级筛选选项
export const tierFilters: TierFilter[] = ['all', 'pro', 'ultra', 'plus', 'free']

// SortKey 是账号列表可排序的列或预设排序维度
export type SortKey =
  | 'default'
  | 'health'
  | 'quota'
  | 'account'
  | 'state'
  | 'tier'
  | 'models'
  | 'window5h'
  | 'lastUsed'

// sortKeys 是全部可排序的列或预设排序维度
export const sortKeys: SortKey[] = [
  'default',
  'health',
  'quota',
  'account',
  'state',
  'tier',
  'models',
  'window5h',
  'lastUsed',
]

// accountStates 是状态筛选的选项顺序
export const accountStates: AccountState[] = [
  'ready',
  'cooldown',
  'initializing',
  'auth_required',
  'unavailable',
  'disabled',
]

// AccountQuery 是保存在地址栏中的搜索词、状态筛选、层级筛选、排序与页码
export interface AccountQuery {
  q: string
  state: AccountState | ''
  tier: TierFilter
  sort: SortKey
  desc: boolean
  page: number
}

// parseAccountQuery 从地址栏参数读出账号列表条件，未知取值按默认处理
export function parseAccountQuery(params: URLSearchParams): AccountQuery {
  const state = params.get('state') ?? ''
  const tier = params.get('tier') ?? ''
  const sort = params.get('sort') ?? ''
  const page = Number(params.get('page'))
  return {
    q: params.get('q') ?? '',
    state: accountStates.includes(state as AccountState) ? (state as AccountState) : '',
    tier: tierFilters.includes(tier as TierFilter) ? (tier as TierFilter) : 'all',
    sort: sortKeys.includes(sort as SortKey) ? (sort as SortKey) : 'default',
    desc: params.get('dir') === 'desc',
    page: Number.isInteger(page) && page > 1 ? page : 1,
  }
}

// accountQueryParams 把账号列表条件写回地址栏参数，默认值不写入
export function accountQueryParams(query: AccountQuery): URLSearchParams {
  const params = new URLSearchParams()
  if (query.q) params.set('q', query.q)
  if (query.state) params.set('state', query.state)
  if (query.tier !== 'all') params.set('tier', query.tier)
  if (query.sort !== 'default') params.set('sort', query.sort)
  if (query.desc) params.set('dir', 'desc')
  if (query.page > 1) params.set('page', String(query.page))
  return params
}

// accountHealthScore 返回账号健康度评分，分数越高越健康
export function accountHealthScore(account: Account): number {
  if (
    !account.enabled ||
    account.state === 'disabled' ||
    account.state === 'auth_required' ||
    account.state === 'unavailable' ||
    account.abuse?.restricted
  ) {
    return 0
  }
  if (account.state === 'cooldown') return 100
  if (account.state === 'initializing') return 150
  if (account.model_cooldowns && account.model_cooldowns.length > 0) return 200
  return 300
}

// accountRemainingQuotaScore 返回账号可用配额评分（剩余比例之和，0-200）
export function accountRemainingQuotaScore(account: Account): number | undefined {
  const current = account.usage?.current
  const weekly = account.usage?.weekly
  if (!current && !weekly) return undefined
  let score = 0
  if (current) score += Math.max(0, 1 - current.used_ratio) * 100
  if (weekly) score += Math.max(0, 1 - weekly.used_ratio) * 100
  return score
}

// sortValue 返回账号在一列上的排序值，没有值时为 undefined 并排在最后
function sortValue(account: Account, key: SortKey): string | number | undefined {
  switch (key) {
    case 'default':
      return undefined
    case 'health':
      return accountHealthScore(account)
    case 'quota':
      return accountRemainingQuotaScore(account)
    case 'account':
      return account.email ?? account.account_id
    case 'state':
      return accountStates.indexOf(account.state)
    case 'tier':
      return account.tier
    case 'models':
      return account.models.length
    case 'window5h':
      return account.usage?.current?.used_ratio
    case 'lastUsed':
      return account.last_used ? Date.parse(account.last_used) : undefined
  }
}

// filterAccounts 按搜索词（邮箱/ID/备注标签）、状态与订阅层级筛选账号并按列排序
export function filterAccounts(accounts: Account[], query: AccountQuery): Account[] {
  const needle = query.q.trim().toLowerCase()
  const matched = accounts.filter((account) => {
    if (query.state && account.state !== query.state) return false
    if (query.tier !== 'all') {
      const normalized = (account.tier ?? 'free').toLowerCase()
      if (normalized !== query.tier) return false
    }
    if (needle) {
      const target = [account.email, account.account_id, account.custom_label]
        .filter(Boolean)
        .join(' ')
        .toLowerCase()
      if (!target.includes(needle)) return false
    }
    return true
  })
  if (query.sort === 'default') {
    return query.desc ? [...matched].reverse() : matched
  }
  return matched.sort((a, b) => {
    const left = sortValue(a, query.sort)
    const right = sortValue(b, query.sort)
    if (left === undefined || right === undefined) {
      return left === right ? 0 : left === undefined ? 1 : -1
    }
    const order =
      typeof left === 'number' && typeof right === 'number'
        ? left - right
        : String(left).localeCompare(String(right))
    return query.desc ? -order : order
  })
}

// tierLabel 返回订阅层级的显示名：免费层级按界面语言，付费层级为官网的 Plus、Pro、Ultra
export function tierLabel(tier: string, free: string): string {
  if (tier === 'free') return free
  return tier.charAt(0).toUpperCase() + tier.slice(1)
}
