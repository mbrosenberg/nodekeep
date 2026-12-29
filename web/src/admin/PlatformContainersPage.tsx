import type { StackRole } from '../api/client'
import { Button, ButtonLink, Card, Empty, ErrorLine, LinkButton, Notice, Pill } from '../components/ui'
import { useAccount } from '../lib/account'
import { platformStack } from '../lib/containers'
import { webAddress } from '../lib/format'
import { stackStatus } from '../lib/git'
import { roleName, useContainerViews } from '../lib/inventory'
import { useLive } from '../lib/live'
import { useSelfUpgrade } from '../lib/maintenance'
import { usePanels } from '../lib/panels'
import { useSearchParam } from '../lib/router'
import { useScans } from '../lib/scans'
import { useStacks } from '../lib/useStacks'
import { ContainerList, ContainerPanels, ContainerRow } from './containers'
import { Page } from './Page'
import { StackDrawer } from './StackDrawer'

/** The order in which a request passes the platform, more or less. */
const roleOrder: StackRole[] = ['ingress', 'dns', 'identity', 'secret-store', 'control-plane', 'app']

/**
 * The containers that every application relies on, apart from the applications
 * themselves: the reverse proxy, the name server, the identity provider, the
 * secret store, and Nodekeep.
 */
export function PlatformContainersPage() {
  const links = useAccount().launcher?.adminLinks ?? {}
  const { git, containers: list, containersError: error } = useLive()
  const configured = git !== undefined && git.sync_state !== 'not_configured'
  const stacks = useStacks()
  const { containers, views: unsorted } = useContainerViews('platform')
  const upgrade = useSelfUpgrade()
  const scans = useScans()
  const panels = usePanels()
  const [requested, setSelected] = useSearchParam('stack')

  const views = unsorted.sort((a, b) => roleOrder.indexOf(a.container.role) - roleOrder.indexOf(b.container.role) || a.container.name.localeCompare(b.container.name))
  // The services that the installer sets up have names that say more than those of their containers.
  const services = platformStack(containers).filter((service) => service.container)
  const defined = configured ? (stacks.data?.stacks ?? []).filter((stack) => stack.scope === 'platform') : []
  // Anybody can write a link. Only a name from the repository opens something.
  const selected = defined.find((stack) => stack.name === requested)
  // A stack that was never applied, or whose containers are gone, has no row among the containers.
  const absent = list?.docker_available ? defined.filter((stack) => !views.some(({ container }) => container.stack === stack.name)) : []
  // The addresses come from the configuration. Only those of the web become links.
  const linkOf = (key: string | undefined) => (key !== undefined && Object.hasOwn(links, key) ? webAddress(links[key]) : undefined)
  return (
    <Page title="Platform containers">
      {panels.stepUpFailed && <Notice tone="fail">Your identity was not confirmed, so nothing was changed.</Notice>}
      {error && <Notice tone="fail">{error}</Notice>}
      {list && !list.docker_available && <Notice tone="warn">The host agent cannot reach Docker, so the state of the containers is unknown.</Notice>}
      {configured && stacks.data && requested !== undefined && !selected && <ErrorLine>The platform has no stack with the name “{requested}”.</ErrorLine>}
      {!list && !error && <Empty>Loading containers…</Empty>}
      {list?.docker_available && views.length === 0 && <Empty>No container of the platform runs on this host.</Empty>}
      {views.length > 0 && (
        <div className="min-w-0 rounded-xl border border-line bg-surface">
          <ContainerList label="Platform containers">
            {views.map((view) => {
              const { container } = view
              const service = services.find((candidate) => candidate.container?.id === container.id)
              const link = linkOf(service?.id) ?? linkOf(container.stack)
              const stack = defined.find((candidate) => candidate.name === container.stack)
              const pending = stack?.drift === 'drifted' || stack?.drift === 'missing' || stack?.drift === 'failed'
              return (
                <ContainerRow
                  key={container.id}
                  view={view}
                  scans={scans}
                  panels={panels}
                  title={service?.name}
                  detail={`${roleName(container.role)} · ${container.image}`}
                  extra={
                    <>
                      {stack && pending && (
                        <Button kind="primary" aria-label={`Review and apply ${stack.name}`} onClick={() => setSelected(stack.name)}>
                          Review & apply
                        </Button>
                      )}
                      {container.role === 'control-plane' && upgrade.data?.update_available && (
                        <LinkButton kind="mint" href="/admin/settings">
                          Upgrade to {upgrade.data.latest_version}
                        </LinkButton>
                      )}
                      {link && (
                        <ButtonLink href={link} target="_blank" rel="noopener noreferrer" icon="external" aria-label={`Admin UI of ${service?.name ?? container.name} (opens in a new tab)`}>
                          Admin UI
                        </ButtonLink>
                      )}
                    </>
                  }
                />
              )
            })}
          </ContainerList>
        </div>
      )}
      {absent.length > 0 && (
        <div className="mt-4">
          <Card title="Stacks without containers" note="In the configuration repository, but not on this host">
            <ul aria-label="Stacks without containers">
              {absent.map((stack) => {
                const status = stackStatus(stack)
                const pending = stack.drift === 'drifted' || stack.drift === 'missing'
                return (
                  <li key={stack.name} aria-label={stack.name} className="flex flex-wrap items-center gap-x-3 gap-y-2.5 border-b border-line/70 px-4 py-3.5 last:border-b-0 lg:px-5">
                    <div className="min-w-0 flex-1 basis-56">
                      <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
                        <b className="truncate font-mono text-[13px] font-semibold">{stack.name}</b>
                        <Pill tone={status.tone}>{status.label}</Pill>
                      </div>
                      <span className="block truncate font-mono text-[12px] text-faint" title={stack.path}>
                        {stack.path}
                      </span>
                      {stack.message && <p className="mt-1 text-[12.5px] text-rose [overflow-wrap:anywhere]">{stack.message}</p>}
                    </div>
                    <Button kind={pending ? 'primary' : 'secondary'} aria-label={`${pending ? 'Review and apply' : 'Review'} ${stack.name}`} onClick={() => setSelected(stack.name)}>
                      {pending ? 'Review & apply' : 'Review'}
                    </Button>
                  </li>
                )
              })}
            </ul>
          </Card>
        </div>
      )}
      {selected && <StackDrawer name={selected.name} title={selected.name} onClose={() => setSelected(undefined)} />}
      <ContainerPanels panels={panels} views={views} scans={scans} />
    </Page>
  )
}
