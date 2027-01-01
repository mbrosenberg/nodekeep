import { createContext } from 'react'

/** The line at the top of a phone, where a page says which one is above it. */
export const PhoneLine = createContext<HTMLElement | null>(null)
