import { useCallback, useEffect, useRef, useState } from 'react'
import type { RefObject } from 'react'
import { detectedReplayTrack, frameAtTime } from './videoOverlay.mjs'
import type { TrackContinuation, VideoFrame } from './videoOverlay.mjs'

type FrameSize = {width: number; height: number}
type Crop = {x: number; y: number; size: number; frameWidth: number; frameHeight: number; following: boolean}
type Props = {
  video: RefObject<HTMLVideoElement | null>
  url?: string
  frames: VideoFrame[]
  fromMediaTime: (video: HTMLVideoElement, seconds: number) => number
  selected: number | null
  continuation?: TrackContinuation
  sourceSize: FrameSize
  size: number
}

export function useReplayCloseup({video, url, frames, fromMediaTime, selected, continuation, sourceSize: {width, height}, size}: Props) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const center = useRef<{x: number; y: number} | null>(null)
  const presented = useRef<{video: HTMLVideoElement; url: string; time: number} | null>(null)
  const [snapshot, setSnapshot] = useState<{url: string; frame?: VideoFrame; crop: Crop}>()
  const currentSnapshot = snapshot?.url === url ? snapshot : undefined
  const {crop, frame} = currentSnapshot ?? {}

  const paint = useCallback((media: HTMLVideoElement, mediaTime: number) => {
    if (!url || media.readyState < 2 || media.seeking || media.error || !media.videoWidth || !media.videoHeight) return
    const frameWidth = width || media.videoWidth
    const frameHeight = height || media.videoHeight
    const frame = frameAtTime(frames, fromMediaTime(media, mediaTime))
    const track = detectedReplayTrack(frame, selected, continuation)
    const following = !!track && track.box_width > 0 && track.box_height > 0 &&
      [track.box_x, track.box_y, track.box_width, track.box_height].every(Number.isFinite)
    const point = following ? {x: track.box_x + track.box_width / 2, y: track.box_y + track.box_height / 2} :
      {x: (center.current?.x ?? 0.5) * frameWidth, y: (center.current?.y ?? 0.5) * frameHeight}
    const side = Math.min(size, frameWidth, frameHeight)
    const x = Math.max(0, Math.min(frameWidth - side, Math.round(point.x - side / 2)))
    const y = Math.max(0, Math.min(frameHeight - side, Math.round(point.y - side / 2)))
    const scaleX = media.videoWidth / frameWidth
    const scaleY = media.videoHeight / frameHeight
    presented.current = {video: media, url, time: mediaTime}
    center.current = {x: (x + side / 2) / frameWidth, y: (y + side / 2) / frameHeight}
    const context = canvas.current?.getContext('2d')
    if (context) {
      context.imageSmoothingEnabled = false
      context.drawImage(media, x * scaleX, y * scaleY, side * scaleX, side * scaleY, 0, 0, size, size)
    }
    // Keep the crop outline and overlay on the frame that supplied the pixels.
    setSnapshot(current => current?.url === url && current.frame === frame &&
      current.crop.x === x && current.crop.y === y && current.crop.size === side &&
      current.crop.frameWidth === frameWidth && current.crop.frameHeight === frameHeight && current.crop.following === following ?
      current : {url, frame, crop: {x, y, size: side, frameWidth, frameHeight, following}})
  }, [width, height, size, frames, fromMediaTime, selected, continuation, url])

  useEffect(() => {
    const media = video.current
    if (!url || !media) {
      canvas.current?.getContext('2d')?.clearRect(0, 0, size, size)
      setSnapshot(undefined)
      return
    }
    const paintCurrent = () => paint(media, media.currentTime)
    media.addEventListener('loadeddata', paintCurrent)
    media.addEventListener('seeked', paintCurrent)
    paint(media, presented.current?.video === media && presented.current.url === url ? presented.current.time : media.currentTime)
    let request: number
    let cancel: () => void
    if (typeof media.requestVideoFrameCallback === 'function') {
      const onFrame: VideoFrameRequestCallback = (_, frame) => {
        paint(media, frame.mediaTime)
        request = media.requestVideoFrameCallback(onFrame)
      }
      request = media.requestVideoFrameCallback(onFrame)
      cancel = () => media.cancelVideoFrameCallback(request)
    } else {
      const update = () => {
        if (presented.current?.video !== media || presented.current.url !== url || presented.current.time !== media.currentTime) paintCurrent()
        request = requestAnimationFrame(update)
      }
      request = requestAnimationFrame(update)
      cancel = () => cancelAnimationFrame(request)
    }
    return () => {
      cancel()
      media.removeEventListener('loadeddata', paintCurrent)
      media.removeEventListener('seeked', paintCurrent)
    }
  }, [video, url, size, paint])

  const position = useCallback((x: number, y: number) => {
    const media = video.current
    if (!media || media.error || media.seeking || !crop || crop.following) return false
    center.current = {x: x / crop.frameWidth, y: y / crop.frameHeight}
    paint(media, presented.current?.video === media && presented.current.url === url ? presented.current.time : media.currentTime)
    return true
  }, [video, crop, paint, url])

  const move = useCallback((dx: number, dy: number) => {
    if (!crop) return false
    const step = Math.max(1, Math.round(crop.size / 5))
    return position(crop.x + crop.size / 2 + dx * step, crop.y + crop.size / 2 + dy * step)
  }, [crop, position])

  return {canvas, crop, frame, move, position}
}
