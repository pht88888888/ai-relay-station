import { Component, type ReactNode } from 'react'

export function PageLoading() {
  return <div role="status" className="space-y-4 p-4">
    <span className="sr-only">页面加载中</span>
    <div className="skeleton h-8 w-36" />
    <div className="skeleton h-24" />
    <div className="skeleton h-44" />
  </div>
}

export class PageBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() { return { failed: true } }
  render() {
    if (!this.state.failed) return this.props.children
    return <div className="m-auto rounded-2xl bg-white p-6 text-center" role="alert">
      <h2 className="font-semibold">页面加载失败</h2>
      <p className="my-3 text-sm text-fog-400">网络可能已断开，或控制台有新版本。</p>
      <button className="button-primary rounded-lg px-4 py-2 text-white" onClick={() => window.location.reload()}>重新加载</button>
    </div>
  }
}
