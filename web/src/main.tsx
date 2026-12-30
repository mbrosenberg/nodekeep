import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { queries } from './api'
import './index.css'
import { router } from './router'
import { AskProvider } from './ui/ask'
import { NoticeProvider } from './ui/notice'

const root = document.getElementById('root')
if (!root) throw new Error('Missing #root element')

createRoot(root).render(
  <StrictMode>
    <QueryClientProvider client={queries}>
      <NoticeProvider>
        <AskProvider>
          <RouterProvider router={router} />
        </AskProvider>
      </NoticeProvider>
    </QueryClientProvider>
  </StrictMode>,
)
