import { type ReactNode, useState } from 'react'
import { IconButton } from './icon-button'
import { Mark } from './mark'
import { NoticeContext } from './notice-context'

export function NoticeProvider({ children }: { children: ReactNode }) {
  const [text, setText] = useState('')
  return (
    <NoticeContext value={setText}>
      {children}
      {/* The buttons of the panel are at the bottom, so it is at the top where the panel lies over the page. */}
      <div role="alert" className="fixed inset-x-4 top-4 z-50 mx-auto max-w-xl min-[1360px]:top-auto min-[1360px]:bottom-6">
        {text && (
          <div className="raised type-sentence flex items-center gap-3 py-2 pr-2 pl-4">
            <Mark kind="wrong" />
            <span className="flex-1">{text}</span>
            <IconButton icon="close" title="Close" onClick={() => setText('')} />
          </div>
        )}
      </div>
    </NoticeContext>
  )
}
