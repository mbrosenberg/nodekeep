import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { api } from '../api'

/** Returns the text once nobody has changed it for a moment. */
function useSettled(text: string): string {
  const [settled, setSettled] = useState(text)
  useEffect(() => {
    const timer = setTimeout(() => setSettled(text), 400)
    return () => clearTimeout(timer)
  }, [text])
  return settled
}

/** What Nodekeep says about a Compose file, while the user writes it. */
export function useComposition(name: string, compose: string) {
  const settled = useSettled(compose)
  return useQuery({
    queryKey: ['composition', name, settled],
    queryFn: async ({ signal }) => (await api.checkCompose({ name, compose: settled }, { signal })).composition ?? null,
    placeholderData: keepPreviousData,
    gcTime: 0,
  })
}
