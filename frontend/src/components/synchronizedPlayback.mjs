// Both videos use the same timeline. Only this controller starts, pauses or
// seeks them; the first available video supplies the playback clock.
export function createSynchronizedPlayback(videos, {
  onState, onTime, onError, timeScale = () => 1, frameRate = () => 30,
  toMediaTime = (video, time) => time * timeScale(video),
  fromMediaTime = (video, time) => time / timeScale(video),
}) {
  let wanted = false, buffering = false, starting = false, disposed = false, generation = 0
  let time = 0, rate = 1, paced = false, pacePaused = false, paceStart = null
  let loop = null
  const loopReached = new Set()
  const cleanups = []
  const availableVideos = () => videos.filter(video => video.readyState >= 1 && !video.error)
  const position = video => fromMediaTime(video, video.currentTime)
  const endTime = media => Math.min(...media.map(video => fromMediaTime(video, video.duration)).filter(Number.isFinite))
  const activeLoop = media => {
    if (!loop) return null
    const end = Math.min(loop.end, endTime(media))
    return loop.start < end ? {
      start: loop.start,
      end,
      lastFrame: end === loop.end && loop.lastFrame !== undefined ? loop.lastFrame : end - 1 / frameRate(),
    } : null
  }
  const notify = () => onState({wanted, buffering, seeking: availableVideos().some(video => video.seeking)})
  const reportTime = seconds => { time = seconds; onTime(time) }
  const pauseMedia = () => { generation++; starting = false; for (const video of availableVideos()) video.pause() }
  const resetPacing = () => { paceStart = null; pacePaused = false }
  const applyRate = media => {
    // Let the browser decode continuously at a supported rate. Pacing
    // below that rate avoids a full keyframe seek for every source frame.
    let supported = rate
    for (const candidate of [rate, 0.063, 0.125, 0.25, 0.5, 1]) {
      if (candidate < rate) continue
      try {
        for (const video of media) video.playbackRate = candidate * timeScale(video)
        supported = candidate
        break
      } catch {
        if (candidate !== 1) continue
        for (const video of media) video.playbackRate = 1
        supported = 1
      }
    }
    if ((supported > rate) !== paced) {
      paced = supported > rate
      resetPacing()
      pauseMedia()
      buffering = false
      notify()
    }
  }
  const ready = media => media.every(video => !video.seeking && video.readyState >= 3)
  const startMedia = () => {
    const available = availableVideos()
    const media = available.filter(video => !loopReached.has(video))
    if (disposed || !wanted || pacePaused || starting || !media.length || media.some(video => video.seeking) || (buffering && !ready(media))) return
    const range = activeLoop(available)
    // Repeating a single frame keeps it on screen.
    if (range && range.lastFrame <= range.start) return
    buffering = false
    starting = true
    const current = ++generation
    notify()
    // Invoke play synchronously from the button handler to retain the user gesture.
    let starts
    try { starts = media.map(video => video.play()) } catch (error) { starts = [Promise.reject(error)] }
    Promise.all(starts).then(() => {
      if (disposed || current !== generation) return
      starting = false
      notify()
    }).catch(error => {
      if (disposed || current !== generation) return
      wanted = false; buffering = false; pauseMedia(); notify(); onError(error)
    })
  }
  const waiting = event => {
    if (!wanted || disposed || pacePaused || loopReached.has(event.currentTarget) || !availableVideos().includes(event.currentTarget)) return
    resetPacing()
    buffering = true
    pauseMedia()
    notify()
  }
  const available = () => {
    if (wanted && (buffering || availableVideos().some(video => video.paused && !loopReached.has(video)))) startMedia()
  }
  const seekFinished = () => { notify(); available() }
  const seek = seconds => {
    const media = availableVideos()
    if (disposed || !Number.isFinite(seconds)) return
    loopReached.clear()
    resetPacing()
    const target = Math.max(0, Math.min(seconds, endTime(media)))
    pauseMedia()
    buffering = false
    for (const video of media) {
      const mediaTime = toMediaTime(video, target)
      if (Math.abs(video.currentTime - mediaTime) > 0.001) video.currentTime = mediaTime
    }
    reportTime(target)
    notify()
    if (wanted && !media.some(video => video.seeking)) startMedia()
  }
  // An original video may take a long time to prepare. Let the ready video
  // play independently and synchronize the other one when it becomes usable.
  const mediaChanged = () => { applyRate(availableVideos()); seek(time) }
  const ended = () => {
    const media = availableVideos()
    const range = activeLoop(media)
    if (wanted && range) { seek(range.start); return }
    wanted = false; buffering = false; pauseMedia(); notify()
    const primary = media[0]
    if (primary) reportTime(position(primary))
  }
  for (const video of videos) {
    for (const [name, handler] of [['waiting', waiting], ['canplay', available], ['seeked', seekFinished], ['ended', ended], ['loadedmetadata', mediaChanged], ['error', mediaChanged]]) {
      video.addEventListener(name, handler)
      cleanups.push(() => video.removeEventListener(name, handler))
    }
    if (video.requestVideoFrameCallback) {
      let request
      const onFrame = (_, frame) => {
        if (disposed) return
        request = video.requestVideoFrameCallback(onFrame)
        const media = availableVideos()
        const range = wanted ? activeLoop(media) : null
        if (!range || range.lastFrame <= range.start || video.seeking || !media.every(item => item.requestVideoFrameCallback) || fromMediaTime(video, frame.mediaTime) < range.lastFrame - 0.001) return
        // Hold each player on its last rendered frame until both reach it.
        loopReached.add(video)
        video.pause()
        if (media.every(item => loopReached.has(item))) seek(range.start)
      }
      request = video.requestVideoFrameCallback(onFrame)
      cleanups.push(() => video.cancelVideoFrameCallback(request))
    }
  }
  return {
    play() {
      const media = availableVideos()
      if (!media.length || disposed) return
      applyRate(media)
      const current = position(media[0])
      const range = activeLoop(media)
      if (range && (current < range.start - 0.001 || current >= range.end)) seek(range.start)
      else if (!range && current >= endTime(media) - 0.001) seek(0)
      loopReached.clear(); resetPacing(); wanted = true; notify(); startMedia()
    },
    pause() { wanted = false; buffering = false; resetPacing(); pauseMedia(); notify() },
    setLoop(range) {
      const resume = loop && !range && availableVideos().some(video => video.paused)
      loop = range
      loopReached.clear()
      if (resume) startMedia()
    },
    setRate(speed) {
      if (!Number.isFinite(speed) || speed <= 0 || disposed || speed === rate) return
      rate = speed
      resetPacing()
      const media = availableVideos()
      applyRate(media)
      if (wanted && media.some(video => video.paused)) startMedia()
    },
    seek,
    update(now = performance.now()) {
      const media = availableVideos()
      const [primary, ...followers] = media
      if (!primary || disposed || media.some(video => video.seeking)) return
      const current = position(primary)
      const range = wanted ? activeLoop(media) : null
      const clockOnly = range && !media.every(video => video.requestVideoFrameCallback)
      const rewindAt = clockOnly ? range.end - Math.min(0.5 / frameRate(), (range.end - range.start) / 2) : Infinity
      if (range && (current >= rewindAt || current < range.start - 0.001)) {
        seek(range.start)
        return
      }
      reportTime(current)
      if (!wanted || buffering || loopReached.size > 0) return
      if (paced) {
        paceStart ??= {now, time}
        const target = paceStart.time + (now - paceStart.now) * rate / 1000
        if (pacePaused) {
          if (time <= target) {
            pacePaused = false
            startMedia()
          }
          return
        }
        if (time - target > Math.min(0.012, 0.5 / frameRate())) {
          pacePaused = true
          pauseMedia()
          return
        }
      }
      if (primary.paused) return
      for (const video of followers) {
        if (!video.seeking && Math.abs(position(video) - time) > 0.04) { seek(time); return }
      }
    },
    dispose() { disposed = true; wanted = false; pauseMedia(); for (const cleanup of cleanups) cleanup() },
  }
}
