import { Component, type ReactNode } from 'react'
import { Screen } from './Screen'

/**
 * Shows a message instead of an empty page if rendering fails. The usual cause is
 * an update of the server: a page from before it refers to files that are gone.
 */
export class ErrorBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  render() {
    if (!this.state.failed) return this.props.children
    return (
      <Screen title="This page could not be loaded">
        <p className="text-muted">Nodekeep may have been updated. Reload the page to continue.</p>
        <button
          type="button"
          className="mt-2 inline-flex h-10 items-center rounded-[10px] bg-emerald px-5 text-sm font-semibold text-[#03130d] hover:bg-mint"
          onClick={() => window.location.reload()}
        >
          Reload
        </button>
      </Screen>
    )
  }
}
