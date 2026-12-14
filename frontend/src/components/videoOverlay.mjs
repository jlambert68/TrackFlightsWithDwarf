// Metadata timestamps are relative to the first frame in each recorded video.
export function frameAtTime(frames, seconds) {
  return frames[frameIndexAtTime(frames, seconds)]
}

export function frameIndexAtTime(frames, seconds) {
  const time = seconds * 1000
  let low = 0, high = frames.length
  while (low < high) {
    const middle = (low + high) >>> 1
    if (frames[middle].time_ms <= time + 0.1) low = middle + 1
    else high = middle
  }
  return low - 1
}

export function selectedTrackAtTime(frames, selected, seconds) {
  if (selected == null) return undefined
  return frameAtTime(frames, seconds)?.tracks?.find(track => track.id === selected)
}

export function detectedReplayTrack(frame, selected, continuation) {
  if (selected == null) return undefined
  const tracks = frame?.tracks
  return tracks?.find(track => track.id === selected && !track.missed_frames) ??
    (continuation && frame?.time_ms > continuation.after ? tracks?.find(track => track.id === continuation.id && !track.missed_frames) : undefined)
}

function trackBoxesOverlap(a, b) {
  const width = Math.min(a.box_x + a.box_width, b.box_x + b.box_width) - Math.max(a.box_x, b.box_x)
  const height = Math.min(a.box_y + a.box_height, b.box_y + b.box_height) - Math.max(a.box_y, b.box_y)
  const area = Math.min(a.box_width * a.box_height, b.box_width * b.box_height)
  return width > 0 && height > 0 && area > 0 && width * height >= area * 0.18
}

// Use a second ID only when the user gave it the same name and the two
// tracks moved together in multiple frames where both were detected.
export function replayTrackContinuation(objects, names, selected) {
  const observations = objects.get(selected)
  const name = names[selected]?.trim()
  if (!name || !observations || observations.length < 3) return undefined
  const end = observations.at(-1).time
  let continuation
  for (const [id, candidate] of objects) {
    if (id === selected || names[id]?.trim() !== name || candidate.length < 3 ||
        candidate.at(-1).time <= end) continue
    const shared = []
    let matching = 0
    let i = nextPointIndex(candidate, observations[0].time - 1)
    for (const observation of observations) {
      while (i < candidate.length && candidate[i].time < observation.time) i++
      const other = candidate[i]
      if (!other || other.time !== observation.time) continue
      shared.push([observation.track, other.track])
      if (trackBoxesOverlap(observation.track, other.track)) matching++
    }
    if (candidate[i]?.time !== end || matching < 3 || matching < 0.75 * shared.length) continue
    const [a, b] = shared[0]
    const [endA, endB] = shared.at(-1)
    const dxA = endA.x - a.x, dyA = endA.y - a.y
    const dxB = endB.x - b.x, dyB = endB.y - b.y
    const movement = Math.hypot(dxA, dyA) * Math.hypot(dxB, dyB)
    if (!(movement >= 36 && dxA * dxB + dyA * dyB >= 0.9 * movement)) continue
    if (continuation !== undefined) return undefined
    continuation = {id, after: end}
  }
  return continuation
}

// Points contain only actual detections of the selected object. Frame stepping
// skips any frames where the tracker only retained a last-seen position.
export function adjacentTrackTimes(points, timeMS) {
  const next = nextPointIndex(points, timeMS)
  const before = points[next - 1]
  return {
    previous: before?.time === timeMS ? points[next - 2]?.time : before?.time,
    next: points[next]?.time,
  }
}

export function adjacentReplayTimes(frames, points, frameIndex) {
  if (points.length > 1) return adjacentTrackTimes(points, frames[frameIndex]?.time_ms ?? -Infinity)
  return {previous: frames[frameIndex - 1]?.time_ms, next: frames[frameIndex + 1]?.time_ms}
}

