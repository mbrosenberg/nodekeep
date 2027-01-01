import { createContext } from 'react'

/**
 * Whether buttons are in a row, a heading, or a notice. They are smaller there, and none of
 * them has the look of the most important button of the page.
 */
export const RowContext = createContext(false)
