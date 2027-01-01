import type { Change } from '../api'

/**
 * What takes only a moment. A button says itself how it goes on, and leaves a receipt. All other
 * changes show their steps in the panel at once.
 */
const quick: ReadonlySet<Change['case']> = new Set<Change['case']>([
  'restart', 'stop', 'start', 'controlService', 'setSecrets', 'removeSecret', 'restoreSecret', 'setSecretAccess', 'renewAccess',
  'removeApp', 'removeImage', 'removeVolume', 'removeContainer', 'removeDisk', 'restoreKept', 'removeKept',
  'changeFile', 'addFolder', 'moveFiles', 'removeFiles', 'acceptVulnerability', 'endAcceptance', 'acceptHardening',
  'setRoute', 'removeRoute', 'setName', 'removeName', 'setFirewall', 'saveFirewallRule', 'removeFirewallRule', 'setAttackerBlocking', 'unblockAttacker', 'setOutgoing',
  'savePerson', 'removePerson', 'removePasskey', 'signOutPerson', 'signOutSession', 'acceptDevice', 'addGroup', 'removeGroup',
  'changeNode', 'addSshKey', 'removeSshKey', 'setNodeTerminal', 'skipBackupParts', 'swapBackupTargets',
  'saveJob', 'removeJob', 'savePlaybook', 'removePlaybook', 'setMessages', 'setAppEmail', 'setSignOn', 'removeSignOn', 'renewSignOn',
])

/** A terminal has a page that shows it, which goes on for as long as somebody uses it. */
export const showsItself = (change: Change['case']) => change === 'openTerminal'

export const isQuick = (change: Change['case']) => quick.has(change)

/** The same for the name that the contract has for the change of a run, such as "save_job". */
export const wasQuick = (change: string) => quick.has(change.replace(/_(.)/g, (_, letter: string) => letter.toUpperCase()) as Change['case'])
