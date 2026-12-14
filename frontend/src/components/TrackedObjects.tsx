import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import './objectTracking.css'
import { ObjectSelect } from './ObjectSelect'
import { objectCropURL } from './ObjectThumbnail'
import { TrackingVideo } from './TrackingVideo'
import type { TrackingVideoHandle } from './TrackingVideo'
import { frameAtTime, nearestCrop, replayTrackContinuation } from './videoOverlay.mjs'
import type { VideoTrack } from './videoOverlay.mjs'

type Point = {x: number; y: number}
type Track = Point & VideoTrack & {speed_px_s?: number}
type Frame = {source_frame: number; time_ms: number; tracks: Track[]}
type Observation = {frame: number; time: number; track: Track}
type DurationRange = {min: number; max: number}
type ObjectJump = {trackID: number}
const emptyObservations: Observation[] = []
const cropFilename = /^track_crops\/object_(\d+)\/frame_(\d+)_\d+ms\.jpe?g$/i

export function formatTimestamp(ms: number) {
  const hours = Math.floor(ms / 3600000), minutes = Math.floor(ms / 60000) % 60, seconds = Math.floor(ms / 1000) % 60
  return `${[hours, minutes, seconds].map(part => String(part).padStart(2, '0')).join(':')}.${String(ms % 1000).padStart(3, '0')}`
}

function trackDuration(observations: Observation[], fps: number) {
  return Math.round(observations[observations.length - 1].time - observations[0].time + 1000 / fps) / 1000
}

function includesDuration(duration: number | undefined, range: DurationRange) {
  return duration !== undefined && duration >= range.min && duration <= range.max
}

