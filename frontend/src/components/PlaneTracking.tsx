import { createContext, useContext, useEffect, useRef, useState } from 'react'
import { LandmarkSetup, LandmarkJoystick, readLandmark } from './LandmarkJoystick'
import type { Landmark, Stick } from './LandmarkJoystick'
import type { FormEvent, ReactNode } from 'react'
import { trackingJob, useTrackingSounds, type TrackingStatus } from './useTrackingSounds'
import { useAircraftMetadata } from '../useFlightTraces'

type Alignment = {
  At: string; Latitude: number; Longitude: number; Height: number
  Landmark?: Landmark; Aircraft?: string[]; Stars: number; MaxError: number; AzOffset: number; ElOffset: number; AzScale: number; ElScale: number
}
type SavedPosition = {Host: string; Camera: Landmark; Target: Landmark; Fit?: Alignment}
type Prediction = {Latitude: number; Longitude: number; Height: number; TrackDeg: number; SpeedKnots: number; Seconds: number; Source: string}
type Target = {ICAO: string; Callsign: string; Distance: number; Elevation: number; Age: number; SearchOnly: boolean; Prediction?: Prediction}
type Candidate = Target & {Rank: number; Reason: string}
type State = TrackingStatus & {
  SavedPosition?: SavedPosition; CanReuse: boolean; Candidates?: Candidate[]
  Joystick?: Stick; Alignment?: Alignment; Started: string
  VerifiedMotors?: { rotation: number; pitch: number }
  CameraSite?: { Latitude: number; Longitude: number; Height: number }
  Target: Target & { AimDistance: number; Azimuth: number; PressureAltitude: boolean }
  Camera: { Azimuth: number; Elevation: number }
}
type Capture = {
  ID: string; Start: string; Test: boolean; Status: string; Error: string; Reason: string; ICAO: string
  Files: { Name: string; Job: string; Result?: { Session: string; NoTracks: boolean } }[] | null
}
const base = '/api/v1/dwarf/'
const fields = [
  ['Latitude', 'Latitude (°)', -90, 90], ['Longitude', 'Longitude (°)', -180, 180],
  ['Height', 'Camera altitude (m)', -500, 9000], ['MinElevation', 'Min elevation (°)', 0, 88, 10],
  ['MaxElevation', 'Max elevation (°)', 1, 89, 80], ['AzOffset', 'Azimuth offset (°)', -360, 360, 0],
  ['ElOffset', 'Elevation offset (°)', -360, 360, 0], ['LeadSeconds', 'Aim ahead (s)', 0, 3, 0.5],
  ['MaxAge', 'Max recording fix age (s)', 1, 10, 3],
  ['PredictionSeconds', 'Max search fix age (s)', 0, 10, 10],
] as const

// Share the existing status poll with the sound cues while viewing other pages.
function usePlaneStatus(visible: boolean, mapVisible: boolean) {
  const [state, setState] = useState<State>()
  const [clips, setClips] = useState<Capture[]>([])
  const [offline, setOffline] = useState(false)
  const sounds = useTrackingSounds(state, offline)
  const polling = visible || mapVisible || !!trackingJob(state) || (!state && !offline)
  useEffect(() => {
    if (!polling) return
    const controller = new AbortController()
    const signal = controller.signal
    let timer: number
    let delay = 1000
    async function refresh() {
      try {
        const request = AbortSignal.any([signal, AbortSignal.timeout(4000)])
        const [status, downloads] = await Promise.all((visible ? ['autotrack', 'downloads'] : ['autotrack']).map(async path => {
          const r = await fetch(base + path, { signal: request })
          if (!r.ok) throw new Error()
          return r.json()
        }))
        setState(status)
        delay = visible && status.Running && status.Joystick ? 350 : mapVisible && trackingJob(status) ? 500 : 1000
        if (downloads) setClips(downloads.items)
        setOffline(false)
      } catch {
        if (!signal.aborted) setOffline(true)
      } finally {
        if (!signal.aborted) timer = window.setTimeout(refresh, delay)
      }
    }
    void refresh()
    return () => { controller.abort(); window.clearTimeout(timer) }
  }, [visible, mapVisible, polling])

  return {state, setState, clips, offline, sounds}
}

