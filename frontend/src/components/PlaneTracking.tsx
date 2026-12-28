import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'

type State = {
  State: string; Error: string; Running: boolean; Test: boolean; ShutterMS: number
  Locked: boolean; Recording: boolean; Started: string; HomeOnly: boolean
  VerifiedMotors?: { rotation: number; pitch: number }
  Target: { ICAO: string; Callsign: string; Distance: number; Azimuth: number; Elevation: number; Age: number; PressureAltitude: boolean }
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
  ['MaxAge', 'Max fix age (s)', 1, 10, 3],
] as const

export function PlaneTracking() {
  const [state, setState] = useState<State>()
  const [site, setSite] = useState<Record<string, number>>({})
  const [clips, setClips] = useState<Capture[]>([])
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const [travelClear, setTravelClear] = useState(false)
  const [motors, setMotors] = useState(false)
  const [offline, setOffline] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    const signal = controller.signal
    fetch('/api/v1/settings', { signal }).then(r => r.json()).then(({ flight }) => {
      setSite({ Latitude: flight.latitude, Longitude: flight.longitude })
    }).catch(() => {})
    let timer: number
    async function refresh() {
      try {
        const [status, downloads] = await Promise.all(['autotrack', 'downloads'].map(async path => {
          const r = await fetch(base + path, { signal })
          if (!r.ok) throw new Error()
          return r.json()
        }))
        setState(status)
        setClips(downloads.items)
        setOffline(false)
      } catch {
        if (!signal.aborted) setOffline(true)
      } finally {
        if (!signal.aborted) timer = window.setTimeout(refresh, 1000)
      }
    }
    void refresh()
    return () => { controller.abort(); window.clearTimeout(timer) }
  }, [])

  async function action(path: string, body = {}) {
    setPending(true)
    setError('')
    try {
      const r = await fetch(base + path, {
        method: 'POST', headers: { 'Content-Type': 'application/json', 'X-TrackFlights-Action': 'autotrack' },
        body: JSON.stringify(body),
      })
      if (!r.ok) throw new Error((await r.text()).trim())
      if (path === 'autotrack/start') {
        setState(await r.json())
        setTravelClear(false)
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Camera command failed')
    } finally { setPending(false) }
  }
  function start(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    void action('autotrack/start', {
      ...Object.fromEntries(fields.map(([key]) => [key, Number(form.get(key))])),
      Confirmed: form.has('confirmed'), MotorFeedback: motors, TravelClear: motors && travelClear,
      AzScale: Number(form.get('AzScale')), ElScale: Number(form.get('ElScale')),
    })
  }
  const busy = pending || state?.Running
  const target = state?.Target
  return <section className="plane-tracking">
    <h2>Nearest plane</h2>
    <p>Live SDR · Airplane Auto Capture · Telephoto · 1/200 s</p>
    <div className="dwarf-camera-controls">
      <strong role="status">{state?.State ?? 'Checking status…'}</strong>
      {state?.ShutterMS === 5 && <span>5 ms verified</span>}
      {state?.Locked && <span>Airplane lock</span>}
      {state?.Recording && <span>Recording {Math.max(0, Math.floor((Date.now() - Date.parse(state.Started)) / 1000))} s</span>}
      {(state?.Running || offline) && <button type="button" disabled={pending} onClick={() => action('autotrack/stop')}>{state?.HomeOnly ? 'Stop calibration' : 'Stop tracking'}</button>}
    </div>
    {offline && <p role="alert">Backend unavailable. Check the camera directly.</p>}
    {(error || state?.Error) && <p className="error" role="alert">{error || state?.Error}</p>}
    {target?.ICAO && <dl className="dwarf-camera-values">
      <div><dt>Intended aircraft</dt><dd>{target.Callsign} {target.ICAO}</dd></div>
      <div><dt>Slant range</dt><dd>{(target.Distance / 1000).toFixed(2)} km</dd></div>
      <div><dt>Fix age</dt><dd>{target.Age.toFixed(1)} s {target.PressureAltitude && '· pressure altitude'}</dd></div>
      <div><dt>Aim (az / el)</dt><dd>{target.Azimuth.toFixed(1)}° / {target.Elevation.toFixed(1)}°</dd></div>
      <div><dt>Camera (az / el)</dt><dd>{state?.Camera.Azimuth.toFixed(1)}° / {state?.Camera.Elevation.toFixed(1)}°</dd></div>
    </dl>}
    <h3>Motor calibration</h3>
    <p>Auto-calibration homes only axes missing their reference (−14520). It can move beyond the tracking limits. Keep the mount clear of cables and obstructions, and away from the Sun throughout its travel.</p>
    <div className="dwarf-camera-controls">
      <label className="travel-clearance"><input type="checkbox" checked={travelClear} disabled={busy} onChange={e => setTravelClear(e.target.checked)}/> Full rotation and tilt are clear</label>
      <button type="button" disabled={!travelClear || busy || offline || !state}
        onClick={() => action('autotrack/start', { HomeOnly: true, TravelClear: travelClear })}>Calibrate motors</button>
    </div>
    {state?.VerifiedMotors && <p>Verified motor readings at calibration · Rotation {state.VerifiedMotors.rotation.toFixed(4)} · Pitch {state.VerifiedMotors.pitch.toFixed(4)}</p>}
    <form onSubmit={start}>
      <p>Check the receiver coordinates against the camera site. Add offsets to the measured angles to align with true north and level. Recheck after moving the mount.</p>
      <div className="dwarf-camera-controls">{fields.map(([name, label, min, max, initial]) =>
        <label key={name}>{label}<input required disabled={busy} type="number" step="any" name={name} min={min} max={max} defaultValue={site[name] ?? initial}/></label>)}</div>
      <p><label><input type="checkbox" checked={motors} disabled={busy} onChange={e => setMotors(e.target.checked)}/> Use calibrated motor readings instead of gyro angles</label></p>
      {motors && <>
        <p>With full travel confirmed above, tracking automatically homes missing references at startup. Homing does not establish true north or level. For each axis enter the signed change in degrees divided by the change in motor reading between two known points. Set offset to known angle minus reading × scale.</p>
        <div className="dwarf-camera-controls">
          <label>Rotation scale (°/unit)<input required type="number" step="any" name="AzScale" disabled={busy}/></label>
          <label>Pitch scale (°/unit)<input required type="number" step="any" name="ElScale" disabled={busy}/></label>
        </div>
      </>}
      <p><label><input type="checkbox" name="confirmed" required disabled={busy}/> I confirmed the site, alignment and unobstructed travel within these limits.</label></p>
      <div className="dwarf-camera-controls">
        <button disabled={busy || offline || !state}>Start plane tracking</button>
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
