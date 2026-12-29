import { PlaneTracking } from "./PlaneTracking"
import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'

export type DwarfPointingInput = { azimuth: string; elevation: string }

export function dwarfPointingValues(pointing: DwarfPointingInput) {
  return {
    azimuth_deg: pointing.azimuth === '' ? undefined : Number(pointing.azimuth),
    elevation_deg: pointing.elevation === '' ? undefined : Number(pointing.elevation),
  }
}

type AngleSource = 'manual' | 'dwarf_gyro'
type CameraSnapshot = {
  captured_at: string
  lens: 'tele' | 'wide'
  exposure_ms?: number
  exposure_preset_ms?: number
  exposure_mode?: string
  gain?: number
  gain_preset?: number
  gain_mode?: string
  focus_position?: number
  azimuth_deg?: number
  elevation_deg?: number
  azimuth_source?: AngleSource
  elevation_source?: AngleSource
  battery_percent?: number
  camera_temperature_c?: number
  width?: number
  height?: number
  horizontal_fov_deg?: number
  vertical_fov_deg?: number
  shooting_mode_id?: number
  last_calibration?: { azimuth_deg?: number; elevation_deg?: number }
  motor_positions?: { rotation?: number; pitch?: number }
  gyro?: { roll_deg?: number; pitch_deg?: number; yaw_deg?: number }
  camera_settings?: { name: string; label?: string; value: unknown }[]
  errors?: string[]
}
type SnapshotResponse = { snapshot: CameraSnapshot; filename: string }

const formatNumber = new Intl.NumberFormat(undefined, { maximumFractionDigits: 3 })
function valueText(value: number | undefined, unit = '') {
  return value === undefined ? '—' : formatNumber.format(value) + unit
}
function angleText(value: number | undefined, source?: AngleSource) {
  const suffix = source === 'manual' ? ' (manual)' : source === 'dwarf_gyro' ? ' (DWARF gyro)' : ''
  return valueText(value, '°') + suffix
}

function DwarfConnection() {
  const [host, setHost] = useState('')
  const [lens, setLens] = useState('tele')
  const [message, setMessage] = useState('')
  const [saving, setSaving] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    fetch('/api/v1/settings', { signal: controller.signal }).then(async response => {
      if (!response.ok) throw new Error()
      const settings = await response.json()
      setHost(settings.dwarf?.host ?? '')
      setLens(settings.dwarf?.camera ?? 'tele')
    }).catch(() => {
      if (!controller.signal.aborted) setMessage('Could not load DWARF connection settings.')
    })
    return () => controller.abort()
  }, [])

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setSaving(true)
    setMessage('')
    try {
      const response = await fetch('/api/v1/settings')
      if (!response.ok) throw new Error()
      const settings = await response.json()
      const saved = await fetch('/api/v1/settings', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...settings, dwarf: { ...settings.dwarf, host: host.trim(), camera: lens } }),
      })
      if (!saved.ok) throw new Error()
      setMessage('DWARF connection settings saved.')
    } catch {
      setMessage('Could not save DWARF connection settings.')
    } finally {
      setSaving(false)
    }
  }

  return <details>
    <summary>DWARF connection</summary>
    <form className="dwarf-camera-controls" onSubmit={save}>
      <label>Camera IP address or hostname<input value={host} onChange={event => setHost(event.currentTarget.value)} required/></label>
      <label>Lens<select value={lens} onChange={event => setLens(event.currentTarget.value)}>
        <option value="tele">Telephoto</option><option value="wide">Wide angle</option>
      </select></label>
      <button type="submit" disabled={saving || !host.trim()}>Save connection</button>
      {message && <span role="status">{message}</span>}
    </form>
  </details>
}

