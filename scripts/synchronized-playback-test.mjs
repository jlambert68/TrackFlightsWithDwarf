import test from 'node:test'
import assert from 'node:assert/strict'
import {createSynchronizedPlayback} from '../frontend/src/components/synchronizedPlayback.mjs'
import {selectedTrackAtTime} from '../frontend/src/components/videoOverlay.mjs'

class FakeVideo extends EventTarget {
  _time = 0
  duration = 20
  readyState = 4
  seeking = false
  paused = true
  playCount = 0
  get currentTime() { return this._time }
  set currentTime(value) { this._time = value; this.seeking = true }
  play() { this.playCount++; this.paused = false; return Promise.resolve() }
  pause() { this.paused = true }
  finishSeek() { this.seeking = false; this.dispatchEvent(new Event('seeked')) }
}

const makePlayer = (videos, timeScale) => {
  const states = [], times = [], errors = []
  const player = createSynchronizedPlayback(videos, {onState: state => states.push(state), onTime: time => times.push(time), onError: error => errors.push(error), timeScale})
  return {player, states, times, errors}
}

test('play, pause and forward/backward seeking control both videos', async () => {
  const a = new FakeVideo(), b = new FakeVideo()
  const {player, states} = makePlayer([a, b])
  player.play(); await Promise.resolve()
  assert.equal(a.paused, false); assert.equal(b.paused, false)
  player.seek(9)
  assert.equal(a.currentTime, 9); assert.equal(b.currentTime, 9)
  assert.equal(a.paused, true); assert.equal(b.paused, true)
  a.finishSeek(); assert.equal(a.paused, true)
  b.finishSeek(); await Promise.resolve()
  assert.equal(a.paused, false); assert.equal(b.paused, false)
  player.seek(2); a.finishSeek(); b.finishSeek(); await Promise.resolve()
  assert.equal(a.currentTime, 2); assert.equal(b.currentTime, 2)
  player.pause()
  assert.equal(a.paused, true); assert.equal(b.paused, true)
  assert.equal(states.at(-1).wanted, false)
  player.dispose()
})

test('pauses both on buffering and resumes only when both are ready', async () => {
  const a = new FakeVideo(), b = new FakeVideo()
  const {player, states} = makePlayer([a, b])
  player.play(); await Promise.resolve()
  b.readyState = 2; b.dispatchEvent(new Event('waiting'))
  assert.equal(a.paused, true); assert.equal(b.paused, true)
  assert.equal(states.at(-1).buffering, true)
  a.dispatchEvent(new Event('canplay')); assert.equal(a.paused, true)
  b.readyState = 4; b.dispatchEvent(new Event('canplay')); await Promise.resolve()
  assert.equal(a.paused, false); assert.equal(b.paused, false)
  player.dispose()
})

test('corrects drift, clamps to the shorter video, and stops both at the end', async () => {
  const a = new FakeVideo(), b = new FakeVideo(); b.duration = 12
  const {player} = makePlayer([a, b])
  player.play(); await Promise.resolve()
  a._time = 5; b._time = 4.8; player.update()
  assert.equal(b.currentTime, 5)
  b.finishSeek()
  player.seek(30)
  assert.equal(a.currentTime, 12); assert.equal(b.currentTime, 12)
  a.finishSeek(); b.finishSeek(); await Promise.resolve()
  b.dispatchEvent(new Event('ended'))
  assert.equal(a.paused, true); assert.equal(b.paused, true)
  player.dispose()
})

test('loops both videos between the chosen times and allows paused inspection outside them', async () => {
  const a = new FakeVideo(), b = new FakeVideo()
  const {player, states} = makePlayer([a, b], video => video === a ? 0.99 : 1)
  player.setLoop({start: 4, end: 5})
  player.play()
  assert.equal(a.currentTime, 3.96)
  assert.equal(b.currentTime, 4)
  a.finishSeek(); b.finishSeek(); await Promise.resolve()
  a._time = 4.98 * 0.99; b._time = 4.98
  player.update()
  assert.equal(b.currentTime, 4.98)
  a._time = 4.99 * 0.99; b._time = 4.99
  player.update()
  assert.equal(a.currentTime, 3.96)
  assert.equal(b.currentTime, 4)
  assert.equal(states.at(-1).wanted, true)
  a.finishSeek(); b.finishSeek(); await Promise.resolve()

  player.pause()
  player.seek(8)
  a.finishSeek(); b.finishSeek()
  player.update()
  assert.equal(b.currentTime, 8)
  player.setLoop(null)
  player.play()
  assert.equal(b.currentTime, 8)
  player.dispose()
})

