import { count, when } from '../ui/format'
import { type Action, type Area, namesOf, type State, strong } from './area'

const all: Action = { word: 'Back up', subject: 'everything', change: { case: 'backUp', value: {} } }

const plainly = (titles: string[]) => strong(namesOf(titles, 'thing'))

export const backups: Area = {
  title: 'Backups',
  icon: 'archive',
  link: { to: '/backups' },
  look: ({ backups }) => {
    if (!backups) return
    const { places, apps, lastTime, tested, problem, failed, secondProblem, broken, missing, overdue, onOneDisk } = backups
    if (places === 0) {
      return { sentence: [], states: [{ level: 'look', sentence: ['Nodekeep makes ', strong('no backups'), ' yet. Choose where they go.'], action: { word: 'Add place', subject: 'for backups', link: { to: '/backups/target' } } }] }
    }
    const states: State[] = []
    if (problem) states.push({ level: 'wrong', alone: true, sentence: [strong('The backups cannot be read.'), ` ${problem}`], action: places > 1 ? { word: 'Swap places', subject: 'for backups', change: { case: 'swapBackupTargets', value: {} } } : all })
    if (failed.length > 0) states.push({ level: 'wrong', sentence: ['The last backup of ', plainly(failed), ' has failed.'], action: all })
    if (secondProblem) states.push({ level: 'wrong', sentence: [strong('The second place'), ' has not got the new ones.'], action: all })
    if (broken.length > 0) states.push({ level: 'wrong', sentence: ['The backup of ', plainly(broken), ' cannot be restored.'], action: all })
    if (overdue.length > 0) states.push({ level: 'look', sentence: ['The last backup of ', plainly(overdue), ' is too old.'], action: all })
    if (!lastTime) states.push({ level: 'look', sentence: ['There is no backup yet.'], action: all })
    else if (missing.length > 0) states.push({ level: 'look', sentence: ['There is no backup of ', plainly(missing), ' yet.'], action: all })
    if (onOneDisk) {
      states.push({
        level: 'look',
        sentence: ['They are on ', strong('the same disk'), ' as the apps, so both are gone if it breaks.'],
        action: places > 1 ? { word: 'Change', subject: 'the second place', link: { to: '/backups/target', search: { second: true } } } : { word: 'Add place', subject: 'for a second copy', link: { to: '/backups/target', search: { second: true } } },
      })
    }
    return {
      sentence: lastTime ? [`Backed up ${apps > 0 ? count(apps, 'app') : 'the node'} ${when(lastTime)}${places > 1 ? `, to ${places} places` : ''}.`] : [],
      more: [tested ? 'The restore test passed.' : 'No restore was tested yet.'],
      states,
    }
  },
  owns: (change) => ['backUp', 'testBackup', 'restoreApp', 'restoreFiles', 'restoreNode', 'setBackupTarget'].includes(change),
}