export function replayFrameSeekTime(frames, timeMS, fps) {
  const following = frames[frameIndexAtTime(frames, timeMS / 1000) + 1]?.time_ms
  const secondsInFrame = following > timeMS ? (following - timeMS) / 1000 : 1 / fps
  return timeMS / 1000 + secondsInFrame / 2
}

// Report time on the tracking timeline when a CFR export rounded the nominal
// FPS slightly. Real duration differences still use the shared clock as-is.
export function trackingTimeScale(duration, frameCount, fps) {
  if (!Number.isFinite(duration) || duration <= 0 || !frameCount || !fps) return 1
  return Math.abs(frameCount / duration - fps) <= 0.001 ? duration * fps / frameCount : 1
}

// Map the tracking clock to the original MP4's presentation timestamps.
// Interpolation retains positions inside a frame when seeking or playing.
export function originalVideoTimeline(original, frames, fps) {
  if (!original || !frames.length || frames.length !== original.frameTimes.length) return undefined
  const trackingTimes = frames.map(frame => frame.time_ms / 1000)
  if (trackingTimes.some((time, index) => !Number.isFinite(time) || (index > 0 && time <= trackingTimes[index - 1]))) return undefined
  const trackingEnd = trackingTimes.at(-1) + 1 / fps
  const {frameTimes, duration} = original
  return {
    scale: duration / trackingEnd,
    toMediaTime: seconds => mapFrameTime(seconds, trackingTimes, trackingEnd, frameTimes, duration),
    fromMediaTime: seconds => mapFrameTime(seconds, frameTimes, duration, trackingTimes, trackingEnd),
  }
}

function mapFrameTime(seconds, from, fromEnd, to, toEnd) {
  if (seconds <= from[0]) return to[0]
  if (seconds >= fromEnd) return toEnd
  let low = 0, high = from.length
  while (low < high) {
    const middle = (low + high) >>> 1
    if (from[middle] <= seconds) low = middle + 1
    else high = middle
  }
  const index = low - 1
  const fraction = (seconds - from[index]) / ((from[low] ?? fromEnd) - from[index])
  return to[index] + fraction * ((to[low] ?? toEnd) - to[index])
}

// Crops can be sampled less often than tracking frames. Avoid showing a stale
// image when there is a long gap in the saved crops.
export function nearestCrop(crops, frame, maxDistance) {
  let low = 0, high = crops.length
  while (low < high) {
    const middle = (low + high) >>> 1
    if (crops[middle].frame < frame) low = middle + 1
    else high = middle
  }
  const before = crops[low - 1], after = crops[low]
  const closest = !before ? after : !after || frame - before.frame <= after.frame - frame ? before : after
  return closest && Math.abs(closest.frame - frame) <= maxDistance ? closest : undefined
}

// Expand tiny boxes for display while retaining the detected center.
export function visibleTrackBox(track, width, height, scale = 4) {
  const boxWidth = Math.min(width, Math.max(track.box_width * scale, width * scale * 0.01))
  const boxHeight = Math.min(height, Math.max(track.box_height * scale, height * scale * 0.01))
  const centerX = track.box_x + track.box_width / 2
  const centerY = track.box_y + track.box_height / 2
  return {
    x: Math.max(0, Math.min(width - boxWidth, centerX - boxWidth / 2)),
    y: Math.max(0, Math.min(height - boxHeight, centerY - boxHeight / 2)),
    width: boxWidth,
    height: boxHeight,
  }
}

function nextPointIndex(points, timeMS) {
  let low = 0, high = points.length
  while (low < high) {
    const middle = (low + high) >>> 1
    if (points[middle].time <= timeMS) low = middle + 1
    else high = middle
  }
  return low
}

export function pathAtTime(points, seconds, maxPoints = 1000) {
  const low = nextPointIndex(points, seconds * 1000 + 0.1)
  const count = Math.min(low, maxPoints)
  if (!count) return ''
  if (count === 1) return `${points[0].x},${points[0].y}`
  return Array.from({length: count}, (_, i) => {
    const point = points[Math.floor(i * (low - 1) / (count - 1))]
    return `${point.x},${point.y}`
  }).join(' ')
}
