import { createContext, useContext } from 'react'

export const NoticeContext = createContext<(text: string) => void>(() => undefined)

/** Returns a function that tells the user that something did not work. */
export const useNotice = () => useContext(NoticeContext)
