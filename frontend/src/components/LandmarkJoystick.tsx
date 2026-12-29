import { useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'

export type Landmark = { Latitude: number; Longitude: number; Height: number }
type View = { Azimuth: number; Elevation: number; Distance: number }
export type Stick = {
  TeleRect?: { X: number; Y: number; Width: number; Height: number }
  Point: Landmark; View: View; Revision: number; FineDegrees: number; FovX: number; FovY: number; Wide: boolean; CanLift: boolean
  Rotation: number; Pitch: number; AzSign: number; ElSign: number; Ask: string
  ShiftX: number; ShiftY: number
  AzFromWide: boolean; ElFromWide: boolean
  RaisingTo: number; Referencing: boolean; LiftPaused: boolean
  CheckingRotation: boolean; RotationChecked: boolean; RotationShift: number
}
const base = '/api/v1/dwarf/autotrack/'
const headers = { 'X-TrackFlights-Action': 'autotrack', 'Content-Type': 'application/json' }
const inputs = [
  ['Latitude', 'Landmark latitude (°)', -90, 90],
  ['Longitude', 'Landmark longitude (°)', -180, 180],
  ['Height', 'Feature altitude (m)', -500, 9000],
] as const

export function readLandmark(form: HTMLFormElement) {
  function value(name: string) {
    const input = form.elements.namedItem(name) as HTMLInputElement
    if (!input.value || !input.checkValidity()) {
      input.focus()
      throw new Error('Enter the camera and landmark coordinates and both altitudes.')
    }
    return input.valueAsNumber
  }
  return {
    Latitude: value('Latitude'), Longitude: value('Longitude'), Height: value('Height'),
    Landmark: { Latitude: value('markLatitude'), Longitude: value('markLongitude'), Height: value('markHeight') }
  }
}

function Bearing({ view }: { view: View }) {
  return <dl className="dwarf-camera-values">
    <div><dt>Distance</dt><dd>{(view.Distance / 1000).toFixed(3)} km</dd></div>
    <div><dt>True bearing</dt><dd>{view.Azimuth.toFixed(3)}°</dd></div>
    <div><dt>Elevation</dt><dd>{view.Elevation.toFixed(3)}°</dd></div>
  </dl>
}

export function LandmarkSetup({ disabled, busy, target, siteFields, children }: {
  disabled: boolean; busy: boolean; target?: Landmark; siteFields: ReactNode; children: ReactNode
}) {
  const [view, setView] = useState<View>()
  const [error, setError] = useState('')
  const panel = useRef<HTMLElement>(null)
  const generation = useRef(0)
  useEffect(() => {
    const form = panel.current?.closest('form')
    function invalidate(e: Event) {
      if (!(e.target instanceof HTMLInputElement) || !/^(mark)?(Latitude|Longitude|Height)$/.test(e.target.name)) return
      generation.current++; setView(undefined); setError('')
    }
    form?.addEventListener('input', invalidate)
    return () => form?.removeEventListener('input', invalidate)
  }, [])
  async function calculate(form: HTMLFormElement) {
    const id = ++generation.current
    setError('')
    try {
      const body = JSON.stringify(readLandmark(form))
      const response = await fetch(base + 'landmark', { method: 'POST', headers, body })
      if (!response.ok) throw new Error((await response.text()).trim())
      const result = await response.json()
      if (id === generation.current) setView(result)
    } catch (e) { if (id === generation.current) setError(e instanceof Error ? e.message : 'Cannot calculate bearing') }
  }
  return <section className="landmark-panel landmark-setup" ref={panel} aria-labelledby="landmark-heading">
    <h2 id="landmark-heading">Target a landmark</h2>
    <p>Opening the wide preview checks both motors and automatically calibrates any missing reference. <strong>Calibration can move the mount to its mechanical limits.</strong> The base then checks 0.30° on either side. If it reports a limit, it moves 3° inward and checks again. Keep the preview open and supervise the mount.</p>
    <div className="landmark-locations">
      <fieldset><legend>DWARF position</legend>{siteFields}</fieldset>
      <fieldset><legend>Target building</legend>
        {inputs.map(([name, label, min, max]) => <label key={name + (target?.[name] ?? '')}>{label}
          <input disabled={busy} type="number" step="any" min={min} max={max} name={'mark' + name} defaultValue={target?.[name] ?? (name === 'Height' ? 0 : undefined)}/>
        </label>)}
      </fieldset>
    </div>
    <p>Enter the camera lens altitude and the height of the point you’ll click using the same reference. Use 0 m for the sea-level waterline.</p>
    <p>Opening the wide preview saves both locations and heights. Save the centered landmark to reuse true north and elevation on your next start.</p>
    {view && <Bearing view={view}/>}
    {error && <p className="error" role="alert">{error}</p>}
    <div className="landmark-checks">{children}</div>
    <p>After calibration and any upward lift, each axis moves 0.30° out and back. Once both checks pass, click the building to switch to telephoto.</p>
    <div className="landmark-actions">
      <button id="align-landmark" type="submit" formNoValidate disabled={disabled}>Open wide preview</button>
      <button type="button" disabled={busy} onClick={e => void calculate(e.currentTarget.form!)}>Calculate bearing</button>
    </div>
  </section>
}

const directions = [['up', '↑'], ['left', '←'], ['right', '→'], ['down', '↓']] as const

export function LandmarkJoystick({ job, stick, offline, stop }: {
  job: string; stick: Stick; offline: boolean; stop: () => void
}) {
  const { Revision: revision, Ask: ask } = stick
  const [fine, setFine] = useState(false)
  const [sent, setSent] = useState(-1)
  const [error, setError] = useState('')
  const [preview, setPreview] = useState<{ src: string; frame: Blob; revision: number; id: number }>()
  const [before, setBefore] = useState<Blob>()
  const [compare, setCompare] = useState(false)
  const [previousUrl, setPreviousUrl] = useState('')
  const sending = useRef(false)
  useEffect(() => {
    if (!before) { setPreviousUrl(''); return }
    const url = URL.createObjectURL(before)
    setPreviousUrl(url)
    return () => URL.revokeObjectURL(url)
  }, [before])
  useEffect(() => {
    if (!revision) return
    const controller = new AbortController()
    let timer: number
    let current = ''
    async function refresh() {
      try {
        const response = await fetch(base + 'joystick?job=' + encodeURIComponent(job) + '&revision=' + revision, {
          headers, cache: 'no-store', signal: controller.signal,
        })
        if (response.status !== 200) throw new Error()
        const frame = await response.blob()
        if (controller.signal.aborted) return
        if (current) URL.revokeObjectURL(current)
        current = URL.createObjectURL(frame)
        setPreview({ src: current, frame, revision, id: Number(response.headers.get('X-Preview-Frame')) })
      } catch {
        if (!controller.signal.aborted) setPreview(undefined)
      } finally {
        if (!controller.signal.aborted) timer = window.setTimeout(refresh, 250)
      }
    }
    void refresh()
    return () => { controller.abort(); window.clearTimeout(timer); if (current) URL.revokeObjectURL(current) }
  }, [job, revision])
  const ready = preview?.revision === revision && !offline && sent !== revision && ask !== 'lifting' && ask !== 'centering' && ask !== 'checking'
  async function command(action: string, point?: { X: number; Y: number; Frame: number }) {
    if (!ready || sending.current) return
    if (directions.some(([side]) => side === action)) setBefore(preview?.frame)
    setCompare(false)
    sending.current = true
    setSent(revision)
    setError('')
    try {
      const response = await fetch(base + 'joystick', {
        method: 'POST', headers, body: JSON.stringify({ Job: job, Revision: revision, Action: action, Fine: fine, Wide: stick.Wide, ...point }),
      })
      if (!response.ok) throw new Error((await response.text()).trim())
      if ((action === 'center' && stick.Wide) || (action === 'tele' && stick.AzFromWide && stick.ElFromWide)) setFine(true)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Check camera connection')
      setSent(-1)
    } finally { sending.current = false }
  }
  const showingBefore = compare && !!previousUrl && (ask === 'horizontal' || ask === 'vertical')
  const axesKnown = stick.AzSign !== 0 && stick.ElSign !== 0
  const recheckWide = !stick.Wide && (ask === 'recheck' || (!ask && (stick.AzFromWide || stick.ElFromWide)))
  const box = stick.Wide ? stick.TeleRect : undefined
  const canCenter = ready && !!preview?.id && !ask && axesKnown && (!stick.Wide || !!box) && stick.FovX > 0 && stick.FovY > 0
  const hint = !axesKnown ? 'Direction check incomplete. Retry in a well-lit, detailed scene or tap a normal arrow on each pending axis to check manually. The first step may go either way.'
    : !stick.FovX ? 'Camera field of view unavailable. Use the arrows to center the building.'
    : stick.Wide ? box ? 'Click the building to move it into telephoto view. The green box shows where telephoto is aimed. Keep the entire path clear and away from the Sun.'
      : 'Lens registration unavailable. Switch to telephoto to center the building.'
    : 'Click or tap the feature to center it with fine movements. Check the crosshair before saving.'
  return <section className="landmark-panel">
    <h2>Target a landmark · {stick.Wide ? 'Wide view' : 'Telephoto'}</h2>
    <Bearing view={stick.View}/>
    {stick.RotationChecked && <p className="landmark-clearance">{stick.RotationShift
      ? 'Startup check passed. The base moved 3° away from its rotation limit.'
      : 'Startup check passed. The base had 0.30° of clearance on both sides.'}</p>}
    {ask === 'checking' && <p className="landmark-hint" role="status">{stick.Referencing
      ? 'Checking motor references. Only axes missing a reference will move to their limits.'
      : stick.CheckingRotation
      ? 'Checking base rotation in both directions. The base may move away from a rotation limit.'
      : stick.LiftPaused
      ? 'Lift paused. The lenses will resume moving automatically once live video and motor positions are verified.'
      : stick.RaisingTo > 0
      ? 'Raising to approximate horizontal · ' + Math.max(0, stick.RaisingTo - stick.Pitch).toFixed(1) + '° remaining. Direction checks follow.'
      : 'Preparing the wide view and checking motor directions.'} Keep the preview open and watch the mount.</p>}
    {!ask && <p className="landmark-hint">{hint}</p>}
    <div className="landmark-preview">
      {showingBefore ? <img src={previousUrl} alt="View before the joystick step"/> : preview?.revision === revision ? <img src={preview.src} alt="Live DWARF view"/> : <span>Waiting for a fresh camera view…</span>}
      {canCenter && preview && <button type="button" className="landmark-aim" aria-label={stick.Wide ? 'Move to this point and switch to telephoto' : 'Center the selected point'} title={stick.Wide ? 'Click to move and switch to telephoto' : 'Click the building to center it'} onClick={e => {
        if (!e.detail) return
        const rect = e.currentTarget.getBoundingClientRect()
        void command('center', { X: (e.clientX - rect.left) / rect.width, Y: (e.clientY - rect.top) / rect.height, Frame: preview.id })
      }}/>}
      {box && preview?.revision === revision && <span className="landmark-footprint" aria-hidden="true" style={{
        left: (box.X - box.Width / 2) * 100 + '%', top: (box.Y - box.Height / 2) * 100 + '%',
        width: box.Width * 100 + '%', height: box.Height * 100 + '%',
      }}/>}
      {showingBefore && <strong className="landmark-before">Before step</strong>}
      {!stick.Wide && preview?.revision === revision && <span className="landmark-reticle" aria-hidden="true"/>}
    </div>
    {ask === 'centering' && <p role="status">{stick.Wide ? 'Moving to the selected point, then switching to telephoto…' : 'Centering the selected point…'} Keep the preview open.</p>}
    <div className="dwarf-camera-controls">
      <button type="button" onClick={stop}>Stop joystick</button>
      {previousUrl && (ask === 'horizontal' || ask === 'vertical') && <button type="button" onClick={() => setCompare(!compare)}>{showingBefore ? 'Show live view' : 'Show before step'}</button>}
      <button type="button" disabled={!ready || !!ask} onClick={() => command(stick.Wide ? 'tele' : 'wide')}>{stick.Wide ? 'Use telephoto' : 'Find in wide view'}</button>
      {!stick.Referencing && <span>Rotation {stick.Rotation.toFixed(4)} · Pitch {stick.Pitch.toFixed(4)}</span>}
    </div>
    {error && <p role="alert" className="error">{error}</p>}
    {ask === 'centering' || ask === 'checking' ? null : ask === 'lifting' ? <p>Raising into the tracking range. Keep the path clear and watch the camera.</p> : <>
      {ask === 'recheck' ? <p role="status">Telephoto movement disagreed with the wide preview. Recheck both directions in wide view before continuing.</p> : ask ? <>
        <p>The camera frames didn’t give a consistent direction. Compare the views. Which way did the stationary scene shift? If unsure, repeat the checks with a detailed, well-lit view.</p>
        <div className="dwarf-camera-controls">
          {(ask === 'horizontal' ? ['left', 'right'] : ['up', 'down']).map(side =>
            <button type="button" key={side} disabled={!ready || showingBefore} onClick={() => command('shift-' + side)}>Scene moved {side}</button>)}
        </div>
      </> : <div className="landmark-steering">
        <div className="landmark-pad" role="group" aria-label="Joystick" onKeyDown={e => {
          const key = directions.find(([name]) => 'arrow' + name === e.key.toLowerCase())
          if (key) { e.preventDefault(); if (!e.repeat) void command(key[0]) }
        }}>
          {directions.map(([action, symbol]) => <button key={action} type="button" style={{ gridArea: action }}
            disabled={!ready} aria-label={'Nudge ' + action} onClick={() => command(action)}>{symbol}</button>)}
        </div>
        <div>
          <label><input type="checkbox" checked={fine} onChange={e => setFine(e.target.checked)}/> Fine steps</label>
          {fine && !!stick.FineDegrees && <p>{stick.FineDegrees.toFixed(4)}° per tap · about {(stick.View.Distance * Math.tan(stick.FineDegrees * Math.PI / 180)).toFixed(2)} m at the landmark. Use telephoto to see small changes.</p>}
          <p>Tap once per step.{!axesKnown && ' The first step on a pending axis may move either way.'}</p>
          <p aria-live="polite">Horizontal {stick.AzFromWide ? 'verified in wide view' : stick.ShiftX ? 'auto-detected' : stick.AzSign ? 'confirmed' : 'pending'} · Vertical {stick.ElFromWide ? 'verified in wide view' : stick.ShiftY ? 'auto-detected' : stick.ElSign ? 'confirmed' : 'pending'}</p>
        </div>
      </div>}
      {recheckWide
        ? <button type="button" disabled={!ready} onClick={() => command('check')}>Recheck in wide view</button>
        : <button type="button" disabled={!ready} onClick={() => command('reset')}>Repeat direction checks</button>}
      {stick.Wide && !!box && !axesKnown && <button type="button" disabled={!ready} onClick={() => command('check')}>Retry automatic checks</button>}
      <p>Center the specified feature on the telephoto crosshair before saving. Save and raise moves vertically up to the minimum tracking elevation.</p>
      <div className="dwarf-camera-controls">
        <button type="button" disabled={!ready || !axesKnown || stick.Wide} onClick={() => command('save')}>Save centered landmark</button>
        {stick.CanLift && <button type="button" disabled={!ready || !axesKnown || stick.Wide} onClick={() => command('lift')}>Save and raise</button>}
      </div>
    </>}
  </section>
}
