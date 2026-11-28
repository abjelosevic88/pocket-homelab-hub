import { useState } from 'react'
import { useApp } from '../../lib/app-context'
import { useDaily } from '../../lib/daily-context'
import { preview, useOutbox } from '../../lib/outbox'
import { usePasses, type Pass } from '../../lib/passes-context'
import { Modal, OverlayPresence } from '../ui'

const hhmm = (at: number, h24?: boolean) => new Date(at).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', ...(h24 ? { hourCycle: 'h23' as const } : {}) })

// "Offline · last updated 14:05" while what shows is the copy kept on this device.
export function OfflineNote() {
  const { offline, savedAt, prefs } = useApp()
  const daily = useDaily()
  const stale = offline || (daily.savedAt !== null && !daily.loading && !daily.error)
  if (!stale) return null
  const at = daily.savedAt ?? savedAt
  return <span className="offline-note" role="status">Offline{at ? ` · last updated ${hhmm(at, prefs.clock24)}` : ''}</span>
}

// The captures waiting on this device: how many, and each one on a tap.
export function OutboxChip() {
  const { items, remove, flush, sending } = useOutbox()
  const [open, setOpen] = useState(false)
  if (!items.length) return null
  const stuck = items.filter(w => w.state !== 'waiting').length
  return <>
    <button className={`outbox-chip ${stuck ? 'stuck' : ''}`} onClick={() => setOpen(true)}>{stuck ? `${stuck} not sent` : `${items.length} waiting to send`}</button>
    <OverlayPresence>{open && <Modal title="Waiting to send" onClose={() => setOpen(false)} className="outbox-sheet">
      <ul className="outbox-list">{items.map(w => <li key={w.id}>
        <div><strong>{w.label}</strong> <span>{preview(w.body)}</span></div>
        <small className={w.state === 'waiting' ? '' : 'problem'}>{w.state === 'waiting' ? `Goes to ${w.app} when you’re online` : w.error}</small>
        {w.state !== 'waiting' && <button className="text-button" onClick={() => void remove(w.id)}>Remove</button>}
      </li>)}</ul>
      {items.some(w => w.state === 'waiting') && <div className="row"><button className="btn" disabled={sending} onClick={() => void flush(true)}>{sending ? 'Sending…' : 'Send now'}</button></div>}
    </Modal>}</OverlayPresence>
  </>
}

function when(p: Pass) {
  if (!p.starts_at) return ''
  const d = new Date(p.starts_at.length === 10 ? p.starts_at + 'T12:00:00' : p.starts_at)
  if (Number.isNaN(d.getTime())) return ''
  const today = new Date(), tomorrow = new Date(Date.now() + 86400_000)
  const day = d.toDateString() === today.toDateString() ? 'Today' : d.toDateString() === tomorrow.toDateString() ? 'Tomorrow' : d.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' })
  return p.starts_at.length > 10 ? `${day} ${d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })}` : day
}
const place = (p: Pass) => p.venue && p.destination ? `${p.venue} → ${p.destination}` : p.destination || p.venue || ''

// Tickets and boarding passes coming up; a tap shows the barcode, offline too.
export function PassesShelf() {
  const { passes } = usePasses()
  const { offline, allTiles, open } = useApp()
  const [shown, setShown] = useState<Pass | null>(null)
  if (!passes.length) return null
  return <section className="passes-shelf" aria-label="Passes">
    <h2 className="shelf-label">Passes</h2>
    <div className="passes-row">{passes.map(p => <button key={`${p.app}-${p.id}`} className="pass-card" style={p.color ? { borderLeftColor: p.color } : undefined} onClick={() => setShown(p)}>
      <strong>{p.name}</strong><span>{[when(p), place(p)].filter(Boolean).join(' · ') || p.kind_label}</span>
    </button>)}</div>
    <OverlayPresence>{shown && <Modal title={shown.name} onClose={() => setShown(null)} className="pass-sheet">
      {shown.code ? <div className="pass-code"><img src={shown.code} alt={`Barcode for ${shown.name}`} /></div> : <p className="muted">This pass has no barcode.</p>}
      <p className="pass-when">{[when(shown), place(shown)].filter(Boolean).join(' · ')}</p>
      {(shown.seat || shown.gate || shown.ref || shown.holder) && <dl className="pass-facts">
        {shown.seat && <div><dt>Seat</dt><dd>{shown.seat}</dd></div>}
        {shown.gate && <div><dt>Gate</dt><dd>{shown.gate}</dd></div>}
        {shown.ref && <div><dt>Booking</dt><dd>{shown.ref}</dd></div>}
        {shown.holder && <div><dt>Name</dt><dd>{shown.holder}</dd></div>}
      </dl>}
      {!offline && shown.url && <div className="row"><button className="btn" onClick={() => {
        const tile = allTiles.find(t => t.slug === shown.app) || allTiles.find(t => t.pocket && t.type === shown.app)
        setShown(null)
        if (tile) open(tile, shown.url); else window.open(shown.url, '_blank', 'noopener')
      }}>Open in {shown.app_name.replace(/^Pocket /, '')}</button></div>}
    </Modal>}</OverlayPresence>
  </section>
}
