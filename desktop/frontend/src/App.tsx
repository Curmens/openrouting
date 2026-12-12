import { useEffect, useState } from 'react'
import Sidebar from './Sidebar'
import UsagePage from './pages/UsagePage'
import HistoryPage from './pages/HistoryPage'
import RunPage from './pages/RunPage'

export type Page = 'run' | 'usage' | 'history'

export default function App() {
  const [page, setPage] = useState<Page>(() => {
    const saved = localStorage.getItem('openroute.page')
    return saved === 'run' || saved === 'history' ? saved : 'usage'
  })
  const [projectID, setProjectID] = useState(() => localStorage.getItem('openroute.project') ?? '')

  useEffect(() => {
    localStorage.setItem('openroute.page', page)
  }, [page])

  useEffect(() => {
    localStorage.setItem('openroute.project', projectID)
  }, [projectID])

  return (
    <div className="app">
      <Sidebar page={page} onPage={setPage} projectID={projectID} onProject={setProjectID} />
      <main className="main">
        <header className="main-header">
          <h1>{page === 'run' ? 'Run' : page === 'usage' ? 'Usage' : 'History'}</h1>
        </header>
        <div className="page-area">
          {page === 'run' && <RunPage projectID={projectID} />}
          {page === 'usage' && <UsagePage projectID={projectID} />}
          {page === 'history' && <HistoryPage projectID={projectID} />}
        </div>
      </main>
    </div>
  )
}