const PlaneStatus = createContext<ReturnType<typeof usePlaneStatus> | null>(null)

export function PlaneStatusProvider({visible, mapVisible, children}: {visible: boolean; mapVisible: boolean; children: ReactNode}) {
  const value = usePlaneStatus(visible, mapVisible)
  const {state, setState} = value
  const [ask, setAsk] = useState(true)
  const saved = state?.SavedPosition
  // Ask once per app load, never immediately after saving a new landmark.
  useEffect(() => {
    if (state && (state.Running || !saved?.Fit)) setAsk(false)
  }, [state, saved])
  return <PlaneStatus.Provider value={value}>
    {children}
    {ask && saved?.Fit && state && !state.Running && <PositioningDialog saved={saved} canReuse={state.CanReuse}
      dismiss={() => setAsk(false)} onChoice={next => { setAsk(false); setState(next) }}/>}
  </PlaneStatus.Provider>
}

function PositioningDialog({saved, canReuse, onChoice, dismiss}: {
  saved: SavedPosition; canReuse: boolean; onChoice: (state: State) => void; dismiss: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    return () => dialog.close()
  }, [])
  async function choose(Choice: 'new' | 'reuse') {
    setPending(true)
    try {
      const response = await fetch(base + 'autotrack/positioning', {
        method: 'POST', headers: {'Content-Type': 'application/json', 'X-TrackFlights-Action': 'autotrack'},
        body: JSON.stringify({Choice, At: saved.Fit!.At}),
      })
      if (!response.ok) throw Error((await response.text()).trim())
      onChoice(await response.json())
      location.hash = 'landmark'
    } catch (e) {
      setPending(false)
      setError(e instanceof Error ? e.message : 'Unable to load positioning')
    }
  }
  return <dialog ref={ref} className="position-dialog" aria-labelledby="position-title" onCancel={e => {e.preventDefault(); if (!pending) dismiss()}}>
    <p className="eyebrow">DWARF · True north and elevation</p>
    <h2 id="position-title">Use saved positioning?</h2>
    <p className="muted">{saved.Host} · Saved {new Date(saved.Fit!.At).toLocaleString()}</p>
    <dl>{[saved.Camera, saved.Target].map((point, i) => <div key={i}>
      <dt>{i ? 'Target' : 'Camera'}</dt>
      <dd>{point.Latitude.toFixed(6)}°, {point.Longitude.toFixed(6)}° · <strong>{point.Height} m</strong></dd>
    </div>)}</dl>
    <p>{canReuse ? 'Use the saved alignment only if the base has stayed in place and the DWARF has not restarted or rehomed.'
      : 'This alignment is expired or invalid. Position the camera again to update true north and elevation.'}</p>
    <p>New positioning resets the alignment and keeps both locations and heights.</p>
    {error && <p className="error" role="alert">{error}</p>}
    <div className="landmark-actions">
      <button disabled={pending} onClick={() => void choose('new')}>New positioning</button>
      <button disabled={pending || !canReuse} onClick={() => void choose('reuse')}>Use saved positioning</button>
      <button disabled={pending} onClick={dismiss}>Later</button>
    </div>
  </dialog>
}

function aircraftName(aircraft: Pick<Candidate, 'ICAO' | 'Callsign'>, metadata: ReturnType<typeof useAircraftMetadata>) {
  const registration = metadata.get(aircraft.ICAO)?.registration?.trim()
  const callsign = aircraft.Callsign?.trim()
  return [...new Set([callsign, registration].filter(value => value && value !== aircraft.ICAO))].join(' · ')
}

