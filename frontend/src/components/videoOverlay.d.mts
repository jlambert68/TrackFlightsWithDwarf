export type VideoTrack = {id: number; x: number; y: number; box_x: number; box_y: number; box_width: number; box_height: number; missed_frames?: number}
export type VideoFrame = {source_frame?: number; time_ms: number; tracks: VideoTrack[]}
export type OverlayPoint = {x: number; y: number; time: number}
export type TrackContinuation = {id: number; after: number}
export function frameAtTime(frames: VideoFrame[], seconds: number): VideoFrame | undefined
export function frameIndexAtTime(frames: VideoFrame[], seconds: number): number
export function selectedTrackAtTime(frames: VideoFrame[], selected: number | null, seconds: number): VideoTrack | undefined
export function detectedReplayTrack(frame: VideoFrame | undefined, selected: number | null, continuation?: TrackContinuation): VideoTrack | undefined
export function replayTrackContinuation(objects: ReadonlyMap<number, readonly {time: number; track: VideoTrack}[]>, names: Record<string, string>, selected: number | null): TrackContinuation | undefined
export function adjacentTrackTimes(points: OverlayPoint[], timeMS: number): {previous?: number; next?: number}
export function adjacentReplayTimes(frames: VideoFrame[], points: OverlayPoint[], frameIndex: number): {previous?: number; next?: number}
export function replayFrameSeekTime(frames: VideoFrame[], timeMS: number, fps: number): number
export function trackingTimeScale(duration: number, frameCount: number, fps: number): number
export type OriginalVideoTiming = {frameTimes: number[]; duration: number}
export function originalVideoTimeline(original: OriginalVideoTiming | null, frames: VideoFrame[], fps: number): {
  scale: number
  toMediaTime(seconds: number): number
  fromMediaTime(seconds: number): number
} | undefined
export function nearestCrop<T extends {frame: number}>(crops: T[], frame: number, maxDistance: number): T | undefined
export function visibleTrackBox(track: VideoTrack, width: number, height: number, scale?: number): {x: number; y: number; width: number; height: number}
export function pathAtTime(points: OverlayPoint[], seconds: number, maxPoints?: number): string
