import { useEffect, useState } from 'react'
import * as Cesium from 'cesium'

type WeatherCell = {
  latitude: number
  longitude: number
  temperatureC?: number
  windMps?: number
  visibilityKm?: number
  cloudCover?: number
  cloudBaseM?: number
  cloudTopM?: number
}

type WeatherGrid = {
  source: 'forecast' | 'analysis'
  spacingKm: number
  validAt: string
  retrievedAt: string
  center: number
  cells: WeatherCell[]
}

type WeatherState = { grid?: WeatherGrid; error?: string }

export function useFlightWeather(active: boolean, replayTime?: number): WeatherState {
  const hour = replayTime === undefined ? undefined : Math.floor(replayTime / 3_600_000) * 3_600_000
  const [revision, setRevision] = useState(0)
  const [result, setResult] = useState<WeatherState & { key: string }>()
  const key = `${hour ?? 'live'}:${revision}`

  useEffect(() => {
    const refresh = () => setRevision(value => value + 1)
    window.addEventListener('trackflights-settings-changed', refresh)
    return () => window.removeEventListener('trackflights-settings-changed', refresh)
  }, [])

  useEffect(() => {
    if (!active) return
    const controller = new AbortController()
    const query = hour === undefined ? '' : `?at=${encodeURIComponent(new Date(hour).toISOString())}`
    let timer: number
    const load = async () => {
      let retry = false
      try {
        const response = await fetch(`/api/v1/flights/weather${query}`, {signal: controller.signal})
        const payload = await response.json()
        if (!response.ok) throw new Error(payload.error || 'SMHI weather is unavailable')
        if (!controller.signal.aborted) setResult({key, grid: payload})
      } catch (error) {
        retry = true
        if (!controller.signal.aborted) {
          setResult({key, error: error instanceof Error ? error.message : 'SMHI weather is unavailable'})
        }
      } finally {
        if (!controller.signal.aborted && (retry || hour === undefined)) {
          timer = window.setTimeout(() => void load(), retry ? 120_000 : 900_000)
        }
      }
    }
    timer = window.setTimeout(() => void load(), hour === undefined ? 0 : 450)
    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [active, hour, key])

  return active && result?.key === key ? result : {}
}

function cloudHeight(meters: number) {
  const feet = Math.round(meters / 0.3048).toLocaleString()
  return `${feet} ft AGL (${Math.round(meters).toLocaleString()} m AGL)`
}

export function FlightWeather({weather, clouds, onCloudsChange}: {
  weather: WeatherState
  clouds: boolean
  onCloudsChange: (visible: boolean) => void
}) {
  const {grid, error} = weather
  const local = grid?.cells[grid.center]
  const measurements = local && [
    local.temperatureC !== undefined ? `${local.temperatureC.toFixed(1)} °C` : null,
    local.windMps !== undefined ? `Wind ${local.windMps.toFixed(1)} m/s` : null,
    local.visibilityKm !== undefined ? `Visibility ${local.visibilityKm.toFixed(1)} km` : null,
  ].filter(Boolean)
  return <details className="flight-weather" open>
    <summary>Weather · SMHI</summary>
    {grid ? <>
      <div className="weather-source">
        {grid.source === 'forecast' ? 'Forecast' : 'Observed-weather analysis'} ·{' '}
        <time dateTime={grid.validAt}>{new Date(grid.validAt).toLocaleString(undefined, {month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit'})}</time>
      </div>
      {measurements?.length ? <div>{measurements.join(' · ')}</div> : null}
      {local?.cloudCover !== undefined && <div>Cloud cover {Math.round(local.cloudCover * 100)}%</div>}
      <div>{local?.cloudBaseM !== undefined && local.cloudCover !== 0
        ? `Cloud base ${cloudHeight(local.cloudBaseM)}`
        : local?.cloudCover === 0 ? 'Clear at receiver' : 'Cloud base unavailable at receiver'}</div>
      <div className="weather-source">{grid.spacingKm} km grid over receiver</div>
    </> : <div role="status">{error || 'Loading weather…'}</div>}
    <label><input type="checkbox" checked={clouds} onChange={event => onCloudsChange(event.target.checked)}/> Show 3D clouds</label>
    {clouds && grid && <div className="weather-base-key">○ Cloud base altitude</div>}
  </details>
}

export function addWeatherClouds(widget: Cesium.CesiumWidget, grid: WeatherGrid, exaggeration: number) {
  const cells = grid.cells.filter(cell => cell.cloudBaseM !== undefined && (cell.cloudCover ?? 1) > 0)
  if (!cells.length) return
  const {scene} = widget
  const collection = scene.primitives.add(new Cesium.CloudCollection())
  const baseColor = Cesium.Color.fromCssColorString('#7dd3fc')
  const markers: Cesium.Entity[] = []
  let sampling = 0

  const render = (positions: Cesium.Cartographic[]) => {
    collection.removeAll()
    for (const marker of markers.splice(0)) widget.entities.remove(marker)
    cells.forEach((cell, index) => {
      const ground = (positions[index].height ?? 0) * exaggeration
      const base = cell.cloudBaseM!
      // When only a base is reported, a shallow cloud depicts the base without implying a measured top.
      const depth = Math.max(120, (cell.cloudTopM ?? base + 200) - base)
      const cover = cell.cloudCover ?? 0.5
      const width = grid.spacingKm * 1000 * (0.38 + 0.53 * Math.sqrt(cover))
      const altitude = ground + base
      collection.add({
        position: Cesium.Cartesian3.fromDegrees(cell.longitude, cell.latitude, altitude + depth / 2),
        scale: new Cesium.Cartesian2(width, depth),
        maximumSize: new Cesium.Cartesian3(width, depth, width * 0.75),
        color: Cesium.Color.WHITE.withAlpha(0.17 + 0.18 * cover),
      })

      const local = cell === grid.cells[grid.center]
      markers.push(widget.entities.add({
        position: Cesium.Cartesian3.fromDegrees(cell.longitude, cell.latitude, altitude),
        ellipse: {
          semiMajorAxis: width * 0.46,
          semiMinorAxis: width * 0.37,
          height: altitude,
          fill: false,
          outline: true,
          outlineColor: baseColor.withAlpha(local ? 0.8 : 0.4),
        },
        label: local ? {
          text: `Cloud base ${cloudHeight(base)}`,
          font: 'bold 12px sans-serif',
          fillColor: baseColor,
          outlineColor: Cesium.Color.BLACK,
          outlineWidth: 3,
          style: Cesium.LabelStyle.FILL_AND_OUTLINE,
          pixelOffset: new Cesium.Cartesian2(0, 14),
          distanceDisplayCondition: new Cesium.DistanceDisplayCondition(0, 60_000),
        } : undefined,
      }))
    })
    scene.requestRender()
  }

  const positionAboveTerrain = () => {
    const generation = ++sampling
    const positions = cells.map(cell => Cesium.Cartographic.fromDegrees(cell.longitude, cell.latitude))
    const terrain = widget.terrainProvider
    for (const position of positions) position.height = scene.globe.getHeight(position) ?? 0
    render(positions)
    if (terrain instanceof Cesium.EllipsoidTerrainProvider) return
    const samples = positions.map(position => Cesium.Cartographic.clone(position))
    // A bounded tile level is supported by both Cesium and ArcGIS terrain providers.
    void Cesium.sampleTerrain(terrain, 10, samples).then(updated => {
      if (generation !== sampling || widget.isDestroyed()) return
      updated.forEach((position, index) => { position.height ??= positions[index].height })
      render(updated)
    }).catch(() => {
      // Retain the heights already available from the globe.
    })
  }

  positionAboveTerrain()
  const removeListener = scene.terrainProviderChanged.addEventListener(positionAboveTerrain)
  return () => {
    sampling++
    removeListener()
    if (widget.isDestroyed()) return
    scene.primitives.remove(collection)
    for (const marker of markers) widget.entities.remove(marker)
    scene.requestRender()
  }
}
