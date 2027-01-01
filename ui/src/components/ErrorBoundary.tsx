import { Component, type ErrorInfo, type ReactNode } from "react";
import { Button } from "./ui";

// ErrorBoundary stands in for what could not be drawn, where React would leave
// the page blank.
export class ErrorBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error(error, info.componentStack);
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <div role="alert" className="flex min-h-[60vh] flex-col items-center justify-center gap-4 px-6 text-center">
        <p className="text-lg font-semibold">这一页出错了</p>
        <Button variant="primary" onClick={() => window.location.reload()}>
          重新载入
        </Button>
      </div>
    );
  }
}
