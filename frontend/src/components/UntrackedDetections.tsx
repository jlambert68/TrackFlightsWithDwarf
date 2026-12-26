import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ObjectThumbnail, objectCropURL } from './ObjectThumbnail'

type Detection = { id: number; x: number; y: number; width: number; height: number }
type ReviewFrame = { source_frame: number; time_ms: number; detections: Detection[] }
type ReviewData = { width: number; height: number; frames: ReviewFrame[] }
type SavedObject = { source_frame: number; name: string; note: string }
type SavedDetections = Record<number, SavedObject>
type ObjectDetails = Pick<SavedObject, 'name' | 'note'>
type SavedDirection = 'previous' | 'next'
type DetectionSelection = { id: number; sourceFrame: number; focus: 'crop' | SavedDirection | null }

export function UntrackedDetections({eventID, frameCount, originalAvailable, showBoxes, detectionJump, onSavedChanged}: {
  eventID: string; frameCount: number; originalAvailable: boolean; showBoxes: boolean
  detectionJump?: {detectionID: number}; onSavedChanged: () => void
}) {
  const [open, setOpen] = useState(false)
  const handledJump = useRef<typeof detectionJump>(undefined)
  const [review, setReview] = useState<ReviewData | null>(null)
  const [index, setIndex] = useState(0)
  const [selection, setSelection] = useState<DetectionSelection | null>(null)
  const [briefOnly, setBriefOnly] = useState(false)
  const [savedOnly, setSavedOnly] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState<SavedDetections | null>(null)
  const [saving, setSaving] = useState(false)
  const [savedError, setSavedError] = useState('')
  const baseURL = `/api/v1/tracking/events/${encodeURIComponent(eventID)}`

  useEffect(() => {
    if (detectionJump) setOpen(true)
  }, [detectionJump])

  useEffect(() => {
    if (!open || review) return
    const controller = new AbortController()
    setError('')
    fetch(`${baseURL}/files/untracked-detections.json`, {signal: controller.signal})
      .then(response => response.ok ? response.json() : Promise.reject())
      .then((data: ReviewData) => { if (!controller.signal.aborted) setReview(data) })
      .catch(() => { if (!controller.signal.aborted) setError('Could not load untracked detections.') })
    return () => controller.abort()
  }, [baseURL, open, review])

  useEffect(() => {
    if (!open || saved !== null) return
    const controller = new AbortController()
    setSavedError('')
    fetch(`${baseURL}/saved-detections?details=1`, {signal: controller.signal})
      .then(response => response.ok ? response.json() : Promise.reject())
      .then((data: SavedDetections) => { if (!controller.signal.aborted) setSaved(data) })
      .catch(() => { if (!controller.signal.aborted) setSavedError('Could not load saved objects.') })
    return () => controller.abort()
  }, [baseURL, open, saved])

  async function updateSaved(detectionID: number, method: 'PUT' | 'DELETE' | 'PATCH', payload?: ObjectDetails | Pick<SavedObject, 'source_frame'>) {
    if (saved === null || saving) return
    setSaving(true)
    setSavedError('')
    try {
      const options = payload ? {method, headers: {'Content-Type': 'application/json'}, body: JSON.stringify(payload)} : {method}
      const response = await fetch(`${baseURL}/saved-detections/${detectionID}?details=1`, options)
      if (!response.ok) throw new Error('Could not update saved objects.')
      setSaved(await response.json() as SavedDetections)
      onSavedChanged()
    } catch {
      setSavedError('Could not update saved objects.')
    } finally {
      setSaving(false)
    }
  }

  const framesBeforeBriefFilter = useMemo(() => {
    if (!review) return []
    if (!savedOnly) return review.frames
    return review.frames.flatMap(frame => {
      const detections = frame.detections.filter(detection => saved?.[detection.id]?.source_frame === frame.source_frame)
      return detections.length ? [{...frame, detections}] : []
    })
  }, [review, savedOnly, saved])
  const frames = useMemo(() => {
    if (!review || !briefOnly) return framesBeforeBriefFilter
    const observations = new Map<number, number>()
    for (const frame of review.frames) {
      for (const detection of frame.detections) {
        observations.set(detection.id, (observations.get(detection.id) ?? 0) + 1)
      }
    }
    return framesBeforeBriefFilter.flatMap(frame => {
      const detections = frame.detections.filter(detection => (observations.get(detection.id) ?? 0) <= 2)
      return detections.length ? [{...frame, detections}] : []
    })
  }, [review, briefOnly, framesBeforeBriefFilter])
  const frameIndex = Math.min(index, Math.max(0, frames.length - 1))
  const frame = frames[frameIndex]
  const activeSelection = selection && selection.sourceFrame === frame?.source_frame ? selection : null
  const savedEntries = useMemo(() => Object.entries(saved ?? {}).sort(([, a], [, b]) => a.source_frame - b.source_frame), [saved])
  const savedFrames = useMemo(() => {
    const sourceFrames = new Set(savedEntries.map(([, object]) => object.source_frame))
    const framesBySource = new Map<number, ReviewFrame>()
    if (sourceFrames.size) for (const frame of review?.frames ?? []) {
      if (sourceFrames.has(frame.source_frame)) framesBySource.set(frame.source_frame, frame)
      if (framesBySource.size === sourceFrames.size) break
    }
    return framesBySource
  }, [review, savedEntries])
  const savedCount = savedEntries.length
  const savedIndex = savedEntries.findIndex(([id]) => Number(id) === activeSelection?.id)
  const previousSaved = savedIndex > 0 ? savedEntries[savedIndex - 1] : undefined
  const nextSaved = savedIndex >= 0 ? savedEntries[savedIndex + 1] : undefined

  const openSavedObject = useCallback((id: number, object: SavedObject, focus: 'crop' | SavedDirection = 'crop') => {
    const matches = (frame: ReviewFrame) => frame.source_frame === object.source_frame && frame.detections.some(detection => detection.id === id)
    let targetIndex = frames.findIndex(matches)
    if (targetIndex < 0) {
      targetIndex = framesBeforeBriefFilter.findIndex(matches)
      if (targetIndex < 0) {
        setSavedError('The saved frame for this object is unavailable.')
        return
      }
      setBriefOnly(false)
    }
    setSavedError('')
    setIndex(targetIndex)
    setSelection({id, sourceFrame: object.source_frame, focus})
  }, [frames, framesBeforeBriefFilter])

  useEffect(() => {
    if (!detectionJump || handledJump.current === detectionJump || !open || !review || !saved) return
    handledJump.current = detectionJump
    const id = detectionJump.detectionID
    if (saved[id]) openSavedObject(id, saved[id])
    else setSavedError('This detection is no longer saved.')
  }, [detectionJump, open, review, saved, openSavedObject])

  function browseToFrame(nextIndex: number) {
    setIndex(nextIndex)
    setSelection(null)
  }

  return <details open={open} onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>Review untracked detections ({frameCount.toLocaleString()} frames)</summary>
    {open && <>
      {error ? <p className="error" role="alert">{error}</p> : !review ? <p role="status">Loading detections…</p> : null}
      {review && <p><label><input type="checkbox" checked={briefOnly} onChange={event => {
        setBriefOnly(event.currentTarget.checked)
        browseToFrame(0)
      }}/> Only detections seen in one or two frames</label></p>}
      {review && <p><label><input type="checkbox" checked={savedOnly} disabled={saved === null} onChange={event => {
        setSavedOnly(event.currentTarget.checked)
        browseToFrame(0)
      }}/> Saved objects only ({savedCount.toLocaleString()})</label>
        {' '}{savedCount > 0 && !saving && <a href={`${baseURL}/saved-objects.zip`} target="_blank" rel="noopener">Export saved objects (ZIP)</a>}
      </p>}
      {review && savedCount > 0 && <><h4>Saved objects</h4>
      <ul className="saved-object-list" aria-label="Saved objects">
        {savedEntries.map(([key, object]) => {
          const id = Number(key)
          const savedFrame = savedFrames.get(object.source_frame)
          const detection = savedFrame?.detections.find(detection => detection.id === id)
          const thumbnail = originalAvailable && savedFrame && detection ? objectCropURL(
            `${baseURL}/review-frame?time_ms=${savedFrame.time_ms}&thumbnail=1&source_frame=${savedFrame.source_frame}`, detection, review, 96) : undefined
          return <li key={key}><button type="button" disabled={!originalAvailable} aria-current={activeSelection?.id === id && frame?.source_frame === object.source_frame ? 'true' : undefined}
            onClick={() => openSavedObject(id, object)}>
            <ObjectThumbnail src={thumbnail}/>
            <span className="saved-object-label">
              <span>{object.name || `Detection ${id}`}</span>
              <small>Frame {object.source_frame.toLocaleString()}</small>
            </span>
          </button></li>
        })}
      </ul></>}
      {savedError && <p className="error" role="alert">{savedError}</p>}
      {review && !frames.length && <p>No detections match this filter.</p>}
      {review && frame && <>
        <div className="video-comparison-controls">
          <button type="button" disabled={frameIndex === 0} onClick={() => browseToFrame(frameIndex - 1)}>Previous frame</button>
          <input type="range" min="0" max={frames.length - 1} value={frameIndex} aria-label="Detection frame" aria-valuetext={`Source frame ${frame.source_frame}`} onChange={event => browseToFrame(event.currentTarget.valueAsNumber)}/>
          <button type="button" disabled={frameIndex === frames.length - 1} onClick={() => browseToFrame(frameIndex + 1)}>Next frame</button>
        </div>
        <p>Source frame {frame.source_frame.toLocaleString()} · {(frame.time_ms / 1000).toFixed(3)} s · {frame.detections.length} {frame.detections.length === 1 ? 'detection' : 'detections'}</p>
        {originalAvailable
          ? <DetectionImage key={frame.source_frame} src={`${baseURL}/review-frame?time_ms=${frame.time_ms}`} frame={frame} showBoxes={showBoxes}
              width={review.width} height={review.height} saved={saved} saving={saving} selection={activeSelection}
              onSelect={id => setSelection(id === null ? null : {id, sourceFrame: frame.source_frame, focus: null})}
              onPreviousSaved={previousSaved && (() => openSavedObject(Number(previousSaved[0]), previousSaved[1], 'previous'))}
              onNextSaved={nextSaved && (() => openSavedObject(Number(nextSaved[0]), nextSaved[1], 'next'))}
              onToggleSaved={id => void (saved?.[id] ? updateSaved(id, 'DELETE') : updateSaved(id, 'PUT', {source_frame: frame.source_frame}))}
              onSaveDetails={(id, details) => void updateSaved(id, 'PATCH', details)}/>
          : <p className="muted">The original recording is unavailable.</p>}
      </>}
    </>}
  </details>
}

