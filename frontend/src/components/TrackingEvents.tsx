import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import './objectTracking.css'
import { objectCropURL, useObjectPreview } from './ObjectThumbnail'
import { formatTimestamp, TrackedObjects } from './TrackedObjects'
import { UntrackedDetections } from './UntrackedDetections'

type NamedTrackingObject = {
  id: number
  name: string
  savedDetection?: boolean
  startTimeMs?: number
  durationSeconds?: number
  thumbnailPath?: string
  preview?: {
    sourceFrame?: number
    frameWidth: number
    frameHeight: number
    box: {box_x: number; box_y: number; box_width: number; box_height: number}
  }
}

type TrackingEvent = {
  id: string
  summary: {
    source?: string
    no_tracks?: boolean
    frames?: number
    created_at?: string
    started_at?: string
    tracked_video?: string
    untracked_detection_frames?: number
  } | null
  trackedObjects?: number
  durationSeconds?: number
  savedObjects?: number
  namedObjects?: NamedTrackingObject[]
}
type EventFiles = {items: string[]; originalAvailable?: boolean; objectThumbnails?: Record<string, string>}
const emptyEventFiles = {items: [] as string[], originalAvailable: false, objectThumbnails: {}}

const eventName = (event: TrackingEvent) => event.summary?.source || event.id
const eventDate = (event: TrackingEvent) => event.summary?.created_at || event.summary?.started_at
const formatCount = (value?: number) => value?.toLocaleString() ?? '—'
const dateFormat = new Intl.DateTimeFormat(undefined, {dateStyle: 'medium', timeStyle: 'short'})
const textOrder = new Intl.Collator(undefined, {numeric: true, sensitivity: 'base'})
const eventBaseURL = (eventID: string) => `/api/v1/tracking/events/${encodeURIComponent(eventID)}`
const eventFileURL = (eventID: string, path: string) => `${eventBaseURL(eventID)}/files/${path.split('/').map(encodeURIComponent).join('/')}`

function eventTimestamp(event: TrackingEvent) {
  const timestamp = Date.parse(eventDate(event) ?? '')
  return Number.isFinite(timestamp) ? timestamp : undefined
}

function formatDuration(seconds?: number) {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return '—'
  if (seconds < 60) return `${seconds.toLocaleString(undefined, {maximumFractionDigits: 1})} s`
  const total = Math.round(seconds)
  const hours = Math.floor(total / 3600)
  const minutes = Math.floor(total / 60) % 60
  const remainder = String(total % 60).padStart(2, '0')
  return hours ? `${hours}:${String(minutes).padStart(2, '0')}:${remainder}` : `${minutes}:${remainder}`
}

function trackingResult(event: TrackingEvent) {
  if (event.summary?.no_tracks || event.trackedObjects === 0) return 'No moving objects tracked'
  if (event.trackedObjects !== undefined) return 'Moving objects tracked'
  if (event.summary?.untracked_detection_frames) return 'Untracked detections'
  if (event.summary?.tracked_video) return 'Tracked video available'
}

type SortDirection = 'ascending' | 'descending'
type SortValue = string | number | null | undefined
type SortColumn = {label: string; value: (event: TrackingEvent) => SortValue; initialDirection: SortDirection; alignCount?: boolean}
const columns = {
  name: {label: 'Video or event', value: eventName, initialDirection: 'ascending'},
  date: {label: 'Date', value: eventTimestamp, initialDirection: 'descending'},
  duration: {label: 'Length', value: event => event.durationSeconds, initialDirection: 'descending'},
  result: {label: 'Tracking result', value: trackingResult, initialDirection: 'ascending'},
  tracked: {label: 'Tracked objects', value: event => event.trackedObjects, initialDirection: 'descending', alignCount: true},
  named: {label: 'Named objects', value: event => event.namedObjects?.length ?? 0, initialDirection: 'descending'},
  untracked: {label: 'Frames with untracked detections', value: event => event.summary?.untracked_detection_frames, initialDirection: 'descending', alignCount: true},
  saved: {label: 'Saved objects', value: event => event.savedObjects, initialDirection: 'descending', alignCount: true},
} satisfies Record<string, SortColumn>
type SortKey = keyof typeof columns
const columnKeys = Object.keys(columns) as SortKey[]

