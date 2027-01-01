import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { bytes, sum } from '../ui/format'
import { Meter } from '../ui/parts'

/** The memory that containers use, and the limit if it is one container. */
export function Memory({ containers, name }: { containers: Container[]; name: string }) {
  const used = sum(containers.map((container) => Number(container.memoryBytes ?? 0)))
  if (used === 0) return <span className="text-bone-3">none</span>
  const limit = containers.length === 1 ? containers[0]?.memoryLimitBytes : undefined
  if (!limit) return bytes(used)
  return (
    <span className="flex flex-col gap-1 whitespace-nowrap">
      {bytes(used)} of {bytes(limit)}
      <Meter value={used / Number(limit)} label={`Memory of ${name}`} />
    </span>
  )
}
