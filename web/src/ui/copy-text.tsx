import { type ReactNode, useState } from 'react'
import { Button } from './action'
import { useNotice } from './notice-context'

interface CopyTextProps {
  text: string
  /** Names the text for people who cannot see what is around it. */
  label?: string
  /** What to do with the text. */
  title?: string
  children?: ReactNode
}

export function CopyButton({ text, label }: { text: string; label?: string }) {
  const [copied, setCopied] = useState('')
  const notice = useNotice()
  const copy = () => navigator.clipboard.writeText(text).then(() => setCopied(text), () => notice('The browser does not allow it. Select the value instead.'))
  return <Button word={copied === text ? 'Copied' : 'Copy'} label={label && `Copy ${label}`} onClick={() => void copy()} />
}

/** A text to use somewhere else, with a button that copies it. */
export function CopyText({ text, label, title, children }: CopyTextProps) {
  return (
    <>
      {title && <p className="text-muted font-sans">{title}</p>}
      <div className="border-line bg-log flex flex-wrap items-center gap-4 rounded-[10px] border px-4 py-3">
        {children}
        <code className="max-h-[60vh] min-w-0 flex-1 basis-60 overflow-auto break-all whitespace-pre-wrap">{text}</code>
        <CopyButton text={text} label={label} />
      </div>
    </>
  )
}
