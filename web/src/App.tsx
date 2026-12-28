import logoMark from '../../assets/logo-mark.svg'

interface Component {
  name: string
  role: string
  privilege: string
  facts: string[]
}

const gateway: Component = {
  name: 'nodekeep-server',
  role: 'Web interface, OIDC sessions, API',
  privilege: 'Unprivileged',
  facts: ['Runs as non-root', 'Read-only root filesystem', 'No access to docker.sock'],
}

const agent: Component = {
  name: 'nodekeep-agent',
  role: 'Host operations, run as a systemd service',
  privilege: 'Privileged',
  facts: ['Listens on a Unix socket only', 'Fixed set of typed RPCs', 'No generic command execution'],
}

const launcherGroups = [
  {
    title: 'Applications',
    tiles: [
      { name: 'photos-app', description: 'Photo library' },
      { name: 'finance-app', description: 'Household budget' },
    ],
  },
  {
    title: 'Admin',
    tiles: [
      { name: 'Backups', description: 'Snapshots and restore tests' },
      { name: 'Security posture', description: 'Vulnerabilities and updates' },
    ],
  },
]

function ComponentCard({ name, role, privilege, facts }: Component) {
  return (
    <article className="flex-1 rounded-xl border border-line bg-surface p-6">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h3 className="font-mono text-lg font-semibold">{name}</h3>
        <span className="text-sm text-mint">{privilege}</span>
      </div>
      <p className="mt-1 text-muted">{role}</p>
      <ul className="mt-5 space-y-2 border-t border-line pt-5 text-sm">
        {facts.map((fact) => (
          <li key={fact}>{fact}</li>
        ))}
      </ul>
      <p className="mt-5 text-sm text-muted">Status: scaffolded, not connected yet</p>
    </article>
  )
}

function TrustBoundary() {
  return (
    <div className="flex items-center justify-center gap-3 lg:w-36 lg:flex-col">
      <span aria-hidden="true" className="h-px flex-1 bg-emerald lg:h-auto lg:w-px" />
      <p className="text-center text-sm text-mint">
        Trust boundary
        <span className="block font-mono text-xs text-muted">Unix socket</span>
      </p>
      <span aria-hidden="true" className="h-px flex-1 bg-emerald lg:h-auto lg:w-px" />
    </div>
  )
}

export function App() {
  return (
    <div className="mx-auto max-w-5xl px-6 py-10 sm:py-14">
      <header className="flex items-center gap-4">
        <img src={logoMark} alt="" width={56} height={56} />
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Nodekeep</h1>
          <p className="text-muted">Control plane for one self-hosted Linux server</p>
        </div>
      </header>

      <main>
        <p className="mt-10 max-w-2xl text-lg leading-relaxed">
          This is the M0 scaffold. It shows how Nodekeep is put together; sign-in and live data
          arrive with M1.
        </p>

        <section aria-labelledby="boundary-heading" className="mt-12">
          <h2 id="boundary-heading" className="text-xl font-semibold">
            Two processes, one boundary
          </h2>
          <div className="mt-5 flex flex-col gap-4 lg:flex-row lg:gap-0">
            <ComponentCard {...gateway} />
            <TrustBoundary />
            <ComponentCard {...agent} />
          </div>
        </section>

        <section aria-labelledby="launcher-heading" className="mt-14">
          <h2 id="launcher-heading" className="text-xl font-semibold">
            Launcher preview
          </h2>
          <p className="mt-1 text-muted">Example tiles. The M1 launcher shows only what your role permits.</p>
          <div className="mt-5 grid gap-8 md:grid-cols-2">
            {launcherGroups.map((group) => (
              <div key={group.title}>
                <h3 className="text-sm font-medium text-muted">{group.title}</h3>
                <ul className="mt-3 grid gap-3 sm:grid-cols-2">
                  {group.tiles.map((tile) => (
                    <li key={tile.name} className="rounded-lg border border-dashed border-line p-4">
                      <p className="font-medium">{tile.name}</p>
                      <p className="mt-1 text-sm text-muted">{tile.description}</p>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        </section>
      </main>

      <footer className="mt-16 border-t border-line pt-6 text-sm text-muted">
        Open source under Apache-2.0.{' '}
        <a
          className="text-mint underline underline-offset-4 hover:text-ink"
          href="https://github.com/mbrosenberg/nodekeep"
        >
          View the source on GitHub
        </a>
      </footer>
    </div>
  )
}