function TargetOrder({rows = [], metadata}: {rows?: Candidate[]; metadata: ReturnType<typeof useAircraftMetadata>}) {
  return <section className="target-order" aria-labelledby="target-order-title">
    <h3 id="target-order-title">Aircraft in target order <span>({rows.length})</span></h3>
    {!rows.length ? <p className="muted">Waiting for aircraft reports…</p> : <>
      <p className="muted">Fresh fixes first, then predicted searches. Each group is sorted by current range. Unranked aircraft are excluded.</p>
      <div className="target-scroll" tabIndex={0}><table>
        <thead><tr><th>#</th><th>Aircraft</th><th>Range</th><th>Elevation</th><th>Camera decision</th></tr></thead>
        <tbody>{rows.map(row => {
          const name = aircraftName(row, metadata)
          return <tr key={row.ICAO} className={row.Rank === 1 ? 'first-target' : ''}>
            <td>{row.Rank || '—'}</td>
            <th scope="row">{name || row.ICAO}{name && <small>{row.ICAO}</small>}</th>
            <td>{row.Distance > 0 ? (row.Distance / 1000).toFixed(2) + ' km' : '—'}</td>
            <td>{row.Distance > 0 ? row.Elevation.toFixed(1) + '°' : '—'}</td>
            <td>{row.Reason}{row.Prediction && <small>{row.SearchOnly && 'Search only · '}{row.Prediction.Source} · {row.Age.toFixed(1)} s since fix</small>}</td>
          </tr>
        })}</tbody>
      </table></div>
    </>}
  </section>
}

export function useCameraRay() {
  const {state, offline} = useContext(PlaneStatus)!
  if (offline || !state?.CameraSite || !trackingJob(state) || !state.Target?.ICAO) return
  const {Latitude, Longitude, Height} = state.CameraSite
  const {ICAO, Callsign, Azimuth, Elevation, AimDistance} = state.Target
  if (![Latitude, Longitude, Height, Azimuth, Elevation, AimDistance].every(Number.isFinite) ||
      Math.abs(Latitude) > 90 || Math.abs(Longitude) > 180 || Math.abs(Elevation) > 90 || AimDistance <= 0) return
  return {
    latitude: Latitude, longitude: Longitude, height: Height,
    azimuth: Azimuth, elevation: Elevation, distance: AimDistance,
    icao: ICAO, name: (state.Target.SearchOnly ? 'Estimated · ' : '') + (Callsign?.trim() || ICAO), recording: state.Recording,
  }
}

export type CameraRay = NonNullable<ReturnType<typeof useCameraRay>>

