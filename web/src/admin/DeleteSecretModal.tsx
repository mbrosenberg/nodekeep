import { deleteSecret, type Secret } from '../api/client'
import { Modal } from '../components/Modal'
import { Button, Notice } from '../components/ui'
import { useProtectedChange, type RunWithStepUp } from '../lib/stepUp'

interface Props {
  secret: Secret
  run: RunWithStepUp
  onClose: () => void
  onDeleted: () => void
  /** Called if the server has refused the change. */
  onFailed: () => void
}

/** Asks for confirmation and deletes a secret. */
export function DeleteSecretModal({ secret, run, onClose, onDeleted, onFailed }: Props) {
  const { busy: deleting, failure, submit } = useProtectedChange(run, onFailed)
  return (
    <Modal
      title="Delete this secret?"
      icon="trash"
      onClose={() => !deleting && onClose()}
      footer={
        <>
          <Button disabled={deleting} onClick={onClose}>
            Cancel
          </Button>
          <Button kind="danger" disabled={deleting} onClick={() => void submit(() => deleteSecret(secret), onDeleted)}>
            {deleting ? 'Deleting…' : 'Delete secret'}
          </Button>
        </>
      }
    >
      {failure && <Notice tone="fail">{failure}</Notice>}
      <p className="font-mono text-[12.5px] text-ink [overflow-wrap:anywhere]">{secret.path}</p>
      <p>This deletes all versions of the secret from OpenBao. It cannot be undone.</p>
      {secret.referenced_by === null && <p>Nodekeep cannot tell whether a stack uses it, because it cannot read the configuration repository.</p>}
      {secret.referenced_by && secret.referenced_by.length > 0 && (
        <p>
          These stacks refer to it: <b className="font-semibold text-ink">{secret.referenced_by.join(', ')}</b>.
        </p>
      )}
    </Modal>
  )
}