function compareSortValues(a: SortValue, b: SortValue, direction: SortDirection) {
  if (a == null) return b == null ? 0 : 1
  if (b == null) return -1
  const order = typeof a === 'number' && typeof b === 'number' ? a - b : textOrder.compare(String(a), String(b))
  return direction === 'ascending' ? order : -order
}

function NamedObject({eventID, object, onOpen}: {eventID: string; object: NamedTrackingObject; onOpen: (eventID: string, object: NamedTrackingObject) => void}) {
  const {name, startTimeMs, durationSeconds, thumbnailPath, preview: frame} = object
  let thumbnail = thumbnailPath ? eventFileURL(eventID, thumbnailPath) : undefined
  if (!thumbnail && frame && startTimeMs !== undefined) {
    const url = `${eventBaseURL(eventID)}/review-frame?time_ms=${startTimeMs}&thumbnail=1`
    const sourceFrame = frame.sourceFrame ? `&source_frame=${frame.sourceFrame}` : ''
    const {box_x: x, box_y: y, box_width: width, box_height: height} = frame.box
    thumbnail = objectCropURL(url + sourceFrame, {x, y, width, height}, {width: frame.frameWidth, height: frame.frameHeight}, 50)
  }
  const preview = useObjectPreview(thumbnail, `Close-up of ${name}`)
  return <>
    <button type="button" className={thumbnail ? 'tracking-event-object-preview' : undefined}
      onClick={() => { preview.hide(); onOpen(eventID, object) }}
      onFocus={event => preview.show(event.currentTarget)} onBlur={preview.hide}
      onPointerEnter={event => { if (event.pointerType !== 'touch') preview.show(event.currentTarget) }}
      onPointerLeave={preview.hide}>{name}</button>
    {startTimeMs !== undefined && <> <span className="tracking-event-object-time">
      ({formatTimestamp(startTimeMs)}{durationSeconds !== undefined && ` · ${durationSeconds.toFixed(3)} s`})
    </span></>}
    {preview.popup}
  </>
}

