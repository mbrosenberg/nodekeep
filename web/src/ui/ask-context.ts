import { createContext, useContext } from 'react'
import type { Plan } from '../gen/nodekeep/v1/change_pb'

export const AskContext = createContext<(plan: Plan) => Promise<boolean>>(() => Promise.resolve(false))

/** Returns a function that asks whether to do something that nothing can take back. */
export const useAsk = () => useContext(AskContext)