test('holds each video on the last rendered frame before restarting both', async () => {
  class FrameVideo extends FakeVideo {
    requestVideoFrameCallback(callback) { this.renderFrame = callback; return 1 }
    cancelVideoFrameCallback() { this.renderFrame = undefined }
  }
  const a = new FrameVideo(), b = new FrameVideo()
  const {player} = makePlayer([a, b], video => video === a ? 0.99 : 1)
  player.setLoop({start: 4, end: 5, lastFrame: 4.967})
  player.play()
  a.finishSeek(); b.finishSeek(); await Promise.resolve()
  a._time = 4.969 * 0.99
  b._time = 4.95
  a.renderFrame(0, {mediaTime: 4.967 * 0.99})
  assert.equal(a.paused, true)
  assert.equal(b.paused, false)
  assert.equal(a.seeking || b.seeking, false)
  b.renderFrame(0, {mediaTime: 4.967})
  assert.equal(a.currentTime, 3.96)
  assert.equal(b.currentTime, 4)
  a.finishSeek(); b.finishSeek(); await Promise.resolve()
  assert.equal(a.paused || b.paused, false)
  player.dispose()
})

test('keeps a single-frame loop still and resumes playback when cleared', async () => {
  const a = new FakeVideo(), b = new FakeVideo()
  const {player, states} = makePlayer([a, b])
  player.setLoop({start: 4.001, end: 4.033, lastFrame: 4})
  player.play()
  a.finishSeek(); b.finishSeek(); player.update()
  assert.equal(a.currentTime, 4.001)
  assert.equal(b.currentTime, 4.001)
  assert.equal(a.paused && b.paused, true)
  assert.equal(states.at(-1).wanted, true)
  player.setLoop(null)
  await Promise.resolve()
  assert.equal(a.paused || b.paused, false)
  player.dispose()
})

test('the loop restarts when a video ends at the loop boundary', async () => {
  const a = new FakeVideo(), b = new FakeVideo()
  b.duration = 12
  const {player, states} = makePlayer([a, b])
  player.setLoop({start: 10, end: 15})
  player.play()
  a.finishSeek(); b.finishSeek(); await Promise.resolve()
  b._time = 12
  b.dispatchEvent(new Event('ended'))
  assert.equal(a.currentTime, 10)
  assert.equal(b.currentTime, 10)
  assert.equal(states.at(-1).wanted, true)
  player.dispose()
})

test('playback failures stop both videos', async () => {
  const a = new FakeVideo(), b = new FakeVideo()
  b.play = () => Promise.reject(new Error('playback blocked'))
  const {player, errors} = makePlayer([a, b])
  player.play(); await new Promise(resolve => setTimeout(resolve, 0))
  assert.equal(a.paused, true); assert.equal(b.paused, true); assert.equal(errors.length, 1)
  player.dispose()
})

test('seeking while paused leaves both videos paused', () => {
  const a = new FakeVideo(), b = new FakeVideo()
  const {player} = makePlayer([a, b])
  player.seek(4)
  a.finishSeek(); b.finishSeek()
  assert.equal(a.currentTime, 4); assert.equal(b.currentTime, 4)
  assert.equal(a.paused, true); assert.equal(b.paused, true)
  assert.equal(a.playCount, 0); assert.equal(b.playCount, 0)
  player.dispose()
})

test('keeps the latest seek from before metadata loads until both players catch up', () => {
  const tracked = new FakeVideo(), original = new FakeVideo()
  tracked.readyState = original.readyState = 0
  const {player, states, times} = makePlayer([tracked, original])
  player.seek(6)
  player.seek(8)

  for (const video of [tracked, original]) {
    video.readyState = 4
    video.dispatchEvent(new Event('loadedmetadata'))
    assert.equal(video.currentTime, 8)
  }
  tracked.finishSeek()
  tracked._time = 7
  player.update()
  assert.equal(states.at(-1).seeking, true)
  assert.equal(times.at(-1), 8)

  player.seek(9)
  original.finishSeek()
  assert.equal(states.at(-1).seeking, true)
  tracked.finishSeek()
  assert.equal(states.at(-1).seeking, false)
  player.update()
  assert.equal(times.at(-1), 9)
  assert.equal(tracked.currentTime, original.currentTime)
  assert.equal(tracked.paused && original.paused, true)
  player.dispose()
})

