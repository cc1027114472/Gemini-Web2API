import type { RequestProtocol, ResponseSource } from '@/features/requests/types'

// ProtocolFamily 是流量日志中展示的协议家族
export type ProtocolFamily = 'openai' | 'claude' | 'gemini'

// isSuccessStatus 判断状态码是否按成功展示，2xx 与 3xx 都属于成功
export function isSuccessStatus(status: number) {
  return status >= 200 && status < 400
}

// statusToneClass 返回状态徽标的颜色类
export function statusToneClass(status: number) {
  return isSuccessStatus(status) ? 'bg-success text-white' : 'bg-error text-white'
}

// protocolFamily 把内部协议入口归为参考实现中的 OpenAI、Claude 与 Gemini 三族
export function protocolFamily(protocol: RequestProtocol): ProtocolFamily {
  if (protocol === 'messages') return 'claude'
  if (protocol === 'gemini' || protocol === 'live') return 'gemini'
  return 'openai'
}

// protocolLabel 返回协议家族在表格与详情徽标中的名称
export function protocolLabel(family: ProtocolFamily) {
  if (family === 'claude') return 'Claude'
  if (family === 'gemini') return 'Gemini'
  return 'OpenAI'
}

// protocolToneClass 返回协议徽标的颜色类
export function protocolToneClass(family: ProtocolFamily) {
  if (family === 'claude') return 'bg-warning-soft text-warning-text'
  if (family === 'gemini') return 'bg-info-soft text-primary'
  return 'bg-success-soft text-success-text'
}

// sourceToneClass 返回响应来源徽标的颜色类
export function sourceToneClass(source: ResponseSource) {
  return source === 'remote' ? 'bg-info-soft text-primary' : 'bg-warning-soft text-warning-text'
}

// maskAccount 按参考实现保留邮箱前三字符并隐藏中间部分，不是邮箱时保持原样
export function maskAccount(label: string) {
  return label.replace(/(.{3}).*(@.*)/, '$1***$2')
}

// modelLabel 在映射模型与使用模型不同时展示转换关系
export function modelLabel(model: string, providerModel: string) {
  if (providerModel && model !== providerModel) return (model || '-') + ' => ' + providerModel
  return model || '-'
}
