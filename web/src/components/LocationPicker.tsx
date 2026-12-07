import { useEffect, useRef, useState, type RefObject } from 'react'
import type { Map as LeafletMap, Marker } from 'leaflet'
import { searchPlaces, type DeparturePoint } from '../lib/departure'
import { getPosition } from '../lib/geolocation'
import { Spinner } from './icons'
import { mapSelectionLabel } from './locationPickerLabel'

const DEFAULT_CENTER = { lat: 25.0478, lng: 121.517 } // 台北車站：地圖顯示與搜尋偏向的預設，不寫入資料

type Props = {
  value: DeparturePoint | null
  onChange: (p: DeparturePoint) => void
  fallbackLabel?: string
}

type LeafletZoomCleanup = LeafletMap & { _onZoomTransitionEnd?: () => void }

type MapHookArgs = {
  expanded: boolean
  value: DeparturePoint | null
  onChange: (p: DeparturePoint) => void
  selectionGen: RefObject<number>
  anchorRef: RefObject<{ lat: number; lng: number } | null>
  lastLabelRef: RefObject<string | null>
  onStopLocating: () => void
}

function useLeafletMap({
  expanded, value, onChange, selectionGen, anchorRef, lastLabelRef, onStopLocating,
}: MapHookArgs) {
  const [mapError, setMapError] = useState('')
  const mapEl = useRef<HTMLDivElement>(null)
  const mapRef = useRef<LeafletMap | null>(null)
  const markerRef = useRef<Marker | null>(null)
  const valueRef = useRef(value)
  const stopLocatingRef = useRef(onStopLocating)

  useEffect(() => {
    valueRef.current = value
    stopLocatingRef.current = onStopLocating
  }, [value, onStopLocating])

  // 展開時才載 Leaflet（含 CSS）；卸載時銷毀地圖
  useEffect(() => {
    if (!expanded || !mapEl.current || mapRef.current) return
    let disposed = false
    const selectMapCoord = (lat: number, lng: number) => {
      selectionGen.current++
      stopLocatingRef.current()
      const next = { lat, lng }
      onChange({ ...next, label: mapSelectionLabel(valueRef.current?.label, anchorRef.current, next) })
    }
    Promise.all([import('leaflet'), import('leaflet/dist/leaflet.css')]).then(([L]) => {
      if (disposed || !mapEl.current) return
      const start = valueRef.current ?? DEFAULT_CENTER
      const map = L.map(mapEl.current).setView([start.lat, start.lng], 15)
      L.tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png', {
        attribution: '&copy; OpenStreetMap contributors', maxZoom: 19,
      }).addTo(map)
      const icon = L.divIcon({ className: 'map-pin', iconSize: [18, 18], iconAnchor: [9, 9] })
      const marker = L.marker([start.lat, start.lng], { draggable: true, icon }).addTo(map)
      marker.on('dragend', () => {
        const p = marker.getLatLng().wrap()
        selectMapCoord(p.lat, p.lng)
      })
      map.on('click', e => {
        const p = e.latlng.wrap()
        marker.setLatLng(p)
        selectMapCoord(p.lat, p.lng)
      })
      mapRef.current = map
      markerRef.current = marker
      setMapError('')
    }).catch(() => {
      if (!disposed) setMapError('地圖載入失敗，請重新整理頁面；也可以先用上面的搜尋或目前位置選點')
    })
    return () => {
      disposed = true
      const map = mapRef.current as LeafletZoomCleanup | null
      map?._onZoomTransitionEnd?.()
      map?.remove()
      mapRef.current = null
      markerRef.current = null
    }
  }, [expanded, onChange, selectionGen, anchorRef])

  useEffect(() => {
    if (!value) {
      anchorRef.current = null
      lastLabelRef.current = null
      return
    }
    if (value.label !== lastLabelRef.current) {
      anchorRef.current = { lat: value.lat, lng: value.lng }
      lastLabelRef.current = value.label
    }
    if (mapRef.current && markerRef.current) {
      markerRef.current.setLatLng([value.lat, value.lng])
      mapRef.current.setView([value.lat, value.lng], 16)
    }
  }, [value, anchorRef, lastLabelRef])

  return { mapEl, mapError }
}

function LocationSearchResults({ results, onSelect }: {
  results: DeparturePoint[]; onSelect: (point: DeparturePoint) => void
}) {
  if (results.length === 0) return null
  return (
    <ul className="space-y-1">
      {results.map(r => (
        <li key={`${r.lat},${r.lng},${r.label}`}>
          <button type="button" className="btn btn-quiet w-full justify-start px-3 text-left text-sm"
            onClick={() => onSelect(r)}>
            <span className="min-w-0 flex-1 truncate text-left">{r.label}</span>
            {r.context && <span className="ml-2 max-w-[45%] truncate text-xs text-fg-muted">{r.context}</span>}
          </button>
        </li>
      ))}
    </ul>
  )
}

