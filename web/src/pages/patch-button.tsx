import type { Patch, ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import type { Then } from '../ui/way-back'
import { linkToPlace } from './place-link'
import { offered, stepFor, together } from './patches'
import { totalOf } from './severity-names'

interface PatchButtonProps {
  patch: Patch
  then?: Then
  /** Tells that the page says what to think of before. */
  explained?: boolean
}

/** Applies a patch. If it may be from somebody else, only its open row does that, which says why. */
export function PatchButton({ patch, then, explained }: PatchButtonProps) {
  if (patch.doubt && !explained) return <ButtonLink word="Show" label={`Show ${patch.title}`} to="/security/patches" search={{ open: patch.id }} />
  return <ChangeButton then={then} word={totalOf(patch) > 0 ? 'Apply patch' : 'Update'} subject={patch.title} change={{ case: 'applyPatches', value: { patchIds: [patch.id] } }} />
}

export function ScanButton({ target }: { target: ScanTarget }) {
  return <ChangeButton word="Scan" subject={target.title} change={{ case: 'scan', value: { targets: [target.id] } }} />
}

interface PatchAllProps {
  patches: Patch[]
  /** What the patches are for, for people who cannot see what is around the button. */
  subject: string
}

/** Applies those of some patches that need no second thought, or offers the only one that is left. */
export function PatchAll({ patches, subject }: PatchAllProps) {
  const all = offered(patches)
  const [only] = all
  if (all.length > 1) return <ChangeButton word="Apply all patches" subject={subject} change={{ case: 'applyPatches', value: { patchIds: all.map((patch) => patch.id) } }} />
  return only && <PatchButton patch={only} />
}

/** Applies the patches that somebody has chosen, and says how many that are. */
export function ApplyChosen({ patches, subject }: PatchAllProps) {
  const ids = together(patches).map(({ id }) => id)
  return ids.length > 0 && <ChangeButton word={`Apply ${ids.length} ${ids.length === 1 ? 'patch' : 'patches'}`} subject={subject} change={{ case: 'applyPatches', value: { patchIds: ids } }} />
}

/** What to do about the vulnerabilities of a place. */
export function PlaceAction({ target, patches }: { target: ScanTarget; patches: Patch[] }) {
  const step = stepFor(target, patches)
  if (step.kind === 'scan') return <ScanButton target={target} />
  if (step.kind === 'take over') return <ButtonLink word="Take over" label={`Take over ${target.containers[0]}`} to="/add-app" search={{ container: target.containers[0] }} />
  // Its page says what to think of before.
  if (step.patches[0]?.major && !step.patches[0].harmless) return <ButtonLink word="Show" label={`Show ${target.title}`} {...linkToPlace(target.id)} />
  return <PatchAll subject={target.title} patches={step.patches} />
}
