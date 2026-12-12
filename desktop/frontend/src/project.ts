import { useEffect, useState } from 'react'
import { ProjectsService } from '../bindings/openrouting/desktop'

// ProjectRoot is the selected project's folder: '' when no project is
// selected (global config only), undefined while loading, null when the
// project is gone.
export type ProjectRoot = string | null | undefined

export function useProjectRoot(projectID: string): { root: ProjectRoot; error: string } {
  const [root, setRoot] = useState<ProjectRoot>(projectID ? undefined : '')
  const [error, setError] = useState('')
  useEffect(() => {
    setError('')
    if (!projectID) {
      setRoot('')
      return
    }
    setRoot(undefined)
    let active = true
    ProjectsService.List()
      .then((projects) => { if (active) setRoot(projects?.find((project) => project.ID === projectID)?.Root ?? null) })
      .catch((cause: unknown) => { if (active) setError(`Could not load projects: ${cause}`) })
    return () => { active = false }
  }, [projectID])
  return { root, error }
}
