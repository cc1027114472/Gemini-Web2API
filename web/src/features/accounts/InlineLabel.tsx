import { Check, Tag, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'

import { accountsMessages } from '@/features/accounts/messages'
import { useMessages } from '@/lib/i18n'

// InlineLabel 允许在列表或卡片中行内编辑账号的自定义备注标签
export function InlineLabel({
  value,
  disabled,
  onSave,
}: {
  value?: string | undefined
  disabled?: boolean | undefined
  onSave: (next: string) => void
}) {
  const m = useMessages(accountsMessages)
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(value ?? '')
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (editing) inputRef.current?.focus()
  }, [editing])

  const start = () => {
    if (disabled) return
    setDraft(value ?? '')
    setEditing(true)
  }

  const commit = () => {
    const trimmed = draft.trim()
    setEditing(false)
    if (trimmed !== (value ?? '')) {
      onSave(trimmed)
    }
  }

  const cancel = () => {
    setDraft(value ?? '')
    setEditing(false)
  }

  if (editing) {
    return (
      <span className="inline-flex items-center gap-1">
        <input
          type="text"
          ref={inputRef}
          value={draft}
          maxLength={48}
          placeholder={m.labelPlaceholder}
          aria-label={m.label}
          className="h-6 w-[120px] rounded-sm border border-border bg-surface px-2 text-xs text-foreground outline-none focus:border-primary"
          onChange={(event) => {
            setDraft(event.target.value)
          }}
          onKeyDown={(event) => {
            if (event.key === 'Enter') {
              event.preventDefault()
              commit()
            } else if (event.key === 'Escape') {
              event.preventDefault()
              cancel()
            }
          }}
        />
        <button
          type="button"
          aria-label={m.save}
          className="inline-flex size-5 items-center justify-center rounded-sm text-primary hover:bg-hover"
          onClick={commit}
        >
          <Check size={12} aria-hidden />
        </button>
        <button
          type="button"
          aria-label={m.cancel}
          className="inline-flex size-5 items-center justify-center rounded-sm text-foreground-muted hover:bg-hover"
          onClick={cancel}
        >
          <X size={12} aria-hidden />
        </button>
      </span>
    )
  }

  return (
    <button
      type="button"
      disabled={disabled}
      title={m.labelPlaceholder}
      className={
        'inline-flex max-w-[140px] items-center gap-1 rounded-sm px-2 py-1 text-xs transition-colors hover:bg-hover disabled:opacity-50 ' +
        (value ? 'bg-primary-soft text-primary' : 'text-foreground-muted')
      }
      onClick={start}
    >
      <Tag size={11} className="shrink-0" aria-hidden />
      <span className="truncate">{value?.trim() ? value : m.labelPlaceholder}</span>
    </button>
  )
}