function DetectionImage({src, frame, width, height, showBoxes, saved, saving, selection, onSelect, onPreviousSaved, onNextSaved, onToggleSaved, onSaveDetails}: {
  src: string; frame: ReviewFrame; width: number; height: number; showBoxes: boolean; saved: SavedDetections | null
  saving: boolean; selection: DetectionSelection | null; onSelect: (id: number | null) => void
  onPreviousSaved?: () => void; onNextSaved?: () => void
  onToggleSaved: (id: number) => void; onSaveDetails: (id: number, details: ObjectDetails) => void
}) {
  const [ready, setReady] = useState(false)
  const [failed, setFailed] = useState(false)
  const selected = frame.detections.find(detection => detection.id === selection?.id)
  const savedObject = selected && saved?.[selected.id]
  const cropPanel = useRef<HTMLElement>(null)
  const previousButton = useRef<HTMLButtonElement>(null)
  const nextButton = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!selected) return
    if (selection?.focus) {
      const directionButton = selection.focus === 'previous' ? previousButton.current : selection.focus === 'next' ? nextButton.current : null
      const target = directionButton && !directionButton.disabled ? directionButton : cropPanel.current
      target?.focus({preventScroll: true})
      target?.scrollIntoView({block: 'nearest'})
    } else if (window.matchMedia('(max-width: 900px)').matches) {
      cropPanel.current?.scrollIntoView({block: 'nearest'})
    }
  }, [selected, selection])
  if (failed) return <p className="error" role="alert">Could not show the original frame.</p>
  return <div className={selected ? 'detection-review-layout has-crop' : 'detection-review-layout'}>
    <div className="detection-review-image">
      <img src={src} alt={`Original recording, frame ${frame.source_frame}`} onLoad={() => setReady(true)} onError={() => setFailed(true)}/>
      {ready && showBoxes && frame.detections.map(detection => <button
          type="button"
          key={detection.id}
          className={saved?.[detection.id] !== undefined ? 'saved-detection' : undefined}
          aria-label={`Show close-up of ${saved?.[detection.id]?.name || `detection ${detection.id}`}`}
          aria-pressed={detection.id === selection?.id}
          onClick={() => onSelect(detection.id)}
          style={{
            left: `${detection.x / width * 100}%`,
            top: `${detection.y / height * 100}%`,
            width: `${detection.width / width * 100}%`,
            height: `${detection.height / height * 100}%`,
          }}
      />)}
    </div>
    {selected && <section ref={cropPanel} className="detection-review-crop" aria-label="Detection close-up" tabIndex={-1}>
      <h4>Detection {selected.id} close-up</h4>
      {savedObject && <div className="detection-review-actions">
        <button ref={previousButton} type="button" disabled={!onPreviousSaved} onClick={onPreviousSaved}>Previous saved object</button>
        <button ref={nextButton} type="button" disabled={!onNextSaved} onClick={onNextSaved}>Next saved object</button>
      </div>}
      <DetectionCrop key={`crop-${selected.id}`} src={src} detection={selected} width={width} height={height}/>
      {savedObject && <SavedObjectDetails key={`details-${selected.id}`} object={savedObject} saving={saving} onSave={details => onSaveDetails(selected.id, details)}/>}
      <div className="detection-review-actions">
        <button type="button" disabled={saved === null || saving} onClick={() => onToggleSaved(selected.id)}>
          {savedObject ? 'Remove from saved objects' : 'Save object'}
        </button>
        <button type="button" onClick={() => onSelect(null)}>Close crop</button>
      </div>
    </section>}
  </div>
}

