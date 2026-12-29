import type { components } from './types'

type Schemas = components['schemas']

export type AppStatus = Schemas['AppStatus']
export type AppStatusEvent = Schemas['AppStatusEvent']
export type AuditEvent = Schemas['AuditEvent']
export type AuditEventList = Schemas['AuditEventList']
export type Baseline = Schemas['Baseline']
export type BaselineControl = Schemas['BaselineControl']
export type BackupsStatus = Schemas['BackupsStatus']
export type BackupSnapshot = Schemas['BackupSnapshot']
export type CertificateStatus = Schemas['CertificateStatus']
export type Container = Schemas['Container']
export type ContainerHardening = Schemas['ContainerHardening']
export type ContainerList = Schemas['ContainerList']
export type CurrentUser = Schemas['CurrentUser']
export type DemoRole = Schemas['DemoRoleRequest']['role']
export type FieldDiff = Schemas['FieldDiff']
export type Firewall = Schemas['Firewall']
export type FirewallChange = Schemas['FirewallChange']
export type FirewallRule = Schemas['FirewallRule']
export type GitStatus = Schemas['GitStatus']
export type HardeningFact = Schemas['HardeningFact']
export type HostStatus = Schemas['HostStatus']
export type ImageChange = Schemas['ImageChange']
export type ImageUpdate = Schemas['ImageUpdate']
export type ImageUpdateRequest = Schemas['ImageUpdateRequest']
export type Launcher = Schemas['Launcher']
export type LauncherTile = Schemas['LauncherTile']
export type PackageUpdate = Schemas['PackageUpdate']
export type Run = Schemas['Run']
export type RunLogLine = Schemas['RunLogLine']
export type ScanRequest = Schemas['ScanRequest']
export type ScannedImage = Schemas['ScannedImage']
export type Secret = Schemas['Secret']
export type SecretRender = Schemas['SecretRender']
export type SecretScope = Schemas['SecretScope']
export type SecretsStatus = Schemas['SecretsStatus']
export type SecurityPosture = Schemas['SecurityPosture']
export type SecurityScan = Schemas['SecurityScan']
export type SelfUpgrade = Schemas['SelfUpgrade']
export type ServiceDiff = Schemas['ServiceDiff']
export type Severity = Schemas['Severity']
export type Stack = Schemas['Stack']
export type StackRole = Schemas['StackRole']
export type StackScope = Schemas['StackScope']
export type ToolStatus = Schemas['ToolStatus']
export type UpdatesStatus = Schemas['UpdatesStatus']
export type Vulnerability = Schemas['Vulnerability']
export type Waiver = Schemas['Waiver']

/** Responses of the GET endpoints, by path without parameters. */
interface Resources {
  '/api/v1/me': CurrentUser
  '/api/v1/launcher': Launcher
  '/api/v1/admin/host': HostStatus
  '/api/v1/admin/containers': ContainerList
  '/api/v1/admin/git': GitStatus
  '/api/v1/admin/stacks': Schemas['StackList']
  '/api/v1/admin/runs': Schemas['RunList']
  '/api/v1/admin/audit': AuditEventList
  '/api/v1/admin/secrets': Schemas['SecretList']
  '/api/v1/admin/secrets/status': SecretsStatus
  '/api/v1/admin/posture': SecurityPosture
  '/api/v1/admin/backups': BackupsStatus
  '/api/v1/admin/updates': UpdatesStatus
  '/api/v1/admin/baseline': Baseline
  '/api/v1/admin/hardening': Schemas['HardeningList']
  '/api/v1/admin/image-updates': Schemas['ImageUpdateList']
  '/api/v1/admin/firewall': Firewall
  '/api/v1/admin/self-upgrade': SelfUpgrade
}

type WithQuery<Path extends string> = Path | `${Path}?${string}`

type ContainerLogsPath = WithQuery<`/api/v1/admin/containers/${string}/logs`>
type StackDiffPath = `/api/v1/admin/stacks/${string}/diff`
type ImageUpdatePath = `/api/v1/admin/stacks/${string}/image-update?${string}`
type RunLogsPath = WithQuery<`/api/v1/admin/runs/${string}/logs`>
type RunPath = `/api/v1/admin/runs/${string}`

