import type { Patch, ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import type { Then } from '../ui/way-back'
import { offered, stepFor } from './patches'
import { totalOf } from './severity-names'

interface PatchButtonProps {
  patch: Patch
  quiet?: boolean
  then?: Then
  /** Tells that the page says what to think of before. */
  explained?: boolean
}

/** Applies a patch. If it may be from somebody else, only the page that says why does that. */
export function PatchButton({ patch, quiet, then, explained }: PatchButtonProps) {
  if (patch.doubt && !explained) return <ButtonLink word="Show" label={`Show ${patch.title}`} quiet={quiet} to="/security/place" search={{ id: patch.target }} />
  return <ChangeButton then={then} word={totalOf(patch) > 0 ? 'Apply patch' : 'Update'} quiet={quiet} subject={patch.title} change={{ case: 'applyPatches', value: { patchIds: [patch.id] } }} />
}

export function ScanButton({ target, quiet }: { target: ScanTarget; quiet?: boolean }) {
  return <ChangeButton word="Scan" quiet={quiet} subject={target.title} change={{ case: 'scan', value: { targets: [target.id] } }} />
}

interface PatchAllProps {
  patches: Patch[]
  /** What the patches are for, for people who cannot see what is around the button. */
  subject: string
  quiet?: boolean
}

/** Applies those of some patches that need no second thought, or offers the only one that is left. */
export function PatchAll({ patches, subject, quiet }: PatchAllProps) {
  const all = offered(patches)
  const [only] = all
  if (all.length > 1) return <ChangeButton word="Apply all patches" quiet={quiet} subject={subject} change={{ case: 'applyPatches', value: { patchIds: all.map((patch) => patch.id) } }} />
  return only && <PatchButton patch={only} quiet={quiet} />
}

/** What to do about the vulnerabilities of a place. */
export function PlaceAction({ target, patches, quiet }: { target: ScanTarget; patches: Patch[]; quiet?: boolean }) {
  const step = stepFor(target, patches)
  if (step.kind === 'scan') return <ScanButton target={target} quiet={quiet} />
  if (step.kind === 'take over') return <ButtonLink word="Take over" label={`Take over ${target.containers[0]}`} quiet={quiet} to="/add-app" search={{ container: target.containers[0] }} />
  // Its page says what to think of before.
  if (step.patches[0]?.major && !step.patches[0].harmless) return <ButtonLink word="Show" label={`Show ${target.title}`} quiet={quiet} to="/security/place" search={{ id: target.id }} />
  return <PatchAll quiet={quiet} subject={target.title} patches={step.patches} />
}
