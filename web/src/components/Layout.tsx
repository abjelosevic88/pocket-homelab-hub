import { AskButton } from './AskButton'
import { OverlayPresence } from './ui'
import React, { useEffect, useState } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router-dom'
import { useApp } from '../lib/app-context'
import { AppIcon } from './AppIcon'
import { Brand } from './Brand'
import { Bell, Calendar, Gear, Grid, Help, Home, Logout, Moon, Plus, Search, Sun } from './icons'
import { AppSheet } from './AppSheet'
import { Palette } from './Palette'
import { PersonalProvider } from '../lib/personal-context'
import { AppWorkspace } from './experience/AppWorkspace'
import { DailyProvider, capture, useDaily } from '../lib/daily-context'
import { OutboxProvider } from '../lib/outbox'
import { PassesProvider } from '../lib/passes-context'
import { OfflineNote, OutboxChip } from './experience/Offline'
import { QuickCapture } from './experience/QuickCapture'
import { FocusSession } from './experience/FocusSession'
import { appearanceFrom, resolvedTheme } from '../lib/theme'
import { friendlyName } from '../lib/catalog'
import { LiveBadge, LiveProvider } from '../lib/live-context'

export default function Layout() {
  const { user } = useApp()
  return <PersonalProvider key={user?.id} userId={user?.id || 0}><DailyProvider><Offline uid={user?.id || 0}><LiveProvider><Desktop /></LiveProvider></Offline></DailyProvider></PersonalProvider>
}

// What keeps working without a connection: captures waiting to be sent, and passes.
function Offline({ uid, children }: { uid: number; children: React.ReactNode }) {
  const { refresh } = useDaily()
  return <OutboxProvider key={uid} uid={uid} onSent={() => { void refresh() }}><PassesProvider key={uid} uid={uid}>{children}</PassesProvider></OutboxProvider>
}

const TITLES: Record<string, string> = { '/': 'Home', '/today': 'Today', '/apps': 'Apps', '/activity': 'Activity', '/settings': 'Settings', '/help': 'Help' }

function Desktop() {
  const { user, prefs, setPrefs, dockTiles, openApps, open, sheet, setSheet, palette, setPalette, launcher, editing, setEditing, prefsError, retryPrefs, logout } = useApp()
  const loc = useLocation()
  const [scrolled, setScrolled] = useState(false)
  useEffect(() => { setEditing(false) }, [loc.pathname, setEditing])
  useEffect(() => { const on = () => setScrolled(window.scrollY > 4); on(); window.addEventListener('scroll', on, { passive: true }); return () => window.removeEventListener('scroll', on) }, [])
  const inApp = loc.pathname.startsWith('/app/')
  const box = launcher?.box?.name || 'Pocket Box'
  const mode = resolvedTheme(appearanceFrom(prefs).theme)
  const initial = (user?.name || user?.email || '?').charAt(0).toUpperCase()
  return <div className={`shell ${inApp ? 'workspace-mode' : ''} ${prefs.density === 'compact' ? 'compact' : ''} ${editing ? 'editing' : ''}`}>
    <aside className="sidebar" aria-label="Sidebar">
      <NavLink to="/" className="side-brand" title={box} aria-label={`${box} home`}><Brand name={box} /></NavLink>
      <nav className="side-nav" aria-label="Main navigation">
        <NavLink to="/" end title="Home"><Home /><span>Home</span></NavLink>
        <NavLink to="/apps" title="Apps"><Grid /><span>Apps</span></NavLink>
        <NavLink to="/today" title="Today"><Calendar /><span>Today</span></NavLink>
        <NavLink to="/activity" title="Activity"><Bell /><span>Activity</span></NavLink>
      </nav>
      <div className="side-label">Favorites</div>
      <div className="side-favorites sidebar-favorites">
        {dockTiles.length ? dockTiles.map(t => <button key={t.key} className={`${openApps.includes(t.key) ? 'open' : ''} ${loc.pathname === `/app/${encodeURIComponent(t.key)}` ? 'current' : ''}`} onClick={() => open(t)} onContextMenu={e => { e.preventDefault(); setSheet(t) }} aria-label={`Open ${t.name}`} title={t.name}><AppIcon t={t} size={26} /><span>{friendlyName(t)}</span><LiveBadge tileKey={t.key} />{t.status && t.status !== 'ok' && <span className="dot down" aria-label="Not responding" />}</button>) : <p>Star an app in its details to keep it here.</p>}
      </div>
      <div className="side-spacer" />
      <nav className="side-nav" aria-label="Help and settings">
        <NavLink to="/help" title="Help"><Help /><span>Help</span></NavLink>
        <NavLink to="/settings" title="Settings"><Gear /><span>Settings</span></NavLink>
      </nav>
      <div className="side-account">
        <NavLink to="/settings" className="avatar" title={user?.name || user?.email || "Your account"} aria-label="Your account settings">{initial}</NavLink>
        <span><strong>{user?.name || 'Your account'}</strong><small>{user?.email}</small></span>
        <button className="iconbtn" onClick={() => { void logout() }} title="Sign out" aria-label="Sign out"><Logout /></button>
      </div>
    </aside>
    <div className="main-col">
      {!inApp && <header className={`topbar ${scrolled ? 'scrolled' : ''}`}>
        <span className="topbar-title">{TITLES[loc.pathname] || ''}</span>
        <span className="mobile-brand"><Brand name={box} compact /></span>
        <button className="search-trigger" onClick={() => setPalette(true)} aria-label="Search apps or intentions"><Search /><span>Search apps…</span><kbd>⌘K</kbd></button>
        <AskButton />
        <button className="iconbtn" onClick={() => setPrefs({ theme: mode === 'dark' ? 'light' : 'dark' })} aria-label={mode === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'} title={mode === 'dark' ? 'Light mode' : 'Dark mode'}>{mode === 'dark' ? <Sun /> : <Moon />}</button>
        <button className="new-button" onClick={() => capture()} aria-label="Quick capture" title="Add a task, note or memory · Ctrl/⌘ Shift K"><Plus /><span>New</span></button>
      </header>}
      {!inApp && <div className="offline-bar"><OfflineNote /><OutboxChip /></div>}
      <main className="desk-main" hidden={inApp}><Outlet /></main>
      <AppWorkspace />
    </div>
    <FocusSession /><QuickCapture />
    {prefsError && <div className="save-notice" role="alert">Your changes haven’t saved yet.<button onClick={retryPrefs}>Try again</button></div>}
    <nav className="mobile-tabs" aria-label="Mobile navigation">
      <NavLink to="/" end><Home size={22} /><span>Home</span></NavLink>
      <NavLink to="/apps"><Grid size={22} /><span>Apps</span></NavLink>
      <NavLink to="/today"><Calendar size={22} /><span>Today</span></NavLink>
      <NavLink to="/activity"><Bell size={22} /><span>Activity</span></NavLink>
      <NavLink to="/settings"><Gear size={22} /><span>Settings</span></NavLink>
    </nav>
    <OverlayPresence>{sheet && <AppSheet t={sheet} onClose={() => setSheet(null)} />}</OverlayPresence>
    <OverlayPresence>{palette && <Palette onClose={() => setPalette(false)} />}</OverlayPresence>
  </div>
}
