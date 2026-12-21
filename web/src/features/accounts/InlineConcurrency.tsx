import { Check, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'

import { accountsMessages } from '@/features/accounts/messages'
import { useMessages } from '@/lib/i18n'

// InlineConcurrency 允许行内编辑单账号最大并发请求数（0 表示不限）
export function InlineConcurrency({
  value = 0,
  disabled,
  onSave,
}: {
  value?: number | undefined
  disabled?: boolean | undefined
  onSave: (next: number) => void
}) {
  const m = useMessages(accountsMessages)
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(value > 0 ? String(value) : '')
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (editing) inputRef.current?.focus()
  }, [editing])

  const start = () => {
    if (disabled) return
    setDraft(value > 0 ? String(value) : '')
    setEditing(true)
  }

  const commit = () => {
    const parsed = Number.parseInt(draft.trim(), 10)
    const next = Number.isFinite(parsed) && parsed > 0 ? parsed : 0
    setEditing(false)
    if (next !== value) {
      onSave(next)
    }
  }

  const cancel = () => {
    setDraft(value > 0 ? String(value) : '')
    setEditing(false)
  }

  if (editing) {
    return (
      <span className="inline-flex items-center gap-1">
        <input
          type="number"
          min={0}
          max={99}
          ref={inputRef}
          value={draft}
          placeholder="0"
          aria-label={m.maxConcurrency}
          className="h-6 w-16 rounded-sm border border-border bg-surface px-2 text-right text-xs text-foreground tabular-nums outline-none focus:border-primary"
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
      title={m.maxConcurrency}
      className="inline-flex items-center rounded-sm px-2 py-1 text-xs text-foreground-muted tabular-nums transition-colors hover:bg-hover hover:text-foreground disabled:opacity-50"
      onClick={start}
    >
      {value > 0 ? String(value) : m.maxConcurrencyUnlimited}
    </button>
  )
}
