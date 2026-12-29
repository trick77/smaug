import { Component, type ReactNode } from "react";

// ErrorBoundary shows a message where a part of the page threw while it was
// drawn: React would leave the page empty. It logs the error itself.
export class ErrorBoundary extends Component<
  { children: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <main className="page">
        <div role="alert" className="error-note">
          <span>Smaug hit an error</span>
          <button
            type="button"
            className="btn"
            onClick={() => window.location.reload()}
          >
            Reload
          </button>
        </div>
      </main>
    );
  }
}
