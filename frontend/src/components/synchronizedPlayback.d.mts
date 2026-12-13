export type PlaybackLoop = {start: number; end: number; lastFrame?: number}
export type SynchronizedPlayback = {play(): void; pause(): void; seek(seconds: number): void; setLoop(range: PlaybackLoop | null): void; setRate(rate: number): void; update(now?: number): void; dispose(): void}
export function createSynchronizedPlayback(videos: HTMLVideoElement[], handlers: {
  onState(state: {wanted: boolean; buffering: boolean; seeking: boolean}): void
  onTime(time: number): void
  onError(error: unknown): void
  timeScale?(video: HTMLVideoElement): number
  frameRate?(): number
  toMediaTime?(video: HTMLVideoElement, time: number): number
  fromMediaTime?(video: HTMLVideoElement, time: number): number
}): SynchronizedPlayback
