import { forwardRef, useCallback, useEffect, useId, useImperativeHandle, useMemo, useRef, useState } from 'react'
import type { MouseEvent } from 'react'
import { adjacentReplayTimes, detectedReplayTrack, frameAtTime, frameIndexAtTime, originalVideoTimeline, replayFrameSeekTime, visibleTrackBox, pathAtTime, trackingTimeScale } from './videoOverlay.mjs'
import type { OriginalVideoTiming, OverlayPoint, TrackContinuation, VideoFrame } from './videoOverlay.mjs'
import { createSynchronizedPlayback } from './synchronizedPlayback.mjs'
import type { PlaybackLoop, SynchronizedPlayback } from './synchronizedPlayback.mjs'
import { useReplayCloseup } from './useReplayCloseup'
import { ReplayVideoPane } from './ReplayVideoPane'
import { ObjectSelect } from './ObjectSelect'
import type { ObjectOption } from './ObjectSelect'

type Props = {
  trackedURL?: string
  originalURL?: string
  trackedNeedsConversion: boolean
  showTargetBoxes: boolean
  frames: VideoFrame[]
  fps: number
  selected: number | null
  continuation?: TrackContinuation
  points: OverlayPoint[]
  name: string
  sourceWidth: number
  sourceHeight: number
  objectOptions: ObjectOption[]
  onSelectObject: (id: number | null) => void
  namedObjectNavigation?: {previous?: () => void; next?: () => void}
  onTimeChange: (time: number) => void
  onPlayingChange: (playing: boolean) => void
  onDurationChange: (duration: number) => void
  onReadyChange: (ready: boolean) => void
}
type OverlayMode = 'off' | 'selected' | 'all'
type OriginalPlaybackInfo = (OriginalVideoTiming & {prepared?: true}) | {prepared: true}
type FrameLoop = PlaybackLoop & {firstFrame: number; lastSourceFrame: number}
export type TrackingVideoHandle = {
  play: () => void
  pause: () => void
  seek: (time: number) => void
  seekFrame: (timeMS: number) => void
  setPlaybackSpeed: (rate: number) => void
  showObjectAtFrame: (timeMS: number, revealReplay: boolean) => void
}
type OverlaySettings = {overlayBoxScale: number; overlayBoxThickness: number; overlayPathThickness: number}
type AppSettings = {tracking: Partial<OverlaySettings> & Record<string, unknown>; [key: string]: unknown}
const overlayDefaults: OverlaySettings = {overlayBoxScale: 4, overlayBoxThickness: 1.5, overlayPathThickness: 1}
const draftFrom = (settings: OverlaySettings) => ({overlayBoxScale: String(settings.overlayBoxScale), overlayBoxThickness: String(settings.overlayBoxThickness), overlayPathThickness: String(settings.overlayPathThickness)})
const closeupSizeKey = 'trackflights-replay-closeup-size'
const closeupMaxSize = 1024
const validCloseupSize = (size: number) => Number.isInteger(size) && size >= 1 && size <= closeupMaxSize
const cropDirections = new Map<string, [number, number]>([['ArrowLeft', [-1, 0]], ['ArrowRight', [1, 0]], ['ArrowUp', [0, -1]], ['ArrowDown', [0, 1]]])
const emptyVideoInfo = {loaded: false, failed: false, duration: 0, width: 0, height: 0}
const loadedVideoInfo = (video: HTMLVideoElement) => ({
  loaded: true, failed: false, duration: video.duration, width: video.videoWidth, height: video.videoHeight,
})

