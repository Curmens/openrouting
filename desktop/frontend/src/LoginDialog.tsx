import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { Browser, Events } from '@wailsio/runtime'
import { LoginService } from '../bindings/openrouting/desktop'
import type { LoginDone, LoginOutput, LoginStarted, RunLine } from '../bindings/openrouting/desktop/models'
import * as $events from '../bindings/events'
import { lineLinks, tildePath } from './accounts'
import { errorText } from './format'

type Props = { root: string; name: string; onClose: () => void }

// LoginDialog runs an account's sign-in command and shows its output. A
// reply typed here goes to the command's input and is not kept.
export default function LoginDialog({ root, name, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null)
  const box = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const id = useRef<number | null>(null)
  const early = useRef<(LoginOutput | LoginDone)[]>([])
  const [started, setStarted] = useState<LoginStarted | null>(null)
  const [lines, setLines] = useState<RunLine[]>([])
  const [done, setDone] = useState<LoginDone | null>(null)
  const [error, setError] = useState('')
  const [reply, setReply] = useState('')
  const [terminal, setTerminal] = useState(false)

  useEffect(() => {
    dialog.current?.showModal()
    let active = true
    const apply = (event: LoginOutput | LoginDone) => {
      if ('Lines' in event) setLines((list) => [...list, ...(event.Lines ?? [])])
      else setDone(event)
    }
    const handle = (event: LoginOutput | LoginDone) => {
      if (!active) return
      if (id.current === null) early.current.push(event)
      else if (event.ID === id.current) apply(event)
    }
    const offOutput = Events.On($events.LoginOutput, ({ data }) => handle(data))
    const offDone = Events.On($events.LoginDone, ({ data }) => handle(data))
    LoginService.Start(root, name).then(
      (result) => {
        if (!active) {
          LoginService.Cancel(result.ID).catch(() => {})
          return
        }
        id.current = result.ID
        setStarted(result)
        early.current.filter((event) => event.ID === result.ID).forEach(apply)
        early.current = []
      },
      (cause) => { if (active) setError(errorText(cause)) },
    )
    return () => {
      active = false
      offOutput()
      offDone()
    }
  }, [root, name])

  useLayoutEffect(() => {
    const el = box.current
    if (el) el.scrollTop = el.scrollHeight
  }, [lines])

  const running = started !== null && done === null

  // The reply box is disabled until the command starts, so focus it after
  // the render that enables it.
  useEffect(() => {
    if (running) input.current?.focus()
  }, [running])

  function close() {
    if (running && id.current !== null) LoginService.Cancel(id.current).catch(() => {})
    dialog.current?.close()
    onClose()
  }

  async function send(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!running || id.current === null) return
    const text = reply
    setReply('')
    try {
      await LoginService.Send(id.current, text)
    } catch (cause) {
      setError(`Could not send the reply: ${errorText(cause)}`)
    }
  }

  async function openTerminal() {
    setError('')
    try {
      if (running && id.current !== null) await LoginService.Cancel(id.current)
      await LoginService.OpenInTerminal(root, name)
      setTerminal(true)
    } catch (cause) {
      setError(`Could not open a terminal: ${errorText(cause)}`)
    }
  }

  let state = 'Starting…'
  if (error && !started) state = error
  else if (done?.Cancelled && terminal) state = 'Continue in the terminal window, then close this.'
  else if (done?.Cancelled) state = 'Cancelled.'
  else if (done?.SignedIn) state = `${done.Status.charAt(0).toUpperCase()}${done.Status.slice(1)}.`
  else if (done) state = `Sign-in did not finish${done.Code ? ` (exit ${done.Code})` : ''}; status: ${done.Status}.`
  else if (started) state = 'Waiting for sign-in… finish it in the browser window that opened, or use a link below.'

  return (
    <dialog ref={dialog} className="login-dialog" aria-labelledby="login-title" onCancel={(event) => { event.preventDefault(); close() }}>
      <h2 id="login-title">Sign in to {name}</h2>
      {started && <p className="history-muted">
        Runs <code>{started.Command}</code> with login folder {tildePath(started.Login)}.
      </p>}
      <p className={`login-state${done?.SignedIn ? ' login-good' : ''}`} role="status">{state}</p>
      <div className="login-output" ref={box} tabIndex={0} aria-label="Sign-in output">
        {lines.length === 0 && <div className="history-muted">{started ? 'No output yet.' : ''}</div>}
        {lines.map((line, index) => (
          <div key={index} className={line.Stderr ? 'login-stderr' : undefined}>
            {lineLinks(line.Text).map((part, i) => part.url
              ? <span key={i} className="login-link">
                  <span className="login-url">{part.text}</span>
                  <button type="button" onClick={() => Browser.OpenURL(part.url!)}>Open</button>
                </span>
              : <span key={i}>{part.text}</span>)}
          </div>
        ))}
      </div>
      <form className="login-reply" onSubmit={send}>
        <label className="run-field">Reply to a prompt
          <input ref={input} value={reply} disabled={!running} autoComplete="off" spellCheck={false}
            placeholder="Paste the code here if it asks for one" onChange={(event) => setReply(event.target.value)} />
        </label>
        <button type="submit" disabled={!running}>Send</button>
      </form>
      {error && started && <p role="alert">{error}</p>}
      <div className="login-actions">
        <button type="button" onClick={openTerminal} disabled={terminal}>Open in Terminal instead</button>
        <button type="button" className="accounts-primary" onClick={close}>{running ? 'Cancel' : 'Close'}</button>
      </div>
    </dialog>
  )
}
