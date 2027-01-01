import { useNavigate } from '@tanstack/react-router'
import { type KeyboardEvent, useEffect, useId, useMemo, useRef, useState } from 'react'
import { type Find, grouped, matching, type Place } from '../pages/finds'
import { useFinds } from '../pages/use-finds'
import { count } from './format'
import { Icon, type IconName } from './icons'
import { usePropose } from './propose'
import type { Entry } from '../areas/area'
import { entries } from './sections'

const placesOf = ({ title, icon, link, tabs = [] }: Entry): Place[] => [
  { title, icon, kind: 'Menu', link },
  // The first part has the address of the entry.
  ...tabs.slice(1).map((tab) => ({ ...tab, icon, kind: title })),
]

/** The pages that somebody can look for, with those that are only a part of another one. */
const pages: Place[] = [
  ...Object.values(entries).flatMap(placesOf),
  { title: 'Domain and certificate', icon: 'globe', kind: 'Network', link: { to: '/network/domain' } },
  { title: 'Accepted CVEs', icon: 'shield', kind: 'Security', link: { to: '/security/cves', search: { only: 'accepted' } } },
  { title: 'Secret reads', icon: 'list', kind: 'History', link: { to: '/history', search: { show: 'secrets' } } },
  { title: 'Messages', icon: 'sliders', kind: 'Settings', link: { to: '/settings/messages' } },
  { title: 'Email', icon: 'sliders', kind: 'Settings', link: { to: '/settings/email' } },
  { title: 'GitHub', icon: 'sliders', kind: 'Settings', link: { to: '/settings/github' } },
  { title: 'Sign of life', icon: 'sliders', kind: 'Settings', link: { to: '/settings/sign-of-life' } },
  { title: 'Your apps', icon: 'out', kind: 'Menu', link: { to: '/start' } },
]

const icons: Partial<Record<string, IconName>> = {
  App: 'apps',
  'Platform service': 'layers',
  'System service': 'units',
  Container: 'box',
  Address: 'globe',
  Secret: 'key',
  Person: 'person',
  Job: 'steps',
  Playbook: 'steps',
  Volume: 'drum',
  Image: 'box',
  Package: 'shield',
  CVE: 'shield',
}

const iconOf = (find: Find): IconName => ('word' in find ? 'play' : find.log ? 'list' : (find.icon ?? icons[find.kind] ?? 'page'))

/** Goes to whatever has the text in its name, and does what the buttons can do. It is the only thing that covers a page. */
export function Search({ open, onClose }: { open: boolean; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    if (open) dialog.current?.showModal()
    else dialog.current?.close()
  }, [open])
  return (
    <dialog
      ref={dialog}
      aria-label="Search"
      // The browser closes it at once, but says so a moment later. Somebody can have opened it again by then.
      onCancel={onClose}
      onClose={(event) => event.currentTarget.open || onClose()}
      // The dialog itself is only hit beside what is in it.
      onClick={(event) => event.target === event.currentTarget && onClose()}
      className="raised text-bone-1 backdrop:bg-ground-0/60 mx-auto mt-24 mb-0 max-h-[calc(100dvh-7rem)] w-[min(35rem,calc(100vw-2rem))] overflow-hidden p-0 max-md:mt-4 open:flex"
    >
      {open && <Palette onClose={onClose} />}
    </dialog>
  )
}

function Palette({ onClose }: { onClose: () => void }) {
  const [text, setText] = useState('')
  // More comes while the list is open. What the user has chosen stays chosen.
  const [key, setKey] = useState<string>()
  const list = useId()
  const navigate = useNavigate()
  const propose = usePropose()
  const { all, loading, failed } = useFinds(pages, true)
  const found = useMemo(() => matching(all, text), [all, text])
  const groups = useMemo(() => grouped(found), [found])
  const items = groups.flatMap(({ finds }) => finds)
  const chosen = items.findIndex((item) => item.key === key)
  const searches = text.trim() !== ''
  // Enter does what the user sees, also if something better comes in that moment.
  if (key === undefined && items[0]) setKey(items[0].key)
  const result = items.length === 0 ? 'Nothing has this name.' : found.length > items.length ? `The first ${items.length} of ${count(found.length, 'result')}` : count(found.length, 'result')
  const status = loading ? 'Loading' : failed ? 'Nodekeep could not look everywhere.' : result
  const idOf = (key: string) => `${list}-${items.findIndex((item) => item.key === key)}`

  const act = (find: Find | undefined) => {
    if (!find) return
    onClose()
    if ('word' in find) propose.mutate(find.change)
    else void navigate(find.link)
  }
  const press = (event: KeyboardEvent<HTMLInputElement>) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key]
    if (step && items.length > 0) {
      event.preventDefault()
      // What was chosen may be gone.
      const next = items[(Math.max(chosen, step === 1 ? -1 : 0) + step + items.length) % items.length]
      if (!next) return
      setKey(next.key)
      document.getElementById(idOf(next.key))?.scrollIntoView({ block: 'nearest' })
    }
    // Enter can also end a character that the keyboard is about to write.
    if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
      // The button that has opened the search gets the keyboard back at once, and the key would press it too.
      event.preventDefault()
      act(items[chosen])
    }
  }
  return (
    <div className="flex min-h-0 w-full flex-col">
      <div className={`flex h-12 flex-none items-center gap-3 px-4 ${searches ? 'border-rule-1 border-b' : ''}`}>
        <Icon name="search" className="text-bone-3" />
        <input
          type="text"
          role="combobox"
          autoFocus
          aria-label="Find or do"
          aria-expanded={searches}
          aria-controls={list}
          aria-autocomplete="list"
          aria-activedescendant={searches && items[chosen] ? idOf(items[chosen].key) : undefined}
          placeholder="Find or do…"
          autoComplete="off"
          autoCapitalize="off"
          spellCheck={false}
          value={text}
          onKeyDown={press}
          onChange={(event) => {
            setText(event.target.value)
            setKey(undefined)
          }}
          className="placeholder:text-bone-3 h-full min-w-0 flex-1 bg-transparent text-[14px] outline-none max-md:text-[16px]"
        />
      </div>
      <div hidden={!searches} className="min-h-0 overflow-y-auto overscroll-contain p-1.5">
        <div id={list} role="listbox" aria-label="Found">
          {groups.map(({ group, finds }) => (
            <ul key={group} role="group" aria-label={group}>
              <li role="presentation" aria-hidden="true" className="type-small text-bone-3 px-2.5 pt-2 pb-1">
                {group}
              </li>
              {finds.map((item) => (
                <li
                  key={item.key}
                  id={idOf(item.key)}
                  role="option"
                  aria-selected={item.key === key}
                  onPointerMove={() => setKey(item.key)}
                  onClick={() => act(item)}
                  className={`flex min-h-9 cursor-pointer items-center gap-3 rounded-md px-2.5 max-md:min-h-11 ${item.key === key ? 'bg-ground-3' : ''}`}
                >
                  <Icon name={iconOf(item)} className="text-bone-3" />
                  <span className="max-w-full truncate font-medium">{item.title}</span>
                  <span className="text-bone-3 min-w-0 flex-1 truncate">{item.detail}</span>
                  <span className="type-small text-bone-3 whitespace-nowrap">{item.kind}</span>
                </li>
              ))}
            </ul>
          ))}
        </div>
        <p role="status" className={`text-bone-3 px-2.5 py-2 ${items.length > 0 && items.length === found.length && !loading && !failed ? 'sr-only' : ''}`}>
          {status}
        </p>
      </div>
    </div>
  )
}
