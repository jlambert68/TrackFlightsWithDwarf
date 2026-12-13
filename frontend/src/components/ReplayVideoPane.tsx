import { useEffect, useRef, useState } from 'react'
import type { CSSProperties, MouseEventHandler, ReactNode } from 'react'

type Props = {
  title: string
  width: number
  height: number
  playing: boolean
  onTogglePlayback: () => void
  frameControls: ReactNode
  frameNumber?: number
  onFrameClick?: MouseEventHandler<HTMLDivElement>
  manualCrop?: boolean
  children: ReactNode
}

export function ReplayVideoPane({title, width, height, playing, onTogglePlayback, frameControls, frameNumber, onFrameClick, manualCrop, children}: Props) {
  const pane = useRef<HTMLDivElement>(null)
  const [fullscreen, setFullscreen] = useState(false)
  const [error, setError] = useState('')
  const enabled = document.fullscreenEnabled && width > 0 && height > 0

  useEffect(() => {
    const update = () => setFullscreen(document.fullscreenElement === pane.current)
    document.addEventListener('fullscreenchange', update)
    return () => document.removeEventListener('fullscreenchange', update)
  }, [])

  async function toggleFullscreen() {
    const element = pane.current
    if (!element) return
    setError('')
    try {
      if (document.fullscreenElement === element) await document.exitFullscreen()
      else await element.requestFullscreen()
    } catch {
      setError('Could not switch fullscreen mode.')
    }
  }

  return <div ref={pane} className="replay-video-pane" style={{'--video-aspect': height > 0 ? width / height : 16 / 9} as CSSProperties}>
    <header>
      <h3>{title}</h3>
      <div className="replay-video-actions">
        {fullscreen && <>
          <button type="button" onClick={onTogglePlayback}>{playing ? 'Pause' : 'Play'}</button>
          {frameControls}
          {frameNumber !== undefined && <span>Frame {frameNumber.toLocaleString()}</span>}
        </>}
        <button type="button" disabled={!fullscreen && !enabled} onClick={() => void toggleFullscreen()}
          aria-label={`${fullscreen ? 'Exit fullscreen for' : 'Fullscreen'} ${title.toLowerCase()}`}>
          {fullscreen ? 'Exit fullscreen' : 'Fullscreen'}
        </button>
      </div>
    </header>
    <div className="replay-video-stage">
      <div className={`tracked-video-player${manualCrop ? ' video-closeup-manual' : ''}`} onClick={onFrameClick}>
        {children}
      </div>
    </div>
    {error && <p className="error" role="alert">{error}</p>}
  </div>
}