export type ResourcePath = WithQuery<keyof Resources> | ContainerLogsPath | StackDiffPath | ImageUpdatePath | RunLogsPath | RunPath

export type Resource<Path extends string> = Path extends WithQuery<infer Base extends keyof Resources>
  ? Resources[Base]
  : Path extends ContainerLogsPath
    ? Schemas['ContainerLogs']
    : Path extends StackDiffPath
      ? Schemas['StackDiff']
      : Path extends ImageUpdatePath
        ? ImageChange
        : Path extends RunLogsPath
          ? Schemas['RunLogs']
          : Path extends RunPath
            ? Run
            : never

export class ApiError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

/** The user has to confirm their identity before the request can be repeated. */
export class StepUpRequiredError extends ApiError {
  readonly url: string
  readonly windowSeconds: number

  constructor(message: string, url: string, windowSeconds: number) {
    super(403, message)
    this.name = 'StepUpRequiredError'
    this.url = url
    this.windowSeconds = windowSeconds
  }
}

/** Text to show when a request failed. */
export function errorMessage(cause: unknown): string {
  return cause instanceof ApiError ? cause.message : 'The response could not be read.'
}

/** Dispatched on `window` when a request finds that the session has ended. */
export const SESSION_ENDED = 'nodekeep:session-ended'

async function request(path: string, init?: RequestInit): Promise<Response> {
  let response: Response
  try {
    response = await fetch(path, { ...init, credentials: 'same-origin' })
  } catch (cause) {
    if (init?.signal?.aborted) throw cause
    throw new ApiError(0, 'Nodekeep cannot be reached.')
  }
  if (response.ok) return response
  if (response.status === 401) window.dispatchEvent(new Event(SESSION_ENDED))

  const problem = (await response.json().catch(() => null)) as Partial<Schemas['ProblemDetails'] & Schemas['StepUpRequired']> | null
  const message = problem?.detail ?? problem?.title ?? `Request failed (${response.status}).`
  if (response.status === 403 && problem?.code === 'step_up_required' && problem.step_up_url) {
    throw new StepUpRequiredError(message, problem.step_up_url, problem.window_seconds ?? 0)
  }
  throw new ApiError(response.status, message)
}

/**
 * Loads a resource. Set background for requests that no action of the user has
 * caused, so that a forgotten page does not keep its session alive.
 */
export async function get<Path extends ResourcePath>(path: Path, signal?: AbortSignal, background = false): Promise<Resource<Path>> {
  const response = await request(path, { signal, headers: background ? { 'Nodekeep-Background': '1' } : undefined })
  return (await response.json()) as Resource<Path>
}

export async function logout(): Promise<void> {
  await request('/api/v1/auth/logout', { method: 'POST' })
}

async function send<T>(method: 'POST' | 'PUT', path: string, body?: unknown): Promise<T> {
  const response = await request(path, {
    method,
    ...(body !== undefined && { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }),
  })
  return (await response.json()) as T
}

function post<T>(path: string, body?: unknown): Promise<T> {
  return send('POST', path, body)
}

export function setDemoRole(role: DemoRole): Promise<CurrentUser> {
  return post('/api/v1/demo/role', { role } satisfies Schemas['DemoRoleRequest'])
}

/** Updates the configuration repository. Resolves when that is done, or takes long and goes on in the background. */
export function syncGit(): Promise<Schemas['GitSyncResult']> {
  return post('/api/v1/admin/git/sync')
}

/** Starts to apply a stack. Fails if commitSha is not the current commit. */
export function applyStack(name: string, commitSha: string): Promise<Run> {
  return post(`/api/v1/admin/stacks/${name}/apply`, { commit_sha: commitSha } satisfies Schemas['ApplyStackRequest'])
}

/** Starts to restart a container. */
export function restartContainer(id: string): Promise<Run> {
  return post(`/api/v1/admin/containers/${id}/restart`)
}

/** Starts to scan the images of all containers for known vulnerabilities. */
export function startScan(): Promise<Run> {
  return post('/api/v1/admin/posture/scan')
}

