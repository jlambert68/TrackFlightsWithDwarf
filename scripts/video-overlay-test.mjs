import test from 'node:test'
import assert from 'node:assert/strict'
import {adjacentReplayTimes, adjacentTrackTimes, detectedReplayTrack, frameAtTime, nearestCrop, originalVideoTimeline, pathAtTime, replayFrameSeekTime, replayTrackContinuation, selectedTrackAtTime, trackingTimeScale, visibleTrackBox} from '../frontend/src/components/videoOverlay.mjs'

const frames = [
  {time_ms: 0, tracks: []},
  {time_ms: 100, tracks: [{id: 1, x: 10, y: 20}]},
  {time_ms: 200, tracks: []},
  {time_ms: 300, tracks: [{id: 1, x: 30, y: 40}]},
]
const points = [{time: 100, x: 10, y: 20}, {time: 300, x: 30, y: 40}]

test('steps through video frames with no selection or with a single detection', () => {
  assert.deepEqual(adjacentReplayTimes(frames, [], 0), {previous: undefined, next: 100})
  assert.deepEqual(adjacentReplayTimes(frames, [], 3), {previous: 200, next: undefined})
  assert.deepEqual(adjacentReplayTimes(frames, [points[0]], 1), {previous: 0, next: 200})
  assert.deepEqual(adjacentReplayTimes(frames, points, 1), {previous: undefined, next: 300})
})

test('seeks inside the requested frame when tracking timestamps are uneven', () => {
  const uneven = [{time_ms: 0}, {time_ms: 12}, {time_ms: 25}]
  assert.equal(frameAtTime(uneven, replayFrameSeekTime(uneven, 12, 30)), uneven[1])
  assert.equal(frameAtTime(uneven, replayFrameSeekTime(uneven, 25, 30)), uneven[2])
})

test('maps each tracked frame to its original presentation time across a timestamp gap', () => {
  const timing = {frameTimes: [0, .1, .6, .7], duration: .8}
  const timeline = originalVideoTimeline(timing, frames, 10)
  assert.equal(timeline.toMediaTime(.2), .6)
  assert.equal(timeline.fromMediaTime(.7), .3)
  assert.equal(timeline.toMediaTime(.4), .8)
  assert.equal(frameAtTime(frames, timeline.fromMediaTime(.59)), frames[1])
  assert.equal(frameAtTime(frames, timeline.fromMediaTime(.6)), frames[2])
  assert.ok(Math.abs(timeline.fromMediaTime(timeline.toMediaTime(.15)) - .15) < 1e-8)
  assert.equal(originalVideoTimeline(timing, frames.slice(1), 10), undefined)
})

test('finds the nearest saved crop without displaying stale images', () => {
  const crops = [{frame: 10}, {frame: 20}, {frame: 40}]
  assert.equal(nearestCrop(crops, 10, 5), crops[0])
  assert.equal(nearestCrop(crops, 16, 5), crops[1])
  assert.equal(nearestCrop(crops, 15, 5), crops[0])
  assert.equal(nearestCrop(crops, 34, 5), undefined)
  assert.equal(nearestCrop(crops, 0, 5), undefined)
  assert.equal(nearestCrop(crops, 45, 5), crops[2])
  assert.equal(nearestCrop([], 10, 5), undefined)
})

test('selects the current recorded frame when playing or seeking', () => {
  assert.equal(frameAtTime(frames, -0.1), undefined)
  assert.equal(frameAtTime(frames, 0.15), frames[1])
  assert.equal(frameAtTime(frames, 0.25), frames[2])
  assert.equal(frameAtTime(frames, 0.3), frames[3])
  assert.equal(frameAtTime(frames, 0.05), frames[0])
})

test('steps between detections on either side of the current frame', () => {
  const detections = [...points, {time: 400, x: 31, y: 41}]
  assert.deepEqual(adjacentTrackTimes(detections, 0), {previous: undefined, next: 100})
  assert.deepEqual(adjacentTrackTimes(detections, 100), {previous: undefined, next: 300})
  assert.deepEqual(adjacentTrackTimes(detections, 200), {previous: 100, next: 300})
  assert.deepEqual(adjacentTrackTimes(detections, 300), {previous: 100, next: 400})
  assert.deepEqual(adjacentTrackTimes(detections, 400), {previous: 300, next: undefined})
  assert.deepEqual(adjacentTrackTimes([{time: 0}], 0), {previous: undefined, next: undefined})
  assert.deepEqual(adjacentTrackTimes([], 100), {previous: undefined, next: undefined})
})

test('shows only the path already travelled at the current time', () => {
  assert.equal(pathAtTime(points, 0), '')
  assert.equal(pathAtTime(points, 0.2), '10,20')
  assert.equal(pathAtTime(points, 0.3), '10,20 30,40')
  assert.equal(pathAtTime(points, 0.1), '10,20')
})