export function TrackingEvents() {
  const [events, setEvents] = useState<TrackingEvent[]>([])
  const [sort, setSort] = useState<{key: SortKey; direction: SortDirection}>({key: 'date', direction: 'descending'})
  const [onlyUntracked, setOnlyUntracked] = useState(false)
  const tableRegion = useRef<HTMLDivElement>(null)
  const replayDetails = useRef<HTMLElement>(null)
  const [selection, setSelection] = useState<{eventID: string; jump?: {trackID: number} | {detectionID: number}}>()
  const selectedID = selection?.eventID ?? ''
  const jump = selection?.jump
  const [eventFiles, setEventFiles] = useState<{id: string; details: EventFiles}>()
  const details = eventFiles?.id === selectedID ? eventFiles.details : undefined
  const {items: files, originalAvailable = false, objectThumbnails = emptyEventFiles.objectThumbnails} = details ?? emptyEventFiles
  const [error, setError] = useState('')
  const [filesError, setFilesError] = useState('')
  const [loading, setLoading] = useState(true)
  const [showTargetBoxes, setShowTargetBoxes] = useState(true)
  const visibleEvents = useMemo(() => {
    const {value} = columns[sort.key]
    return events
      .filter(event => !onlyUntracked || (event.summary?.untracked_detection_frames ?? 0) > 0)
      .sort((a, b) => compareSortValues(value(a), value(b), sort.direction) ||
        compareSortValues(eventTimestamp(a), eventTimestamp(b), 'descending'))
  }, [events, onlyUntracked, sort])
  const selected = visibleEvents.find(event => event.id === selectedID)
  const noTracks = selected?.summary?.no_tracks === true
  const reviewFrames = selected?.summary?.untracked_detection_frames ?? 0

  function openNamedObject(eventID: string, object: NamedTrackingObject) {
    setSelection({eventID, jump: object.savedDetection ? {detectionID: object.id} : {trackID: object.id}})
  }

  useEffect(() => {
    if (jump) replayDetails.current?.scrollIntoView({block: 'start'})
  }, [jump])

  function sortBy(key: SortKey) {
    setSort(current => {
      if (current.key !== key) return {key, direction: columns[key].initialDirection}
      return {key, direction: current.direction === 'ascending' ? 'descending' : 'ascending'}
    })
    if (tableRegion.current) tableRegion.current.scrollTop = 0
  }

  const refresh = useCallback(async (signal?: AbortSignal) => {
    try {
      const response = await fetch('/api/v1/tracking/events', {signal, cache: 'no-store'})
      if (!response.ok) throw new Error('Could not list recorded events')
      const data: {items: TrackingEvent[]} = await response.json()
      if (!signal?.aborted) {
        setEvents(data.items)
        setError('')
        setLoading(false)
      }
    } catch (e) {
      if (!signal?.aborted) { setError(e instanceof Error ? e.message : 'Could not list recorded events'); setLoading(false) }
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    void refresh(controller.signal)
    const timer = window.setInterval(() => void refresh(controller.signal), 5000)
    return () => { controller.abort(); window.clearInterval(timer) }
  }, [refresh])

  useEffect(() => {
    setFilesError('')
    if (!selectedID) return
    const controller = new AbortController()
    fetch(`/api/v1/tracking/events/${encodeURIComponent(selectedID)}/files`, {signal: controller.signal})
      .then(r => r.ok ? r.json() : Promise.reject())
      .then((details: EventFiles) => {
        if (!controller.signal.aborted) setEventFiles({id: selectedID, details})
      })
      .catch(() => { if (!controller.signal.aborted) setFilesError('Could not load event files') })
    return () => controller.abort()
  }, [selectedID])

  const fileURL = useCallback((path: string) => eventFileURL(selectedID, path), [selectedID])
  const refreshAfterNameChange = useCallback(() => { void refresh() }, [refresh])
  const crop = files.find(file => /\.(jpg|png)$/i.test(file))
  const video = files.find(file => file === 'tracked.mp4') ?? files.find(file => file === 'tracked.avi')
  const trackedURL = video === 'tracked.avi' ? `/api/v1/tracking/events/${encodeURIComponent(selectedID)}/video` : video ? fileURL(video) : undefined
  const originalURL = originalAvailable ? `/api/v1/tracking/events/${encodeURIComponent(selectedID)}/original-video` : undefined
  const hasTrackingPlayback = reviewFrames === 0 || Boolean(video) || files.includes('tracking.json')
  return <section className="tracking-results">
    <h2>Processed videos</h2>
    <div className="tracking-event-controls">
      <button type="button" onClick={() => void refresh()}>Refresh events</button>
      <label><input type="checkbox" checked={onlyUntracked} onChange={event => {
        setOnlyUntracked(event.currentTarget.checked)
        if (tableRegion.current) tableRegion.current.scrollTop = 0
      }}/> Only videos with untracked detections</label>
    </div>
    {error && <p className="error" role="alert">{error}</p>}
    {loading ? <p className="muted">Loading processed videos…</p> : visibleEvents.length === 0 ? <p className="muted">{onlyUntracked && events.length > 0 ? 'No videos have untracked detections.' : 'No processed videos yet.'}</p> : <div ref={tableRegion} className="tracking-event-list" role="region" aria-label="Processed videos" tabIndex={0}>
      <table>
        <thead><tr>{columnKeys.map(key => {
          const column: SortColumn = columns[key]
          const direction = sort.key === key ? sort.direction : undefined
          return <th key={key} scope="col" aria-sort={direction} className={column.alignCount ? 'tracking-event-count' : undefined}>
            <button type="button" onClick={() => sortBy(key)}>
              {column.label}
              <span aria-hidden="true">{direction === 'ascending' ? '▲' : direction === 'descending' ? '▼' : '↕'}</span>
            </button>
          </th>
        })}</tr></thead>
        <tbody>{visibleEvents.map(event => {
          const date = eventDate(event)
          const current = selectedID === event.id
          const frames = event.summary?.frames
          return <tr key={event.id} className={current ? 'selected' : undefined}>
            <th scope="row">
              <button type="button" aria-current={current ? 'true' : undefined} onClick={() => setSelection({eventID: event.id})}>
                {eventName(event)}
              </button>
              {event.summary?.source && <small>{event.id}</small>}
            </th>
            <td className="tracking-event-date">{date && Number.isFinite(Date.parse(date)) ? <time dateTime={date}>{dateFormat.format(new Date(date))}</time> : '—'}</td>
            <td>{formatDuration(event.durationSeconds)}{frames !== undefined && <small>{formatCount(frames)} frames</small>}</td>
            <td>{trackingResult(event) ?? '—'}</td>
            <td className="tracking-event-count">{formatCount(event.trackedObjects)}</td>
            <td className="tracking-event-named-objects">{event.namedObjects?.length ? event.namedObjects.map((object, index) =>
              <Fragment key={`${object.savedDetection ? 'saved' : 'track'}-${object.id}`}>{index > 0 && ', '}<NamedObject eventID={event.id} object={object} onOpen={openNamedObject}/></Fragment>) : '—'}</td>
            <td className="tracking-event-count">{formatCount(event.summary?.untracked_detection_frames)}</td>
            <td className="tracking-event-count">{formatCount(event.savedObjects)}</td>
          </tr>
        })}</tbody>
      </table>
    </div>}
    {selected && <section ref={replayDetails}>
      <h3>{noTracks || reviewFrames > 0 ? selected.summary?.source ?? selected.id : selected.id}</h3>
      {files.includes('dwarf-camera.json') && <p><a href={fileURL('dwarf-camera.json')} download="dwarf-camera.json">Download DWARF camera readings</a></p>}
      {originalAvailable && (reviewFrames > 0 || !noTracks && hasTrackingPlayback) &&
        <p><label><input type="checkbox" checked={showTargetBoxes} onChange={event => setShowTargetBoxes(event.currentTarget.checked)}/> Show target boxes</label></p>}
      {noTracks ? <p>No moving objects tracked.</p> : <>
        {video && <p><a href={fileURL(video)} download={video}>Download tracked video ({video === 'tracked.avi' ? 'AVI' : 'MP4'})</a></p>}
        {crop && <img className="tracking-crop" src={fileURL(crop)} alt="Tracked object crop"/>}
        {!details && !filesError && <p className="muted" role="status">Loading video details…</p>}
        {details && hasTrackingPlayback && <TrackedObjects key={selectedID} eventID={selectedID} files={files} fileURL={fileURL} objectThumbnails={objectThumbnails} trackedURL={trackedURL} originalURL={originalURL} trackedNeedsConversion={video === 'tracked.avi'} showTargetBoxes={showTargetBoxes} onShowTargetBoxesChange={setShowTargetBoxes} onNamesChanged={refreshAfterNameChange} objectJump={jump && 'trackID' in jump ? jump : undefined}/>}
      </>}
      {reviewFrames > 0 && <UntrackedDetections key={selected.id} eventID={selected.id} frameCount={reviewFrames} originalAvailable={originalAvailable} showBoxes={showTargetBoxes}
        detectionJump={jump && 'detectionID' in jump ? jump : undefined} onSavedChanged={refreshAfterNameChange}/>}
      <details><summary>Event details</summary><pre>{JSON.stringify(selected.summary, null, 2)}</pre></details>
      <h4>Files</h4>{filesError && <p className="error" role="alert">{filesError}</p>}<ul>{files.slice(0, 100).map(file => <li key={file}><a href={fileURL(file)} target="_blank" rel="noreferrer">{file}</a></li>)}</ul>{files.length > 100 && <p className="muted">Showing the first 100 files.</p>}
    </section>}
  </section>
}
