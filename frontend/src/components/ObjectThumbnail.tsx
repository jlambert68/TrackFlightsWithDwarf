import { memo, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

type Size = {width: number; height: number}
type Box = Size & {x: number; y: number}

export function objectCropURL(url: string, box: Box, frame: Size, minimumSize: number) {
  if (frame.width <= 0 || frame.height <= 0 || box.width <= 0 || box.height <= 0 ||
      ![box.x, box.y, box.width, box.height].every(Number.isFinite)) return undefined
  const size = Math.max(minimumSize, 3 * Math.max(box.width, box.height))
  const width = Math.min(frame.width, size)
  const height = Math.min(frame.height, size)
  const x = Math.max(0, Math.min(frame.width - width, Math.round(box.x + (box.width - width) / 2)))
  const y = Math.max(0, Math.min(frame.height - height, Math.round(box.y + (box.height - height) / 2)))
  return `${url}&crop=${x},${y},${width},${height}`
}

const pending = new WeakMap<Element, () => void>()
let observer: IntersectionObserver | undefined

function previewPlacement(anchor: HTMLElement) {
  const {clientWidth: width, clientHeight: height} = document.documentElement
  const margin = 8
  const gap = 10
  const size = Math.min(256, width - 2 * margin, height - 2 * margin)
  const bounds = anchor.getBoundingClientRect()
  let left = bounds.right + gap
  let top = bounds.top + (bounds.height - size) / 2
  if (left + size > width - margin) {
    left = bounds.left - gap - size
    if (left < margin) {
      left = bounds.left
      top = bounds.bottom + gap + size <= height - margin ? bounds.bottom + gap : bounds.top - gap - size
    }
  }
  return {
    left: Math.max(margin, Math.min(left, width - size - margin)),
    top: Math.max(margin, Math.min(top, height - size - margin)),
    width: size, height: size,
  }
}

function ObjectPreviewImage({src, alt}: {src: string; alt: string}) {
  const [failed, setFailed] = useState(false)
  return failed ? <span>Close-up unavailable</span> : <img src={src} alt={alt} onError={() => setFailed(true)}/>
}

export function useObjectPreview(src?: string, alt = '') {
  const [preview, setPreview] = useState<ReturnType<typeof previewPlacement> | null>(null)

  useEffect(() => {
    if (!preview) return
    const dismiss = () => setPreview(null)
    const dismissOnEscape = (event: KeyboardEvent) => { if (event.key === 'Escape') dismiss() }
    window.addEventListener('scroll', dismiss, {capture: true, passive: true})
    window.addEventListener('resize', dismiss)
    window.addEventListener('keydown', dismissOnEscape)
    return () => {
      window.removeEventListener('scroll', dismiss, true)
      window.removeEventListener('resize', dismiss)
      window.removeEventListener('keydown', dismissOnEscape)
    }
  }, [preview])

  return {
    show: (anchor: HTMLElement) => { if (src) setPreview(previewPlacement(anchor)) },
    hide: () => setPreview(null),
    popup: preview && src && createPortal(
      <span className="object-thumbnail-preview" style={preview} aria-hidden={alt ? undefined : true}>
        <ObjectPreviewImage key={src} src={src} alt={alt}/>
      </span>, document.body),
  }
}

export const ObjectThumbnail = memo(function ObjectThumbnail({src}: {src?: string}) {
  const element = useRef<HTMLSpanElement>(null)
  const [visible, setVisible] = useState(false)
  const [failedSource, setFailedSource] = useState<string>()
  const imageURL = visible && src !== failedSource ? src : undefined
  const preview = useObjectPreview(src !== failedSource ? src : undefined)

  useEffect(() => {
    const target = element.current
    if (!target || !src || visible) return
    if (typeof IntersectionObserver === 'undefined') {
      setVisible(true)
      return
    }
    // Load only visible previews. A single recording can have thousands of
    // objects, and missing saved crops require decoding an original frame.
    observer ??= new IntersectionObserver((entries, current) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue
        current.unobserve(entry.target)
        pending.get(entry.target)?.()
        pending.delete(entry.target)
      }
    })
    pending.set(target, () => setVisible(true))
    observer.observe(target)
    return () => {
      observer?.unobserve(target)
      pending.delete(target)
    }
  }, [src, visible])

  return <>
    <span ref={element} className="object-thumbnail" aria-hidden="true"
      onPointerEnter={event => {
        if (event.pointerType !== 'touch') preview.show(event.currentTarget)
      }}
      onPointerLeave={preview.hide}>
      {imageURL && <img key={imageURL} src={imageURL} alt="" decoding="async" onError={() => setFailedSource(imageURL)}/>}
    </span>
    {preview.popup}
  </>
})