export function DwarfCamera({ pointing, onPointingChange, tracking, showConnection }: {
  pointing: DwarfPointingInput
  onPointingChange: (pointing: DwarfPointingInput) => void
  tracking?: boolean
  showConnection?: boolean
}) {
  const [result, setResult] = useState<SnapshotResponse>()
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const snapshot = result?.snapshot

  async function fetchSettings(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setLoading(true)
    setError('')
    try {
      const response = await fetch('/api/v1/dwarf/snapshot', {
        method: 'POST',
        headers: {'Content-Type': 'application/json'},
        body: JSON.stringify(dwarfPointingValues(pointing)),
      })
      if (!response.ok) throw new Error((await response.text()).trim() || 'Could not read the DWARF.')
      setResult(await response.json() as SnapshotResponse)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not read the DWARF.')
    } finally {
      setLoading(false)
    }
  }

  return <section className="dwarf-camera">
    {!showConnection && <h2>DWARF camera</h2>}
    {showConnection ? <PlaneTracking/> : <p><a href="#landmark">Target a landmark with the DWARF camera</a></p>}
    {showConnection && <h2>Camera settings</h2>}
    <form className="dwarf-camera-controls" onSubmit={fetchSettings}>
      <button type="submit" disabled={loading}>{loading ? 'Reading camera…' : 'Read and save camera settings'}</button>
      <label>Manual azimuth (°)<input type="number" min="0" max="360" step="any" value={pointing.azimuth} disabled={tracking}
        onChange={event => onPointingChange({...pointing, azimuth: event.currentTarget.value})}/></label>
      <label>Manual elevation (°)<input type="number" min="-90" max="90" step="any" value={pointing.elevation} disabled={tracking}
        onChange={event => onPointingChange({...pointing, elevation: event.currentTarget.value})}/></label>
    </form>
    <p className="muted">Optional manual angles apply to a fixed camera position. Live DWARF recordings also save timestamped readings.</p>
    {showConnection && <DwarfConnection/>}
    {error && <p className="error" role="alert">{error}</p>}
    {snapshot && result && <>
      <div className="dwarf-camera-controls">
        <time dateTime={snapshot.captured_at}>{new Date(snapshot.captured_at).toLocaleString()}</time>
        <span>{snapshot.lens === 'wide' ? 'Wide-angle lens' : 'Telephoto lens'}</span>
        <a download={result.filename} href={'data:application/json;charset=utf-8,' + encodeURIComponent(JSON.stringify(snapshot, null, 2))}>Download JSON</a>
      </div>
      <dl className="dwarf-camera-values">
        <div><dt>Shutter time</dt><dd>{valueText(snapshot.exposure_ms, ' ms')}{snapshot.exposure_mode ? ` (${snapshot.exposure_mode})` : ''}</dd></div>
        {snapshot.exposure_preset_ms !== undefined && <div><dt>Shutter preset</dt><dd>{valueText(snapshot.exposure_preset_ms, ' ms')}</dd></div>}
        <div><dt>Gain</dt><dd>{valueText(snapshot.gain)}{snapshot.gain_mode ? ` (${snapshot.gain_mode})` : ''}</dd></div>
        {snapshot.gain_preset !== undefined && <div><dt>Gain preset</dt><dd>{valueText(snapshot.gain_preset)}</dd></div>}
        <div><dt>Focus position</dt><dd>{valueText(snapshot.focus_position)}</dd></div>
        <div><dt>Azimuth</dt><dd>{angleText(snapshot.azimuth_deg, snapshot.azimuth_source)}</dd></div>
        <div><dt>Elevation</dt><dd>{angleText(snapshot.elevation_deg, snapshot.elevation_source)}</dd></div>
        <div><dt>Battery</dt><dd>{valueText(snapshot.battery_percent, '%')}</dd></div>
        <div><dt>Sensor temperature</dt><dd>{valueText(snapshot.camera_temperature_c, ' °C')}</dd></div>
        {snapshot.width && snapshot.height && <div><dt>Resolution</dt><dd>{snapshot.width} × {snapshot.height}</dd></div>}
        {snapshot.horizontal_fov_deg !== undefined && snapshot.vertical_fov_deg !== undefined &&
          <div><dt>Field of view</dt><dd>{valueText(snapshot.horizontal_fov_deg, '°')} × {valueText(snapshot.vertical_fov_deg, '°')}</dd></div>}
      </dl>
      {snapshot.errors?.length ? <ul className="muted" role="status">{snapshot.errors.map(message => <li key={message}>{message}</li>)}</ul> : null}
      {(snapshot.camera_settings?.length || snapshot.last_calibration || snapshot.motor_positions || snapshot.gyro || snapshot.shooting_mode_id !== undefined) ?
        <details><summary>More camera readings</summary>
          <dl className="dwarf-camera-values">
            {snapshot.camera_settings?.map((setting, index) =>
              <div key={index}><dt>{setting.name}</dt><dd>{setting.label || String(setting.value)}</dd></div>)}
            {snapshot.shooting_mode_id !== undefined && <div><dt>Shooting mode ID</dt><dd>{snapshot.shooting_mode_id}</dd></div>}
            {snapshot.last_calibration && <div><dt>Last calibration (azimuth / elevation)</dt><dd>{valueText(snapshot.last_calibration.azimuth_deg, '°')} / {valueText(snapshot.last_calibration.elevation_deg, '°')}</dd></div>}
            {snapshot.motor_positions && <div><dt>Motor positions (rotation / pitch)</dt><dd>{valueText(snapshot.motor_positions.rotation)} / {valueText(snapshot.motor_positions.pitch)}</dd></div>}
            {snapshot.gyro && <div><dt>Gyro (roll / pitch / yaw)</dt><dd>{valueText(snapshot.gyro.roll_deg, '°')} / {valueText(snapshot.gyro.pitch_deg, '°')} / {valueText(snapshot.gyro.yaw_deg, '°')}</dd></div>}
          </dl>
        </details> : null}
    </>}
  </section>
}
