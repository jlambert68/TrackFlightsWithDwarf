import { memo, useEffect, useId, useRef, useState } from 'react'
import type { KeyboardEvent } from 'react'
import { ObjectThumbnail } from './ObjectThumbnail'

export type ObjectOption = {id: number; label: string; thumbnail?: string}

const emptyOption = {id: null, label: 'Select an object', thumbnail: undefined}

export const ObjectSelect = memo(function ObjectSelect({label, options, value, onChange}: {
  label: string; options: ObjectOption[]; value: number | null; onChange: (id: number | null) => void
}) {
  const id = useId()
  const listID = `${id}-choices`
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const typeahead = useRef({text: '', time: 0})
  const choices = [emptyOption, ...options]
  const selectedIndex = Math.max(0, choices.findIndex(option => option.id === value))
  const selected = choices[selectedIndex]
  const activeIndex = Math.min(active, choices.length - 1)

  useEffect(() => {
    if (open) document.getElementById(`${listID}-${activeIndex}`)?.scrollIntoView({block: 'nearest'})
  }, [open, listID, activeIndex])

  function choose(index: number) {
    onChange(choices[index].id)
    setOpen(false)
  }

  function handleKey(event: KeyboardEvent<HTMLButtonElement>) {
    if (event.ctrlKey || event.altKey || event.metaKey) return
    const {key} = event
    if (key === 'Escape' && open) {
      setOpen(false)
    } else if (open && (key === 'Enter' || key === ' ')) {
      choose(activeIndex)
    } else if (key === 'ArrowDown' || key === 'ArrowUp') {
      setActive(open ? Math.max(0, Math.min(activeIndex + (key === 'ArrowDown' ? 1 : -1), options.length)) : selectedIndex)
      setOpen(true)
    } else if (open && (key === 'Home' || key === 'End')) {
      setActive(key === 'Home' ? 0 : options.length)
    } else if (key.length === 1 && key !== ' ') {
      const {text, time} = typeahead.current
      const character = key.toLowerCase()
      const search = event.timeStamp - time < 600 ? text + character : character
      typeahead.current = {text: search, time: event.timeStamp}
      const match = options.findIndex(option => option.label.toLowerCase().replace(/^#/, '').startsWith(search.replace(/^#/, '')))
      if (match < 0) return
      setActive(match + 1)
      setOpen(true)
    } else {
      return
    }
    event.preventDefault()
  }

  return <div className="object-select">
    <span id={id}>{label}</span>
    <div className="object-select-control">
      <button type="button" role="combobox" aria-labelledby={id} aria-expanded={open} aria-controls={open ? listID : undefined}
        aria-activedescendant={open ? `${listID}-${activeIndex}` : undefined} disabled={options.length === 0}
        onKeyDown={handleKey} onBlur={() => setOpen(false)} onClick={event => {
          event.currentTarget.focus({preventScroll: true})
          setActive(selectedIndex)
          setOpen(!open)
        }}>
        {selected.id !== null && <ObjectThumbnail src={selected.thumbnail}/>}
        <span className="object-select-value">{selected.label}</span>
        <span aria-hidden="true" className="object-select-arrow">▾</span>
      </button>
      {open && <ul id={listID} role="listbox" aria-labelledby={id} className="object-select-options" onMouseDown={event => event.preventDefault()}>
        {choices.map((option, index) => <li key={option.id ?? 'none'} id={`${listID}-${index}`} role="option" aria-selected={index === selectedIndex}
          className={index === activeIndex ? 'object-option-active' : undefined} onClick={() => choose(index)}>
          {option.id !== null && <ObjectThumbnail src={option.thumbnail}/>}
          <span>{option.label}</span>
        </li>)}
      </ul>}
    </div>
  </div>
})