export function TrackedObjects({eventID, files, fileURL, objectThumbnails, trackedURL, originalURL, trackedNeedsConversion, showTargetBoxes, onShowTargetBoxesChange, onNamesChanged, objectJump}: {
  eventID: string; files: string[]; fileURL: (path: string) => string; objectThumbnails: Record<string, string>; trackedURL?: string; originalURL?: string;
  trackedNeedsConversion: boolean; showTargetBoxes: boolean; onShowTargetBoxesChange: (show: boolean) => void; onNamesChanged: () => void; objectJump?: ObjectJump
}) {
  const hasTrackingFile = files.includes('tracking.json')
  const [frames, setFrames] = useState<Frame[]>([])
  const [loadingFrames, setLoadingFrames] = useState(hasTrackingFile)
  const [cropFiles, setCropFiles] = useState<string[]>([])
  const [names, setNames] = useState<Record<string, string>>({})
  const [selected, setSelected] = useState<number | null>(null)
  const [durationRange, setDurationRange] = useState<DurationRange | null>(null)
  const [durationError, setDurationError] = useState('')
  const durationFilter = useRef<HTMLFormElement>(null)
  const [position, setPosition] = useState(0)
  const [playing, setPlaying] = useState(false)
  const videoPlayer = useRef<TrackingVideoHandle>(null)
  const handledJump = useRef<ObjectJump>(undefined)
  const [videoTime, setVideoTime] = useState(0)
  const [videoPlaying, setVideoPlaying] = useState(false)
  const [videoDuration, setVideoDuration] = useState(0)
  const [videoReady, setVideoReady] = useState(false)
  const hasVideo = Boolean(trackedURL || originalURL)
  const [name, setName] = useState('')
  const [message, setMessage] = useState('')
  const [fps, setFPS] = useState(10)
  const [sourceSize, setSourceSize] = useState({width: 0, height: 0})

  useEffect(() => {
    const controller = new AbortController()
    setFrames([]); setNames({}); setSelected(null); setPosition(0); setPlaying(false); setVideoTime(0); setVideoPlaying(false); setVideoDuration(0); setVideoReady(false); setMessage(''); setSourceSize({width: 0, height: 0})
    fetch(`/api/v1/tracking/events/${encodeURIComponent(eventID)}/names`, {signal: controller.signal})
      .then(r => r.ok ? r.json() : Promise.reject()).then(setNames)
      .catch(() => { if (!controller.signal.aborted) setMessage('Could not load object names') })
    setLoadingFrames(hasTrackingFile)
    if (hasTrackingFile) {
      fetch(fileURL('tracking.json'), {signal: controller.signal})
        .then(r => r.ok ? r.json() : Promise.reject()).then((data: {frames: Frame[]; fps?: number; width?: number; height?: number}) => {
          if (controller.signal.aborted) return
          setFrames(data.frames ?? [])
          setFPS(data.fps && Number.isFinite(data.fps) && data.fps > 0 ? data.fps : 10)
          setSourceSize({width: data.width ?? 0, height: data.height ?? 0})
        })
        .catch(() => { if (!controller.signal.aborted) setMessage('Could not load tracking data') })
        .finally(() => { if (!controller.signal.aborted) setLoadingFrames(false) })
    }
    return () => controller.abort()
  }, [eventID, fileURL, hasTrackingFile])

  const objects = useMemo(() => {
    const byID = new Map<number, Observation[]>()
    for (const frame of frames) for (const track of frame.tracks ?? []) {
      if (track.missed_frames) continue
      const entries = byID.get(track.id) ?? []
      entries.push({frame: frame.source_frame, time: frame.time_ms, track})
      byID.set(track.id, entries)
    }
    if (!files.includes('tracking.json')) {
      for (const id of Object.keys(objectThumbnails)) byID.set(Number(id), [])
      for (const file of files) {
        const match = /^track_crops\/object_(\d+)\//.exec(file)
        if (match) byID.set(Number(match[1]), [])
      }
    }
    return byID
  }, [frames, files, objectThumbnails])
  const objectOptions = useMemo(() => [...objects.entries()].sort(([a], [b]) => a - b).map(([id, entries]) => {
    const name = names[String(id)]
    const first = entries[0]
    const duration = first ? trackDuration(entries, fps) : undefined
    const timing = first ? ` · first ${formatTimestamp(first.time)} · ${duration?.toFixed(3)} s` : ''
    const savedCrop = objectThumbnails[String(id)]
    const savedFrame = savedCrop && cropFilename.exec(savedCrop)?.[2]
    const preview = (savedFrame ? entries.find(entry => entry.frame === Number(savedFrame)) : undefined) ?? first
    let thumbnail = savedCrop && (!preview || !originalURL || preview.frame === Number(savedFrame)) ? fileURL(savedCrop) : undefined
    if (!thumbnail && preview && originalURL) {
      const {box_x: x, box_y: y, box_width: width, box_height: height} = preview.track
      const sourceFrame = preview.frame - frames[0].source_frame + 1
      const url = `/api/v1/tracking/events/${encodeURIComponent(eventID)}/review-frame?time_ms=${preview.time}&thumbnail=1`
      const frameParameter = Number.isSafeInteger(sourceFrame) && sourceFrame > 0 ? `&source_frame=${sourceFrame}` : ''
      thumbnail = objectCropURL(url + frameParameter, {x, y, width, height}, sourceSize, 50)
    }
    return {id, label: `#${id}${name ? ` — ${name}` : ''}${timing}`, thumbnail, previewTime: preview?.time, duration}
  }), [objects, names, fps, objectThumbnails, fileURL, originalURL, frames, eventID, sourceSize])
  const visibleObjects = useMemo(() => durationRange ? objectOptions.filter(option => includesDuration(option.duration, durationRange)) : objectOptions, [objectOptions, durationRange])
  const namedTracks = useMemo(() => Object.entries(names).flatMap(([key, name]) => {
    const id = Number(key)
    const first = objects.get(id)?.[0]
    return name.trim() && first && Number.isFinite(first.time) ? [{id, time: first.time}] : []
  }).sort((a, b) => a.time - b.time || a.id - b.id), [names, objects])
  const observations = (selected === null ? undefined : objects.get(selected)) ?? emptyObservations
  const continuation = useMemo(() => replayTrackContinuation(objects, names, selected), [objects, names, selected])
  const selectObject = useCallback((id: number | null) => {
    setSelected(id)
    setPosition(0)
    setPlaying(false)
    const time = visibleObjects.find(option => option.id === id)?.previewTime
    if (time !== undefined) videoPlayer.current?.seekFrame(time)
  }, [visibleObjects])

  const jumpToObject = useCallback((trackID: number, revealReplay: boolean) => {
    const entries = objects.get(trackID)
    if (!entries) {
      setMessage('No recorded first frame is available for this object.')
      return
    }
    const first = entries[0]
    if (durationRange && !includesDuration(first && trackDuration(entries, fps), durationRange)) {
      durationFilter.current?.reset()
    }
    setSelected(trackID)
    setPosition(0)
    setPlaying(false)
    onShowTargetBoxesChange(true)
    setMessage(first && Number.isFinite(first.time) ? '' : 'No recorded first frame is available for this object.')
    if (first && Number.isFinite(first.time)) videoPlayer.current?.showObjectAtFrame(first.time, revealReplay)
    else videoPlayer.current?.pause()
  }, [objects, durationRange, fps, onShowTargetBoxesChange])

  useEffect(() => {
    if (!objectJump || handledJump.current === objectJump || loadingFrames) return
    handledJump.current = objectJump
    jumpToObject(objectJump.trackID, true)
    videoPlayer.current?.setPlaybackSpeed(0.1)
  }, [objectJump, loadingFrames, jumpToObject])

  const namedIndex = namedTracks.findIndex(track => track.id === selected)
  const previousNamed = namedTracks[namedIndex - 1]
  const nextNamed = namedTracks[namedIndex + 1]
  const namedObjectNavigation = namedTracks.length ? {
    previous: previousNamed ? () => jumpToObject(previousNamed.id, false) : undefined,
    next: nextNamed ? () => jumpToObject(nextNamed.id, false) : undefined,
  } : undefined

  function applyDurationFilter(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const values = new FormData(event.currentTarget)
    const min = Number(values.get('minDuration') || 0)
    const max = Number(values.get('maxDuration') || Infinity)
    if (max < min) {
      setDurationError('Maximum duration must be at least the minimum duration.')
      return
    }
    setDurationError('')
    const range = min > 0 || max < Infinity ? {min, max} : null
    setDurationRange(range)
    if (range && selected !== null && !includesDuration(objectOptions.find(option => option.id === selected)?.duration, range)) selectObject(null)
  }
  useEffect(() => {
    setCropFiles([])
    if (selected === null) return
    const controller = new AbortController()
    fetch(`/api/v1/tracking/events/${encodeURIComponent(eventID)}/objects/${selected}/crops`, {signal: controller.signal})
      .then(r => r.ok ? r.json() : Promise.reject()).then((data: {items: string[]}) => {
        if (!controller.signal.aborted) setCropFiles(data.items)
      })
      .catch(() => { if (!controller.signal.aborted) setMessage('Could not load object close-ups') })
    return () => controller.abort()
  }, [eventID, selected])
  const crops = useMemo(() => selected === null ? [] : cropFiles.flatMap(path => {
    const match = cropFilename.exec(path)
    return match && Number(match[1]) === selected ? [{path, frame: Number(match[2])}] : []
  }).sort((a, b) => a.frame - b.frame), [cropFiles, selected])
  const length = Math.max(observations.length, crops.length)
  const index = Math.min(position, Math.max(0, length - 1))
  const currentFrame = hasVideo ? frameAtTime(frames, videoTime) as Frame | undefined : undefined
  const videoTrack = currentFrame?.tracks?.find(track => track.id === selected)
  const current = hasVideo ? (currentFrame && videoTrack ? {frame: currentFrame.source_frame, time: currentFrame.time_ms, track: videoTrack} : undefined) : observations[Math.min(index, Math.max(0, observations.length - 1))]
  const crop = hasVideo && observations.length ? (current && !current.track.missed_frames ? nearestCrop(crops, current.frame, Math.max(1, Math.ceil(fps / 2))) : undefined) : current && crops.length ? nearestCrop(crops, current.frame, Infinity) : crops[Math.min(index, crops.length - 1)]
  const points = useMemo(() => observations.map(({track: {x, y}, time}) => ({x, y, time})), [observations])
  const bounds = useMemo(() => points.reduce<{minX: number; minY: number; maxX: number; maxY: number} | null>((b, p) => b ? {minX: Math.min(b.minX, p.x), minY: Math.min(b.minY, p.y), maxX: Math.max(b.maxX, p.x), maxY: Math.max(b.maxY, p.y)} : {minX: p.x, minY: p.y, maxX: p.x, maxY: p.y}, null), [points])
  const padding = bounds ? Math.max(10, (bounds.maxX - bounds.minX) * .05, (bounds.maxY - bounds.minY) * .05) : 10

  useEffect(() => { setName(selected === null ? '' : names[String(selected)] ?? '') }, [selected, eventID, names])
  useEffect(() => {
    if (hasVideo || !playing || length < 2) return
    const timer = window.setInterval(() => setPosition(i => i + 1 >= length ? 0 : i + 1), 1000 / Math.min(30, fps))
    return () => window.clearInterval(timer)
  }, [hasVideo, playing, length, fps])
  const save = async () => {
    if (selected === null) return
    setMessage('')
    try {
      const r = await fetch(`/api/v1/tracking/events/${encodeURIComponent(eventID)}/names/${selected}`, {method: 'PUT', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({name})})
      if (!r.ok) throw new Error('Could not save object name')
      setNames(await r.json()); setMessage('Name saved')
      onNamesChanged()
    } catch (e) { setMessage(e instanceof Error ? e.message : 'Could not save object name') }
  }
  return <section className="tracked-objects">
    {frames.length > 0 && objects.size > 0 && <form ref={durationFilter} className="track-duration-filter" aria-label="Filter by track duration" onSubmit={applyDurationFilter}
      onChange={() => setDurationError('')} onReset={() => { setDurationRange(null); setDurationError('') }}>
      <label>Minimum track duration (s) <input name="minDuration" type="number" min="0" step="0.001" placeholder="0"/></label>
      <label>Maximum track duration (s) <input name="maxDuration" type="number" min="0" step="0.001" placeholder="Any"/></label>
      <button type="submit">Apply filter</button>
      <button type="reset">Clear filter</button>
      {durationError && <p className="error" role="alert">{durationError}</p>}
      {durationRange && <p className="muted" role="status">Showing {visibleObjects.length.toLocaleString()} of {objects.size.toLocaleString()} tracked objects</p>}
    </form>}
    {hasVideo && <TrackingVideo ref={videoPlayer} key={eventID} trackedURL={trackedURL} originalURL={originalURL} trackedNeedsConversion={trackedNeedsConversion} showTargetBoxes={showTargetBoxes} frames={frames} fps={fps} selected={selected} continuation={continuation} points={points} name={selected === null ? '' : names[String(selected)] ?? ''} sourceWidth={sourceSize.width} sourceHeight={sourceSize.height} objectOptions={visibleObjects} onSelectObject={selectObject} namedObjectNavigation={namedObjectNavigation} onTimeChange={setVideoTime} onPlayingChange={setVideoPlaying} onDurationChange={setVideoDuration} onReadyChange={setVideoReady}/>}
    <h3>Tracked objects</h3>
    {objects.size === 0 ? <p className="muted">{loadingFrames ? 'Loading object tracking data…' : 'No object tracking data is available for this event.'}</p> : visibleObjects.length === 0 ? <p className="muted">No tracked objects match the duration filter.</p> : <>
      <ObjectSelect label="Object" options={visibleObjects} value={selected} onChange={selectObject}/>
      {selected !== null && <><div className="object-name"><label>Name <input maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label><button onClick={() => void save()}>Save name</button></div>
        {observations.length > 0 && <p>First seen at {formatTimestamp(observations[0].time)} · Frame {observations[0].frame.toLocaleString()} · Track duration {trackDuration(observations, fps).toFixed(3)} s</p>}
        <div className="object-review"><div><h4>Object close-up</h4>{crop ? <><img key={crop.path} className="object-closeup" src={fileURL(crop.path)} alt={`Object ${selected} close-up`} /><p className="muted">Saved frame {crop.frame}{current && crop.frame !== current.frame ? ' (nearest available)' : ''}</p></> : <p className="muted">{hasVideo && (!current || current.track.missed_frames) ? 'The object is not visible at this point in the video.' : hasVideo && crops.length ? 'No close-up was saved for this position.' : 'No close-up images were saved for this object.'}</p>}</div><div><h4>Tracking path</h4>{bounds ? <svg className="object-path" viewBox={`${bounds.minX-padding} ${bounds.minY-padding} ${Math.max(1, bounds.maxX-bounds.minX)+2*padding} ${Math.max(1, bounds.maxY-bounds.minY)+2*padding}`} aria-label={`Path for object ${selected}`}><polyline points={points.map(p => `${p.x},${p.y}`).join(' ')} fill="none" stroke="#f2c75c" strokeWidth={2} vectorEffect="non-scaling-stroke" />{current && <circle cx={current.track.x} cy={current.track.y} r={padding/2} fill="#ff6b5d" />}</svg> : <p className="muted">No path was saved for this object.</p>}</div></div>
        {hasVideo ? <div className="object-playback"><button type="button" disabled={!videoReady} onClick={() => videoPlaying ? videoPlayer.current?.pause() : videoPlayer.current?.play()}>{videoPlaying ? 'Pause' : 'Play'}</button><input aria-label="Object playback position" type="range" min="0" max={videoDuration || 0} step="0.01" value={Math.min(videoTime, videoDuration || 0)} disabled={!videoReady || !videoDuration} onChange={e => videoPlayer.current?.seek(Number(e.target.value))}/><span>{current ? `${(current.time / 1000).toFixed(2)} s · frame ${current.frame}${current.track.missed_frames ? ' (last seen)' : ''}` : `${videoTime.toFixed(2)} s · object not detected`}</span></div> : length > 0 && <div className="object-playback"><button onClick={() => setPlaying(!playing)}>{playing ? 'Pause' : 'Play'}</button><input aria-label="Object playback position" type="range" min="0" max={length-1} value={index} onChange={e => setPosition(Number(e.target.value))}/><span>{current ? `${(current.time / 1000).toFixed(2)} s · frame ${current.frame}` : `${index + 1} / ${length}`}</span></div>}
      </>}
    </>}{message && <p role="status">{message}</p>}
  </section>
}
