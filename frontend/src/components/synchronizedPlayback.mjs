// Both videos use the same timeline. Only this controller starts, pauses or
// seeks them; the first available video supplies the playback clock.
export function createSynchronizedPlayback(videos, {onState, onTime, onError, timeScale = () => 1}) {
  let wanted = false, buffering = false, starting = false, disposed = false, generation = 0
  let time = 0
  const cleanups = []
  const availableVideos = () => videos.filter(video => video.readyState >= 1 && !video.error)
  const position = video => video.currentTime / timeScale(video)
  const endTime = media => Math.min(...media.map(video => video.duration / timeScale(video)).filter(Number.isFinite))
  const notify = () => onState({wanted, buffering})
  const reportTime = seconds => { time = seconds; onTime(time) }
  const pauseMedia = () => { generation++; starting = false; for (const video of availableVideos()) video.pause() }
  const ready = media => media.every(video => !video.seeking && video.readyState >= 3)
  const startMedia = () => {
    const media = availableVideos()
    if (disposed || !wanted || starting || !media.length || media.some(video => video.seeking) || (buffering && !ready(media))) return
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
    if (!wanted || disposed || !availableVideos().includes(event.currentTarget)) return
    buffering = true
    pauseMedia()
    notify()
  }
  const available = () => {
    const media = availableVideos()
    if (wanted && (buffering || media.some(video => video.paused)) && !media.some(video => video.seeking) && (!buffering || ready(media))) startMedia()
  }
  const seek = seconds => {
    const media = availableVideos()
    if (!media.length || !Number.isFinite(seconds)) return
    const target = Math.max(0, Math.min(seconds, endTime(media)))
    pauseMedia()
    buffering = false
    for (const video of media) {
      const mediaTime = target * timeScale(video)
      if (Math.abs(video.currentTime - mediaTime) > 0.001) video.currentTime = mediaTime
    }
    reportTime(target)
    notify()
    if (wanted && !media.some(video => video.seeking)) startMedia()
  }
  // An original video may take a long time to prepare. Let the ready video
  // play independently and synchronize the other one when it becomes usable.
  const mediaChanged = () => seek(time)
  const ended = () => {
    wanted = false; buffering = false; pauseMedia(); notify()
    const primary = availableVideos()[0]
    if (primary) reportTime(position(primary))
  }
  for (const video of videos) {
    for (const [name, handler] of [['waiting', waiting], ['canplay', available], ['seeked', available], ['ended', ended], ['loadedmetadata', mediaChanged], ['error', mediaChanged]]) {
      video.addEventListener(name, handler)
      cleanups.push(() => video.removeEventListener(name, handler))
    }
  }
  return {
    play() {
      const media = availableVideos()
      if (!media.length || disposed) return
      if (position(media[0]) >= endTime(media) - 0.001) seek(0)
      wanted = true; notify(); startMedia()
    },
    pause() { wanted = false; buffering = false; pauseMedia(); notify() },
    seek,
    update() {
      const [primary, ...followers] = availableVideos()
      if (!primary || disposed || primary.seeking) return
      reportTime(position(primary))
      if (!wanted || buffering || primary.paused) return
      for (const video of followers) {
        if (!video.seeking && Math.abs(position(video) - time) > 0.04) { seek(time); return }
      }
    },
    dispose() { disposed = true; wanted = false; pauseMedia(); for (const cleanup of cleanups) cleanup() },
  }
}
