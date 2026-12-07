import { useEffect, useRef } from 'react'

/**
 * Modal panel on a native <dialog>: Esc closes it, focus stays inside, and on
 * close focus returns to the element that opened it without scrolling the page.
 * side="right" is a side panel on desktop; both variants fill a phone screen.
 */
export function Sheet({ open, onClose, labelledBy, side = 'right', className, children }: {
  open: boolean
  onClose: () => void
  labelledBy: string
  side?: 'right' | 'left'
  className?: string
  children: React.ReactNode
}): React.JSX.Element {
  const ref = useRef<HTMLDialogElement | null>(null)
  const opener = useRef<HTMLElement | null>(null)
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose

  useEffect(() => {
    const dialog = ref.current
    if (!dialog) return
    if (open && !dialog.open) {
      opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
      dialog.showModal()
    } else if (!open && dialog.open) {
      dialog.close()
    }
  }, [open])

  useEffect(() => {
    const dialog = ref.current
    if (!dialog) return
    function handleClose(): void {
      const target = opener.current
      opener.current = null
      if (target && target.isConnected) target.focus({ preventScroll: true })
      onCloseRef.current()
    }
    dialog.addEventListener('close', handleClose)
    return () => dialog.removeEventListener('close', handleClose)
  }, [])

  return (
    <dialog
      ref={ref}
      className={`sheet sheet-${side}${className ? ` ${className}` : ''}`}
      aria-labelledby={labelledBy}
      onClick={(event) => {
        // A click on the backdrop lands on the dialog element itself.
        if (event.target === event.currentTarget) event.currentTarget.close()
      }}
    >
      {open ? <div className="sheet-body">{children}</div> : null}
    </dialog>
  )
}