export const TrackingVideo = forwardRef<TrackingVideoHandle, Props>(function TrackingVideo({trackedURL, originalURL, trackedNeedsConversion, showTargetBoxes, frames, fps, selected, continuation, points, name, sourceWidth, sourceHeight, objectOptions, onSelectObject, namedObjectNavigation, onTimeChange, onPlayingChange, onDurationChange, onReadyChange}, ref) {
  const replay = useRef<HTMLElement>(null)
  const tracked = useRef<HTMLVideoElement>(null)
  const original = useRef<HTMLVideoElement>(null)
  const controller = useRef<SynchronizedPlayback | null>(null)
  const [originalPlayback, setOriginalPlayback] = useState<{url: string; info: OriginalPlaybackInfo | null} | null>(null)
  const playbackInfo = originalPlayback?.url === originalURL ? originalPlayback?.info ?? null : null
  const originalPrepared = playbackInfo !== null && 'prepared' in playbackInfo
  const originalTiming = playbackInfo && 'frameTimes' in playbackInfo ? playbackInfo : null
  const originalTimeline = useMemo(() => originalVideoTimeline(originalTiming, frames, fps), [originalTiming, frames, fps])
  const directPlayback = !originalPrepared && originalTiming !== null && (!frames.length || originalTimeline !== undefined)
  const originalSrc = originalURL && originalPlayback?.url === originalURL ?
    (directPlayback ? `${originalURL}?direct=1` : originalURL) : undefined
  const timeline = useRef({frameCount: frames.length, fps, originalTimeline})
  timeline.current = {frameCount: frames.length, fps, originalTimeline}
  const timeScale = useCallback((video: HTMLVideoElement) => {
    const {frameCount, fps, originalTimeline} = timeline.current
    return video === original.current && originalTimeline ? originalTimeline.scale : trackingTimeScale(video.duration, frameCount, fps)
  }, [])
  const fromMediaTime = useCallback((video: HTMLVideoElement, seconds: number) => {
    const mapping = video === original.current ? timeline.current.originalTimeline : undefined
    return mapping ? mapping.fromMediaTime(seconds) : seconds / timeScale(video)
  }, [timeScale])
  const [speed, setSpeed] = useState(1)
  const speedRef = useRef(speed)
  const setPlaybackSpeed = useCallback((rate: number) => {
    speedRef.current = rate
    setSpeed(rate)
    controller.current?.setRate(rate)
  }, [])
  const [time, setTime] = useState(0)
  const timeRef = useRef(0)
  const [loopCount, setLoopCount] = useState('30')
  const [frameLoop, setFrameLoop] = useState<FrameLoop | null>(null)
  const [playing, setPlaying] = useState(false)
  const [buffering, setBuffering] = useState(false)
  const [seeking, setSeeking] = useState(false)
  const [error, setError] = useState('')
  const [trackedInfo, setTrackedInfo] = useState(emptyVideoInfo)
  const [originalInfo, setOriginalInfo] = useState(emptyVideoInfo)
  const [originalPercent, setOriginalPercent] = useState<number | null>(0)
  const [closeupSize, setCloseupSize] = useState(() => {
    try {
      const saved = Number(localStorage.getItem(closeupSizeKey))
      if (validCloseupSize(saved)) return saved
    } catch { /* Storage can be unavailable. */ }
    return 50
  })
  const [closeupSizeInput, setCloseupSizeInput] = useState(() => String(closeupSize))
  const {canvas: closeupCanvas, crop, frame: originalFrame, move: moveCloseup, position: positionCloseup} = useReplayCloseup({
    video: original,
    url: originalInfo.failed ? undefined : originalSrc,
    frames, fromMediaTime, selected, continuation, size: closeupSize,
    sourceSize: {width: sourceWidth, height: sourceHeight},
  })
  const [overlayMode, setOverlayMode] = useState<OverlayMode>('selected')
  const maskID = `tracking-path-mask-${useId().replace(/[^a-zA-Z0-9_-]/g, '')}`
  const [overlaySettings, setOverlaySettings] = useState(overlayDefaults)
  const [overlayDraft, setOverlayDraft] = useState(() => draftFrom(overlayDefaults))
  const [settingsMessage, setSettingsMessage] = useState('')
  const [savingSettings, setSavingSettings] = useState(false)

  useEffect(() => {
    const abort = new AbortController()
    fetch('/api/v1/settings', {signal: abort.signal}).then(r => r.ok ? r.json() : Promise.reject()).then((config: AppSettings) => {
      const values = {...overlayDefaults, ...Object.fromEntries(Object.entries(config.tracking ?? {}).filter(([key, value]) => key in overlayDefaults && typeof value === 'number'))} as OverlaySettings
      setOverlaySettings(values); setOverlayDraft(draftFrom(values))
    }).catch(() => { if (!abort.signal.aborted) setSettingsMessage('Could not load overlay settings') })
    return () => abort.abort()
  }, [])

  useEffect(() => {
    try { localStorage.setItem(closeupSizeKey, String(closeupSize)) } catch { /* Storage can be unavailable. */ }
  }, [closeupSize])

  const nextOverlaySettings: OverlaySettings = {overlayBoxScale: Number(overlayDraft.overlayBoxScale), overlayBoxThickness: Number(overlayDraft.overlayBoxThickness), overlayPathThickness: Number(overlayDraft.overlayPathThickness)}
  const validOverlaySettings = Object.values(overlayDraft).every(value => value.trim() !== '') && Object.values(nextOverlaySettings).every(Number.isFinite) && nextOverlaySettings.overlayBoxScale >= 1 && nextOverlaySettings.overlayBoxScale <= 20 && nextOverlaySettings.overlayBoxThickness >= 0.25 && nextOverlaySettings.overlayBoxThickness <= 12 && nextOverlaySettings.overlayPathThickness >= 0.25 && nextOverlaySettings.overlayPathThickness <= 12
  const saveOverlaySettings = async () => {
    if (!validOverlaySettings) { setSettingsMessage('Enter a box scale from 1 to 20 and line thicknesses from 0.25 to 12 pixels.'); return }
    setSavingSettings(true); setSettingsMessage('')
    try {
      const latestResponse = await fetch('/api/v1/settings')
      if (!latestResponse.ok) throw new Error('Could not load settings')
      const latest: AppSettings = await latestResponse.json()
      const response = await fetch('/api/v1/settings', {method: 'PUT', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({...latest, tracking: {...latest.tracking, ...nextOverlaySettings}})})
      if (!response.ok) throw new Error('Could not save overlay settings')
      setOverlaySettings(nextOverlaySettings); setSettingsMessage('Overlay settings saved')
    } catch (e) { setSettingsMessage(e instanceof Error ? e.message : 'Could not save overlay settings') } finally { setSavingSettings(false) }
  }

  useEffect(() => {
    timeRef.current = 0
    setTime(0); setPlaying(false); setBuffering(false); setSeeking(false); setError('')
    setFrameLoop(null)
    setTrackedInfo(emptyVideoInfo)
  }, [trackedURL, originalURL])

  useEffect(() => {
    setOriginalInfo(emptyVideoInfo)
  }, [originalSrc])

  useEffect(() => {
    if (!originalURL) return
    const abort = new AbortController()
    fetch(`${originalURL}-timing`, {signal: abort.signal, cache: 'no-store'})
      .then(response => response.ok ? response.json() as Promise<OriginalPlaybackInfo | null> : null)
      .catch(() => null)
      .then(info => { if (!abort.signal.aborted) setOriginalPlayback({url: originalURL, info}) })
    return () => abort.abort()
  }, [originalURL])

  useEffect(() => {
    if (!originalURL || originalSrc !== originalURL || originalPrepared || originalInfo.loaded || originalInfo.failed) return
    const abort = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    setOriginalPercent(0)
    const poll = async () => {
      try {
        const response = await fetch(`${originalURL}-progress`, {signal: abort.signal, cache: 'no-store'})
        if (response.ok) {
          const progress: {percent: number | null} = await response.json()
          if (!abort.signal.aborted) setOriginalPercent(progress.percent)
        }
      } catch {
        // The video request owns playback errors. Retry the progress poll.
      } finally {
        if (!abort.signal.aborted) timer = setTimeout(poll, 1000)
      }
    }
    void poll()
    return () => { abort.abort(); clearTimeout(timer) }
  }, [originalURL, originalSrc, originalPrepared, originalInfo.loaded, originalInfo.failed])

  useEffect(() => {
    const videos = [tracked.current, original.current].filter((video): video is HTMLVideoElement => video !== null)
    setPlaying(false); setBuffering(false); setSeeking(false); onPlayingChange(false)
    if (!videos.length) return
    const player = createSynchronizedPlayback(videos, {
      onState: state => { setPlaying(state.wanted); setBuffering(state.buffering); setSeeking(state.seeking); onPlayingChange(state.wanted) },
      onTime: time => { timeRef.current = time; setTime(time); onTimeChange(time) },
      onError: () => setError('Playback could not start. Please try again.'),
      timeScale,
      toMediaTime: (video, time) => {
        const mapping = video === original.current ? timeline.current.originalTimeline : undefined
        return mapping ? mapping.toMediaTime(time) : time * timeScale(video)
      },
      fromMediaTime,
      frameRate: () => timeline.current.fps,
    })
    controller.current = player
    player.setRate(speedRef.current)
    let request = 0
    const update = (now: number) => { player.update(now); request = requestAnimationFrame(update) }
    request = requestAnimationFrame(update)
    return () => { cancelAnimationFrame(request); player.dispose(); if (controller.current === player) controller.current = null }
  }, [trackedURL, originalURL, onPlayingChange, onTimeChange, timeScale, fromMediaTime])

  const currentIndex = frameIndexAtTime(frames, time)
  const currentFrame = frames[currentIndex]
  const frameNumber = currentFrame ? currentFrame.source_frame ?? currentIndex + 1 : undefined
  const visibleObjectIDs = useMemo(() => new Set(objectOptions.map(object => object.id)), [objectOptions])
  const track = detectedReplayTrack(currentFrame, selected, continuation)
  const originalTrack = detectedReplayTrack(originalFrame, selected, continuation)
  const showSelected = showTargetBoxes && overlayMode === 'selected'
  const showAll = showTargetBoxes && overlayMode === 'all'
  const path = originalFrame ? pathAtTime(points, originalFrame.time_ms / 1000) : ''
  const width = sourceWidth || originalInfo.width || trackedInfo.width
  const height = sourceHeight || originalInfo.height || trackedInfo.height
  const box = track && width > 0 && height > 0 ? visibleTrackBox(track, width, height, overlaySettings.overlayBoxScale) : null
  const originalBox = originalTrack && width > 0 && height > 0 ? visibleTrackBox(originalTrack, width, height, overlaySettings.overlayBoxScale) : null
  const labelSize = Math.max(width, height) / 45
  const labelGap = Math.max(width, height) / 100
  const labelY = originalBox ? (originalBox.y >= labelSize + labelGap ? originalBox.y - labelGap : Math.min(height - labelGap, originalBox.y + originalBox.height + labelSize + labelGap)) : 0
  const label = name ? `${name} (#${originalTrack?.id})` : `#${originalTrack?.id}`
  const available = [trackedURL && !trackedInfo.failed ? trackedInfo : null, originalURL && !originalInfo.failed ? originalInfo : null].filter((info): info is typeof trackedInfo => info !== null)
  const ready = available.some(info => info.loaded)
  const durations = available.map(info => (
    info === originalInfo && originalTimeline ? originalTimeline.fromMediaTime(info.duration) :
      info.duration / trackingTimeScale(info.duration, frames.length, fps)
  )).filter(duration => Number.isFinite(duration) && duration > 0)
  const duration = durations.length ? Math.min(...durations) : 0
  useEffect(() => { onDurationChange(duration); onReadyChange(ready) }, [duration, ready, onDurationChange, onReadyChange])
  const mismatch = durations.length === 2 && Math.abs(durations[0] - durations[1]) > 0.15
  const formatTime = (seconds: number) => { const n = Math.max(0, Math.floor(seconds)); return `${Math.floor(n / 60)}:${String(n % 60).padStart(2, '0')}` }
  const seekReplay = useCallback((seconds: number, pause = false) => {
    const player = controller.current
    if (!player) return
    if (pause) player.pause()
    if (frameLoop && (seconds < frameLoop.start || seconds >= frameLoop.end)) {
      player.setLoop(null)
      setFrameLoop(null)
    }
    player.seek(seconds)
  }, [frameLoop])
  const seekToTrackFrame = useCallback((timeMS: number | undefined, pause = true) => {
    if (timeMS !== undefined) seekReplay(replayFrameSeekTime(frames, timeMS, fps), pause)
  }, [frames, fps, seekReplay])
  useImperativeHandle(ref, () => ({
    play: () => controller.current?.play(),
    pause: () => controller.current?.pause(),
    seek: seekReplay,
    seekFrame: timeMS => seekToTrackFrame(timeMS, false),
    setPlaybackSpeed,
    showObjectAtFrame: (timeMS, revealReplay) => {
      setOverlayMode('selected')
      seekToTrackFrame(timeMS)
      if (revealReplay) {
        replay.current?.focus({preventScroll: true})
        replay.current?.scrollIntoView({block: 'start'})
      }
    },
  }), [seekReplay, seekToTrackFrame, setPlaybackSpeed])
  const {previous, next} = adjacentReplayTimes(frames, points, currentIndex)
  const frameStepsAtPlaybackPosition = useCallback(() => adjacentReplayTimes(frames, points, frameIndexAtTime(frames, timeRef.current)), [frames, points])
  const first = points[0]?.time
  const last = points.at(-1)?.time
  useEffect(() => {
    if (!ready) return
    const handleReplayKey = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.altKey || event.metaKey || event.shiftKey) return
      const target = event.target
      if (!(target instanceof HTMLElement) || target.isContentEditable) return
      const focusedControl = target.closest('input, select, textarea, [role="textbox"], [role="combobox"], [role="slider"], [role="spinbutton"]')
      const canMoveFromControl = event.ctrlKey && replay.current?.contains(target) && target.matches('select, [role="combobox"], input[type="range"]')
      const closedObjectPicker = target.matches('.object-select-control > [role="combobox"][aria-expanded="false"]')
      if (focusedControl && !closedObjectPicker && !canMoveFromControl) return
      const scope = replay.current?.closest('.tracked-objects')
      if (!scope?.contains(target) && target !== document.body && target !== document.documentElement) return
      if (event.ctrlKey) {
        const direction = cropDirections.get(event.key)
        if (direction && moveCloseup(...direction)) event.preventDefault()
        return
      }
      const direction = event.key === 'ArrowLeft' ? 'previous' : event.key === 'ArrowRight' ? 'next' : undefined
      const timeMS = event.key === 'Home' ? first : event.key === 'End' ? last : direction ? frameStepsAtPlaybackPosition()[direction] : undefined
      if (timeMS === undefined || timeMS / 1000 >= duration) return
      event.preventDefault()
      if ((event.key === 'Home' || event.key === 'End') && event.repeat) return
      if (!event.repeat || ![tracked.current, original.current].some(video => video?.seeking)) {
        seekToTrackFrame(timeMS)
      }
    }
    document.addEventListener('keydown', handleReplayKey)
    return () => document.removeEventListener('keydown', handleReplayKey)
  }, [ready, first, last, duration, frameStepsAtPlaybackPosition, seekToTrackFrame, moveCloseup])

  const frameButtons = <>
    <button type="button" aria-keyshortcuts="ArrowLeft" title={points.length > 1 ? 'Previous detected frame (Left Arrow)' : 'Previous video frame (Left Arrow)'}
      disabled={!ready || previous === undefined || previous / 1000 >= duration} onClick={() => seekToTrackFrame(frameStepsAtPlaybackPosition().previous)}>Previous frame</button>
    <button type="button" aria-keyshortcuts="ArrowRight" title={points.length > 1 ? 'Next detected frame (Right Arrow)' : 'Next video frame (Right Arrow)'}
      disabled={!ready || next === undefined || next / 1000 >= duration} onClick={() => seekToTrackFrame(frameStepsAtPlaybackPosition().next)}>Next frame</button>
  </>

  const positionCloseupOnVideo = (event: MouseEvent<HTMLDivElement>) => {
    if (!crop || crop.following) return
    const bounds = event.currentTarget.getBoundingClientRect()
    if (positionCloseup((event.clientX - bounds.left) / bounds.width * crop.frameWidth, (event.clientY - bounds.top) / bounds.height * crop.frameHeight)) {
      replay.current?.focus({preventScroll: true})
    }
  }
  const cropOutline = !seeking && crop && <div className="video-closeup-outline" aria-hidden="true" style={{
    left: `${crop.x / crop.frameWidth * 100}%`,
    top: `${crop.y / crop.frameHeight * 100}%`,
    width: `${crop.size / crop.frameWidth * 100}%`,
    height: `${crop.size / crop.frameHeight * 100}%`,
  }}/>
  function handleOriginalError() {
    if (directPlayback && originalURL) {
      setOriginalPlayback({url: originalURL, info: null})
    } else {
      setOriginalInfo({...emptyVideoInfo, failed: true})
    }
  }
  function togglePlayback() {
    setError('')
    if (playing) controller.current?.pause()
    else controller.current?.play()
  }
  const requestedFrames = Number(loopCount)
  const validLoopCount = Number.isSafeInteger(requestedFrames) && requestedFrames > 0
  function toggleLoop() {
    const player = controller.current
    if (!player) return
    if (frameLoop) {
      player.setLoop(null)
      setFrameLoop(null)
      return
    }
    const firstIndex = frameIndexAtTime(frames, timeRef.current)
    const firstFrame = frames[firstIndex]
    if (!firstFrame || !ready || !validLoopCount) return
    const lastPlayable = frameAtTime(frames, duration - 0.001)
    const lastIndex = Math.min(firstIndex + requestedFrames - 1, lastPlayable ? frames.indexOf(lastPlayable) : frames.length - 1)
    if (lastIndex < firstIndex) return
    const lastFrame = frames[lastIndex]
    const followingFrame = frames[lastIndex + 1]
    // Recorded timestamps are truncated to milliseconds. Seek just inside
    // the first frame and wrap at the start of the frame after the range.
    const start = (firstFrame.time_ms + 1) / 1000
    const end = Math.min(duration, followingFrame ? followingFrame.time_ms / 1000 : lastFrame.time_ms / 1000 + 1 / fps)
    if (start >= end) return
    const range = {start, end, lastFrame: lastFrame.time_ms / 1000, firstFrame: firstFrame.source_frame ?? firstIndex + 1, lastSourceFrame: lastFrame.source_frame ?? lastIndex + 1}
    setError('')
    setFrameLoop(range)
    player.setLoop(range)
    player.seek(start)
    player.play()
  }
  return <section ref={replay} tabIndex={0} className="video-comparison" aria-label="Tracked and original videos">
    <div className="video-overlay-controls">
      <ObjectSelect label="Selected object" options={objectOptions} value={selected} onChange={onSelectObject}/>
      {namedObjectNavigation && <div className="named-object-navigation" role="group" aria-label="Named object navigation">
        <button type="button" disabled={!namedObjectNavigation.previous} onClick={namedObjectNavigation.previous}>Previous named object</button>
        <button type="button" disabled={!namedObjectNavigation.next} onClick={namedObjectNavigation.next}>Next named object</button>
      </div>}
      <label className="original-overlay-option">Original video overlay <select value={overlayMode} disabled={!originalURL || !showTargetBoxes} onChange={e => setOverlayMode(e.target.value as OverlayMode)}>
        <option value="off">Off</option>
        <option value="selected">Selected object</option>
        <option value="all">All targets</option>
      </select></label>
      <button type="button" aria-keyshortcuts="Home" title="Go to object’s first position (Home)" disabled={!ready || first === undefined || first / 1000 >= duration} onClick={() => seekToTrackFrame(first)}>Go to object’s first position</button>
      <button type="button" aria-keyshortcuts="End" title="Go to object’s last position (End)" disabled={!ready || last === undefined || last / 1000 >= duration} onClick={() => seekToTrackFrame(last)}>Go to object’s last position</button>
      {frameButtons}
    </div>
    <details className="video-overlay-settings"><summary>Overlay appearance</summary><div>
      <label>Box size multiplier <input type="number" min="1" max="20" step="0.5" value={overlayDraft.overlayBoxScale} onChange={e => setOverlayDraft(current => ({...current, overlayBoxScale: e.target.value}))}/></label>
      <label>Box line thickness (px) <input type="number" min="0.25" max="12" step="0.25" value={overlayDraft.overlayBoxThickness} onChange={e => setOverlayDraft(current => ({...current, overlayBoxThickness: e.target.value}))}/></label>
      <label>Tracking line thickness (px) <input type="number" min="0.25" max="12" step="0.25" value={overlayDraft.overlayPathThickness} onChange={e => setOverlayDraft(current => ({...current, overlayPathThickness: e.target.value}))}/></label>
      <button type="button" disabled={savingSettings || !validOverlaySettings} onClick={() => void saveOverlaySettings()}>{savingSettings ? 'Saving…' : 'Save appearance'}</button>
    </div>{settingsMessage && <p role="status">{settingsMessage}</p>}</details>
    <section className="video-closeup" aria-label="Video close-up" aria-keyshortcuts="Control+ArrowLeft Control+ArrowRight Control+ArrowUp Control+ArrowDown">
      <h3>Close-up</h3>
      <div className="video-closeup-content">
        <canvas ref={closeupCanvas} width={closeupSize} height={closeupSize} role="img" aria-label="Magnified video area" style={{visibility: seeking ? 'hidden' : undefined}}/>
        <div>
          <label>Crop size (px) <input type="number" min="1" max={closeupMaxSize} step="1" value={closeupSizeInput} onChange={event => {
            const {value, valueAsNumber} = event.currentTarget
            setCloseupSizeInput(value)
            if (validCloseupSize(valueAsNumber)) setCloseupSize(valueAsNumber)
          }} onBlur={() => setCloseupSizeInput(String(closeupSize))}/></label>
          <p className="muted">{!originalURL || originalInfo.failed ? 'Original video unavailable.' : !crop ? 'Waiting for the original video…' :
            crop.following ? (originalTrack?.id === selected ? 'Following the selected object.' : `Following the selected object via track #${originalTrack?.id}.`) :
              <>Click the original video or use <kbd>Ctrl</kbd> + arrow keys to move the crop.</>}</p>
        </div>
      </div>
    </section>
    <div className="video-comparison-grid">
      <div>{trackedURL ? <><ReplayVideoPane title="Tracked video" width={trackedInfo.width} height={trackedInfo.height} playing={playing} onTogglePlayback={togglePlayback} frameControls={frameButtons} frameNumber={frameNumber}>
        <video ref={tracked} muted playsInline preload="auto" src={trackedURL} onLoadedMetadata={e => setTrackedInfo(loadedVideoInfo(e.currentTarget))} onError={() => setTrackedInfo({...emptyVideoInfo, failed: true})}>Your browser cannot play this video.</video>
        {!seeking && showTargetBoxes && trackedInfo.loaded && box && <svg className="tracked-video-overlay" viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" aria-hidden="true">
          <rect {...box} fill="none" stroke="#ffe358" strokeWidth={overlaySettings.overlayBoxThickness} vectorEffect="non-scaling-stroke"/>
        </svg>}
      </ReplayVideoPane>{trackedInfo.failed ? <p className="error" role="alert">The tracked video could not be played.</p> : trackedNeedsConversion && !trackedInfo.loaded ? <p className="muted" role="status">Preparing tracked video for playback…</p> : null}</> : <><h3>Tracked video</h3><p className="muted">No tracked video is available.</p></>}</div>
      <div>{originalURL ? <><ReplayVideoPane title="Original video" width={originalInfo.width} height={originalInfo.height} playing={playing} onTogglePlayback={togglePlayback}
        onFrameClick={positionCloseupOnVideo} manualCrop={!!crop && !crop.following} frameControls={frameButtons} frameNumber={originalFrame?.source_frame}>
        <video ref={original} muted playsInline preload="auto" src={originalSrc} onLoadedMetadata={e => setOriginalInfo(loadedVideoInfo(e.currentTarget))} onError={handleOriginalError}>Your browser cannot play this video.</video>
        {!seeking && (showAll || showSelected && selected !== null) && width > 0 && height > 0 && <svg className="tracked-video-overlay" viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" aria-hidden="true">
        {showAll && originalFrame?.tracks?.filter(item => !item.missed_frames && visibleObjectIDs.has(item.id)).map(item =>
          <rect key={item.id} {...visibleTrackBox(item, width, height, overlaySettings.overlayBoxScale)} fill="none" stroke="#ff5858" strokeWidth={overlaySettings.overlayBoxThickness} vectorEffect="non-scaling-stroke"/>)}
        {showSelected && originalBox && <defs><mask id={maskID} maskUnits="userSpaceOnUse" x="0" y="0" width={width} height={height}><rect x="0" y="0" width={width} height={height} fill="white"/><rect x={originalBox.x} y={originalBox.y} width={originalBox.width} height={originalBox.height} fill="black"/></mask></defs>}
        {showSelected && path && <polyline points={path} fill="none" stroke="#ffe358" strokeWidth={overlaySettings.overlayPathThickness} vectorEffect="non-scaling-stroke" mask={originalBox ? `url(#${maskID})` : undefined}/>}
        {showSelected && originalBox && <><rect {...originalBox} fill="none" stroke="#ff5858" strokeWidth={overlaySettings.overlayBoxThickness} vectorEffect="non-scaling-stroke"/><text x={Math.max(0, Math.min(originalBox.x, width-width/5))} y={labelY} fontSize={labelSize} fill="#fff" stroke="#000" strokeWidth={Math.max(width, height)/400} paintOrder="stroke">{label}</text></>}
      </svg>}{cropOutline}</ReplayVideoPane>{originalInfo.failed ? <p className="error" role="alert">The original video could not be played. Conversion requires FFmpeg on the server.</p> : !originalInfo.loaded ? <p className="muted" role="status">
        {originalSrc === originalURL && !originalPrepared && originalPercent !== 100 ?
          <>Preparing original video for playback…{originalPercent !== null && ` ${originalPercent}%`}</> : 'Loading original video…'}
      </p> : showSelected && selected === null ? <p className="muted">Select an object above to see its overlay.</p> : showSelected && originalFrame && !originalTrack ? <p className="muted">The selected object has no recorded position at this point in the video.</p> : null}</> : <><h3>Original video</h3><p className="muted">No original video was saved or could be matched to this event. New tracking sessions save an original event video by default.</p></>}</div>
    </div>
    <div className="video-comparison-controls">
      <button type="button" disabled={!ready} onClick={togglePlayback}>{playing ? 'Pause' : 'Play'}</button>
      <label>Playback speed <select value={speed} onChange={event => setPlaybackSpeed(Number(event.currentTarget.value))}>
        <option value={1}>1×</option>
        <option value={0.5}>1/2×</option>
        <option value={0.25}>1/4×</option>
        <option value={0.1}>1/10×</option>
        <option value={0.05}>1/20×</option>
      </select></label>
      <button type="button" disabled={!ready} onClick={() => seekReplay(timeRef.current - 5)}>−5 seconds</button>
      <input aria-label="Video position" type="range" min="0" max={duration || 0} step="0.01" value={Math.min(time, duration || 0)} disabled={!ready || !duration} onChange={e => seekReplay(Number(e.target.value))}/>
      <button type="button" disabled={!ready} onClick={() => seekReplay(timeRef.current + 5)}>+5 seconds</button>
      <span>{formatTime(time)} / {formatTime(duration)}{frameNumber !== undefined && ` · Frame ${frameNumber.toLocaleString()}`}</span>
      {seeking ? <span role="status">Seeking…</span> : buffering && <span role="status">Buffering both videos…</span>}
    </div>
    <div className="video-loop-controls">
      <label>Frames to loop <input type="number" min="1" step="1" value={loopCount} disabled={frameLoop !== null} onChange={event => setLoopCount(event.currentTarget.value)}/></label>
      <button type="button" disabled={!frameLoop && (!ready || !currentFrame || !validLoopCount)} onClick={toggleLoop}>
        {frameLoop ? 'Stop loop' : 'Loop from this frame'}
      </button>
      {frameLoop && <span role="status">Looping frames {frameLoop.firstFrame.toLocaleString()}–{frameLoop.lastSourceFrame.toLocaleString()}</span>}
    </div>
    {mismatch && <p className="muted">The recordings have different lengths; playback stops at the end of the shorter video.</p>}
    {error && <p className="error" role="alert">{error}</p>}
  </section>
})