test('limits a long path while retaining both ends', () => {
  const many = Array.from({length: 5000}, (_, i) => ({time: i, x: i, y: 0}))
  const path = pathAtTime(many, 5).split(' ')
  assert.equal(path.length, 1000)
  assert.equal(path[0], '0,0')
  assert.equal(path.at(-1), '4999,0')
})

test('selects only the requested object at the shared playback time', () => {
  const records = [
    {time_ms: 0, tracks: [{id: 1, x: 10, y: 20}, {id: 2, x: 90, y: 80}]},
    {time_ms: 100, tracks: [{id: 2, x: 95, y: 85}]},
    {time_ms: 200, tracks: [{id: 1, x: 30, y: 40}]},
  ]
  assert.equal(selectedTrackAtTime(records, null, 0), undefined)
  assert.equal(selectedTrackAtTime(records, 1, 0.1), undefined)
  assert.equal(selectedTrackAtTime(records, 2, 0.1).x, 95)
  assert.equal(selectedTrackAtTime(records, 1, 0.2).x, 30)
  assert.equal(selectedTrackAtTime(records, 1, 0).x, 10)
})

test('follows a same-named continuation after the selected fragment loses its detection', () => {
  const observations = (id, rows) => rows.map(([x, y, box_x, box_y, box_width, box_height], i) => ({
    time: i * 33, track: {id, x, y, box_x, box_y, box_width, box_height},
  }))
  const fragment = observations(1261, [
    [562, 71, 549, 63, 26, 17], [580, 81, 554, 65, 52, 32],
    [624, 105, 612, 96, 24, 18], [612, 100, 607, 95, 11, 10],
  ])
  const longer = observations(1262, [
    [529, 53, 482, 25, 95, 56], [591, 88, 576, 78, 31, 20],
    [624, 105, 610, 94, 28, 22], [621, 104, 614, 99, 15, 11], [657, 124, 645, 114, 24, 20],
  ])
  const unrelated = longer.map(({time, track}, i) => ({time, track: {...track, id: 1264, x: 700 - i * 40}}))
  const objects = new Map([[1261, fragment], [1262, longer], [1264, unrelated]])
  const names = {1261: 'Cylinder', 1262: 'Cylinder', 1264: 'Cylinder'}
  const continuation = replayTrackContinuation(objects, names, 1261)
  assert.deepEqual(continuation, {id: 1262, after: fragment[3].time})
  assert.equal(replayTrackContinuation(objects, {...names, 1262: 'Bird'}, 1261), undefined)
  objects.set(1264, longer)
  assert.equal(replayTrackContinuation(objects, names, 1261), undefined)

  const lastSeen = {...fragment[3].track, missed_frames: 1}
  assert.equal(detectedReplayTrack({time_ms: 0, tracks: [fragment[0].track, longer[0].track]}, 1261, continuation), fragment[0].track)
  assert.equal(detectedReplayTrack({time_ms: 0, tracks: [longer[0].track]}, 1261, continuation), undefined)
  assert.equal(detectedReplayTrack({time_ms: 132, tracks: [lastSeen, longer[4].track]}, 1261, continuation), longer[4].track)
  assert.equal(detectedReplayTrack({time_ms: 165, tracks: [lastSeen, {...longer[4].track, missed_frames: 1}]}, 1261, continuation), undefined)
})

test('makes a tiny marker visible without moving it outside the frame', () => {
  const box = visibleTrackBox({box_x: 2000, box_y: 1000, box_width: 4, box_height: 4}, 3840, 2160)
  assert.ok(box.width >= 153 && box.height >= 86)
  assert.equal(box.x + box.width / 2, 2002)
  assert.equal(box.y + box.height / 2, 1002)
  const edge = visibleTrackBox({box_x: 0, box_y: 0, box_width: 4, box_height: 4}, 3840, 2160)
  assert.equal(edge.x, 0); assert.equal(edge.y, 0)
  const larger = visibleTrackBox({box_x: 2000, box_y: 1000, box_width: 4, box_height: 4}, 3840, 2160, 8)
  assert.equal(larger.width, box.width * 2)
  assert.equal(larger.height, box.height * 2)
})
test('slightly rounded playback rates preserve the tracking frame number', () => {
  const fps = 29.98354567251187, frames = 63778, trackedFPS = 29.984
  const scale = trackingTimeScale(frames / trackedFPS, frames, fps)
  const frame = 63022
  const middle = (frame - 0.5) / fps
  assert.equal(Math.floor(middle * trackedFPS * scale) + 1, frame)
  assert.equal(Math.floor(middle * trackedFPS) + 1, frame + 1)
  assert.equal(trackingTimeScale(2000, frames, fps), 1)
})