test('a late original joins the tracked video at the corresponding frame', async () => {
  const tracked = new FakeVideo(), original = new FakeVideo()
  original.readyState = 0
  const {player, times, errors} = makePlayer([tracked, original], video => video === tracked ? 0.99998 : 1)
  player.seek(10)
  assert.equal(tracked.currentTime, 9.9998)
  assert.equal(original.currentTime, 0)
  tracked.finishSeek()
  player.play()
  await Promise.resolve()
  assert.equal(tracked.paused, false)
  assert.equal(original.playCount, 0)

  original.readyState = 4
  original.dispatchEvent(new Event('loadedmetadata'))
  assert.equal(original.currentTime, 10)
  original.finishSeek()
  await Promise.resolve()
  assert.equal(tracked.paused, false)
  assert.equal(original.paused, false)
  player.update()
  assert.equal(times.at(-1), 10)
  assert.deepEqual(errors, [])
  player.dispose()
})

test('a rate below the browser limit paces both videos without seeking', async () => {
  class LimitedVideo extends FakeVideo {
    _rate = 1
    get playbackRate() { return this._rate }
    set playbackRate(rate) {
      if (rate < 0.0625) throw new RangeError('unsupported playback rate')
      this._rate = rate
    }
  }
  const tracked = new LimitedVideo(), original = new LimitedVideo()
  const {player, states, errors} = makePlayer([tracked, original])
  player.seek(0.5 / 30)
  tracked.finishSeek(); original.finishSeek()
  player.setRate(1 / 20)
  player.play()
  await Promise.resolve()
  assert.equal(tracked.playbackRate, 0.063)
  assert.equal(original.playbackRate, 0.063)
  player.update(0)
  tracked._time += 0.063; original._time += 0.063
  player.update(1000)
  assert.equal(tracked.paused, true)
  assert.equal(original.paused, true)
  assert.equal(states.at(-1).wanted, true)
  player.update(1200)
  assert.equal(tracked.paused, true)
  player.update(1270)
  await Promise.resolve()
  assert.equal(tracked.paused, false)
  assert.equal(original.paused, false)
  assert.equal(tracked.seeking || original.seeking, false)

  player.setRate(0.25)
  await Promise.resolve()
  assert.equal(tracked.playbackRate, 0.25)
  assert.equal(original.playbackRate, 0.25)
  assert.equal(tracked.paused, false)
  assert.equal(original.paused, false)
  assert.deepEqual(errors, [])
  player.dispose()
})

test('paused playback does not resume when delayed play promises settle', async () => {
  const a = new FakeVideo(), b = new FakeVideo()
  let resolvePlay
  b.play = () => { b.paused = false; return new Promise(resolve => { resolvePlay = resolve }) }
  const {player, states} = makePlayer([a, b])
  player.play()
  player.pause()
  resolvePlay(); await Promise.resolve(); await Promise.resolve()
  assert.equal(a.paused, true); assert.equal(b.paused, true)
  assert.equal(states.at(-1).wanted, false)
  player.dispose()
})

test('the selected-object overlay follows both videos when seeking', () => {
  const a = new FakeVideo(), b = new FakeVideo()
  const frames = [{time_ms: 0, tracks: [{id: 4, x: 10}]}, {time_ms: 5000, tracks: [{id: 4, x: 30}]}, {time_ms: 10000, tracks: [{id: 4, x: 60}]}]
  let overlay
  const player = createSynchronizedPlayback([a, b], {onState() {}, onTime: time => { overlay = selectedTrackAtTime(frames, 4, time) }, onError(error) { throw error }})
  player.seek(10)
  assert.equal(a.currentTime, 10); assert.equal(b.currentTime, 10); assert.equal(overlay.x, 60)
  a.finishSeek(); b.finishSeek()
  player.seek(0)
  assert.equal(a.currentTime, 0); assert.equal(b.currentTime, 0); assert.equal(overlay.x, 10)
  player.dispose()
})