/** Starts to scan the images of the containers that fit every field of the filter. */
export function startScanOf(filter: ScanRequest): Promise<Run> {
  return post('/api/v1/admin/posture/scan', filter)
}

/** Where to load the review of another tag for the image of a service, which changes nothing. */
export function imageUpdatePath(stack: string, service: string, tag: string): ImageUpdatePath {
  return `/api/v1/admin/stacks/${stack}/image-update?${new URLSearchParams({ service, tag }).toString()}`
}

/** Starts to commit a reviewed change of an image tag, and to apply the stack. Requires a step-up. */
export function applyImageUpdate(review: ImageChange, tag: string): Promise<Run> {
  const body: ImageUpdateRequest = { service: review.service, tag, commit_sha: review.commit_sha }
  return post(`/api/v1/admin/stacks/${review.stack}/image-update`, body)
}

/** Starts to apply firewall.yaml. Fails if commitSha is not the current commit. Requires a step-up. */
export function applyFirewall(commitSha: string): Promise<Run> {
  return post('/api/v1/admin/firewall/apply', { commit_sha: commitSha } satisfies Schemas['ApplyFirewallRequest'])
}

/** Starts to upgrade Nodekeep to a release such as "v1.2.3". Requires a step-up. */
export function applySelfUpgrade(version: string): Promise<Run> {
  return post('/api/v1/admin/self-upgrade/apply', { version } satisfies Schemas['SelfUpgradeRequest'])
}

/** Starts a backup. */
export function startBackup(): Promise<Run> {
  return post('/api/v1/admin/backups/run')
}

/** Starts to restore the latest snapshot to a temporary directory, and to verify it. */
export function startRestoreTest(): Promise<Run> {
  return post('/api/v1/admin/backups/restore-test')
}

/** Starts to install the pending updates of the host. Requires a step-up. */
export function applyUpdates(): Promise<Run> {
  return post('/api/v1/admin/updates/apply')
}

/** Starts to compare the host with its baseline, which changes nothing. */
export function checkBaseline(): Promise<Run> {
  return post('/api/v1/admin/baseline/check')
}

/** Starts to run the playbook of the host baseline. Requires a step-up. */
export function applyBaseline(): Promise<Run> {
  return post('/api/v1/admin/baseline/apply')
}

/** What names a secret. */
export type SecretPath = Pick<Secret, 'scope' | 'target' | 'topic'>

function secretAddress({ scope, target, topic }: SecretPath): string {
  return `/api/v1/admin/secrets/${[scope, target, topic].map(encodeURIComponent).join('/')}`
}

/**
 * Stores a new version of a secret, which consists of exactly these values.
 * Fails if expectedVersion is not the current one; 0 means a new secret.
 * Requires a step-up.
 */
export function putSecret(path: SecretPath, values: Record<string, string>, expectedVersion: number): Promise<Secret> {
  return send('PUT', secretAddress(path), { values, expected_version: expectedVersion } satisfies Schemas['PutSecretRequest'])
}

/** Deletes a secret with all its versions. Requires a step-up. */
export async function deleteSecret(path: SecretPath): Promise<void> {
  await request(secretAddress(path), { method: 'DELETE' })
}

/**
 * Prepares a step-up, and returns the address at the identity provider where the
 * user confirms their identity. The provider sends the browser to returnTo, a
 * path within Nodekeep, afterwards. The request cannot be a link: another site
 * could then start a step-up that the user did not ask for.
 */
export async function startStepUp(cause: StepUpRequiredError, returnTo: string): Promise<string> {
  const { redirect_url: address } = await post<Schemas['StepUpStart']>(`${cause.url}?return_to=${encodeURIComponent(returnTo)}`)
  // Never open anything but a page, whatever the response contains.
  if (!/^https?:\/\//i.test(address)) throw new ApiError(0, 'The response could not be read.')
  return address
}

/** Activates a step-up in demo mode, which has no identity provider. */
export function demoStepUp(): Promise<CurrentUser> {
  return post('/api/v1/demo/step-up')
}

export function isAdmin(user: CurrentUser): boolean {
  return user.roles.includes('admin')
}
