import { type ReactNode, useState } from 'react'
import { Icon } from './icons'
import { NoticeContext } from './notice-context'

export function NoticeProvider({ children }: { children: ReactNode }) {
  const [text, setText] = useState('')
  return (
    <NoticeContext value={setText}>
      {children}
      <div role="alert" className="fixed inset-x-4 bottom-24 z-50 mx-auto max-w-xl md:bottom-6">
        {text && (
          <div className="border-critical bg-critical-bg flex items-center gap-3 rounded-[10px] border px-4 py-2.5 font-sans text-sm">
            <span className="flex-1">{text}</span>
            <button type="button" aria-label="Close" onClick={() => setText('')} className="flex size-8 items-center justify-center">
              <Icon name="close" />
            </button>
          </div>
        )}
      </div>
    </NoticeContext>
  )
}
