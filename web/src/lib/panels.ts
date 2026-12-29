import { useState } from 'react'
import { useStartRun } from './actions'
import { useSearchParam } from './router'
import { useStepUpFailed } from './stepUp'

/**
 * Which panel of which container is open. The address names the container whose
 * vulnerabilities are shown. The update of an image asks for a step-up, so the
 * page also learns here that one has failed in this window.
 */
export function usePanels() {
  const [cves, setCves] = useSearchParam('cves')
  const [panel, setPanel] = useState<{ kind: 'update' | 'logs'; name: string }>()
  const restart = useStartRun()
  const [stepUpFailed, forgetStepUp] = useStepUpFailed()
  return {
    cves,
    panel,
    restart,
    /** Whether a step-up failed right before the page was opened, until the user tries again. */
    stepUpFailed,
    forgetStepUp,
    openCves: (name: string) => {
      setPanel(undefined)
      setCves(name)
    },
    openUpdate: (name: string) => {
      forgetStepUp()
      setCves(undefined)
      setPanel({ kind: 'update', name })
    },
    openLogs: (name: string) => {
      restart.reset()
      setCves(undefined)
      setPanel({ kind: 'logs', name })
    },
    close: () => {
      setPanel(undefined)
      setCves(undefined)
    },
  }
}

export type Panels = ReturnType<typeof usePanels>
