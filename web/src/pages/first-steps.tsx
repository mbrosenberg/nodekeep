import type { LinkProps } from '@tanstack/react-router'
import { useState } from 'react'
import { useCall, api } from '../api'
import { Button, ButtonLink } from '../ui/action'
import { Icon } from '../ui/icons'
import { Lines, Section } from '../ui/parts'
import { useBackups } from './use-backups'
import { useFirewall } from './use-firewall'
import { usePeople } from './use-people'
import { useWorkloads } from './use-workloads'
import { useHardening } from './vulnerabilities'

const hidden = 'nodekeep.first-steps.hidden'

/** What a new node still needs. It goes away once all of it is done, or the user hides it. */
export function FirstSteps() {
  const [hide, setHide] = useState(() => localStorage.getItem(hidden) !== null)
  if (hide) return null
  return (
    <Steps
      onHide={() => {
        localStorage.setItem(hidden, 'yes')
        setHide(true)
      }}
    />
  )
}

function Steps({ onHide }: { onHide: () => void }) {
  const session = useCall(['session'], (signal) => api.getSession({}, { signal })).data
  const people = usePeople().data
  const backups = useBackups().data
  const hardening = useHardening().data
  const firewall = useFirewall().data
  const workloads = useWorkloads().data
  // Until everything is known, nothing is said, so that the page does not jump.
  if (!session || !people || !backups || !hardening || !firewall || !workloads) return null
  const me = people.people.find((person) => person.email === session.user?.email)
  const steps: { title: string; text: string; done: boolean; link: LinkProps }[] = [
    { title: 'Add a second passkey', text: 'If you lose the only one, somebody has to go to the node.', done: (me?.passkeys.length ?? 0) > 1, link: { to: '/people' } },
    { title: 'Choose where backups go', text: 'Nodekeep then makes them every night, and tests them.', done: backups.target !== undefined, link: { to: '/backups' } },
    { title: 'Turn on the firewall', text: 'Only what you need stays reachable.', done: firewall.on, link: { to: '/firewall' } },
    { title: 'Check the hardening', text: 'See how well Debian is protected, and fix what is open.', done: hardening.checkTime !== undefined, link: { to: '/security/hardening' } },
    { title: 'Add your first app', text: 'From GitHub, an image, or a Compose file.', done: workloads.apps.length > 0, link: { to: '/add-app' } },
  ]
  const open = steps.filter((step) => !step.done)
  if (open.length === 0) return null
  return (
    <Section title="First steps" note={`${steps.length - open.length} of ${steps.length} done`} actions={<Button word="Hide" label="Hide the first steps" onClick={onHide} />}>
      <Lines>
        {open.map(({ title, text, link }) => (
          <div key={title} className="flex items-center gap-4 px-4 py-2.5">
            <Icon name="arrow" />
            <p className="min-w-0 flex-1">
              {title}
              <span className="text-muted block font-sans">{text}</span>
            </p>
            <ButtonLink word="Open" label={title} {...link} />
          </div>
        ))}
      </Lines>
    </Section>
  )
}
