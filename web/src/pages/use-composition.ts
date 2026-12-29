import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api } from '../api'
import type { Composition } from '../gen/nodekeep/v1/app_pb'
import { useSettled } from '../ui/use-settled'

/** A Compose file about which Nodekeep has said something already. */
export interface Checked {
  compose: string
  composition?: Composition
}

/** What Nodekeep says about a Compose file, while the user writes it. */
export function useComposition(name: string, compose: string, known: Checked) {
  const settled = useSettled(compose)
  return useQuery({
    queryKey: ['composition', name, settled],
    queryFn: async ({ signal }) => (await api.checkCompose({ name, compose: settled }, { signal })).composition ?? null,
    initialData: settled === known.compose ? known.composition : undefined,
    placeholderData: keepPreviousData,
    gcTime: 0,
  })
}
