import { useNavigate } from '@tanstack/react-router'
import { type KeyboardEvent, useId, useMemo, useRef, useState } from 'react'
import { type Find, matching, type Place } from '../pages/finds'
import { useFinds } from '../pages/use-finds'
import { Sign } from './action'
import { count } from './format'
import { usePropose } from './propose'

/** More than fit on a screen would hide that the text can be longer. */
const most = 12

interface SearchProps {
  id: string
  pages: Place[]
  /** What opens it, for people with a keyboard. */
  shortcut?: string
  /** Called once the user has chosen something. */
  onChosen?: () => void
}

/** Goes to whatever has the text in its name, and does what the buttons can do. */
export function Search({ id, pages, shortcut, onChosen }: SearchProps) {
  const [text, setText] = useState('')
  const [open, setOpen] = useState(false)
  // More comes while the list is open. What the user has chosen stays chosen.
  const [key, setKey] = useState<string>()
  const input = useRef<HTMLInputElement>(null)
  const list = useId()
  const navigate = useNavigate()
  const propose = usePropose()
  const { all, loading, failed } = useFinds(pages, open)
  const found = useMemo(() => matching(all, text), [all, text])
  const items = found.slice(0, most)
  const chosen = items.findIndex((item) => item.key === key)
  const shown = open && text.trim() !== ''
  // Enter does what the user sees, also if something better comes in that moment.
  if (key === undefined && items[0]) setKey(items[0].key)
  const result = found.length === 0 ? 'Nothing has this name.' : found.length > most ? `The first ${most} of ${count(found.length, 'result')}` : count(found.length, 'result')
  const status = loading ? 'Loading' : failed ? 'Nodekeep could not look everywhere.' : result
  const optionId = (index: number) => `${list}-${index}`

  const choose = (index: number) => {
    setKey(items[index]?.key)
    document.getElementById(optionId(index))?.scrollIntoView({ block: 'nearest' })
  }
  const act = (find: Find | undefined) => {
    if (!find) return
    setText('')
    setKey(undefined)
    input.current?.blur()
    onChosen?.()
    if ('word' in find) propose.mutate(find.change)
    else void navigate(find.link)
  }
  const press = (event: KeyboardEvent<HTMLInputElement>) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key]
    if (step && items.length > 0) {
      event.preventDefault()
      // What was chosen may be gone.
      choose((Math.max(chosen, step === 1 ? -1 : 0) + step + items.length) % items.length)
    }
    // Enter can also end a character that the keyboard is about to write.
    if (event.key === 'Enter' && !event.nativeEvent.isComposing) act(items[chosen])
    if (event.key === 'Escape') event.currentTarget.blur()
  }
  return (
    <div className="relative mx-auto w-full max-w-80 flex-1 max-md:max-w-none max-md:flex-none">
      <input
        ref={input}
        id={id}
        type="search"
        role="combobox"
        aria-label="Find or do"
        aria-expanded={shown}
        aria-controls={list}
        aria-autocomplete="list"
        aria-activedescendant={shown && items[chosen] ? optionId(chosen) : undefined}
        placeholder={['Find or do…', shortcut].filter(Boolean).join('  ')}
        autoComplete="off"
        autoCapitalize="off"
        spellCheck={false}
        value={text}
        onFocus={() => setOpen(true)}
        onBlur={() => setOpen(false)}
        onKeyDown={press}
        onChange={(event) => {
          setText(event.target.value)
          setKey(undefined)
        }}
        className="border-line bg-log placeholder:text-muted min-h-8 w-full rounded-md border px-3 max-md:min-h-11 max-md:text-base"
      />
      <div
        hidden={!shown}
        // The input would lose the focus first, and the list would be gone.
        onPointerDown={(event) => event.preventDefault()}
        className="card bg-raised absolute top-full left-1/2 z-30 mt-1.5 max-h-[70dvh] w-full -translate-x-1/2 overflow-y-auto! py-1 max-md:max-h-[45dvh] md:w-120"
      >
        <ul id={list} role="listbox" aria-label="Found">
          {items.map((item, index) => (
            <li
              key={item.key}
              id={optionId(index)}
              role="option"
              aria-selected={index === chosen}
              onPointerMove={() => setKey(item.key)}
              onClick={() => act(item)}
              className={`flex cursor-pointer items-center gap-2 px-3 py-1.5 max-md:min-h-11 ${index === chosen ? 'bg-soft' : ''}`}
            >
              {'word' in item && <Sign word={item.word} />}
              <span className="max-w-full truncate">{item.title}</span>
              <span className="text-muted min-w-0 flex-1 truncate">{item.detail}</span>
              <span className="text-muted">{item.kind}</span>
            </li>
          ))}
        </ul>
        <p role="status" className={`text-muted px-3 py-1.5 font-sans ${items.length > 0 && items.length === found.length && !loading && !failed ? 'sr-only' : ''}`}>
          {status}
        </p>
      </div>
    </div>
  )
}