function SavedObjectDetails({object, saving, onSave}: {object: SavedObject; saving: boolean; onSave: (details: ObjectDetails) => void}) {
  const [name, setName] = useState(object.name)
  const [note, setNote] = useState(object.note)
  const changed = name.trim() !== object.name || note !== object.note
  return <form className="saved-object-details" onSubmit={event => {
    event.preventDefault()
    if (changed && !saving) onSave({name: name.trim(), note})
  }}>
    <label>Name <input value={name} maxLength={256} disabled={saving} onChange={event => setName(event.currentTarget.value)}/></label>
    <label>Note <textarea value={note} maxLength={4096} rows={3} disabled={saving} onChange={event => setNote(event.currentTarget.value)}/></label>
    <button type="submit" disabled={!changed || saving}>Save details</button>
  </form>
}

function DetectionCrop({src, detection, width, height}: {src: string; detection: Detection; width: number; height: number}) {
  const [status, setStatus] = useState<'loading' | 'ready' | 'error'>('loading')
  const crop = objectCropURL(src, detection, {width, height}, 96)
  if (!crop || status === 'error') return <p className="error" role="alert">Could not load the close-up.</p>
  return <>
    {status === 'loading' && <p role="status">Loading close-up…</p>}
    <img
      src={crop}
      alt={`Close-up of detection ${detection.id} from the original recording`}
      onLoad={() => setStatus('ready')}
      onError={() => setStatus('error')}
      hidden={status !== 'ready'}
    />
  </>
}