export function PlaneTracking() {
  const {state, setState, clips, offline, sounds} = useContext(PlaneStatus)!
  useEffect(() => {
    if (location.hash === '#landmark') document.getElementById('landmark')?.scrollIntoView()
  }, [])
  const [site, setSite] = useState<Record<string, number>>({})
  const [landmarkTarget, setLandmarkTarget] = useState<Landmark>()
  const [levelPitch, setLevelPitch] = useState<number>()
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const [travelClear, setTravelClear] = useState(false)
  const [ignoreStartLimits, setIgnoreStartLimits] = useState(false)
  const [useAlignment, setUseAlignment] = useState(true)
  const [setupRevision, setSetupRevision] = useState(0)
  const alignment = state?.Alignment
  const aligned = Boolean(alignment && useAlignment)
  const landmarkAligned = aligned && !!alignment?.Landmark
  const [motors, setMotors] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    const signal = controller.signal
    fetch('/api/v1/settings', { signal }).then(r => r.json()).then(({ flight, dwarf }) => {
      setSite({ Latitude: flight.latitude, Longitude: flight.longitude })
      const point = dwarf?.landmark
      if (point) setLandmarkTarget({ Latitude: point.latitude, Longitude: point.longitude, Height: point.height })
      if (dwarf?.horizontal && dwarf.horizontal.host === dwarf.host) setLevelPitch(dwarf.horizontal.pitch)
    }).catch(() => {})
    return () => controller.abort()
  }, [])

  async function action(path: string, body = {}) {
    if (path === 'autotrack/stop') sounds.listen('')
    setPending(true)
    setError('')
    try {
      const r = await fetch(base + path, {
        method: 'POST', headers: { 'Content-Type': 'application/json', 'X-TrackFlights-Action': 'autotrack' },
        body: JSON.stringify(body),
      })
      if (!r.ok) throw new Error((await r.text()).trim())
      if (path === 'autotrack/start') {
        const started: State = await r.json()
        setState({...started, SavedPosition: state?.SavedPosition})
        sounds.listen(trackingJob(started))
        if (trackingJob(started)) document.getElementById('landmark')?.scrollIntoView()
        setTravelClear(false)
        setIgnoreStartLimits(false)
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Camera command failed')
    } finally { setPending(false) }
  }
  function start(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const button = (e.nativeEvent as SubmitEvent).submitter?.id
    const alignOnly = button === 'align-stars'
    const dayAlign = button === 'align-aircraft'
    let landmark: Landmark | undefined
    if (button === 'align-landmark') {
      if (!travelClear || !form.has('confirmed')) {
        setError('Confirm the camera site, level base and clear travel before opening the live view.')
        return
      }
      try { landmark = readLandmark(e.currentTarget).Landmark }
      catch (err) { setError(err instanceof Error ? err.message : 'Check landmark'); return }
    }
    const calibrating = alignOnly || dayAlign || !!landmark
    if (calibrating) setUseAlignment(true)
    else sounds.prepare()
    void action('autotrack/start', {
      ...Object.fromEntries(fields.map(([key]) => [key, Number(form.get(key))])),
      Confirmed: form.has('confirmed'), MotorFeedback: motors && !calibrating, AutoDirections: !!landmark, AutoHome: !!landmark,
      LevelPitch: landmark && form.has('raiseToLevel') ? levelPitch : undefined,
      AlignOnly: alignOnly, DayAlign: dayAlign, Landmark: landmark, VideoLag: dayAlign ? Number(form.get('VideoLag')) : 0,
      UseSky: aligned && !calibrating, TravelClear: (calibrating || motors) && travelClear,
      IgnoreStartLimits: landmarkAligned && !calibrating && ignoreStartLimits,
      AzScale: Number(form.get('AzScale')), ElScale: Number(form.get('ElScale')),
    })
  }
  const busy = pending || state?.Running
  const [review, setReview] = useState(false)
  const saved = state?.SavedPosition
  const target = state?.Target
  const prediction = target?.Prediction
  // Resolve display names separately so a database delay cannot hold up
  // status updates or affect which local aircraft the mount selects.
  const addresses = new Set(state?.Candidates?.map(row => row.ICAO))
  if (target?.ICAO) addresses.add(target.ICAO)
  const metadata = useAircraftMetadata(Array.from(addresses, icao => ({icao})))
  const joystick = state?.Running && state.Joystick
  return <section className="plane-tracking" id="landmark">
    <div className="dwarf-camera-controls">
      <strong role="status">{state?.State ?? 'Checking status…'}</strong>
      {state?.ShutterMS === 5 && <span>5 ms verified</span>}
      {state?.Locked && <span>Airplane lock</span>}
      {state?.Recording && <span>Recording {Math.max(0, Math.floor((Date.now() - Date.parse(state.Started)) / 1000))} s</span>}
      {(state?.Running || offline) && <button type="button" disabled={pending} onClick={() => action('autotrack/stop')}>{state?.HomeOnly || state?.AlignOnly || state?.DayAlign || state?.Joystick ? 'Stop calibration' : 'Stop tracking'}</button>}
    </div>
    {offline && <p role="alert">Backend unavailable. Check the camera directly.</p>}
    {(error || state?.Error) && <p className="error" role="alert">{error || state?.Error}</p>}
    {joystick && <LandmarkJoystick key={state.Job} job={state.Job} stick={joystick} offline={offline || pending} stop={() => void action('autotrack/stop')}/>}
    {target?.ICAO && <dl className="dwarf-camera-values">
      <div><dt>Intended aircraft</dt><dd>{aircraftName(target, metadata)} {target.ICAO}</dd></div>
      <div><dt>Slant range</dt><dd>{(target.Distance / 1000).toFixed(2)} km</dd></div>
      <div><dt>Fix age</dt><dd>{target.Age.toFixed(1)} s {target.PressureAltitude && '· pressure altitude'}</dd></div>
      {prediction && <>
        <div><dt>Predicted aim point</dt><dd>{prediction.Latitude.toFixed(5)}°, {prediction.Longitude.toFixed(5)}° · {Math.round(prediction.Height)} m</dd></div>
        <div><dt>Ground track and speed</dt><dd>{prediction.TrackDeg.toFixed(1)}° · {Math.round(prediction.SpeedKnots)} kt · {prediction.Source}</dd></div>
        <div><dt>Time from fix to aim</dt><dd>{prediction.Seconds.toFixed(1)} s{target.SearchOnly && ' · Search only'}</dd></div>
      </>}
      <div><dt>Aim (az / el)</dt><dd>{target.Azimuth.toFixed(1)}° / {target.Elevation.toFixed(1)}°</dd></div>
      <div><dt>Camera (az / el)</dt><dd>{state?.Camera.Azimuth.toFixed(1)}° / {state?.Camera.Elevation.toFixed(1)}°</dd></div>
    </dl>}
    {trackingJob(state) && !offline && <TargetOrder rows={state?.Candidates} metadata={metadata}/>}
    {saved?.Fit && !busy && <>
      <button type="button" className="position-review" onClick={() => setReview(true)}>Review saved positioning</button>
      {review && <PositioningDialog saved={saved} canReuse={!!state?.CanReuse} dismiss={() => setReview(false)}
        onChoice={next => { setReview(false); setUseAlignment(true); setIgnoreStartLimits(false); setSetupRevision(n => n + 1); setState(next) }}/>}
    </>}
    <form onSubmit={start} hidden={!!joystick}>
      <LandmarkSetup key={setupRevision} target={saved?.Target ?? landmarkTarget} busy={!!busy} disabled={!travelClear || !!busy || offline || !state}
        siteFields={fields.slice(0, 3).map(([name, label, min, max]) =>
          <label key={name}>{label}<input required disabled={busy} type="number" step="any" name={name} min={min} max={max}
            defaultValue={name === 'Height' || name === 'Latitude' || name === 'Longitude' ? (alignment?.[name] ?? saved?.Camera[name] ?? site[name]) : site[name]}/></label>)}>
        {levelPitch && <label><input type="checkbox" name="raiseToLevel" defaultChecked disabled={busy}/>
          Raise the lenses to approximate horizontal before checking directions (saved motor pitch {levelPitch}°, up to 75° of upward travel).</label>}
        <label className="travel-clearance"><input type="checkbox" checked={travelClear} disabled={busy} onChange={e => setTravelClear(e.target.checked)}/> Full rotation and tilt are clear and the entire path is away from the Sun.</label>
        <label><input type="checkbox" name="confirmed" required disabled={busy}/> I confirmed the camera site and level base. For tracking, the camera is still aligned.</label>
      </LandmarkSetup>
      <h3>Motor calibration</h3>
      <p>Auto-calibration homes only axes missing their reference (−14520). It can move beyond the tracking limits. Keep the mount clear of cables and obstructions, and away from the Sun throughout its travel.</p>
      <div className="dwarf-camera-controls">
        <button type="button" disabled={!travelClear || busy || offline || !state}
          onClick={() => action('autotrack/start', { HomeOnly: true, TravelClear: travelClear })}>Calibrate motors</button>
      </div>
      {state?.VerifiedMotors && <p>Verified motor readings at calibration · Rotation {state.VerifiedMotors.rotation.toFixed(4)} · Pitch {state.VerifiedMotors.pitch.toFixed(4)}</p>}
      <h2>Nearest plane</h2>
      <p>Live SDR · Airplane Auto Capture · Telephoto · 1/200 s</p>
      <label><input type="checkbox" name="trackingSounds" checked={sounds.checked}
        onChange={e => sounds.toggle(e.target.checked)}/> Tracking sounds · low boing every 3 s while searching, high boing every 1 s on airplane lock</label>
      {sounds.unavailable && <p role="status">Browser audio is unavailable. Enable sound in this tab and try again.</p>}
      <h3>True north and elevation</h3>
      <p>Level the base, check the camera site and confirm full travel above. At night, aim at a clear star field 20–70° above the horizon.</p>
      <p>By day, use referenced motors and live local SDR. Aim the wide camera at a clear flight path 20–65° above the horizon. Keep it at least 45° away from the Sun and supervise throughout. After two aircraft agree, the mount takes small steps on both axes and checks a third aircraft. Allow up to 30 minutes.</p>
      {alignment && <>
        <p>Aligned {new Date(alignment.At).toLocaleString()} · {alignment.Landmark ? <>Centered landmark · {alignment.Landmark.Latitude}°, {alignment.Landmark.Longitude}° · {alignment.Landmark.Height} m</> : <>{alignment.Aircraft ? 'SDR aircraft ' + alignment.Aircraft.join(', ') : alignment.Stars + ' star matches'} · maximum disagreement {alignment.MaxError.toFixed(3)}°</>}</p>
        <p>Azimuth = {alignment.AzScale} × rotation + ({alignment.AzOffset.toFixed(3)}°) · Elevation = {alignment.ElScale} × pitch + ({alignment.ElOffset.toFixed(3)}°)</p>
        <label><input type="checkbox" checked={useAlignment} disabled={busy} onChange={e => { setUseAlignment(e.target.checked); setIgnoreStartLimits(false) }}/> Use {alignment.Landmark ? 'landmark' : 'verified'} alignment for tracking. Realign after moving or restarting the camera.</label>
      </>}
      <div className="dwarf-camera-controls">{fields.slice(3).map(([name, label, min, max, initial]) =>
        (!aligned || (name !== 'AzOffset' && name !== 'ElOffset')) && <label key={name}>{label}<input required disabled={busy} type="number" step="any" name={name} min={min} max={max} defaultValue={initial}/></label>)}</div>
      <p className="muted">The camera predicts motion from ADS-B or recent positions. If a fix gets too old for recording, it can keep searching up to the maximum search age measured from the fix. Set search age to 0 to disable this extra time.</p>
      <details>
        <summary>Daytime video timing</summary>
        <label>Wide stream delay (s) <input name="VideoLag" type="number" step="0.01" min="0" max="2" defaultValue="0.25" required disabled={busy}/></label>
        <p>Synchronize the SDR and camera computer clocks. Adjust for measured stream delay if available. Aim ahead applies only during tracking.</p>
      </details>
      {!aligned && <p><label><input type="checkbox" checked={motors} disabled={busy} onChange={e => setMotors(e.target.checked)}/> Use calibrated motor readings instead of gyro angles</label></p>}
      {!aligned && motors && <>
        <p>With full travel confirmed above, tracking automatically homes missing references at startup. Homing does not establish true north or level. For each axis enter the signed change in degrees divided by the change in motor reading between two known points. Set offset to known angle minus reading × scale.</p>
        <div className="dwarf-camera-controls">
          <label>Rotation scale (°/unit)<input required type="number" step="any" name="AzScale" disabled={busy}/></label>
          <label>Pitch scale (°/unit)<input required type="number" step="any" name="ElScale" disabled={busy}/></label>
        </div>
      </>}
      <p>
        <label><input type="checkbox" name="IgnoreStartLimits" checked={landmarkAligned && ignoreStartLimits} disabled={!landmarkAligned || busy}
          onChange={e => setIgnoreStartLimits(e.target.checked)}/> Ignore starting elevation limits for this run</label>
        <br/>{landmarkAligned
          ? 'When a plane is available, the mount can move vertically into range before aiming. Keep the path clear. Start within 20° of the range and at or above −5°. Aircraft limits and Sun checks stay active.'
          : 'Save a centered landmark and use its alignment to enable this option.'}
      </p>
      <div className="dwarf-camera-controls">
        <button disabled={busy || offline || !state}>Start plane tracking</button>
        <button id="align-aircraft" type="submit" disabled={!travelClear || busy || offline || !state}>Align from aircraft</button>
        <button id="align-stars" type="submit" disabled={!travelClear || busy || offline || !state}>Align from stars</button>
        <button type="button" disabled={busy || offline || !state} onClick={() => action('autotrack/start', { Test: true })}>Run stationary camera test</button>
      </div>
    </form>
    <p className="muted">The test activates Airplane detection, then records about 3 seconds without an app-directed slew. It saves a real video. Both modes download and analyze locally. Stopping leaves queued clips running.</p>
    {clips.length > 0 && <><h2>Camera clips</h2>
      {clips.map(c => <div key={c.ID} className="plane-clip">
        <strong>{c.Test ? 'Stationary test' : c.ICAO}</strong> · {new Date(c.Start).toLocaleString()} · {c.Status} {c.Reason && '· ' + c.Reason}
        {c.Files?.map(f => <div key={f.Name}>{f.Name} {f.Job} {f.Result?.Session} {f.Result?.NoTracks && '· No tracks'}</div>)}
        {c.Error && <p className="error">{c.Error} <button disabled={pending} onClick={() => action('downloads/' + c.ID + '/retry')}>Retry</button></p>}
      </div>)}
    </>}
  </section>
}
