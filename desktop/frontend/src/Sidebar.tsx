import { useEffect, useState } from 'react'
import { ProjectsService } from '../bindings/openrouting/desktop'
import type { ProjectInfo } from '../bindings/openrouting/desktop/models'
import type { Page } from './App'

type SidebarProps = {
  page: Page
  onPage: (page: Page) => void
  projectID: string
  onProject: (projectID: string) => void
}

export default function Sidebar({ page, onPage, projectID, onProject }: SidebarProps) {
  const [projects, setProjects] = useState<ProjectInfo[]>([])
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')

  useEffect(() => {
    let active = true
    ProjectsService.List()
      .then((list) => { if (active) setProjects(list ?? []) })
      .catch((cause: unknown) => { if (active) setError(`Could not load projects: ${cause}`) })
      .finally(() => { if (active) setBusy(false) })
    return () => { active = false }
  }, [])

  async function openFolder() {
    setBusy(true)
    setError('')
    try {
      const project = await ProjectsService.OpenFolder()
      if (project) {
        setProjects(await ProjectsService.List() ?? [])
        onProject(project.ID)
      }
    } catch (cause) {
      setError(`Could not open folder: ${cause}`)
    } finally {
      setBusy(false)
    }
  }

  return (
    <aside className="sidebar">
      <div className="sidebar-drag" aria-hidden="true" />
      <div className="sidebar-content">
        <div className="app-name">openroute</div>
        <div className="project-controls">
          <select aria-label="Project" value={projectID} onChange={(event) => onProject(event.target.value)}>
            <option value="">All projects</option>
            {projects.map(({ ID, Name, Root }) => (
              <option key={ID} value={ID} title={Root}>{Name}</option>
            ))}
          </select>
          <button type="button" className="open-folder" disabled={busy} onClick={openFolder}>Open folder…</button>
          {error && <p className="sidebar-error" role="status">{error}</p>}
        </div>
        <nav className="sidebar-nav" aria-label="Pages">
          <button type="button" aria-current={page === 'run' ? 'page' : undefined} onClick={() => onPage('run')}>
            New run
          </button>
          <button type="button" aria-current={page === 'usage' ? 'page' : undefined} onClick={() => onPage('usage')}>
            Usage
          </button>
          <button type="button" aria-current={page === 'history' ? 'page' : undefined} onClick={() => onPage('history')}>
            History
          </button>
          <button type="button" aria-current={page === 'accounts' ? 'page' : undefined} onClick={() => onPage('accounts')}>
            Accounts
          </button>
          <button type="button" aria-current={page === 'routes' ? 'page' : undefined} onClick={() => onPage('routes')}>
            Routes
          </button>
        </nav>
      </div>
    </aside>
  )
}
