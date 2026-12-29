import { useEffect, useRef, useState } from 'react'

export type TrackingStatus = {
  Job: string; Running: boolean; State: string; Error: string; ShutterMS: number
  Locked: boolean; Recording: boolean; Test: boolean; HomeOnly: boolean
  AlignOnly: boolean; DayAlign: boolean; Joystick?: unknown
}

export function trackingJob(s?: TrackingStatus) {
  return s?.Running && !s.Test && !s.HomeOnly && !s.AlignOnly && !s.DayAlign && !s.Joystick
    && !s.Error && s.State !== 'Stopping' ? s.Job : ''
}

// A fast pitch drop followed by progressively smaller rebounds.
function boing(ctx: AudioContext, pitch: number) {
  const tone = ctx.createOscillator()
  const envelope = ctx.createGain()
  const now = ctx.currentTime
  tone.frequency.setValueAtTime(pitch * 1.65, now)
  for (const [seconds, ratio] of [[.045, .78], [.095, 1.22], [.15, .9], [.205, 1.06], [.27, 1]]) {
    tone.frequency.exponentialRampToValueAtTime(pitch * ratio, now + seconds)
  }
  envelope.gain.setValueAtTime(0, now)
  envelope.gain.linearRampToValueAtTime(.12, now + .008)
  envelope.gain.exponentialRampToValueAtTime(.0001, now + .36)
  tone.connect(envelope).connect(ctx.destination)
  tone.start(now)
  tone.stop(now + .37)
  return () => envelope.disconnect()
}

export function useTrackingSounds(status: TrackingStatus | undefined, offline: boolean) {
  const audio = useRef<AudioContext | null>(null)
  const [enabled, setEnabled] = useState(true)
  const [listening, setListening] = useState('')
  const [unavailable, setUnavailable] = useState(false)
  const job = trackingJob(status)
  const checked = job ? enabled && listening === job : enabled

  // Call synchronously from a click, before awaiting the start request.
  function unlock() {
    const failed = () => { setUnavailable(true); setEnabled(false) }
    try {
      audio.current ??= new AudioContext()
      setUnavailable(false)
      void audio.current.resume().catch(failed)
    } catch { failed() }
  }

  function toggle(on: boolean) {
    setEnabled(on)
    if (on) unlock()
    setListening(on ? job : '')
  }

  // The shutter is verified after preparation and any motor homing.
  const playing = checked && !!job && !offline && status?.ShutterMS === 5 && status.State !== 'Ending capture'
  const high = !!(status?.Locked || status?.Recording)
  useEffect(() => {
    const ctx = audio.current
    if (!playing || !ctx) return
    let silence: (() => void) | undefined
    const play = () => {
      if (ctx.state === 'running') silence = boing(ctx, high ? 560 : 280)
    }
    play()
    const timer = window.setInterval(play, high ? 1000 : 3000)
    return () => { window.clearInterval(timer); silence?.() }
  }, [playing, high])

  useEffect(() => () => { void audio.current?.close(); audio.current = null }, [])
  return { checked, toggle, unavailable, prepare: () => { if (enabled) unlock() }, listen: setListening }
}
