import { useRouter, useRouterState } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { RunPanel } from '../pages/run-panel'
import { sawFailure, useActivity, useRunning } from '../runs'
import { ActivityPanel } from './activity'
import { PanelFoot } from './panel-frame'
import { allRuns, isPanelOpen, setFormHost, useOpenForm, usePanel, useShownRun } from './panel-state'
import { Sheet } from './sheet'
import { TrialQuestion } from './trial'
import { useWide } from './use-wide'

/** Stands for the form where others have the ID of a run. */
const theForm = 'form'

function AllRuns() {
  // Whoever sees the list has seen which ones have failed.
  useEffect(() => sawFailure(), [])
  return <ActivityPanel />
}

/** Closes what is open with the key for that, unless something in front of it needs the key. */
function useEscape(close: (() => void) | undefined) {
  useEffect(() => {
    if (!close) return
    const press = (event: KeyboardEvent) => {
      const { target } = event
      const clears = target instanceof HTMLInputElement && target.type === 'search' && target.value !== ''
      if (event.key === 'Escape' && !event.defaultPrevented && !clears && !document.querySelector('dialog:modal')) close()
    }
    window.addEventListener('keydown', press)
    return () => window.removeEventListener('keydown', press)
  }, [close])
}

/**
 * The part of the page at the right: a run, a form, or all runs. The page next to it can still be
 * used. trial is a run that goes back by itself. Its question stays below whatever the panel shows, and
 * comes again on each page until somebody has decided.
 */
export function Panel({ trial }: { trial?: string }) {
  const run = useShownRun()
  const form = useOpenForm()
  const wide = useWide()
  const { show, close } = usePanel()
  const pathname = useRouterState({ select: ({ location }) => location.pathname })
  const leave = run !== undefined ? close : form?.leave
  const isOpen = leave !== undefined
  const now = run ?? (form && theForm)
  // What was there stays until it has moved away.
  const [last, setLast] = useState(now)
  if (now !== undefined && now !== last) setLast(now)
  const [isThere, setThere] = useState(isOpen)
  if (isOpen && !isThere) setThere(true)
  const router = useRouter()
  useEffect(() => {
    if (trial) show(trial)
  }, [trial, show])
  useEffect(() => {
    // Somebody who closes it has it again on the next page. A form there stays open above it.
    if (trial && !isPanelOpen(router)) show(trial)
  }, [trial, pathname, router, show])
  useEscape(wide ? leave : undefined)
  const shown = now ?? last
  const { lost } = useActivity()
  const asking = useRunning((run) => run.trial !== undefined && run.id !== shown)
  const content = (
    <>
      {shown === allRuns ? <AllRuns /> : shown !== undefined && shown !== theForm && <RunPanel key={shown} id={shown} />}
      {/* A form keeps what is in it while the panel shows the run that saves it. */}
      {form && <div ref={setFormHost} className={run === undefined ? 'contents' : 'hidden'} />}
      {asking && (
        <PanelFoot>
          <TrialQuestion named run={asking} lost={lost} />
        </PanelFoot>
      )}
    </>
  )
  if (!wide) {
    return (
      leave && (
        <Sheet bare id="panel" label="Activity" onClose={leave}>
          {content}
        </Sheet>
      )
    )
  }
  if (!isThere) return null
  return (
    <aside
      aria-label="Activity"
      inert={!isOpen}
      onAnimationEnd={({ target, currentTarget }) => target === currentTarget && !isOpen && setThere(false)}
      className={`bg-ground-2 border-rule-2 sticky top-0 right-0 z-30 flex h-dvh w-[440px] flex-none flex-col border-l max-[1360px]:fixed ${isOpen ? 'animate-panel' : 'animate-panel-away'}`}
    >
      {content}
    </aside>
  )
}
