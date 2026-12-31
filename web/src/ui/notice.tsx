import { type ReactNode, useState } from 'react'
import { Icon } from './icons'
import { Mark } from './mark'
import { NoticeContext } from './notice-context'

export function NoticeProvider({ children }: { children: ReactNode }) {
  const [text, setText] = useState('')
  return (
    <NoticeContext value={setText}>
      {children}
      <div role="alert" className="fixed inset-x-4 bottom-24 z-50 mx-auto max-w-xl md:bottom-6">
        {text && (
          <div className="raised type-sentence flex items-center gap-3 py-2 pr-2 pl-4">
            <Mark kind="wrong" />
            <span className="flex-1">{text}</span>
            <button type="button" aria-label="Close" onClick={() => setText('')} className="text-bone-2 hover:bg-ground-3 flex size-8 items-center justify-center rounded-md max-md:size-10">
              <Icon name="close" />
            </button>
          </div>
        )}
      </div>
    </NoticeContext>
  )
}