function toggleLabel(expanded: boolean, shownLabel?: string): string {
  if (expanded) return '完成'
  return shownLabel ? '變更' : '選擇出發點'
}

function LocationExpandedPanel({
  query, searching, error, results, locating, mapError, mapEl,
  onQueryChange, onSearch, onSelectResult, onUseGPS,
}: {
  query: string
  searching: boolean
  error: string
  results: DeparturePoint[]
  locating: boolean
  mapError: string
  mapEl: RefObject<HTMLDivElement | null>
  onQueryChange: (value: string) => void
  onSearch: (e: React.FormEvent) => void
  onSelectResult: (point: DeparturePoint) => void
  onUseGPS: () => void
}) {
  return (
    <div className="space-y-2">
      <form onSubmit={onSearch} className="flex gap-2">
        <input className="field flex-1" placeholder="搜尋地點，如：台北車站" aria-label="搜尋出發點"
          value={query} onChange={e => onQueryChange(e.target.value)} />
        <button type="submit" className="btn btn-quiet px-4" disabled={searching}>
          {searching ? <Spinner className="h-4 w-4" /> : '搜尋'}
        </button>
      </form>
      {error && <p role="alert" className="text-xs text-danger">{error}</p>}
      <LocationSearchResults results={results} onSelect={onSelectResult} />
      <button type="button" className="btn btn-quiet w-full" onClick={onUseGPS}
        disabled={locating} aria-busy={locating}>
        {locating ? <><Spinner className="h-4 w-4" />定位中…</> : '使用目前位置'}
      </button>
      {mapError && <p role="alert" className="text-xs text-danger">{mapError}</p>}
      <div ref={mapEl} className="isolate h-56 w-full overflow-hidden rounded-card border border-border" aria-label="出發點地圖" />
      <p className="text-xs text-fg-muted">搜尋後可拖曳圖釘或點地圖微調</p>
    </div>
  )
}

export default function LocationPicker({ value, onChange, fallbackLabel }: Props) {
  const [expanded, setExpanded] = useState(false)
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<DeparturePoint[]>([])
  const [searching, setSearching] = useState(false)
  const [error, setError] = useState('')
  const [locating, setLocating] = useState(false)
  const mountedRef = useRef(true)
  const selectionGen = useRef(0)
  const anchorRef = useRef<{ lat: number; lng: number } | null>(null)
  const lastLabelRef = useRef<string | null>(null)

  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])

  const { mapEl, mapError } = useLeafletMap({
    expanded, value, onChange, selectionGen, anchorRef, lastLabelRef,
    onStopLocating: () => setLocating(false),
  })

  async function runSearch(e: React.FormEvent) {
    e.preventDefault()
    if (!query.trim() || searching) return
    setSearching(true)
    setError('')
    try {
      const hits = await searchPlaces(query.trim(), value ?? DEFAULT_CENTER)
      if (!mountedRef.current) return
      setResults(hits)
      if (hits.length === 0) setError('找不到這個地點，換個關鍵字或直接點地圖')
    } catch (err) {
      if (mountedRef.current) setError(err instanceof Error ? err.message : '地點搜尋失敗')
    } finally {
      if (mountedRef.current) setSearching(false)
    }
  }

  async function useGPS() {
    const gen = ++selectionGen.current
    setError('')
    setLocating(true)
    try {
      const pos = await getPosition(navigator.geolocation)
      if (!mountedRef.current || gen !== selectionGen.current) return
      anchorRef.current = { lat: pos.lat, lng: pos.lng }
      lastLabelRef.current = '目前位置'
      onChange({ ...pos, label: '目前位置' })
    } catch (err) {
      if (mountedRef.current && gen === selectionGen.current) {
        setError(err instanceof Error ? err.message : '無法取得目前位置')
      }
    } finally {
      if (mountedRef.current && gen === selectionGen.current) setLocating(false)
    }
  }

  function pickSearchResult(point: DeparturePoint) {
    selectionGen.current++
    setLocating(false)
    anchorRef.current = { lat: point.lat, lng: point.lng }
    lastLabelRef.current = point.label
    onChange(point)
    setResults([])
  }

  const shownLabel = value?.label ?? fallbackLabel

  return (
    <div className="space-y-2">
      <div className="flex items-center gap-2">
        <span className="flex-1 truncate text-sm">
          {shownLabel ? <>出發點：<span className="font-semibold">{shownLabel}</span></> : '尚未選擇出發點'}
        </span>
        <button type="button" className="btn btn-quiet px-3 text-sm" onClick={() => setExpanded(x => !x)}>
          {toggleLabel(expanded, shownLabel)}
        </button>
      </div>
      {expanded && (
        <LocationExpandedPanel query={query} searching={searching} error={error} results={results}
          locating={locating} mapError={mapError} mapEl={mapEl}
          onQueryChange={setQuery} onSearch={runSearch} onSelectResult={pickSearchResult} onUseGPS={useGPS} />
      )}
    </div>
  )
}
