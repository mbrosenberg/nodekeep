import { useSearch } from '@tanstack/react-router'
import { useMemo } from 'react'
import { readFilter, type SecurityFilter } from './security-filter'

/** The filter in the address of this page. */
export function useSecurityFilter(): SecurityFilter {
  const search = useSearch({ strict: false }) as Record<string, unknown>
  return useMemo(() => readFilter(search), [search])
}
