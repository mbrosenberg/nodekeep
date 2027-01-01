import type { Change } from './api'

interface Facts {
  /** What a run does, before its end. */
  doing?: string
  /**
   * It takes only a moment. A button says itself how it goes on, and leaves a receipt. All other
   * changes show their steps in the panel at once.
   */
  quick?: true
  /** Nobody can reach Nodekeep for a while. */
  restarts?: true
  /** It leaves the containers of an app alone, although it is about the app. */
  aside?: true
}

const quick = { quick: true } as const

/** What the interface knows about the changes of the contract. */
const facts: Partial<Record<NonNullable<Change['case']>, Facts>> = {
  restart: { doing: 'Restarting', quick: true },
  stop: { doing: 'Stopping', quick: true },
  start: { doing: 'Starting', quick: true },
  controlService: quick,
  repairWorkload: { doing: 'Repairing' },

  addApp: { doing: 'Adding' },
  removeApp: quick,
  setAppSource: quick,
  setAppVersion: { doing: 'Updating' },
  updateWorkloads: { doing: 'Updating' },
  applyPatches: { doing: 'Updating' },
  upgradeDatabase: { doing: 'Updating' },
  restoreAppVersion: { doing: 'Restoring' },
  moveData: { doing: 'Moving data' },
  setOutgoing: quick,
  setAppEmail: quick,
  setSignOn: quick,
  removeSignOn: quick,
  renewSignOn: quick,

  updateNodekeep: { doing: 'Updating', restarts: true },
  followVersion: { restarts: true },
  restoreRelease: { restarts: true },
  restartNode: { restarts: true },
  shutDownNode: { restarts: true },
  changeNode: quick,
  addSshKey: quick,
  removeSshKey: quick,
  setNodeTerminal: quick,
  restoreService: { doing: 'Restoring' },

  removeImage: quick,
  removeVolume: quick,
  removeContainer: quick,
  removeDisk: quick,
  restoreKept: { doing: 'Bringing back', quick: true },
  removeKept: quick,
  changeFile: quick,
  addFolder: quick,
  moveFiles: quick,
  removeFiles: quick,

  setSecrets: quick,
  removeSecret: quick,
  restoreSecret: quick,
  setSecretAccess: quick,
  renewAccess: quick,

  scan: { doing: 'Scanning', aside: true },
  checkHardening: { doing: 'Checking' },
  acceptVulnerability: quick,
  acceptVulnerabilities: quick,
  endAcceptance: quick,
  acceptHardening: quick,

  setRoute: quick,
  removeRoute: quick,
  setName: quick,
  removeName: quick,
  setFirewall: quick,
  saveFirewallRule: quick,
  removeFirewallRule: quick,
  setAttackerBlocking: quick,
  unblockAttacker: quick,
  blockAttacker: quick,

  savePerson: quick,
  removePerson: quick,
  removePasskey: quick,
  signOutPerson: quick,
  signOutSession: quick,
  acceptDevice: quick,
  addGroup: quick,
  saveGroup: quick,
  removeGroup: quick,

  backUp: { doing: 'Backing up' },
  testBackup: { doing: 'Testing', aside: true },
  testDatabaseUpgrade: { doing: 'Testing', aside: true },
  testAppEmail: { doing: 'Testing', aside: true },
  restoreApp: { doing: 'Restoring' },
  restoreFiles: { doing: 'Restoring' },
  skipBackupParts: { quick: true, aside: true },
  swapBackupTargets: quick,

  saveJob: quick,
  removeJob: quick,
  runJob: { doing: 'Running' },
  savePlaybook: quick,
  updatePlaybook: { doing: 'Updating', quick: true },
  removePlaybook: quick,
  checkPlaybook: { doing: 'Checking' },
  runPlaybook: { doing: 'Running' },
  undoRun: { doing: 'Undoing' },
  setMessages: quick,
}

/** The name of a change in the interface. A run has it as the contract writes it, such as "save_job". */
export const caseOf = (change: string) => change.replace(/_(.)/g, (_, letter: string) => letter.toUpperCase()) as NonNullable<Change['case']>

/** Takes the name of a change as the contract has it too. */
export const factsOf = (change = ''): Facts => facts[caseOf(change)] ?? {}

/** A terminal has a page that shows it, which goes on for as long as somebody uses it. */
export const showsItself = (change: Change['case']) => change === 'openTerminal'
