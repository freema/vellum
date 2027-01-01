import { type CSSProperties, type ReactNode, Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import {
  ApiClient,
  ConflictError,
  AuthError,
  ExistsError,
  NotFoundError,
  RevokeRefusedError,
  relativeAge,
  type Note,
  type NoteEntry,
  type SearchResult,
  type TagCount,
  type Connection,
  type AgentInfo,
  type AgentMessage,
  type AgentsData,
  type ConnectionsData,
  type CuratorFix,
  type CuratorReport,
  type ActivityData,
  type ActivityEvent,
  type Notification,
  type ShareLink,
  type SharingMode,
} from '../lib/api'
import { CommandPalette, PaletteItem, Highlight } from '../components/palette'
import { MarkdownView } from '../components/markdown'
import { LogoMark } from '../components/Logo'
import { Icon, GithubMark, type IconName } from '../components/Icon'
import { BackCloses, EscMark, SheetClose } from '../components/overlay'
import { usePersistedState } from '../lib/usePersistedState'
import { isPhone, usePhone } from '../lib/usePhone'

/** The open editor's unsaved state, shared with the workspace (see carryDraft). */
type LiveDraft = { path: string; content: string; saved: string; etag: string } | null

type TypeFilter = 'all' | 'task' | 'knowledge'
type ViewMode = 'edit' | 'split' | 'preview'
type Toast = { text: string; tone: 'ok' | 'danger' }

/** What a phone shows, one at a time. It follows from the URL: a note, a list
 * (any filter, `dir=` for the whole vault), or neither. */
type Pane = 'folders' | 'notes' | 'note'
type Address = { pathname: string; search: string }
/** Kept with every history entry: the address of the one before it, which is
 * where Back leads. Missing on an entry the app did not open itself. */
type NavState = { back?: Address } | null
const FILTERS = ['dir', 'tags', 'type', 'status']

const STATUS: Record<string, { label: string; dot: string; soft: string; text: string }> = {
  backlog: {
    label: 'Backlog',
    dot: 'var(--status-backlog)',
    soft: 'var(--status-backlog-soft)',
    text: 'var(--status-backlog-text)',
  },
  'in-progress': {
    label: 'In progress',
    dot: 'var(--status-inprogress)',
    soft: 'var(--status-inprogress-soft)',
    text: 'var(--status-inprogress-text)',
  },
  done: {
    label: 'Done',
    dot: 'var(--status-done)',
    soft: 'var(--status-done-soft)',
    text: 'var(--status-done-text)',
  },
}
const STATUS_ORDER = ['backlog', 'in-progress', 'done'] as const

interface TourStep {
  id: string
  place?: 'right' | 'below-left' | 'below-right'
  title: string
  body: string
}
const TOUR: TourStep[] = [
  {
    id: 'tourSearch',
    place: 'below-left',
    title: 'Find anything',
    body: 'Search across every note and #tag. Press ⌘K from anywhere in the vault.',
  },
  {
    id: 'tourTree',
    place: 'right',
    title: 'Your vault',
    body: 'Folders live here. Click one to open it, or drag a note onto a folder to move it.',
  },
  {
    id: 'tourNewFolder',
    place: 'right',
    title: 'New folder',
    body: 'Add a folder with the ＋ button — it nests under whatever folder you have selected.',
  },
  {
    id: 'tourList',
    place: 'right',
    title: 'Notes & filters',
    body: 'Notes in the open folder. Filter by task / knowledge and by status.',
  },
  {
    id: 'tourToolbar',
    place: 'below-left',
    title: 'Format markdown',
    body: 'Bold, headings, lists, checkboxes and links — or just type the syntax by hand.',
  },
  {
    id: 'tourModes',
    place: 'below-right',
    title: 'Edit · Split · Preview',
    body: 'Write raw markdown, see it rendered, or keep both side by side.',
  },
  {
    id: 'notifBtn',
    place: 'below-right',
    title: 'Notifications',
    body: 'Curator suggestions, overdue tasks and new MCP sessions land here.',
  },
  {
    id: 'activityBtn',
    place: 'below-right',
    title: 'Activity & curator',
    body: 'A live log of what the curator agent and connected clients did to your vault.',
  },
  {
    id: 'tourStar',
    place: 'below-right',
    title: 'Open source',
    body: 'Vellum is open source — star it on GitHub if you find it useful.',
  },
  {
    id: 'tourHelp',
    place: 'below-right',
    title: 'Help anytime',
    body: 'Reopen this tour and the markdown cheatsheet from here whenever you need it.',
  },
]
// A phone shows one pane at a time, so there each step names the one it needs.
const PHONE_TOUR: (TourStep & { pane: Pane; edit?: boolean })[] = [
  {
    pane: 'folders',
    id: 'tourTree',
    place: 'below-right',
    title: 'Your vault',
    body: 'Folders live here. Tap one to see its notes; the ⋯ next to it adds a note or a folder inside.',
  },
  {
    pane: 'folders',
    id: 'tourNewFolder',
    title: 'New folder',
    body: 'Add a folder at the top level of the vault with the ＋ button.',
  },
  {
    pane: 'folders',
    id: 'tourSearch',
    title: 'Find anything',
    body: 'Search across every note and #tag, from any screen.',
  },
  {
    pane: 'notes',
    id: 'tourList',
    place: 'below-right',
    title: 'Notes & filters',
    body: 'Notes in the open folder. Filter by task / knowledge and by status, tap one to open it.',
  },
  {
    pane: 'notes',
    id: 'tourBack',
    title: 'One step back',
    body: 'The label says where it leads. The phone’s own Back button does the same.',
  },
  {
    pane: 'note',
    id: 'tourModes',
    title: 'Edit · Preview',
    body: 'A note opens for reading. Switch to Edit to write raw markdown.',
  },
  {
    pane: 'note',
    edit: true,
    id: 'tourToolbar',
    title: 'Format markdown',
    body: 'Bold, headings, lists, checkboxes and links — or just type the syntax by hand. Swipe the row for more.',
  },
  {
    pane: 'note',
    id: 'tourMore',
    title: 'Everything else',
    body: 'Connections, notifications, activity and Help are in here. Help has this tour too.',
  },
]

function noteType(e: NoteEntry): 'task' | 'knowledge' {
  return e.type === 'task' ? 'task' : 'knowledge'
}
function basename(path: string): string {
  return path.split('/').pop() ?? path
}
function dirname(path: string): string {
  const i = path.lastIndexOf('/')
  return i < 0 ? '' : path.slice(0, i)
}
// The folders above dir, top one first: a/b/c → a, a/b.
function parentDirs(dir: string): string[] {
  const parts = dir.split('/')
  return parts.slice(1).map((_, i) => parts.slice(0, i + 1).join('/'))
}
// Path order that keeps a folder's subfolders right below it. A plain sort
// would put `projects-old` between `projects` and `projects/demo`.
function byTreeOrder(a: string, b: string): number {
  const x = a.replaceAll('/', '\0')
  const y = b.replaceAll('/', '\0')
  return x < y ? -1 : x > y ? 1 : 0
}
// Mirrors the server's slugify (internal/vault/structure.go) so a note named
// in the UI gets the same filename an MCP write_note would have picked. Two
// details are deliberate: Go's regexp `\s` is ASCII-only (a non-breaking or
// ideographic space is stripped, not turned into a dash), and Go's ToLower
// has no final-sigma rule, so `Σ` is folded before lowercasing.
function slugify(title: string): string {
  const slug = title
    .trim()
    .replace(/Σ/g, 'σ')
    .toLowerCase()
    .replace(/[\t\n\f\r ]+/g, '-')
    .replace(/[^\p{L}\p{N}-]+/gu, '')
    .replace(/-{2,}/g, '-')
    .replace(/^-+|-+$/g, '')
  return truncateSlug(slug) || 'untitled'
}
// Same 200-byte cut as the server: a pasted paragraph must not become a
// filename the kernel rejects.
function truncateSlug(slug: string): string {
  const enc = new TextEncoder()
  if (enc.encode(slug).length <= 200) return slug
  let out = ''
  let bytes = 0
  for (const ch of slug) {
    const n = enc.encode(ch).length
    if (bytes + n > 200) break
    out += ch
    bytes += n
  }
  return out.replace(/^-+|-+$/g, '')
}
// `untitled.md` / `untitled-3.md` are the placeholder names a note carries
// before it has a title — the only ones we ever rename on the user's behalf.
function isUnnamed(path: string): boolean {
  return /^untitled(-\d+)?\.md$/i.test(basename(path))
}
function isInside(path: string, dir: string): boolean {
  return dir === '' || path.startsWith(dir + '/')
}
// The name a folder goes by in the tree; '' is the whole vault.
function folderName(dir: string): string {
  if (!dir) return 'All notes'
  return ['inbox', 'projects', 'archive'].includes(dir) ? dirLabel(dir) : basename(dir)
}
// Notes pane listing dir, with nothing else filtered.
function listAddress(dir: string, tag = ''): Address {
  const params = new URLSearchParams({ dir })
  if (tag) params.set('tags', tag)
  return { pathname: '/', search: `?${params}` }
}
// friendly label for the currently selected directory (for placeholders)
function dirLabel(dir: string): string {
  if (!dir) return 'the vault'
  const leaf = dir.split('/').pop() ?? dir
  return leaf.charAt(0).toUpperCase() + leaf.slice(1)
}

export default function Workspace({ api, version }: { api: ApiClient; version: string }) {
  const navigate = useNavigate()
  const { pathname, search, state, key: entryKey } = useLocation()
  const back = (state as NavState)?.back
  const params = useParams()
  const selectedPath = params['*'] || ''
  // Which note is open *now*: a move or delete finishes several round trips
  // after it was started, by which time the user may have opened another note
  // — navigating from a captured value would yank them back.
  const selectedPathRef = useRef(selectedPath)
  useEffect(() => {
    selectedPathRef.current = selectedPath
  }, [selectedPath])

  const [entries, setEntries] = useState<NoteEntry[]>([])
  const [tags, setTags] = useState<TagCount[]>([])
  // Path of the note just created from the ＋ button: the editor selects its
  // title so naming it (and with it the file) is the obvious next keystroke.
  const [namePath, setNamePath] = useState('')

  // List filters live in the URL (?dir=…&tags=a,b&type=task&status=done) so
  // a refresh keeps the view and a filtered view can be shared or
  // bookmarked. Writes use replace: Back steps between notes, not filters.
  const [searchParams, setSearchParams] = useSearchParams()
  const selectedDir = searchParams.get('dir') ?? ''
  const rawType = searchParams.get('type')
  const typeFilter: TypeFilter = rawType === 'task' || rawType === 'knowledge' ? rawType : 'all'
  const rawStatus = searchParams.get('status') ?? ''
  const statusFilter = rawStatus in STATUS ? rawStatus : ''
  const activeTags = useMemo(
    () => searchParams.get('tags')?.split(',').filter(Boolean) ?? [],
    [searchParams],
  )
  const patchFilters = useCallback(
    (patch: Record<string, string>) => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev)
          for (const [k, v] of Object.entries(patch)) {
            if (v) next.set(k, v)
            else next.delete(k)
          }
          return next
        },
        { replace: true, state },
      )
    },
    [setSearchParams, state],
  )
  const setSelectedDir = useCallback((dir: string) => patchFilters({ dir }), [patchFilters])
  const setTypeFilter = useCallback(
    (t: TypeFilter) => patchFilters({ type: t === 'all' ? '' : t }),
    [patchFilters],
  )
  const setStatusFilter = useCallback((s: string) => patchFilters({ status: s }), [patchFilters])
  const setActiveTags = useCallback(
    (list: string[]) => patchFilters({ tags: list.join(',') }),
    [patchFilters],
  )

  const phone = usePhone()
  const pane: Pane = selectedPath
    ? 'note'
    : FILTERS.some((f) => searchParams.has(f))
      ? 'notes'
      : 'folders'
  // Edit or Preview on a phone. Not the desktop's sticky preference: a note
  // opens for reading and a new one for writing. Held here because naming a
  // new note remounts the editor.
  const [phoneMode, setPhoneMode] = useState<'edit' | 'preview'>('preview')

  const [paletteOpen, setPaletteOpen] = useState(false)
  const [helpOpen, setHelpOpen] = useState(false)
  const [theme, setTheme] = usePersistedState<'light' | 'dark'>('vellum_theme', () =>
    window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light',
  )
  const [toast, setToast] = useState<Toast | null>(null)
  const [saving, setSaving] = useState(false)
  // Expanded folders of the tree, by path. Held here and not in the tree, so
  // a re-scan or a note switch leaves it alone.
  const [openDirs, setOpenDirs] = usePersistedState<string[]>('vellum_tree_open', ['projects'])
  // The folder last revealed; a new object each time, so that revealing the
  // same folder again scrolls the tree back to it.
  const [revealed, setRevealed] = useState({ dir: '' })
  const [dragPath, setDragPath] = useState<string | null>(null)
  const [dropDir, setDropDir] = useState<string | null>(null)
  // The step and the layout it was started in: the two have different steps.
  const [tour, setTour] = useState<{ phone: boolean; step: number } | null>(null)
  const tourSteps = phone ? PHONE_TOUR : TOUR
  const tourStep = tour?.phone === phone ? tour.step : null
  const [folders, setFolders] = useState<string[]>([])
  // The folder that gets the new one while its name is typed ('' = vault root).
  const [addingFolder, setAddingFolder] = useState<string | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  const [folderToDelete, setFolderToDelete] = useState<string | null>(null)

  // top-bar panels + their data
  const [connOpen, setConnOpen] = useState(false)
  const [connData, setConnData] = useState<ConnectionsData | null>(null)
  const [agentsData, setAgentsData] = useState<AgentsData | null>(null)
  const [roomOpen, setRoomOpen] = useState(false)
  const [roomMessages, setRoomMessages] = useState<AgentMessage[] | null>(null)
  const [notifOpen, setNotifOpen] = useState(false)
  const [notifs, setNotifs] = useState<Notification[]>([])
  const [unread, setUnread] = useState(0)
  const [activityOpen, setActivityOpen] = useState(false)
  const [activityData, setActivityData] = useState<ActivityData | null>(null)
  const [activityFilter, setActivityFilter] = useState<'all' | 'mcp' | 'curator' | 'errors'>('all')
  const [activitySearch, setActivitySearch] = useState('')
  const [errorCount, setErrorCount] = useState(0)
  const [starCount, setStarCount] = useState<number | null>(null)

  // Public links. `sharing` is what the server was started with — off hides
  // the feature completely rather than offering a button that 404s.
  const [sharing, setSharing] = useState<SharingMode>('off')
  const [shares, setShares] = useState<ShareLink[]>([])
  const [sharesOpen, setSharesOpen] = useState(false)
  const shareByPath = useMemo(() => new Map(shares.map((sh) => [sh.path, sh])), [shares])
  // Read inside the vault poll, which must not be rebuilt when the mode
  // arrives — that would restart the 30 s interval.
  const sharingRef = useRef<SharingMode>('off')
  useEffect(() => {
    sharingRef.current = sharing
  }, [sharing])

  const rootRef = useRef<HTMLDivElement>(null)
  const toastTimer = useRef<number | undefined>(undefined)

  const refresh = useCallback(async () => {
    try {
      const [notes, tagList, dirs] = await Promise.all([
        api.listNotes(),
        api.tags(),
        api.listFolders().catch(() => [] as string[]),
      ])
      setEntries(notes)
      setTags(tagList)
      setFolders(dirs)
      // Links ride along with the vault poll: an agent can share a note over
      // MCP, and another tab can revoke one, so the marks in the list have to
      // re-sync the same way note content does.
      if (sharingRef.current !== 'off') {
        const data = await api.shares().catch(() => null)
        if (data) setShares(data.shares)
      }
    } catch (err) {
      if (!(err instanceof AuthError)) console.error(err)
    }
  }, [api])

  // What this server can do. Fetched once; it only changes on a restart, and
  // a restart drops the session anyway.
  useEffect(() => {
    void api
      .capabilities()
      .then((caps) => {
        setSharing(caps.sharing)
        if (caps.sharing !== 'off') void refresh()
      })
      .catch(() => {
        /* offline or unauthorized — the reconnect overlay handles it */
      })
  }, [api, refresh])

  const shareNote = useCallback(
    async (path: string, expiresIn: number): Promise<ShareLink> => {
      const link = await api.createShare(path, expiresIn)
      setShares((prev) => [link, ...prev.filter((sh) => sh.token !== link.token)])
      return link
    },
    [api],
  )

  const unshareNote = useCallback(
    async (token: string) => {
      await api.revokeShare(token)
      setShares((prev) => prev.filter((sh) => sh.token !== token))
    },
    [api],
  )

  useEffect(() => {
    void refresh()
  }, [refresh])

  // Continuous vault scan: MCP clients write to the vault behind the SPA's
  // back, so the tree/list silently re-syncs every 30 s and whenever the tab
  // regains focus. The manual re-scan button stays for impatient moments.
  useEffect(() => {
    const id = window.setInterval(() => {
      if (!document.hidden) void refresh()
    }, 30_000)
    const onFocus = () => void refresh()
    window.addEventListener('focus', onFocus)
    return () => {
      window.clearInterval(id)
      window.removeEventListener('focus', onFocus)
    }
  }, [refresh])

  // Server-down detection (deploy restart): any failed API call flips the
  // reconnect overlay on; /healthz polling flips it back off.
  const [offline, setOffline] = useState(false)
  const [retryIn, setRetryIn] = useState(4)
  useEffect(() => {
    api.onUnavailable = () => setOffline(true)
    return () => {
      api.onUnavailable = undefined
    }
  }, [api])
  const probeHealth = useCallback(async () => {
    try {
      const res = await fetch('/healthz')
      if (res.ok) {
        setOffline(false)
        void refresh()
        return true
      }
    } catch {
      /* still down */
    }
    return false
  }, [refresh])
  useEffect(() => {
    if (!offline) return
    setRetryIn(4)
    const id = window.setInterval(() => {
      setRetryIn((s) => {
        if (s > 1) return s - 1
        void probeHealth()
        return 4
      })
    }, 1000)
    return () => window.clearInterval(id)
  }, [offline, probeHealth])

  const showToast = useCallback((text: string, tone: 'ok' | 'danger' = 'ok') => {
    window.clearTimeout(toastTimer.current)
    setToast({ text, tone })
    toastTimer.current = window.setTimeout(() => setToast(null), 2400)
  }, [])

  // Manual vault re-scan — picks up notes added/changed via MCP without a full
  // page reload (otherwise the only way to see them).
  const doRefresh = useCallback(async () => {
    setRefreshing(true)
    try {
      await refresh()
      showToast('Vault re-scanned')
    } finally {
      setRefreshing(false)
    }
  }, [refresh, showToast])

  // notification + error badges on load
  useEffect(() => {
    api
      .notifications()
      .then((n) => {
        setNotifs(n.notifications)
        setUnread(n.unread)
      })
      .catch(() => {})
    api
      .activity('all')
      .then((d) => setErrorCount(d.errorCount))
      .catch(() => {})
  }, [api])

  // GitHub star count — best effort, silently ignored offline / rate-limited
  useEffect(() => {
    let alive = true
    fetch('https://api.github.com/repos/freema/vellum')
      .then((r) => (r.ok ? r.json() : null))
      .then((d) => {
        if (alive && d && typeof d.stargazers_count === 'number') setStarCount(d.stargazers_count)
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  // ---- top-bar panels ----
  const loadLive = useCallback(() => {
    api.connections().then(setConnData).catch(() => {})
    api.agents().then(setAgentsData).catch(() => {})
  }, [api])
  // The agents room: re-read every 5 s while it is open.
  useEffect(() => {
    if (!roomOpen) return
    const load = () => {
      if (document.hidden) return
      api
        .agentMessages()
        .then((d) => setRoomMessages(d.messages))
        .catch(() => {})
      loadLive()
    }
    load()
    const id = window.setInterval(load, 5_000)
    return () => window.clearInterval(id)
  }, [roomOpen, api, loadLive])
  const openConnections = useCallback(() => {
    setConnOpen(true)
    loadLive()
  }, [loadLive])
  // Who is connected changes behind the SPA's back, like the vault does: the
  // count in the top bar used to stay at 0 until the drawer was first opened.
  // Re-read every 30 s and on focus, and every 5 s while the drawer is open.
  // (The agents overview also carries the claim TTL the task labels need.)
  useEffect(() => {
    loadLive()
    const id = window.setInterval(
      () => {
        if (!document.hidden) loadLive()
      },
      connOpen ? 5_000 : 30_000,
    )
    window.addEventListener('focus', loadLive)
    return () => {
      window.clearInterval(id)
      window.removeEventListener('focus', loadLive)
    }
  }, [loadLive, connOpen])
  const claimTtl = agentsData?.claimTtlSeconds ?? 3600
  const loadActivity = useCallback(
    (f: 'all' | 'mcp' | 'curator' | 'errors') => {
      api
        .activity(f)
        .then((d) => {
          setActivityData(d)
          setErrorCount(d.errorCount)
        })
        .catch(() => {})
    },
    [api],
  )
  const openActivity = useCallback(() => {
    setActivityOpen(true)
    setNotifOpen(false)
    loadActivity(activityFilter)
  }, [loadActivity, activityFilter])
  const openNotifications = useCallback(() => {
    setNotifOpen((o) => !o)
    api
      .notifications()
      .then((n) => {
        setNotifs(n.notifications)
        setUnread(n.unread)
      })
      .catch(() => {})
  }, [api])
  const revokeConn = useCallback(
    async (id: string) => {
      try {
        await api.revokeConnection(id)
        setConnData(await api.connections())
        showToast('Access revoked — the client has to be approved again', 'danger')
      } catch (err) {
        if (err instanceof RevokeRefusedError) showToast(err.message, 'danger')
        else if (!(err instanceof AuthError)) showToast('Revoke failed', 'danger')
      }
    },
    [api, showToast],
  )
  const runCurator = useCallback(async () => {
    try {
      const r = await api.runCurator()
      setActivityData(await api.activity(activityFilter))
      showToast(
        r.enabled ? `Curator checked the vault: ${r.changes} thing${r.changes === 1 ? '' : 's'} to look at` : 'Curator is off',
      )
    } catch (err) {
      if (!(err instanceof AuthError)) showToast('Curator run failed', 'danger')
    }
  }, [api, activityFilter, showToast])
  const [curatorFixing, setCuratorFixing] = useState(false)
  const fixCurator = useCallback(
    async (fix: CuratorFix, done: string) => {
      if (
        fix.action === 'merge-tags' &&
        !window.confirm(`Retag every note that has #${fix.from.join(', #')} with #${fix.tag}?`)
      )
        return
      setCuratorFixing(true)
      try {
        const r = await api.curatorFix(fix)
        const inline = r.inline?.length ?? 0
        if (r.existing) showToast('That task is already open')
        else showToast(
          inline > 0 ? `${done}. ${inline} note${inline === 1 ? ' keeps' : 's keep'} the old hashtag in the text` : done,
        )
        setActivityData(await api.activity(activityFilter))
        void refresh()
      } catch (err) {
        if (!(err instanceof AuthError)) showToast('That did not work', 'danger')
      } finally {
        setCuratorFixing(false)
      }
    },
    [api, activityFilter, showToast, refresh],
  )
  const changeActivityFilter = useCallback(
    (f: 'all' | 'mcp' | 'curator' | 'errors') => {
      setActivityFilter(f)
      loadActivity(f)
    },
    [loadActivity],
  )
  const markAllRead = useCallback(() => {
    setNotifs((ns) => ns.map((n) => ({ ...n, read: true })))
    setUnread(0)
  }, [])
  const dismissNotif = useCallback((id: string) => {
    setNotifs((ns) => ns.filter((n) => n.id !== id))
    setUnread((u) => Math.max(0, u - 1))
  }, [])

  // Applied as an effect so both the persisted initial value and later
  // toggles reach the <html> attribute the CSS tokens key off.
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme === 'dark' ? 'dark' : 'light')
  }, [theme])
  const toggleTheme = () => setTheme((t) => (t === 'light' ? 'dark' : 'light'))

  // ---- keyboard: ⌘K palette, Escape closes overlays ----
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && (e.key === 'k' || e.key === 'K')) {
        e.preventDefault()
        setPaletteOpen((o) => !o)
        return
      }
      if (e.key === 'Escape') {
        setPaletteOpen(false)
        setHelpOpen(false)
        setTour(null)
        setConnOpen(false)
        setNotifOpen(false)
        setActivityOpen(false)
        setAddingFolder(null)
      }
    }
    window.addEventListener('keydown', handler)
    return () => window.removeEventListener('keydown', handler)
  }, [])

  // ---- onboarding tour: auto-start once per browser ----
  const startTour = useCallback(() => {
    setHelpOpen(false)
    setPaletteOpen(false)
    setTour({ phone: isPhone(), step: 0 })
  }, [])
  useEffect(() => {
    let seen = false
    try {
      seen = !!localStorage.getItem('vellum_onboarded')
    } catch {
      /* private mode */
    }
    // On a phone it would cover most of the screen; there it is only in Help.
    if (seen || isPhone()) return
    const t = window.setTimeout(startTour, 700)
    return () => window.clearTimeout(t)
  }, [startTour])
  const endTour = useCallback(() => {
    try {
      if (!isPhone()) localStorage.setItem('vellum_onboarded', '1')
    } catch {
      /* ignore */
    }
    setTour(null)
  }, [])

  // ---- derived tree data ----
  const counts = useMemo(() => {
    const byDir = new Map<string, number>()
    for (const e of entries) {
      const parts = e.path.split('/')
      for (let i = 1; i <= parts.length - 1; i++) {
        const dir = parts.slice(0, i).join('/')
        byDir.set(dir, (byDir.get(dir) ?? 0) + 1)
      }
    }
    return byDir
  }, [entries])

  // per-folder counts of notes matching the active tag filter — powers the
  // "1/6" badges shown while one or more tags are selected.
  const matchCounts = useMemo(() => {
    const byDir = new Map<string, number>()
    if (activeTags.length === 0) return byDir
    for (const e of entries) {
      if (!activeTags.every((t) => e.tags?.includes(t))) continue
      const parts = e.path.split('/')
      for (let i = 1; i <= parts.length - 1; i++) {
        const dir = parts.slice(0, i).join('/')
        byDir.set(dir, (byDir.get(dir) ?? 0) + 1)
      }
    }
    return byDir
  }, [entries, activeTags])

  // Directories come from the real folder list (so empty folders show too);
  // note paths are a fallback if the folders endpoint is unavailable.
  const dirSet = useMemo(() => {
    const set = new Set<string>(folders)
    for (const d of counts.keys()) set.add(d)
    return set
  }, [folders, counts])

  // The tree itself: folder → its direct subfolders, '' for the vault root.
  const childDirs = useMemo(() => {
    const byParent = new Map<string, string[]>()
    for (const d of [...dirSet].sort()) {
      const siblings = byParent.get(dirname(d))
      if (siblings) siblings.push(d)
      else byParent.set(dirname(d), [d])
    }
    return byParent
  }, [dirSet])

  const allDirs = useMemo(() => {
    const set = new Set<string>(['inbox', 'projects', 'archive', ...dirSet])
    return [...set].sort(byTreeOrder)
  }, [dirSet])

  const toggleDir = useCallback(
    (dir: string) =>
      setOpenDirs((open) => (open.includes(dir) ? open.filter((d) => d !== dir) : [...open, dir])),
    [setOpenDirs],
  )
  // Expand everything above dir, so that its own row shows in the tree.
  const revealDir = useCallback(
    (dir: string) => {
      if (!dir) return
      setOpenDirs((open) => {
        const missing = parentDirs(dir).filter((d) => !open.includes(d))
        return missing.length ? [...open, ...missing] : open
      })
      setRevealed({ dir })
    },
    [setOpenDirs],
  )
  // The open note's folder and the selected one are revealed when they change
  // (which includes the first load). Going through the notes of one folder
  // changes neither, so a branch the user has just collapsed stays collapsed.
  const noteDir = dirname(selectedPath)
  useEffect(() => revealDir(noteDir), [noteDir, revealDir])
  useEffect(() => revealDir(selectedDir), [selectedDir, revealDir])

  const listEntries = useMemo(() => {
    return entries
      .filter((e) => isInside(e.path, selectedDir))
      .filter((e) => typeFilter === 'all' || noteType(e) === typeFilter)
      .filter((e) => statusFilter === '' || e.status === statusFilter)
      .filter((e) => activeTags.every((t) => e.tags?.includes(t)))
      .sort((a, b) => b.modTime - a.modTime)
  }, [entries, selectedDir, typeFilter, statusFilter, activeTags])

  // The phone's tour only puts another pane on show, with the first note of the
  // list if none is open. The address stays, so closing the tour at any step
  // leaves the workspace and the history as they were.
  const phoneStep = phone && tourStep !== null ? PHONE_TOUR[tourStep] : null
  const shownPane = phoneStep?.pane ?? pane
  const shownPath = selectedPath || (phoneStep && (listEntries[0] ?? entries[0])?.path) || ''

  // All client-side navigation goes through goto so the filter query string
  // survives — switching notes must not drop an active folder/tag filter.
  const goto = useCallback(
    (to: string, replace = false) => {
      navigate(
        { pathname: to, search },
        { replace, state: { back: replace ? back : { pathname, search } } },
      )
    },
    [navigate, pathname, search, back],
  )

  const openNote = useCallback(
    (path: string) => {
      setPaletteOpen(false)
      setPhoneMode('preview')
      // Already open (picked again from search): no second history entry.
      if (path === selectedPath) return
      if (phone && pane === 'folders') {
        // From search or ＋: its folder goes in between, to go back to.
        const list = listAddress(dirname(path))
        navigate(list, { state: { back: { pathname, search } } })
        navigate({ ...list, pathname: `/n/${path}` }, { state: { back: list } })
      } else {
        goto(`/n/${path}`)
      }
    },
    [goto, navigate, phone, pane, pathname, search, selectedPath],
  )

  // Folders → Notes on a phone. The wide layout has both side by side and
  // only narrows the list (setSelectedDir).
  const openList = (list: Address) => navigate(list, { state: { back: { pathname, search } } })

  // Opened below the top level (a link to a note, a bookmarked list, a window
  // made narrower): put the levels above into the history, so that Back goes
  // up through them instead of out of the app.
  const seeded = useRef('')
  useEffect(() => {
    if (!phone || back || pane === 'folders' || seeded.current === entryKey) return
    seeded.current = entryKey
    const filters = new URLSearchParams(search)
    const dir = filters.get('dir')
    if (pane === 'notes') filters.set('dir', dir ?? '')
    else if (dir === null || !isInside(selectedPath, dir)) filters.set('dir', noteDir)
    const top = { pathname: '/', search: '' }
    const list = { pathname: '/', search: `?${filters}` }
    navigate(top, { replace: true })
    navigate(list, { state: { back: top } })
    if (pane === 'note') navigate({ ...list, pathname }, { state: { back: list } })
  }, [phone, back, pane, entryKey, selectedPath, noteDir, pathname, search, navigate])

  // Another note, or the same one reopened, is for reading again.
  useEffect(() => {
    const onPop = () => setPhoneMode('preview')
    window.addEventListener('popstate', onPop)
    return () => window.removeEventListener('popstate', onPop)
  }, [])

  const noteTitle = (path: string) => entries.find((e) => e.path === path)?.title ?? basename(path)
  const backLabel = () => {
    if (phoneStep) return shownPane === 'note' ? folderName(selectedDir) : 'Folders'
    if (!back?.search && !back?.pathname.startsWith('/n/')) return 'Folders'
    if (!back.pathname.startsWith('/n/')) {
      return folderName(new URLSearchParams(back.search).get('dir') ?? '')
    }
    const path = back.pathname.slice(3)
    try {
      return noteTitle(decodeURIComponent(path))
    } catch {
      return noteTitle(path) // a bare % in the file name
    }
  }

  // A new note starts unnamed: the file follows the title as soon as the user
  // types one (see nameFromTitle). The writes are create-only — the local
  // listing can be stale, and picking a taken name must never overwrite it.
  const createNote = async (inDir?: string) => {
    const dir = inDir || selectedDir || 'inbox'
    try {
      let path = ''
      for (let i = 1; ; i++) {
        path = `${dir}/untitled${i === 1 ? '' : `-${i}`}.md`
        if (entries.some((e) => e.path === path)) continue
        try {
          await api.putNote(path, '# Untitled\n', undefined, { createOnly: true })
          break
        } catch (err) {
          if (!(err instanceof ExistsError) || i > 50) throw err
        }
      }
      setNamePath(path)
      await refresh()
      openNote(path)
      setPhoneMode('edit')
      showToast(`New note in ${dir.split('/').pop()}`)
    } catch (err) {
      if (!(err instanceof AuthError)) showToast('Could not create note', 'danger')
    }
  }

  // Stable identity: the editor consumes the focus request from an effect.
  const clearNamePath = useCallback(() => setNamePath(''), [])

  // The open editor's live draft. A move remounts the panel on the new path
  // (key={selectedPath}), so keystrokes typed while the file was in flight
  // would be left behind in the old panel — its autosave would land on a path
  // that no longer exists. Path-level actions carry them over instead.
  const liveDraft = useRef<LiveDraft>(null)
  const carryDraft = useCallback(
    async (from: string, to: string) => {
      const live = liveDraft.current
      if (!live || live.path !== from || live.content === live.saved) return
      try {
        // Conditional on the version we moved, so the carry can't overwrite a
        // change someone else made to the note in the meantime.
        await api.putNote(to, live.content, live.etag)
      } catch (err) {
        if (err instanceof ConflictError) {
          showToast('The note changed elsewhere — the last edits were not applied', 'danger')
        } else if (!(err instanceof AuthError)) {
          showToast('The last edits could not be saved', 'danger')
        }
      }
    },
    [api, showToast],
  )

  // The open note got another path. The editor remounts there, so the caret has
  // to come along, or the on-screen keyboard closes in the middle of a word.
  const caret = useRef<[number, number] | null>(null)
  const follow = useCallback(
    (from: string, to: string) => {
      if (from !== selectedPathRef.current) return
      const el = document.activeElement
      caret.current =
        el instanceof HTMLTextAreaElement && el.classList.contains('ws-editor__raw')
          ? [el.selectionStart, el.selectionEnd]
          : null
      goto(`/n/${to}`, true)
    },
    [goto],
  )

  // Give an unnamed note the filename its title asks for (issue #1): a note
  // created from the UI would otherwise stay untitled.md in the vault no
  // matter what the user called it in the editor.
  const nameFromTitle = useCallback(
    async (from: string, title: string) => {
      const stem = slugify(title)
      if (stem === 'untitled') return
      const dir = dirname(from)
      const at = (name: string) => (dir ? `${dir}/${name}` : name)
      try {
        // Same walk as createNote: skip the names we know are taken, and let
        // the server's 409 catch the ones our listing has not seen yet.
        for (let i = 1; ; i++) {
          const name = `${stem}${i === 1 ? '' : `-${i}`}.md`
          const to = at(name)
          if (to === from) return // already the name the title asks for
          if (entries.some((e) => e.path === to)) continue
          try {
            await api.moveNote(from, to)
          } catch (err) {
            if (err instanceof ExistsError && i <= 50) continue
            throw err
          }
          await refresh()
          await carryDraft(from, to)
          follow(from, to)
          showToast(`Saved as ${name}`)
          return
        }
      } catch (err) {
        // The note keeps its placeholder name — renaming by hand still works.
        if (!(err instanceof AuthError)) showToast('Could not name the file', 'danger')
      }
    },
    [api, entries, refresh, carryDraft, follow, showToast],
  )

  // ---- path-level actions ----
  const moveToDir = useCallback(
    async (from: string, dir: string) => {
      if (dirname(from) === dir) return
      const to = `${dir}/${basename(from)}`
      try {
        await api.moveNote(from, to)
        await refresh()
        await carryDraft(from, to)
        follow(from, to)
        showToast(`Moved to ${dir.split('/').pop()}`)
      } catch (err) {
        if (err instanceof ExistsError) showToast('A note of that name is already there', 'danger')
        else if (!(err instanceof AuthError)) showToast('Move failed', 'danger')
      } finally {
        setDragPath(null)
        setDropDir(null)
      }
    },
    [api, refresh, carryDraft, follow, showToast],
  )

  const renameNote = useCallback(
    async (from: string, rawName: string) => {
      let name = rawName.trim()
      if (!name) return
      // A dot-name is skipped by the vault scan: the note would still be on
      // disk but gone from the list, search and MCP after the next index build.
      if (name.startsWith('.')) {
        showToast('A name starting with a dot would hide the note', 'danger')
        return
      }
      if (!/\.(md|markdown)$/i.test(name)) name += '.md'
      const to = dirname(from) ? `${dirname(from)}/${name}` : name
      if (to === from) return
      try {
        await api.moveNote(from, to)
        await refresh()
        await carryDraft(from, to)
        follow(from, to)
        showToast('Renamed')
      } catch (err) {
        if (err instanceof ExistsError) showToast('That name is already taken', 'danger')
        else if (!(err instanceof AuthError)) showToast('Rename failed', 'danger')
      }
    },
    [api, refresh, carryDraft, follow, showToast],
  )

  const deleteNote = useCallback(
    async (path: string) => {
      try {
        await api.deleteNote(path)
        await refresh()
        if (path === selectedPathRef.current) {
          if (phone) navigate(-1)
          else goto('/', true)
        }
        showToast('Note deleted', 'danger')
      } catch (err) {
        if (!(err instanceof AuthError)) showToast('Delete failed', 'danger')
      }
    },
    [api, refresh, goto, navigate, phone, showToast],
  )

  const deleteFolder = useCallback(
    async (dir: string) => {
      setFolderToDelete(null)
      try {
        const r = await api.deleteFolder(dir)
        await refresh()
        // One history operation: drop the dir filter and leave the open note
        // together when both pointed inside the deleted folder.
        const inside = (p: string) => p === dir || p.startsWith(dir + '/')
        setOpenDirs((open) => open.filter((d) => !inside(d)))
        const next = new URLSearchParams(searchParams)
        if (inside(selectedDir)) next.delete('dir')
        if (inside(selectedPath)) {
          navigate(
            { pathname: '/', search: next.toString() ? `?${next}` : '' },
            { replace: true, state },
          )
        } else if (inside(selectedDir)) {
          setSearchParams(next, { replace: true, state })
        }
        showToast(`Folder deleted${r.notes ? ` · ${r.notes} note${r.notes === 1 ? '' : 's'}` : ''}`, 'danger')
      } catch (err) {
        if (!(err instanceof AuthError)) showToast('Could not delete folder', 'danger')
      }
    },
    [
      api,
      refresh,
      selectedPath,
      selectedDir,
      searchParams,
      setSearchParams,
      state,
      setOpenDirs,
      navigate,
      showToast,
    ],
  )

  const addFolder = useCallback(
    async (rawName: string) => {
      setAddingFolder(null)
      // `a/b` makes both levels at once, like mkdir -p.
      const segments = rawName.split('/').map((s) => s.trim()).filter(Boolean)
      if (segments.length === 0) return
      // Same rule as the server, and it covers `..` too: a dot folder is
      // skipped by the vault scan, so it would never show up here.
      if (segments.some((s) => s.startsWith('.'))) {
        showToast('A folder name can’t start with a dot', 'danger')
        return
      }
      const name = segments.join('/')
      const path = addingFolder ? `${addingFolder}/${name}` : name
      try {
        await api.createFolder(path)
        await refresh()
        if (phone) revealDir(path) // selecting would leave the tree
        else setSelectedDir(path)
        showToast(`Folder “${name}” created`)
      } catch (err) {
        if (!(err instanceof AuthError)) showToast('Could not create folder', 'danger')
      }
    },
    [api, refresh, addingFolder, phone, revealDir, setSelectedDir, showToast],
  )

  const shownEntry = entries.find((e) => e.path === shownPath)
  const subfolderCount =
    folderToDelete === null
      ? 0
      : [...dirSet].filter((d) => d.startsWith(folderToDelete + '/')).length

  return (
    <div className={`ws ws--${shownPane}`} ref={rootRef}>
      <TopBar
        version={version}
        backTo={shownPane === 'folders' ? null : backLabel()}
        onBack={() => navigate(-1)}
        title={shownPane === 'note' ? noteTitle(shownPath) : folderName(selectedDir)}
        onCreate={() => void createNote()}
        activeTags={activeTags}
        onRemoveTag={(t) => setActiveTags(activeTags.filter((x) => x !== t))}
        onOpenPalette={() => setPaletteOpen(true)}
        onToggleTheme={toggleTheme}
        onOpenHelp={() => setHelpOpen(true)}
        connActiveCount={connData?.connectedCount ?? connData?.activeCount ?? 0}
        onOpenConnections={openConnections}
        onOpenAgents={() => setRoomOpen(true)}
        agentsWaiting={(agentsData?.agents ?? []).reduce((n, a) => n + a.waiting.length + a.working.length, 0)}
        starCount={starCount}
        unreadCount={unread}
        onOpenNotifications={openNotifications}
        onOpenActivity={openActivity}
        errorCount={errorCount}
        shareCount={sharing === 'off' ? null : shares.length}
        onOpenShares={() => setSharesOpen(true)}
      />
      <div className="ws-body">
        <TreePanel
          counts={counts}
          matchCounts={matchCounts}
          filtering={activeTags.length > 0}
          childDirs={childDirs}
          openDirs={openDirs}
          onToggleDir={toggleDir}
          revealed={revealed}
          selectedDir={selectedDir}
          onSelectDir={phone ? (dir) => openList(listAddress(dir)) : setSelectedDir}
          addingFolder={addingFolder}
          onStartAddFolder={setAddingFolder}
          onAddFolder={addFolder}
          onCancelAddFolder={() => setAddingFolder(null)}
          refreshing={refreshing}
          onRefresh={doRefresh}
          onDeleteFolder={setFolderToDelete}
          onNewNoteIn={(dir) => void createNote(dir)}
          tags={tags}
          activeTags={activeTags}
          onToggleTag={(t) =>
            phone
              ? openList(listAddress('', t))
              : setActiveTags(
                  activeTags.includes(t) ? activeTags.filter((x) => x !== t) : [...activeTags, t],
                )
          }
          onClearTags={() => setActiveTags([])}
          totalNotes={entries.length}
          dropDir={dropDir}
          dragging={dragPath !== null}
          onDropDir={(dir) => dragPath && moveToDir(dragPath, dir)}
          onDragOverDir={setDropDir}
        />
        <ListPanel
          entries={listEntries}
          selectedDir={selectedDir}
          selectedPath={selectedPath}
          typeFilter={typeFilter}
          statusFilter={statusFilter}
          onTypeFilter={setTypeFilter}
          onStatusFilter={setStatusFilter}
          activeTags={activeTags}
          onRemoveTag={(t) => setActiveTags(activeTags.filter((x) => x !== t))}
          onOpen={openNote}
          onHover={(p) => api.prefetchNote(p)}
          onCreate={() => void createNote()}
          onDragStart={setDragPath}
          onDragEnd={() => {
            setDragPath(null)
            setDropDir(null)
          }}
          sharedPaths={shareByPath}
          claimTtl={claimTtl}
        />
        <EditorPanel
          key={shownPath}
          api={api}
          path={shownPath}
          tags={shownEntry && (shownEntry.tags ?? [])}
          claimTtl={claimTtl}
          allDirs={allDirs}
          phoneMode={phoneStep?.edit ? 'edit' : phoneMode}
          onPhoneMode={setPhoneMode}
          onSaved={refresh}
          onSavingChange={setSaving}
          onMove={moveToDir}
          onRename={renameNote}
          onNameFromTitle={nameFromTitle}
          liveDraft={liveDraft}
          caret={caret}
          focusTitle={selectedPath !== '' && selectedPath === namePath}
          onTitleFocused={clearNamePath}
          onDelete={deleteNote}
          onOpenPalette={() => setPaletteOpen(true)}
          onBack={() =>
            phone ? navigate(listAddress('inbox'), { replace: true, state }) : goto('/')
          }
          showToast={showToast}
          sharing={sharing}
          share={shareByPath.get(shownPath)}
          onShare={shareNote}
          onUnshare={unshareNote}
          onManageShares={() => setSharesOpen(true)}
        />
      </div>
      <footer className="ws-statusbar">
        {selectedPath ? (
          <span className="ws-statusbar__path" title={selectedPath}>
            <span className="ws-statusbar__dir">{noteDir}</span>
            {noteDir && <span className="ws-statusbar__slash">/</span>}
            <span className="ws-statusbar__file">{basename(selectedPath)}</span>
          </span>
        ) : (
          <span className="ws-statusbar__dir" title={selectedDir || undefined}>
            {selectedDir || 'vault'}
          </span>
        )}
        <span className="ws-statusbar__spacer" />
        <span className="ws-statusbar__extra">{entries.length} notes</span>
        <span className="ws-statusbar__extra ws-statusbar__sep">·</span>
        <span className="ws-statusbar__extra">md</span>
        {selectedPath && (
          <>
            <span className="ws-statusbar__extra ws-statusbar__sep">·</span>
            <span className={saving ? 'ws-statusbar__dirty' : 'ws-statusbar__saved'}>
              {saving ? 'Saving…' : 'Saved ✓'}
            </span>
          </>
        )}
      </footer>
      {paletteOpen && (
        <PaletteOverlay
          api={api}
          onClose={() => setPaletteOpen(false)}
          onOpen={(path) => {
            // Also when the note sits in the folder that is already open: a
            // search result says nothing about where the tree stands.
            revealDir(dirname(path))
            openNote(path)
          }}
        />
      )}
      {offline && (
        <div className="ws-overlay-scrim">
          <div className="ws-err ws-err--card">
            <div className="ws-err__code ws-err__code--warn">503</div>
            <div className="ws-err__label ws-err__label--warn">HTTP 503 · Unavailable</div>
            <div className="ws-err__title">Vellum is restarting</div>
            <div className="ws-err__body">
              The server is coming back up after an update. This usually takes a few seconds — the
              page will reconnect on its own.
            </div>
            <div className="ws-err__pill">
              <span className="ws-err__pill-dot" />
              retrying in {retryIn}s…
            </div>
            <div className="ws-err__actions">
              <button className="v-btn v-btn--primary" onClick={() => void probeHealth()}>
                Reconnect now
              </button>
            </div>
          </div>
        </div>
      )}
      {toast && (
        <div className="ws-toast">
          <span
            className="ws-toast__dot"
            style={{ background: toast.tone === 'danger' ? 'var(--danger)' : 'var(--status-done)' }}
          />
          {toast.text}
        </div>
      )}
      {connOpen && (
        <ConnectionsDrawer
          data={connData}
          agents={agentsData?.agents ?? []}
          onClose={() => setConnOpen(false)}
          onRevoke={revokeConn}
          onOpenNote={(path) => {
            setConnOpen(false)
            openNote(path)
          }}
        />
      )}
      {roomOpen && (
        <AgentsRoom
          agents={agentsData?.agents ?? []}
          messages={roomMessages}
          onClose={() => setRoomOpen(false)}
          onOpenNote={(path) => {
            setRoomOpen(false)
            openNote(path)
          }}
        />
      )}
      {sharesOpen && (
        <SharesDrawer
          shares={shares}
          sharing={sharing}
          onClose={() => setSharesOpen(false)}
          onOpenNote={(path) => {
            setSharesOpen(false)
            openNote(path)
          }}
          onRevoke={(token) => {
            void unshareNote(token).then(
              () => showToast('Link revoked'),
              () => showToast('Could not revoke the link', 'danger'),
            )
          }}
          showToast={showToast}
        />
      )}
      {notifOpen && (
        <NotificationsPopover
          items={notifs}
          onClose={() => setNotifOpen(false)}
          onMarkAllRead={markAllRead}
          onDismiss={dismissNotif}
          onViewActivity={openActivity}
        />
      )}
      {activityOpen && (
        <ActivityDrawer
          data={activityData}
          filter={activityFilter}
          totalNotes={entries.length}
          search={activitySearch}
          onSearch={setActivitySearch}
          onFilter={changeActivityFilter}
          onRunCurator={runCurator}
          agents={(agentsData?.agents ?? []).map((a) => a.name).filter((n) => n !== 'owner' && n !== 'curator')}
          fixing={curatorFixing}
          onFix={fixCurator}
          onClose={() => setActivityOpen(false)}
          onOpenNote={(path) => {
            setActivityOpen(false)
            openNote(path)
          }}
          showToast={showToast}
        />
      )}
      {folderToDelete !== null && (
        <div className="ws-overlay ws-overlay--center" onClick={() => setFolderToDelete(null)}>
          <BackCloses onClose={() => setFolderToDelete(null)} />
          <div className="v-modal" style={{ width: 440 }} onClick={(e) => e.stopPropagation()}>
            <div className="v-modal__title">Delete this folder?</div>
            <div className="v-modal__body">
              The folder <span className="v-modal__code">{folderToDelete}</span>
              {subfolderCount > 0 &&
                `, its ${subfolderCount} subfolder${subfolderCount === 1 ? '' : 's'}`}{' '}
              and its{' '}
              <b style={{ color: 'var(--danger)' }}>
                {entries.filter((e) => e.path.startsWith(folderToDelete + '/')).length}
              </b>{' '}
              note(s) will be removed from the vault. This can’t be undone.
            </div>
            <div className="v-modal__actions">
              <button className="v-modal__cancel" onClick={() => setFolderToDelete(null)}>
                Cancel
              </button>
              <button
                className="v-modal__confirm v-modal__confirm--danger"
                onClick={() => deleteFolder(folderToDelete)}
              >
                Delete folder
              </button>
            </div>
          </div>
        </div>
      )}
      {helpOpen && (
        <HelpModal
          endpoint={connData?.endpoint ?? `${window.location.origin}/mcp`}
          onClose={() => setHelpOpen(false)}
          onStartTour={startTour}
          showToast={showToast}
        />
      )}
      {tourStep !== null && (
        <TourOverlay
          steps={tourSteps}
          step={tourStep}
          rootRef={rootRef}
          onPrev={() => setTour({ phone, step: Math.max(0, tourStep - 1) })}
          onNext={() =>
            tourStep >= tourSteps.length - 1 ? endTour() : setTour({ phone, step: tourStep + 1 })
          }
          onSkip={endTour}
        />
      )}
    </div>
  )
}

// ---------------------------------------------------------------- top bar

/** Tags the list is filtered by, each with a × to drop it. */
function ActiveTags({ tags, onRemove }: { tags: string[]; onRemove: (t: string) => void }) {
  return tags.map((t) => (
    <span key={t} className="ws-active-tag">
      #{t}
      <span role="button" aria-label={`Remove the filter #${t}`} onClick={() => onRemove(t)}>
        ×
      </span>
    </span>
  ))
}

function TopBar({
  version,
  backTo,
  onBack,
  title,
  onCreate,
  activeTags,
  onRemoveTag,
  onOpenPalette,
  onToggleTheme,
  onOpenHelp,
  connActiveCount,
  onOpenConnections,
  onOpenAgents,
  agentsWaiting,
  starCount,
  unreadCount,
  onOpenNotifications,
  onOpenActivity,
  errorCount,
  shareCount,
  onOpenShares,
}: {
  version: string
  /** Phone: where the back control leads, null on the top level. */
  backTo: string | null
  onBack: () => void
  /** Phone: the open folder or note. */
  title: string
  onCreate: () => void
  activeTags: string[]
  onRemoveTag: (t: string) => void
  onOpenPalette: () => void
  onToggleTheme: () => void
  onOpenHelp: () => void
  connActiveCount: number
  onOpenConnections: () => void
  onOpenAgents: () => void
  /** Tasks agents hold or have waiting, for the badge. */
  agentsWaiting: number
  starCount: number | null
  unreadCount: number
  onOpenNotifications: () => void
  onOpenActivity: () => void
  errorCount: number
  /** null when the server has sharing off — then the control is absent. */
  shareCount: number | null
  onOpenShares: () => void
}) {
  // On a phone everything right of the search sits in one ⋯ menu.
  const [menuOpen, setMenuOpen] = useState(false)
  const closeMenu = () => setMenuOpen(false)
  return (
    <header className="ws-topbar">
      {backTo !== null && (
        <button
          id="tourBack"
          className="ws-topbar__back"
          onClick={onBack}
          aria-label={`Back to ${backTo}`}
        >
          <Icon name="chevron" size={20} />
          <span>{backTo}</span>
        </button>
      )}
      <span className="ws-topbar__title">{title}</span>
      <div className="ws-topbar__brand">
        <LogoMark size={27} variant="paper" surface="var(--bg)" />
        <span className="ws-topbar__wordmark">vellum</span>
      </div>
      <span className="ws-topbar__divider" />
      <button
        id="tourSearch"
        className="ws-topbar__search"
        onClick={onOpenPalette}
        aria-label="Search notes"
      >
        <Icon name="search" size={15} className="ws-topbar__search-icon" />
        <span className="ws-topbar__search-placeholder">Search notes…</span>
        <span className="ws-topbar__kbd">⌘K</span>
      </button>
      <span className="ws-topbar__tags">
        <ActiveTags tags={activeTags} onRemove={onRemoveTag} />
      </span>
      <span className="ws-topbar__spacer" />
      <button className="ws-icon-btn ws-topbar__new" onClick={onCreate} aria-label="New note">
        <Icon name="plus" size={20} />
      </button>
      <button
        id="tourMore"
        className="ws-icon-btn ws-notif-btn ws-topbar__more"
        onClick={() => setMenuOpen((o) => !o)}
        aria-label={menuOpen ? 'Close' : 'More'}
        aria-expanded={menuOpen}
      >
        <Icon name={menuOpen ? 'x' : 'more'} size={menuOpen ? 18 : 20} />
        {!menuOpen && (unreadCount > 0 || errorCount > 0) && <span className="ws-notif-btn__dot" />}
      </button>
      {menuOpen && (
        <>
          <BackCloses onClose={closeMenu} />
          <div className="ws-popover-scrim" onClick={closeMenu} />
        </>
      )}
      <div
        className={`ws-topbar__menu${menuOpen ? ' ws-topbar__menu--open' : ''}`}
        onClick={closeMenu}
      >
        <button className="ws-conn-pill" onClick={onOpenConnections} title="MCP connections">
          <span className="ws-conn-pill__dot" />
          <span className="ws-topbar__label">Connections</span>
          <span className="ws-conn-pill__count">{connActiveCount}</span>
          <span className="ws-conn-pill__label">connected</span>
        </button>
        <button
          className="ws-icon-btn ws-activity-btn"
          onClick={onOpenAgents}
          title="Agents: who is connected and what they hand to each other"
        >
          <Icon name="chat" size={16} />
          <span className="ws-topbar__label">Agents</span>
          {agentsWaiting > 0 && <span className="ws-agents-btn__badge">{agentsWaiting}</span>}
        </button>
        <a
          id="tourStar"
          className="ws-star"
          href="https://github.com/freema/vellum"
          target="_blank"
          rel="noopener"
          title="Star Vellum on GitHub"
        >
          <GithubMark size={14} />
          <span className="ws-topbar__label">Star on GitHub</span>
          <span className="ws-star__label">Star</span>
          {starCount != null && (
            <span className="ws-star__count">
              <span className="ws-star__glyph">★</span>
              {starCount}
            </span>
          )}
        </a>
        <span className="ws-topbar__version">{version}</span>
        <button className="ws-icon-btn" onClick={onToggleTheme} title="Toggle midnight ink">
          <Icon name="moon" size={16} />
          <span className="ws-topbar__label">Light or dark</span>
        </button>
        <button
          id="notifBtn"
          className="ws-icon-btn ws-notif-btn"
          onClick={onOpenNotifications}
          title="Notifications"
        >
          <Icon name="bell" size={16} />
          <span className="ws-topbar__label">Notifications</span>
          {unreadCount > 0 && <span className="ws-notif-btn__dot" />}
        </button>
        {shareCount !== null && (
          <button
            id="sharesBtn"
            className="ws-icon-btn ws-shares-btn"
            onClick={onOpenShares}
            title="Public links"
          >
            <Icon name="share" size={16} />
            <span className="ws-topbar__label">Public links</span>
            {shareCount > 0 && <span className="ws-shares-btn__badge">{shareCount}</span>}
          </button>
        )}
        <button
          id="activityBtn"
          className="ws-icon-btn ws-activity-btn"
          onClick={onOpenActivity}
          title="Activity, errors & curator log"
        >
          <Icon name="activity" size={16} />
          <span className="ws-topbar__label">Activity</span>
          {errorCount > 0 && <span className="ws-activity-btn__badge">{errorCount}</span>}
        </button>
        <button id="tourHelp" className="ws-icon-btn" onClick={onOpenHelp} title="Help & tour">
          <Icon name="help" size={16} />
          <span className="ws-topbar__label">Help</span>
        </button>
      </div>
    </header>
  )
}

// ---------------------------------------------------------------- tree

// Deeper folders keep the indent of this level: the panel is 220px wide, and
// a few more steps would leave no room for the names.
const MAX_INDENT = 6

function TreePanel({
  counts,
  matchCounts,
  filtering,
  childDirs,
  openDirs,
  onToggleDir,
  revealed,
  selectedDir,
  onSelectDir,
  tags,
  activeTags,
  onToggleTag,
  totalNotes,
  dropDir,
  dragging,
  onDropDir,
  onDragOverDir,
  addingFolder,
  onStartAddFolder,
  onAddFolder,
  onCancelAddFolder,
  refreshing,
  onRefresh,
  onDeleteFolder,
  onNewNoteIn,
  onClearTags,
}: {
  counts: Map<string, number>
  matchCounts: Map<string, number>
  filtering: boolean
  /** Folder → its direct subfolders; '' holds the folders of the vault root. */
  childDirs: Map<string, string[]>
  /** Paths of the expanded folders. */
  openDirs: string[]
  onToggleDir: (dir: string) => void
  /** The folder to bring into view, see revealDir. */
  revealed: { dir: string }
  selectedDir: string
  onSelectDir: (dir: string) => void
  tags: TagCount[]
  activeTags: string[]
  onToggleTag: (t: string) => void
  totalNotes: number
  dropDir: string | null
  dragging: boolean
  onDropDir: (dir: string) => void
  onDragOverDir: (dir: string | null) => void
  /** The folder a new one is being named in, null when none is. */
  addingFolder: string | null
  onStartAddFolder: (dir: string) => void
  onAddFolder: (name: string) => void
  onCancelAddFolder: () => void
  refreshing: boolean
  onRefresh: () => void
  onDeleteFolder: (dir: string) => void
  onNewNoteIn: (dir: string) => void
  onClearTags: () => void
}) {
  // Folder ⋯ menu — deleting is a deliberate two-step action (the old inline ×
  // was too easy to hit by accident).
  const [folderMenu, setFolderMenu] = useState<{
    dir: string
    label: string
    deletable: boolean
    x: number
    y: number
  } | null>(null)
  // A phone has no selected folder for ＋ to work in, so there every folder
  // has the menu and can get a note or a subfolder from it.
  const phone = usePhone()

  // Tag filter state: the query narrows by name; the list caps at TAG_LIMIT
  // until expanded (searching always shows every match). The expansion is a
  // sticky preference; the query is per-visit.
  const [tagQuery, setTagQuery] = useState('')
  const [tagsExpanded, setTagsExpanded] = usePersistedState('vellum_tags_expanded', false)

  // Scroll a revealed folder into view as soon as its row exists, which on a
  // fresh load is only once the folder list is here, and leave one more row
  // visible past it. Moves this panel alone; scrollIntoView would scroll
  // everything around it as well.
  const treeRef = useRef<HTMLElement>(null)
  const scrollTo = useRef('')
  useEffect(() => {
    scrollTo.current = revealed.dir
  }, [revealed])
  useEffect(() => {
    const tree = treeRef.current
    // (On a phone the tree may be out of sight; then it waits.)
    if (!tree || !tree.clientHeight || !scrollTo.current || childDirs.size === 0) return
    const row = tree.querySelector(`[data-dir="${CSS.escape(scrollTo.current)}"]`)
    if (!row) return
    scrollTo.current = ''
    const view = tree.getBoundingClientRect()
    const at = row.getBoundingClientRect()
    if (at.top < view.top) tree.scrollTop -= view.top - at.top + at.height
    else if (at.bottom > view.bottom) tree.scrollTop += at.bottom - view.bottom + at.height
  })

  const dropProps = (dir: string) => ({
    onDragOver: (e: React.DragEvent) => {
      if (!dragging) return
      e.preventDefault()
      if (dropDir !== dir) onDragOverDir(dir)
    },
    onDragLeave: () => {
      if (dropDir === dir) onDragOverDir(null)
    },
    onDrop: (e: React.DragEvent) => {
      e.preventDefault()
      onDropDir(dir)
    },
  })

  // While a tag filter is active, every folder shows "matching / total"
  // (e.g. 1/6) with the matching part highlighted; otherwise the plain total.
  const renderCount = (dir: string, asBadge: boolean) => {
    const total = counts.get(dir) ?? 0
    if (filtering) {
      const m = matchCounts.get(dir) ?? 0
      return (
        <span className={`ws-tree__frac${m > 0 ? ' ws-tree__frac--hit' : ''}`}>
          <b>{m}</b>/{total}
        </span>
      )
    }
    if (asBadge && total > 0) return <span className="ws-tree__badge">{total}</span>
    return <span className="ws-tree__count">{total}</span>
  }

  const kebab = (dir: string, label: string, deletable: boolean) => (
    <span
      className={`ws-tree__kebab${folderMenu?.dir === dir ? ' ws-tree__kebab--open' : ''}`}
      title="Folder actions"
      role="button"
      aria-label={`Actions for ${label}`}
      onClick={(e) => {
        e.stopPropagation()
        const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
        setFolderMenu(
          folderMenu?.dir === dir ? null : { dir, label, deletable, x: r.right, y: r.bottom },
        )
      }}
    >
      ⋯
    </span>
  )

  // One folder and, when it is expanded, everything below it. The folders of
  // the vault root have the wider row; from there on every level is a child
  // row, one indent step further in.
  const folderRows = (
    dir: string,
    depth: number,
    label: string,
    icon: IconName,
    opts: { badge?: boolean; deletable?: boolean } = {},
  ): React.ReactNode => {
    const children = childDirs.get(dir) ?? []
    const open = children.length > 0 && openDirs.includes(dir)
    const selected = selectedDir === dir
    const selectedClass = depth === 0 ? ' ws-tree__row--selected' : ' ws-tree__child--active'
    const caret = children.length > 0 && (
      <button
        className="ws-tree__toggle"
        aria-expanded={open}
        aria-label={`${open ? 'Collapse' : 'Expand'} ${label}`}
        onClick={(e) => {
          e.stopPropagation()
          onToggleDir(dir)
        }}
      >
        {open ? '▾' : '▸'}
      </button>
    )
    return (
      <Fragment key={dir}>
        <div
          className={`ws-tree__row${depth > 0 ? ' ws-tree__child' : ''}${selected ? selectedClass : ''}${dropDir === dir ? ' ws-tree__row--drop' : ''}`}
          title={dir}
          data-dir={dir}
          onClick={() => onSelectDir(selected ? dirname(dir) : dir)}
          {...dropProps(dir)}
        >
          {depth === 0 ? (
            <span className="ws-tree__caret">{caret}</span>
          ) : (
            <span
              className="ws-tree__rail"
              style={{ '--level': Math.min(depth, MAX_INDENT) } as React.CSSProperties}
            >
              {caret}
            </span>
          )}
          <span className="ws-tree__glyph">
            <Icon name={icon} size={depth === 0 ? 14 : 13} />
          </span>
          <span className="ws-tree__name">{label}</span>
          {(opts.deletable || phone) && kebab(dir, label, !!opts.deletable)}
          {renderCount(dir, !!opts.badge)}
        </div>
        {open &&
          children.map((d) => folderRows(d, depth + 1, basename(d), 'folder', { deletable: true }))}
      </Fragment>
    )
  }
  const otherTopDirs = (childDirs.get('') ?? []).filter(
    (d) => d !== 'inbox' && d !== 'projects' && d !== 'archive',
  )

  return (
    <aside id="tourTree" className="ws-tree vscroll" ref={treeRef}>
      <div className="ws-tree__head">
        <span className="ws-tree__label">Vault</span>
        <span className="ws-tree__head-right">
          <span className="ws-tree__total">{totalNotes} notes</span>
          <button
            className="ws-tree__add"
            onClick={onRefresh}
            title="Re-scan the vault (pick up changes made via MCP)"
            disabled={refreshing}
          >
            <Icon name="refresh" size={13} className={refreshing ? 'ws-spin' : undefined} />
          </button>
          <button
            id="tourNewFolder"
            className="ws-tree__add"
            onClick={() => onStartAddFolder(selectedDir)}
            title="New folder"
          >
            <Icon name="plus" size={14} />
          </button>
        </span>
      </div>
      {addingFolder !== null && (
        <div className="ws-tree__newfolder">
          <span className="ws-tree__newfolder-glyph">
            <Icon name="folder" size={13} />
          </span>
          <input
            className="ws-tree__newfolder-input"
            autoFocus
            placeholder={`New folder in ${dirLabel(addingFolder)}`}
            title={`New folder in ${addingFolder || 'the vault'}`}
            onKeyDown={(e) => {
              if (e.key === 'Enter') onAddFolder((e.target as HTMLInputElement).value)
              else if (e.key === 'Escape') {
                e.stopPropagation()
                onCancelAddFolder()
              }
            }}
            onBlur={(e) => onAddFolder(e.target.value)}
          />
        </div>
      )}
      <div className="ws-tree__row ws-tree__all" onClick={() => onSelectDir('')}>
        <span className="ws-tree__caret" />
        <span className="ws-tree__glyph">
          <Icon name="list" size={14} />
        </span>
        <span className="ws-tree__name">{folderName('')}</span>
        <span className="ws-tree__count">{totalNotes}</span>
      </div>
      {folderRows('inbox', 0, 'Inbox', 'inbox', { badge: true })}
      {folderRows('projects', 0, 'Projects', 'folder')}
      {otherTopDirs.map((dir) => folderRows(dir, 0, dir, 'folder', { deletable: true }))}
      {folderRows('archive', 0, 'Archive', 'archive')}
      <div className="ws-tree__divider" />
      {(() => {
        const TAG_LIMIT = 12
        const tq = tagQuery.trim().toLowerCase()
        const sorted = [...tags].sort((a, b) => b.count - a.count || a.tag.localeCompare(b.tag))
        let matched = tq ? sorted.filter((t) => t.tag.toLowerCase().includes(tq)) : sorted
        if (activeTags.length) {
          // pinned first, so an active tag never hides below the cap
          const act = matched.filter((t) => activeTags.includes(t.tag))
          if (act.length) matched = [...act, ...matched.filter((t) => !activeTags.includes(t.tag))]
        }
        const searching = tq !== ''
        const showAll = searching || tagsExpanded
        const shown = showAll ? matched : matched.slice(0, TAG_LIMIT)
        return (
          <>
            <div className="ws-tags__head">
              <span className="ws-tree__label">Tags</span>
              <span className="ws-tags__total">{tags.length}</span>
              <span style={{ flex: 1 }} />
              {activeTags.length > 0 && (
                <span className="ws-tags__clear" onClick={onClearTags}>
                  clear
                </span>
              )}
            </div>
            <div className="ws-tags__search">
              <span className="ws-tags__search-icon">⌕</span>
              <input
                value={tagQuery}
                onChange={(e) => {
                  setTagQuery(e.target.value)
                  setTagsExpanded(false)
                }}
                placeholder="Filter tags…"
              />
              {tagQuery !== '' && (
                <span className="ws-tags__search-clear" title="Clear" onClick={() => setTagQuery('')}>
                  ×
                </span>
              )}
            </div>
            <div className={`ws-tree__cloud${showAll ? ' ws-tree__cloud--all' : ''}`}>
              {shown.map((t) => (
                <button
                  key={t.tag}
                  className={`ws-tag-pill${activeTags.includes(t.tag) ? ' ws-tag-pill--active' : ''}`}
                  onClick={() => onToggleTag(t.tag)}
                >
                  #{t.tag}
                  <span className="ws-tag-pill__count">{t.count}</span>
                </button>
              ))}
              {searching && matched.length === 0 && (
                <span className="ws-tags__empty">No tags match “{tagQuery.trim()}”.</span>
              )}
            </div>
            {matched.length > TAG_LIMIT && !searching && (
              <div className="ws-tags__more" onClick={() => setTagsExpanded((e) => !e)}>
                {tagsExpanded ? '▴ Show less' : `▾ Show all ${matched.length}`}
              </div>
            )}
          </>
        )
      })()}
      {folderMenu && (
        <div className="ws-folder-menu-backdrop" onClick={() => setFolderMenu(null)}>
          <BackCloses onClose={() => setFolderMenu(null)} />
          <div
            className="ws-folder-menu"
            style={phone ? {} : { top: folderMenu.y + 4, left: Math.max(8, folderMenu.x - 186) }}
            onClick={(e) => e.stopPropagation()}
          >
            <div className="ws-sheet-head">
              <div className="ws-folder-menu__label">{folderMenu.label}</div>
              <SheetClose onClose={() => setFolderMenu(null)} />
            </div>
            <div
              className="ws-folder-menu__item"
              onClick={() => {
                const d = folderMenu.dir
                setFolderMenu(null)
                onNewNoteIn(d)
              }}
            >
              <span className="ws-folder-menu__glyph">＋</span>
              New note here
            </div>
            {phone && (
              <div
                className="ws-folder-menu__item"
                onClick={() => {
                  const d = folderMenu.dir
                  setFolderMenu(null)
                  onStartAddFolder(d)
                }}
              >
                <Icon name="folder" size={13} />
                New folder here
              </div>
            )}
            {folderMenu.deletable && (
              <div
                className="ws-folder-menu__item ws-folder-menu__item--danger"
                onClick={() => {
                  const d = folderMenu.dir
                  setFolderMenu(null)
                  onDeleteFolder(d)
                }}
              >
                <Icon name="trash" size={13} />
                Delete folder…
              </div>
            )}
          </div>
        </div>
      )}
    </aside>
  )
}

// ---------------------------------------------------------------- list

function ListPanel({
  entries,
  selectedDir,
  selectedPath,
  typeFilter,
  statusFilter,
  onTypeFilter,
  onStatusFilter,
  activeTags,
  onRemoveTag,
  onOpen,
  onHover,
  onCreate,
  onDragStart,
  onDragEnd,
  sharedPaths,
  claimTtl,
}: {
  entries: NoteEntry[]
  selectedDir: string
  selectedPath: string
  typeFilter: TypeFilter
  statusFilter: string
  onTypeFilter: (t: TypeFilter) => void
  onStatusFilter: (s: string) => void
  activeTags: string[]
  onRemoveTag: (t: string) => void
  onOpen: (path: string) => void
  onHover: (path: string) => void
  onCreate: () => void
  onDragStart: (path: string) => void
  onDragEnd: () => void
  /** Notes that currently have a public link, keyed by path. */
  sharedPaths: Map<string, ShareLink>
  /** Seconds a task claim holds without being renewed. */
  claimTtl: number
}) {
  const phone = usePhone()
  // Coming back from a note keeps the place in the list, another folder or tag
  // starts at the top.
  const bodyRef = useRef<HTMLDivElement>(null)
  const listed = `${selectedDir}#${activeTags.join()}`
  useEffect(() => {
    if (phone && bodyRef.current) bodyRef.current.scrollTop = 0
  }, [phone, listed])
  const crumb = selectedDir === '' ? 'vault' : selectedDir.split('/').join(' / ')
  return (
    <section id="tourList" className="ws-list">
      <div className="ws-list__header">
        <div
          className={`ws-list__crumb-row${selectedDir.includes('/') ? '' : ' ws-list__crumb-row--top'}`}
        >
          <span className="ws-list__crumb" title={selectedDir || undefined}>
            {crumb}
          </span>
          <button className="ws-list__add" onClick={onCreate} title="New note">
            <Icon name="plus" size={16} />
          </button>
        </div>
        <div className="ws-type-toggle">
          {(
            [
              ['all', 'All', null],
              ['task', 'Tasks', <span key="d" className="ws-type-toggle__dot" />],
              ['knowledge', 'Knowledge', <span key="s" className="ws-type-toggle__square" />],
            ] as const
          ).map(([key, label, marker]) => (
            <button
              key={key}
              className={`ws-type-toggle__item${typeFilter === key ? ' ws-type-toggle__item--active' : ''}`}
              onClick={() => {
                if (key === 'knowledge') onStatusFilter('')
                onTypeFilter(key)
              }}
            >
              {marker}
              {label}
            </button>
          ))}
        </div>
        {typeFilter !== 'knowledge' && (
          <div className="ws-segmented">
            {(
              [
                ['', 'All'],
                ['backlog', 'Backlog'],
                ['in-progress', 'Doing'],
                ['done', 'Done'],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                className={`ws-segmented__item${statusFilter === key ? ' ws-segmented__item--active' : ''}`}
                onClick={() => onStatusFilter(key)}
              >
                {label}
              </button>
            ))}
          </div>
        )}
        {activeTags.length > 0 && (
          <div className="ws-list__tags">
            <ActiveTags tags={activeTags} onRemove={onRemoveTag} />
          </div>
        )}
      </div>
      <div className="ws-list__body vscroll" ref={bodyRef}>
        {entries.map((e) => (
          <div
            key={e.path}
            className={`ws-note-row${e.path === selectedPath ? ' ws-note-row--active' : ''}`}
            onClick={() => onOpen(e.path)}
            onMouseEnter={() => onHover(e.path)}
            draggable={!phone}
            onDragStart={(ev) => {
              ev.dataTransfer.effectAllowed = 'move'
              onDragStart(e.path)
            }}
            onDragEnd={onDragEnd}
          >
            <div className="ws-note-row__title-line">
              {noteType(e) === 'task' ? (
                <span
                  className="ws-note-row__dot"
                  style={{ background: STATUS[e.status ?? 'backlog']?.dot ?? 'var(--status-backlog)' }}
                />
              ) : (
                <span className="ws-note-row__square" />
              )}
              <span className="ws-note-row__title">{e.title}</span>
              {sharedPaths.has(e.path) && (
                <Icon
                  name="share"
                  size={12}
                  className="ws-note-row__shared"
                  aria-label="Has a public link"
                />
              )}
            </div>
            {e.excerpt && <div className="ws-note-row__snippet">{e.excerpt}</div>}
            <div className="ws-note-row__meta">
              {(e.tags ?? []).slice(0, 3).map((t) => (
                <span key={t} className="ws-note-row__tag">
                  #{t}
                </span>
              ))}
              {noteType(e) === 'task' && <TaskWho who={taskWho(e, claimTtl)} small />}
              <span style={{ flex: 1 }} />
              <span className="ws-note-row__age">{relativeAge(e.modTime)}</span>
            </div>
          </div>
        ))}
        {entries.length === 0 && (
          <div className="ws-list__empty">
            <div className="ws-list__empty-glyph">∅</div>
            <div className="ws-list__empty-title">Nothing here</div>
            <div className="ws-list__empty-body">No notes match this filter.</div>
          </div>
        )}
      </div>
    </section>
  )
}

// ---------------------------------------------------------------- editor

const TOOLBAR: { icon?: IconName; label?: string; title: string; kind: FormatKind }[] = [
  { label: 'B', title: 'Bold  ⌘B', kind: 'bold' },
  { label: 'I', title: 'Italic  ⌘I', kind: 'italic' },
  { label: 'H1', title: 'Heading 1', kind: 'h1' },
  { label: 'H2', title: 'Heading 2', kind: 'h2' },
  { icon: 'list', title: 'Bullet list', kind: 'list' },
  { icon: 'checkSquare', title: 'Checkbox', kind: 'check' },
  { icon: 'quote', title: 'Quote', kind: 'quote' },
  { icon: 'code', title: 'Inline code', kind: 'code' },
  { icon: 'link', title: 'Link a note', kind: 'wiki' },
]

const MODES: ViewMode[] = ['edit', 'split', 'preview']
const PHONE_MODES: ViewMode[] = ['edit', 'preview']

/** Editor-pane error states per design/Vellum-Error-Pages.dc.html: a missing
 * deep link (404), a note deleted while open (410) and a failed read (500). */
function NoteErrorState({
  kind,
  path,
  onOpenPalette,
  onBack,
  onRetry,
}: {
  kind: 'notfound' | 'gone' | 'error'
  path: string
  onOpenPalette: () => void
  onBack: () => void
  onRetry: () => void
}) {
  const dir = path.includes('/') ? path.slice(0, path.lastIndexOf('/') + 1) : ''
  const searchBtn = (
    <button className="v-btn v-btn--secondary" onClick={onOpenPalette}>
      Search the vault <span className="ws-key">⌘K</span>
    </button>
  )
  const backBtn = (primary: boolean) => (
    <button className={`v-btn ${primary ? 'v-btn--primary' : 'v-btn--secondary'}`} onClick={onBack}>
      Back to inbox
    </button>
  )

  if (kind === 'gone') {
    return (
      <div className="ws-err">
        <div className="ws-err__glyph">⌫</div>
        <div className="ws-err__label ws-err__label--danger">HTTP 410 · Gone</div>
        <div className="ws-err__title">This note was deleted</div>
        <div className="ws-err__body">
          It was removed from the vault — by an agent or another editor — and is no longer
          available.
        </div>
        <div className="ws-err__detail">
          <s>{path}</s>
        </div>
        <div className="ws-err__actions">
          {backBtn(true)}
          {searchBtn}
        </div>
      </div>
    )
  }

  if (kind === 'error') {
    return (
      <div className="ws-err">
        <div className="ws-err__code ws-err__code--danger">500</div>
        <div className="ws-err__label ws-err__label--danger">HTTP 500 · Server error</div>
        <div className="ws-err__title">The vault couldn&apos;t be read</div>
        <div className="ws-err__body">
          Something broke while reading the note. Your files are safe — this is on the server. Try
          again in a moment.
        </div>
        <div className="ws-err__actions">
          <button className="v-btn v-btn--primary" onClick={onRetry}>
            Retry
          </button>
          {backBtn(false)}
        </div>
      </div>
    )
  }

  return (
    <div className="ws-err">
      <div className="ws-err__code">404</div>
      <div className="ws-err__label">HTTP 404 · Not found</div>
      <div className="ws-err__title">No note lives here</div>
      <div className="ws-err__body">
        The path didn&apos;t resolve to anything in the vault. It may have been renamed or moved to
        another folder.
      </div>
      <div className="ws-err__detail">
        {dir}
        <b>{basename(path)}</b>
      </div>
      <div className="ws-err__actions">
        <button className="v-btn v-btn--primary" onClick={onOpenPalette}>
          Search the vault <span className="ws-key">⌘K</span>
        </button>
        {backBtn(false)}
      </div>
    </div>
  )
}

function EditorPanel({
  api,
  path,
  tags,
  claimTtl,
  allDirs,
  phoneMode,
  onPhoneMode,
  onSaved,
  onSavingChange,
  onMove,
  onRename,
  onNameFromTitle,
  liveDraft,
  caret,
  focusTitle,
  onTitleFocused,
  onDelete,
  onOpenPalette,
  onBack,
  showToast,
  sharing,
  share,
  onShare,
  onUnshare,
  onManageShares,
}: {
  api: ApiClient
  path: string
  /** The note's tags as last listed: unlike note.tags they follow a save. */
  tags?: string[]
  /** Seconds a task claim holds without being renewed. */
  claimTtl: number
  allDirs: string[]
  phoneMode: 'edit' | 'preview'
  onPhoneMode: (mode: 'edit' | 'preview') => void
  onSaved: () => void
  onSavingChange: (saving: boolean) => void
  onMove: (from: string, dir: string) => void
  onRename: (from: string, name: string) => void
  onNameFromTitle: (from: string, title: string) => void
  liveDraft: React.RefObject<LiveDraft>
  /** Where the caret stood when the note's path changed under it. */
  caret: React.RefObject<[number, number] | null>
  focusTitle: boolean
  onTitleFocused: () => void
  onDelete: (path: string) => void
  onOpenPalette: () => void
  onBack: () => void
  showToast: (text: string, tone?: 'ok' | 'danger') => void
  sharing: SharingMode
  /** The note's live public link, if it has one. */
  share?: ShareLink
  onShare: (path: string, expiresIn: number) => Promise<ShareLink>
  onUnshare: (token: string) => Promise<void>
  onManageShares: () => void
}) {
  const navigate = useNavigate()
  const { pathname, search } = useLocation()
  const phone = usePhone()
  const [note, setNote] = useState<Note | null>(null)
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState<'notfound' | 'gone' | 'error' | null>(null)
  const [retryTick, setRetryTick] = useState(0)
  const [draft, setDraft] = useState('')
  const [titleDraft, setTitleDraft] = useState('')
  const [etag, setEtag] = useState('')
  // The view mode is a sticky global preference: the panel remounts per note
  // (key={path}), so plain state would snap back to split on every switch.
  const [rawMode, setMode] = usePersistedState<ViewMode>('vellum_editor_mode', 'split')
  const wideMode: ViewMode = rawMode === 'edit' || rawMode === 'preview' ? rawMode : 'split'
  const mode = phone ? phoneMode : wideMode
  const [conflict, setConflict] = useState<{ content: string; etag: string } | null>(null)
  const [statusMenu, setStatusMenu] = useState(false)
  const [moveMenu, setMoveMenu] = useState(false)
  const [shareMenu, setShareMenu] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [copied, setCopied] = useState(false)
  const copiedTimer = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(copiedTimer.current), [])
  const saveTimer = useRef<number | undefined>(undefined)
  const rawRef = useRef<HTMLTextAreaElement>(null)
  const titleRef = useRef<HTMLInputElement | HTMLTextAreaElement>(null)
  // Hash and content of the last version known to be on disk, plus the queue
  // that keeps saves from overlapping. Refs, not state: a save that starts
  // before React has re-rendered still has to see the newest hash.
  const etagRef = useRef('')
  const savedRef = useRef('')
  const saveChain = useRef<Promise<void>>(Promise.resolve())
  // Latest note/draft/etag for the revalidation poll — reading state through a
  // ref keeps the poll callback stable and out of the effect deps.
  const liveRef = useRef({ note, draft, etag })
  useEffect(() => {
    liveRef.current = { note, draft, etag }
    // Published to the workspace so a move can carry unsaved keystrokes to
    // the new path instead of stranding them on the old one. The hash comes
    // from the ref so the carry writes against the version actually on disk.
    liveDraft.current = note
      ? { path, content: draft, saved: savedRef.current, etag: etagRef.current }
      : null
  })
  useEffect(() => {
    const ref = liveDraft
    return () => {
      if (ref.current?.path === path) ref.current = null
    }
  }, [liveDraft, path])

  useEffect(() => {
    if (!path) return
    let cancelled = false
    setLoading(true)
    setLoadError(null)
    void api
      .getNote(path)
      .then((n) => {
        if (cancelled) return
        setNote(n)
        setDraft(n.content)
        setTitleDraft(n.title)
        setEtag(n.hash)
        etagRef.current = n.hash
        savedRef.current = n.content
        onSavingChange(false)
      })
      .catch((err) => {
        if (cancelled || err instanceof AuthError) return
        setLoadError(err instanceof NotFoundError ? 'notfound' : 'error')
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [api, path, onSavingChange, retryTick])

  // A freshly created note opens with its placeholder title selected — typing
  // over it names both the note and the file.
  useEffect(() => {
    if (!focusTitle || !note) return
    onTitleFocused()
    titleRef.current?.focus()
    titleRef.current?.select()
  }, [focusTitle, note, onTitleFocused])

  useEffect(() => {
    if (!note || !caret.current) return
    rawRef.current?.focus()
    rawRef.current?.setSelectionRange(...caret.current)
    caret.current = null
  }, [note, caret])

  // Keep the open note in sync with the vault: an MCP write shows up without a
  // reload, an external delete switches to the "deleted" state. Local edits are
  // never touched — a remote change only lands when the draft is clean (a dirty
  // draft keeps the existing If-Match → conflict flow).
  useEffect(() => {
    if (!path) return
    let alive = true
    const revalidate = async () => {
      const { note: cur } = liveRef.current
      if (!cur || document.hidden) return
      try {
        const n = await api.getNote(path) // cached + If-None-Match → cheap 304
        if (!alive) return
        setLoadError((e) => (e === 'gone' ? null : e)) // recreated meanwhile
        const { note: still, draft: d } = liveRef.current
        if (!still || n.hash === still.hash || d !== still.content) return
        setNote(n)
        setDraft(n.content)
        setTitleDraft(n.title)
        setEtag(n.hash)
        etagRef.current = n.hash
        savedRef.current = n.content
      } catch (err) {
        if (alive && err instanceof NotFoundError) setLoadError('gone')
      }
    }
    const id = window.setInterval(() => void revalidate(), 20000)
    const onFocus = () => void revalidate()
    window.addEventListener('focus', onFocus)
    return () => {
      alive = false
      window.clearInterval(id)
      window.removeEventListener('focus', onFocus)
    }
  }, [api, path])

  // The autosave debounce (1 s) leaves a window where a refresh or tab close
  // eats the last keystrokes. When the page hides, flush the dirty draft with
  // a keepalive request that outlives the page. flushedRef dedupes the two
  // events (visibilitychange + pagehide) firing for the same content — a
  // second PUT would carry a stale etag and manufacture a conflict.
  const flushedRef = useRef<string | null>(null)
  useEffect(() => {
    if (!path) return
    const flush = () => {
      const { note: cur, draft: d } = liveRef.current
      if (!cur || d === cur.content || flushedRef.current === d) return
      flushedRef.current = d
      window.clearTimeout(saveTimer.current)
      api
        .putNote(path, d, etagRef.current, { keepalive: true })
        .then((newTag) => {
          etagRef.current = newTag
          savedRef.current = d
          setEtag(newTag)
          setNote((c) => (c ? { ...c, content: d, hash: newTag } : c))
          onSavingChange(false)
        })
        .catch(() => {
          // Conflict or network loss — if the page survives, the regular
          // save/revalidation flow picks the draft up again.
          flushedRef.current = null
        })
    }
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') flush()
    }
    window.addEventListener('pagehide', flush)
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      window.removeEventListener('pagehide', flush)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [api, path, onSavingChange])

  // Leaving the note — switching in the list, or the panel remounting on the
  // new path after a move — must not strand the keystrokes still sitting in
  // the debounce window. Queued behind any in-flight save so the write goes
  // out with the current hash.
  useEffect(() => {
    return () => {
      window.clearTimeout(saveTimer.current)
      const { note: cur, draft: d } = liveRef.current
      if (!cur || d === savedRef.current) return
      void saveChain.current.then(() =>
        d === savedRef.current
          ? undefined
          : api.putNote(path, d, etagRef.current).then(onSaved, (err) => {
              if (err instanceof ConflictError) {
                showToast('The note changed elsewhere — the last edits were not applied', 'danger')
              }
            }),
      )
    }
  }, [api, path, onSaved, showToast])

  // Reports whether the content reached the vault — callers that follow a save
  // with another write (the title rename) must not act on a failed one.
  //
  // Saves are serialized and read the hash from a ref rather than state: a
  // second PUT started while one is in flight (blur landing on the heels of
  // the debounce, ⌘S over an autosave) would carry the pre-flight hash and
  // 409 against our own write, popping a conflict dialog over nothing.
  const save = useCallback(
    (content: string, ifMatch?: string): Promise<boolean> => {
      const run = saveChain.current.then(async (): Promise<boolean> => {
        if (ifMatch === undefined && savedRef.current === content) {
          onSavingChange(false) // the queued write already landed
          return true
        }
        try {
          const newTag = await api.putNote(path, content, ifMatch ?? etagRef.current)
          etagRef.current = newTag
          savedRef.current = content
          setEtag(newTag)
          // Mirror the saved state into the note object — the revalidation poll
          // compares against it to tell "clean draft" from "unsaved edits".
          setNote((cur) => (cur ? { ...cur, content, hash: newTag } : cur))
          onSavingChange(false)
          onSaved()
          return true
        } catch (err) {
          if (err instanceof ConflictError) {
            setConflict({ content: err.content, etag: err.etag })
          } else if (!(err instanceof AuthError)) {
            console.error(err)
            onSavingChange(false)
          }
          return false
        }
      })
      saveChain.current = run.then(
        () => undefined,
        () => undefined,
      )
      return run
    },
    [api, path, onSaved, onSavingChange],
  )

  const queueSave = useCallback(
    (content: string) => {
      onSavingChange(true)
      window.clearTimeout(saveTimer.current)
      saveTimer.current = window.setTimeout(() => void save(content), 1000)
    },
    [save, onSavingChange],
  )

  const onEdit = (value: string) => {
    setDraft(value)
    queueSave(value)
  }

  // apply immediately (checkbox toggle, title, status) without debounce
  const commit = useCallback(
    (content: string): Promise<boolean> => {
      setDraft(content)
      onSavingChange(true)
      window.clearTimeout(saveTimer.current)
      return save(content)
    },
    [save, onSavingChange],
  )

  // The field the caret was last put in. Until then it stands at 0, in front of
  // the frontmatter, where a toolbar button would break it.
  const placed = useRef<HTMLTextAreaElement | null>(null)
  const applyFormat = (kind: FormatKind) => {
    const el = rawRef.current
    if (!el) return
    if (placed.current !== el) el.setSelectionRange(el.value.length, el.value.length)
    const next = formatSelection(el, kind)
    if (next) {
      setDraft(next.value)
      queueSave(next.value)
      requestAnimationFrame(() => {
        el.focus()
        try {
          el.setSelectionRange(next.start, next.end)
        } catch {
          /* ignore */
        }
      })
    }
  }

  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      const inRaw = document.activeElement === rawRef.current
      if ((e.metaKey || e.ctrlKey) && (e.key === 's' || e.key === 'S')) {
        e.preventDefault()
        window.clearTimeout(saveTimer.current)
        void save(draft)
      }
      if (inRaw && (e.metaKey || e.ctrlKey) && (e.key === 'b' || e.key === 'B')) {
        e.preventDefault()
        applyFormat('bold')
      }
      if (inRaw && (e.metaKey || e.ctrlKey) && (e.key === 'i' || e.key === 'I')) {
        e.preventDefault()
        applyFormat('italic')
      }
    }
    window.addEventListener('keydown', handler)
    return () => window.removeEventListener('keydown', handler)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [draft, save])

  if (path && loadError) {
    return (
      <main className="ws-editor">
        <NoteErrorState
          kind={loadError}
          path={path}
          onOpenPalette={onOpenPalette}
          onBack={onBack}
          onRetry={() => setRetryTick((t) => t + 1)}
        />
      </main>
    )
  }

  if (!path || !note) {
    return (
      <main className="ws-editor">
        <div className="ws-editor__empty">
          {path && loading ? (
            <div className="ws-loading">
              <span className="ws-spinner ws-spinner--lg" />
              <div className="ws-loading__text">Opening note…</div>
            </div>
          ) : (
            <div className="v-empty" style={{ border: 'none', background: 'transparent' }}>
              <div className="v-empty__glyph">∅</div>
              <div className="v-empty__title">No note open</div>
              <div className="v-empty__body">Pick a note from the list or press ⌘K.</div>
            </div>
          )}
        </div>
      </main>
    )
  }

  // Derive type/status from the live draft so the header updates immediately
  // after a status change or an inline frontmatter edit (the loaded note object
  // is only re-fetched when the path changes).
  const type = frontmatterValue(draft, 'type') === 'task' ? 'task' : 'knowledge'
  const status = frontmatterValue(draft, 'status')
  const st = STATUS[status] ?? STATUS.backlog
  const draftBody = stripFrontmatter(draft)
  const wordCount = draftBody.trim() ? draftBody.trim().split(/\s+/).length : 0
  const showRaw = mode !== 'preview'
  const showPreview = mode !== 'edit'

  const commitTitle = () => {
    const t = titleDraft.trim() || 'Untitled'
    // Compare against the title the draft itself carries, not note.title: the
    // loaded note keeps the title it had when it was opened, so renaming A → B
    // and back to A would look like a no-op and never reach the file. A note
    // with no title of its own falls back to note.title (the filename stem),
    // so merely focusing and leaving the input writes no heading.
    if (t === (draftTitle(draft) ?? note.title)) return
    const titled = setTitle(draft, t)
    void commit(titled).then((saved) => {
      // A note that never got a name of its own follows its title into the
      // matching filename. Wait for the title to be on disk with nothing newer
      // in flight: moving the file out from under a pending autosave would
      // flush those keystrokes back to the old path.
      if (saved && isUnnamed(path) && liveRef.current.draft === titled) onNameFromTitle(path, t)
    })
  }

  // One line that scrolls, or on a phone a textarea, so that a long title wraps.
  const titleProps = {
    className: 'ws-editor__title-input',
    'aria-label': 'Note title',
    value: titleDraft,
    onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) =>
      setTitleDraft(e.target.value.replace(/\s*\n\s*/g, ' ')),
    onBlur: commitTitle,
    onKeyDown: (e: React.KeyboardEvent<HTMLElement>) => {
      if (e.key === 'Enter') {
        e.preventDefault()
        e.currentTarget.blur()
      }
    },
    spellCheck: false,
  }

  // Typing `# Heading` straight into the body is as common as using the title
  // field, and it must name the file just the same — on leaving the pane, so a
  // half-typed heading never becomes the filename.
  const nameFromBody = () => {
    if (!isUnnamed(path)) return
    const t = draftTitle(draft)
    if (!t || t === 'Untitled') return
    if (draft === note.content) {
      onNameFromTitle(path, t)
      return
    }
    window.clearTimeout(saveTimer.current)
    void save(draft).then((saved) => {
      if (saved && liveRef.current.draft === draft) onNameFromTitle(path, t)
    })
  }
  const setStatus = (next: string) => {
    setStatusMenu(false)
    if (next === status) return
    void commit(setFrontmatterStatus(draft, next))
    showToast(`Marked ${STATUS[next].label.toLowerCase()}`)
  }
  const toggleCheckbox = (index: number) => {
    const next = toggleTaskLine(draft, index)
    if (next !== draft) void commit(next)
  }
  // The whole note as it stands in the editor — frontmatter included, unsaved
  // keystrokes too — so a paste elsewhere is the file, not a rendering of it.
  const copyNote = () => {
    const failed = () => showToast('Copy failed', 'danger')
    // No clipboard API outside a secure context (plain http on a LAN).
    const written = navigator.clipboard?.writeText(draft)
    if (!written) return failed()
    void written.then(() => {
      setCopied(true)
      window.clearTimeout(copiedTimer.current)
      copiedTimer.current = window.setTimeout(() => setCopied(false), 1600)
      showToast('Note copied')
    }, failed)
  }

  return (
    <main className="ws-editor">
      {loading && <div className="ws-editor__loadbar" />}
      <div className="ws-editor__header">
        <div className="ws-editor__title-row">
          {phone ? (
            <textarea
              ref={(el) => {
                titleRef.current = el
              }}
              rows={1}
              enterKeyHint="done"
              {...titleProps}
            />
          ) : (
            <input
              ref={(el) => {
                titleRef.current = el
              }}
              {...titleProps}
            />
          )}
          <div className="ws-editor__actions">
            <div id="tourModes" className="ws-segmented ws-editor__modes">
              {(phone ? PHONE_MODES : MODES).map((m) => (
                <button
                  key={m}
                  className={`ws-segmented__item${mode === m ? ' ws-segmented__item--active' : ''}`}
                  onClick={() => (phone && m !== 'split' ? onPhoneMode(m) : setMode(m))}
                >
                  {m[0].toUpperCase() + m.slice(1)}
                </button>
              ))}
            </div>
            <button
              className="ws-icon-btn"
              title="Copy note as Markdown"
              aria-label="Copy note as Markdown"
              onClick={copyNote}
            >
              <Icon name={copied ? 'check' : 'copy'} size={15} />
            </button>
            {sharing !== 'off' && (
              <span className="ws-share-wrap">
                <button
                  className={`ws-icon-btn${share ? ' ws-icon-btn--live' : ''}`}
                  title={share ? 'Shared — public link' : 'Share this note'}
                  onClick={() => {
                    setShareMenu((o) => !o)
                    setMoveMenu(false)
                    setStatusMenu(false)
                  }}
                >
                  <Icon name="share" size={15} />
                </button>
                {shareMenu && (
                  <SharePopover
                    share={share}
                    onShare={(seconds) => onShare(path, seconds)}
                    onUnshare={onUnshare}
                    onManageShares={() => {
                      setShareMenu(false)
                      onManageShares()
                    }}
                    onClose={() => setShareMenu(false)}
                    showToast={showToast}
                  />
                )}
              </span>
            )}
            <button className="ws-icon-btn ws-icon-btn--danger" title="Delete note" onClick={() => setConfirmDelete(true)}>
              <Icon name="trash" size={15} />
            </button>
          </div>
        </div>
        <div className="ws-editor__meta">
          <span className="ws-type-badge">
            {type === 'task' ? (
              <span className="ws-note-row__dot" style={{ background: st.dot }} />
            ) : (
              <span className="ws-note-row__square" style={{ width: 7, height: 7 }} />
            )}
            {type}
          </span>
          {type === 'task' && (
            <span className="ws-status-chip-wrap">
              <button
                className="ws-status-chip"
                style={{ color: st.text, background: st.soft }}
                onClick={() => {
                  setStatusMenu((o) => !o)
                  setMoveMenu(false)
                }}
              >
                <span className="ws-note-row__dot" style={{ background: st.dot }} />
                {st.label}
                <span className="ws-status-chip__caret">▾</span>
              </button>
              {statusMenu && phone && (
                <>
                  <BackCloses onClose={() => setStatusMenu(false)} />
                  <div className="ws-popover-scrim" onClick={() => setStatusMenu(false)} />
                </>
              )}
              {statusMenu && (
                <div className="ws-menu ws-status-menu">
                  {phone && (
                    <div className="ws-sheet-head">
                      <div className="ws-menu__label">Status</div>
                      <SheetClose onClose={() => setStatusMenu(false)} />
                    </div>
                  )}
                  {STATUS_ORDER.map((k) => (
                    <div
                      key={k}
                      className={`ws-menu__item${status === k ? ' ws-menu__item--current' : ''}`}
                      onClick={() => setStatus(k)}
                    >
                      <span className="ws-note-row__dot" style={{ background: STATUS[k].dot }} />
                      {STATUS[k].label}
                    </div>
                  ))}
                </div>
              )}
            </span>
          )}
          {type === 'task' && (
            <TaskWho
              who={taskWho(
                {
                  status,
                  assignee: frontmatterValue(draft, 'assignee'),
                  from: frontmatterValue(draft, 'from'),
                  claimedBy: frontmatterValue(draft, 'claimed_by'),
                  claimedAt: claimedAtSeconds(frontmatterValue(draft, 'claimed_at')),
                },
                claimTtl,
              )}
            />
          )}
          {(tags ?? note.tags ?? []).map((t) => (
            <span key={t} className="ws-meta-tag">
              #{t}
            </span>
          ))}
          <span className="ws-editor__meta-spacer" style={{ flex: 1 }} />
          <span className="ws-move-wrap">
            <button
              className="ws-move-btn"
              onClick={() => {
                setMoveMenu((o) => !o)
                setStatusMenu(false)
              }}
            >
              <Icon name="move" size={14} />
              Move to…
            </button>
            {moveMenu && phone && <div className="ws-popover-scrim" />}
            {moveMenu && (
              <MovePopover
                path={path}
                allDirs={allDirs}
                onMove={(dir) => {
                  setMoveMenu(false)
                  onMove(path, dir)
                }}
                onRename={(name) => {
                  setMoveMenu(false)
                  onRename(path, name)
                }}
                onClose={() => setMoveMenu(false)}
              />
            )}
          </span>
          <span className="ws-editor__modified">modified {relativeAge(Date.parse(note.modTime) / 1000)}</span>
        </div>
      </div>

      {showRaw && (
        <div id="tourToolbar" className="ws-toolbar">
          {TOOLBAR.map((b, i) => (
            <button
              key={i}
              className={`ws-toolbar__btn${b.label === 'B' ? ' ws-toolbar__btn--bold' : ''}${b.label === 'I' ? ' ws-toolbar__btn--italic' : ''}`}
              title={b.title}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => applyFormat(b.kind)}
            >
              {b.icon ? <Icon name={b.icon} size={15} /> : b.label}
            </button>
          ))}
          <span style={{ flex: 1 }} />
          <span className="ws-toolbar__count">
            {wordCount} {wordCount === 1 ? 'word' : 'words'}
          </span>
        </div>
      )}

      <div className="ws-editor__body">
        {showRaw && (
          <textarea
            ref={rawRef}
            className={`ws-editor__raw vscroll${showPreview ? '' : ' ws-editor__raw--full'}`}
            value={draft}
            onChange={(e) => onEdit(e.target.value)}
            onFocus={(e) => {
              placed.current = e.currentTarget
            }}
            onBlur={nameFromBody}
            spellCheck={false}
          />
        )}
        {showPreview && (
          <div className="ws-editor__preview vscroll">
            <MarkdownView
              body={draftBody}
              onWikilink={(target) =>
                navigate(`/wl/${encodeURIComponent(target)}`, {
                  state: { back: { pathname, search } },
                })
              }
              onToggleCheckbox={toggleCheckbox}
            />
          </div>
        )}
      </div>

      {confirmDelete && (
        <div className="ws-overlay ws-overlay--center" onClick={() => setConfirmDelete(false)}>
          <BackCloses onClose={() => setConfirmDelete(false)} />
          <div className="v-modal" style={{ width: 420 }} onClick={(e) => e.stopPropagation()}>
            <div className="v-modal__title">Delete this note?</div>
            <div className="v-modal__body">
              <span className="v-modal__code">{basename(path)}</span> will be removed from the vault.
              This can’t be undone.
            </div>
            <div className="v-modal__actions">
              <button className="v-modal__cancel" onClick={() => setConfirmDelete(false)}>
                Cancel
              </button>
              <button
                className="v-modal__confirm v-modal__confirm--danger"
                onClick={() => {
                  setConfirmDelete(false)
                  onDelete(path)
                }}
              >
                Delete
              </button>
            </div>
          </div>
        </div>
      )}

      {conflict && (
        <div className="ws-overlay ws-overlay--center">
          {/* Back returns to the text undecided; the next save asks again. */}
          <BackCloses
            onClose={() => {
              setConflict(null)
              showToast('Not saved, the note changed on disk', 'danger')
            }}
          />
          <div className="v-modal" style={{ width: 440 }}>
            <div className="v-modal__title">Note changed on disk</div>
            <div className="v-modal__body">
              Someone else saved <span className="v-modal__code">{path}</span> while you were editing.
              Load the latest version, or overwrite it with yours.
            </div>
            <div className="v-modal__actions">
              <button
                className="v-modal__cancel"
                onClick={() => {
                  setDraft(conflict.content)
                  setEtag(conflict.etag)
                  etagRef.current = conflict.etag
                  savedRef.current = conflict.content
                  setNote((cur) =>
                    cur ? { ...cur, content: conflict.content, hash: conflict.etag } : cur,
                  )
                  onSavingChange(false)
                  setConflict(null)
                }}
              >
                Load latest version
              </button>
              <button
                className="v-modal__confirm"
                style={{ background: 'var(--accent)', borderColor: 'var(--accent)' }}
                onClick={() => {
                  void save(draft, conflict.etag)
                  setConflict(null)
                }}
              >
                Overwrite with mine
              </button>
            </div>
          </div>
        </div>
      )}
    </main>
  )
}

// ---------------------------------------------------------------- sharing

/** Lifetimes offered in the UI, in seconds. 0 = until revoked. */
const SHARE_TTLS: { label: string; seconds: number }[] = [
  { label: '7 days', seconds: 7 * 86400 },
  { label: '30 days', seconds: 30 * 86400 },
  { label: 'No expiry', seconds: 0 },
]

/**
 * Turning one note into a link. Two states in one popover: the offer, and the
 * link itself. The offer says plainly what "public" means here, because this
 * is the one control in vellum that hands data to someone who has no account.
 */
function SharePopover({
  share,
  onShare,
  onUnshare,
  onManageShares,
  onClose,
  showToast,
}: {
  share?: ShareLink
  onShare: (seconds: number) => Promise<ShareLink>
  onUnshare: (token: string) => Promise<void>
  onManageShares: () => void
  onClose: () => void
  showToast: (text: string, tone?: 'ok' | 'danger') => void
}) {
  const [ttl, setTtl] = useState(0)
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState(false)
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  // A link is only useful once it is somewhere else, so it is selected the
  // moment it exists — copying is then one keystroke even if the clipboard
  // API is unavailable (it needs a secure context).
  useEffect(() => {
    if (share) inputRef.current?.select()
  }, [share])

  const copy = () => {
    const url = share?.url ?? ''
    void navigator.clipboard?.writeText(url).then(
      () => {
        setCopied(true)
        window.setTimeout(() => setCopied(false), 1600)
      },
      () => {
        inputRef.current?.select()
        showToast(`Copy failed — the link is selected${isPhone() ? '' : ', press ⌘C'}`, 'danger')
      },
    )
  }

  const create = () => {
    setBusy(true)
    void onShare(ttl).then(
      () => {
        setBusy(false)
        showToast('Public link created')
      },
      () => {
        setBusy(false)
        showToast('Could not create the link', 'danger')
      },
    )
  }

  const revoke = () => {
    if (!share) return
    setBusy(true)
    void onUnshare(share.token).then(
      () => {
        setBusy(false)
        showToast('Link revoked')
      },
      () => {
        setBusy(false)
        showToast('Could not revoke the link', 'danger')
      },
    )
  }

  return (
    <>
      <BackCloses onClose={onClose} />
      <div className="ws-popover-scrim" onClick={onClose} />
      <div className="ws-share-pop" onClick={(e) => e.stopPropagation()}>
        <div className="ws-share-pop__head">
          <span className="ws-share-pop__title">Share this note</span>
          <span className="ws-share-pop__esc" role="button" aria-label="Close" onClick={onClose}>
            <EscMark />
          </span>
        </div>

        {!share && (
          <>
            <div className="ws-share-pop__body">
              Anyone with the link can read this note without signing in. They always see the
              current version, and they can’t edit it or reach anything else in the vault.
            </div>
            <div className="ws-share-pop__ttl">
              {SHARE_TTLS.map((t) => (
                <button
                  key={t.label}
                  className={`ws-share-pop__ttl-item${ttl === t.seconds ? ' ws-share-pop__ttl-item--active' : ''}`}
                  onClick={() => setTtl(t.seconds)}
                >
                  {t.label}
                </button>
              ))}
            </div>
            <button className="v-btn v-btn--primary ws-share-pop__cta" disabled={busy} onClick={create}>
              <Icon name="share" size={14} />
              {busy ? 'Creating…' : 'Create public link'}
            </button>
          </>
        )}

        {share && (
          <>
            <div className="ws-share-pop__linkrow">
              <input ref={inputRef} className="ws-share-pop__link" readOnly value={share.url} />
              <button className="ws-share-pop__copy" onClick={copy} title="Copy link">
                <Icon name={copied ? 'check' : 'copy'} size={14} />
                {copied ? 'Copied' : 'Copy'}
              </button>
            </div>
            <div className="ws-share-pop__stats">
              <span>
                <Icon name="eye" size={12} /> {share.views} {share.views === 1 ? 'view' : 'views'}
              </span>
              <span className="ws-share-pop__sep">·</span>
              <span>{share.expiresIn ? `expires in ${share.expiresIn}` : 'no expiry'}</span>
              <span className="ws-share-pop__spacer" />
              <a href={share.url} target="_blank" rel="noreferrer noopener">
                Open
              </a>
            </div>
            <div className="ws-share-pop__foot">
              <span className="ws-share-pop__manage" onClick={onManageShares}>
                All public links
              </span>
              <span className="ws-share-pop__spacer" />
              <button className="ws-share-pop__revoke" disabled={busy} onClick={revoke}>
                Stop sharing
              </button>
            </div>
          </>
        )}
      </div>
    </>
  )
}

/** Every live link in one place, so "what have I published?" has an answer
 * that does not require opening notes one by one. */
function SharesDrawer({
  shares,
  sharing,
  onClose,
  onOpenNote,
  onRevoke,
  showToast,
}: {
  shares: ShareLink[]
  sharing: SharingMode
  onClose: () => void
  onOpenNote: (path: string) => void
  onRevoke: (token: string) => void
  showToast: (text: string, tone?: 'ok' | 'danger') => void
}) {
  const views = shares.reduce((sum, sh) => sum + sh.views, 0)
  const copy = (url: string) => {
    void navigator.clipboard?.writeText(url).then(
      () => showToast('Link copied'),
      () => showToast('Copy failed', 'danger'),
    )
  }
  return (
    <div className="ws-drawer-scrim" onClick={onClose}>
      <BackCloses onClose={onClose} />
      <div className="ws-drawer vscroll" onClick={(e) => e.stopPropagation()}>
        <div className="ws-drawer__head">
          <div className="ws-drawer__head-row">
            <div>
              <div className="ws-drawer__title">Public links</div>
              <div className="ws-drawer__sub">
                Notes readable by anyone holding the link, without signing in.
              </div>
            </div>
            <button className="ws-drawer__esc" aria-label="Close" onClick={onClose}>
              <EscMark />
            </button>
          </div>
          <div className="ws-conn__stats">
            <div className="ws-conn__stat">
              <div className="ws-conn__stat-n">{shares.length}</div>
              <div className="ws-conn__stat-l">live links</div>
            </div>
            <div className="ws-conn__stat-div" />
            <div className="ws-conn__stat">
              <div className="ws-conn__stat-n">{views}</div>
              <div className="ws-conn__stat-l">views</div>
            </div>
          </div>
          {sharing === 'on' && (
            <div className="ws-share-card__note">
              Agents connected over MCP can create links too (VELLUM_SHARING=on).
            </div>
          )}
        </div>
        <div className="ws-drawer__body">
          {shares.map((sh) => (
            <div key={sh.token} className="ws-share-card">
              <div className="ws-share-card__top">
                <span className="ws-share-card__title" onClick={() => onOpenNote(sh.path)}>
                  {sh.title}
                </span>
                <span className="ws-share-card__age">{sh.created} ago</span>
              </div>
              <div className="ws-share-card__path">{sh.path}</div>
              <div className="ws-share-card__url" onClick={() => copy(sh.url)} title="Copy link">
                <Icon name="link" size={12} />
                <span className="ws-share-card__url-text">{sh.url}</span>
                <Icon name="copy" size={12} className="ws-share-card__url-copy" />
              </div>
              <div className="ws-share-card__foot">
                <span>
                  {sh.views} {sh.views === 1 ? 'view' : 'views'}
                </span>
                {sh.lastView && (
                  <>
                    <span className="ws-share-card__sep">·</span>
                    <span>last {sh.lastView} ago</span>
                  </>
                )}
                <span className="ws-share-card__sep">·</span>
                <span>{sh.expiresIn ? `expires in ${sh.expiresIn}` : 'no expiry'}</span>
                <span className="ws-share-card__spacer" />
                <span className="ws-conn-card__revoke" onClick={() => onRevoke(sh.token)}>
                  Revoke
                </span>
              </div>
            </div>
          ))}
          {shares.length === 0 && (
            <div className="ws-drawer__empty">
              <div className="ws-drawer__empty-glyph">∅</div>
              <div className="ws-drawer__empty-title">Nothing is shared</div>
              <div className="ws-drawer__empty-sub">
                Open a note and use Share to hand someone a read-only link.
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- move popover

/** A folder path on one line. When it does not fit, the parents are cut and
 * the folder's own name stays readable; the tooltip has the whole path. */
function DirPath({ dir }: { dir: string }) {
  const parents = parentDirs(dir).map(basename).join(' / ')
  return (
    <span className="ws-dirpath" title={dir}>
      {parents && <span className="ws-dirpath__parents">{parents}</span>}
      <span className="ws-dirpath__leaf">
        {parents && ' / '}
        {basename(dir)}
      </span>
    </span>
  )
}

function MovePopover({
  path,
  allDirs,
  onMove,
  onRename,
  onClose,
}: {
  path: string
  allDirs: string[]
  onMove: (dir: string) => void
  onRename: (name: string) => void
  onClose: () => void
}) {
  const [name, setName] = useState(basename(path))
  const currentDir = dirname(path)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    document.addEventListener('mousedown', onDoc)
    return () => document.removeEventListener('mousedown', onDoc)
  }, [onClose])
  return (
    <div className="ws-menu ws-move-menu" ref={ref}>
      <BackCloses onClose={onClose} />
      <div className="ws-sheet-head">
        <div className="ws-menu__label">Rename file</div>
        <SheetClose onClose={onClose} />
      </div>
      <input
        className="ws-move-menu__input"
        value={name}
        onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault()
            if (name.trim() && name !== basename(path)) onRename(name)
          }
        }}
        spellCheck={false}
        autoCapitalize="none"
        enterKeyHint="done"
      />
      <div className="ws-menu__label">Move to folder</div>
      <div className="ws-move-menu__list vscroll">
        {allDirs.map((dir) => (
          <div
            key={dir}
            className={`ws-menu__item${dir === currentDir ? ' ws-menu__item--current' : ''}`}
            onClick={() => onMove(dir)}
          >
            <Icon name="folder" size={13} />
            <DirPath dir={dir} />
            <span style={{ flex: 1 }} />
            {dir === currentDir && <span className="ws-menu__check">✓</span>}
          </div>
        ))}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- markdown

function stripFrontmatter(content: string): string {
  if (!content.startsWith('---\n')) return content
  const end = content.indexOf('\n---\n', 4)
  if (end < 0) return content
  return content.slice(end + 5)
}

/** Who a task is for and who holds it, as one short label. */
interface Who {
  /** working = a live claim, stale = a claim that expired, waiting = assigned. */
  state: 'working' | 'stale' | 'waiting'
  agent: string
  label: string
  title: string
}

/**
 * Sums up a task's handoff fields (docs/handoff.md). A claim counts while the
 * task is in progress and claimed_at is younger than the server's claim TTL;
 * after that the task is free for the next agent, and the label says so.
 */
function taskWho(
  t: { status?: string; assignee?: string; from?: string; claimedBy?: string; claimedAt?: number },
  claimTtl: number,
): Who | null {
  const from = t.from ? `, handed over by ${t.from}` : ''
  if (t.status === 'in-progress' && t.claimedBy) {
    const age = t.claimedAt ? Date.now() / 1000 - t.claimedAt : Infinity
    if (age < claimTtl) {
      return {
        state: 'working',
        agent: t.claimedBy,
        label: `@${t.claimedBy} working`,
        title: `${t.claimedBy} is working on this${t.claimedAt ? `, last confirmed ${relativeAge(t.claimedAt)} ago` : ''}${from}`,
      }
    }
    return {
      state: 'stale',
      agent: t.claimedBy,
      label: `@${t.claimedBy} stalled`,
      title: `${t.claimedBy} claimed this and has not confirmed it since; another agent can take it over${from}`,
    }
  }
  if (t.assignee && t.status !== 'done') {
    return {
      state: 'waiting',
      agent: t.assignee,
      label: `for @${t.assignee}`,
      title: `Waiting for ${t.assignee}${from}`,
    }
  }
  return null
}

/** claimed_at as the frontmatter writes it (quoted RFC 3339) → Unix seconds. */
function claimedAtSeconds(raw: string): number | undefined {
  const ms = Date.parse(raw.replace(/^["']|["']$/g, ''))
  return Number.isNaN(ms) ? undefined : ms / 1000
}

function TaskWho({ who, small }: { who: Who | null; small?: boolean }) {
  if (!who) return null
  return (
    <span className={`ws-who ws-who--${who.state}${small ? ' ws-who--small' : ''}`} title={who.title}>
      {who.state === 'working' && <span className="ws-who__dot" />}
      {who.label}
    </span>
  )
}

/** Read a top-level frontmatter scalar (e.g. type, status) from live content. */
function frontmatterValue(content: string, key: string): string {
  if (!content.startsWith('---\n')) return ''
  const end = content.indexOf('\n---\n', 4)
  if (end < 0) return ''
  const line = content
    .slice(4, end)
    .split('\n')
    .find((l) => new RegExp(`^${key}:`, 'i').test(l))
  return line ? line.slice(line.indexOf(':') + 1).trim() : ''
}

/**
 * The title the content itself declares — frontmatter `title:`, else the
 * first heading outside a fenced block, else null (the server then falls back
 * to the filename). Mirrors deriveTitle in internal/vault/parse.go, down to
 * accepting any heading level.
 */
function draftTitle(content: string): string | null {
  const fm = frontmatterValue(content, 'title')
  if (fm) return fm
  let fenced = false
  for (const line of stripFrontmatter(content).split('\n')) {
    if (/^\s{0,3}(```|~~~)/.test(line)) fenced = !fenced
    else if (!fenced) {
      const heading = line.match(/^#{1,6}\s+(.+?)\s*$/)
      if (heading) return heading[1]
    }
  }
  return null
}

// ---------------------------------------------------------------- content edits

/** Replace the note title, following deriveTitle precedence (fm title → first heading → prepend). */
function setTitle(content: string, title: string): string {
  if (content.startsWith('---\n')) {
    const end = content.indexOf('\n---\n', 4)
    if (end >= 0) {
      const front = content.slice(4, end)
      const rest = content.slice(end + 5)
      const lines = front.split('\n')
      const ti = lines.findIndex((l) => /^title:/i.test(l))
      if (ti >= 0) lines[ti] = `title: ${title}`
      else lines.unshift(`title: ${title}`)
      return `---\n${lines.join('\n')}\n---\n${rest}`
    }
  }
  // no frontmatter — edit first H1 or prepend one
  const lines = content.split('\n')
  const hi = lines.findIndex((l) => /^#\s+/.test(l))
  if (hi >= 0) {
    lines[hi] = `# ${title}`
    return lines.join('\n')
  }
  return `# ${title}\n\n${content}`
}

/** Set the frontmatter `status:` line, creating frontmatter if absent. */
function setFrontmatterStatus(content: string, status: string): string {
  if (content.startsWith('---\n')) {
    const end = content.indexOf('\n---\n', 4)
    if (end >= 0) {
      const lines = content.slice(4, end).split('\n')
      const si = lines.findIndex((l) => /^status:/i.test(l))
      if (si >= 0) lines[si] = `status: ${status}`
      else lines.push(`status: ${status}`)
      return `---\n${lines.join('\n')}\n---\n${content.slice(end + 5)}`
    }
  }
  return `---\ntype: task\nstatus: ${status}\n---\n\n${content}`
}

/** Flip the index-th GFM task checkbox in the body region. */
function toggleTaskLine(content: string, index: number): string {
  const body = stripFrontmatter(content)
  const offset = content.length - body.length
  const lines = body.split('\n')
  let n = -1
  for (let i = 0; i < lines.length; i++) {
    const m = lines[i].match(/^(\s*[-*+] )\[([ xX])\]/)
    if (!m) continue
    n++
    if (n === index) {
      const done = m[2].toLowerCase() === 'x'
      lines[i] = lines[i].replace(/^(\s*[-*+] )\[[ xX]\]/, `$1[${done ? ' ' : 'x'}]`)
      return content.slice(0, offset) + lines.join('\n')
    }
  }
  return content
}

type FormatKind = 'bold' | 'italic' | 'code' | 'wiki' | 'h1' | 'h2' | 'list' | 'check' | 'quote'

/** Apply a markdown format to the textarea's current selection. */
function formatSelection(
  el: HTMLTextAreaElement,
  kind: FormatKind,
): { value: string; start: number; end: number } | null {
  const val = el.value
  const s = el.selectionStart
  const e = el.selectionEnd
  const sel = val.slice(s, e)
  const pair = (open: string, close: string, ph: string) => {
    const inner = sel || ph
    const value = val.slice(0, s) + open + inner + close + val.slice(e)
    const ns = s + open.length
    return { value, start: ns, end: ns + inner.length }
  }
  const line = (prefix: string) => {
    let ls = val.lastIndexOf('\n', s - 1) + 1
    let le = val.indexOf('\n', e)
    if (le === -1) le = val.length
    const block = val.slice(ls, le)
    const nb = block
      .split('\n')
      .map((l) => prefix + l)
      .join('\n')
    return { value: val.slice(0, ls) + nb + val.slice(le), start: ls, end: ls + nb.length }
  }
  switch (kind) {
    case 'bold':
      return pair('**', '**', 'bold')
    case 'italic':
      return pair('*', '*', 'italic')
    case 'code':
      return pair('`', '`', 'code')
    case 'wiki':
      return pair('[[', ']]', 'note')
    case 'h1':
      return line('# ')
    case 'h2':
      return line('## ')
    case 'list':
      return line('- ')
    case 'check':
      return line('- [ ] ')
    case 'quote':
      return line('> ')
    default:
      return null
  }
}

// ---------------------------------------------------------------- help modal

function HelpModal({
  endpoint,
  onClose,
  onStartTour,
  showToast,
}: {
  endpoint: string
  onClose: () => void
  onStartTour: () => void
  showToast: (text: string, tone?: 'ok' | 'danger') => void
}) {
  const phone = usePhone()
  const cliCmd = `claude mcp add --transport http vellum ${endpoint}`
  const copy = (text: string, label: string) => {
    void navigator.clipboard?.writeText(text).then(
      () => showToast(`${label} copied`),
      () => showToast('Copy failed', 'danger'),
    )
  }
  const md: [string, string][] = [
    ['# H1', 'Heading'],
    ['**b**', 'Bold'],
    ['*i*', 'Italic'],
    ['- item', 'List'],
    ['- [ ]', 'Checkbox'],
    ['> q', 'Quote'],
    ['`code`', 'Inline code'],
    ['[[note]]', 'Link a note'],
  ]
  const keys: [string, string][] = [
    ['⌘K', 'Search notes'],
    ['⌘B', 'Bold selection'],
    ['⌘I', 'Italic selection'],
    ['⌘S', 'Save now'],
    ['esc', 'Close panel'],
  ]
  return (
    <div className="ws-overlay ws-overlay--center" onClick={onClose}>
      <BackCloses onClose={onClose} />
      <div className="ws-help vscroll" onClick={(e) => e.stopPropagation()}>
        <div className="ws-help__head">
          <div>
            <div className="ws-help__title">Help</div>
            <div className="ws-help__sub">
              {phone ? 'Markdown syntax and connecting a client.' : 'Markdown syntax and keyboard shortcuts.'}
            </div>
          </div>
          <button className="ws-help__esc" aria-label="Close" onClick={onClose}>
            <EscMark />
          </button>
        </div>
        <div className="ws-help__body">
          <button className="ws-help__tour" onClick={onStartTour}>
            Take the guided tour →
          </button>
          <div className="ws-help__grid">
            <div>
              <div className="ws-help__label">Markdown</div>
              <div className="ws-help__rows">
                {md.map(([code, desc]) => (
                  <div key={code} className="ws-help__row">
                    <code className="ws-help__code">{code}</code>
                    <span className="ws-help__desc">{desc}</span>
                  </div>
                ))}
              </div>
            </div>
            <div>
              {!phone && (
                <>
                  <div className="ws-help__label">Shortcuts</div>
                  <div className="ws-help__rows" style={{ marginBottom: 24 }}>
                    {keys.map(([k, desc]) => (
                      <div key={k} className="ws-help__row">
                        <span className="ws-help__kbd">{k}</span>
                        <span className="ws-help__desc">{desc}</span>
                      </div>
                    ))}
                  </div>
                </>
              )}
              <div className="ws-help__label">Note types</div>
              <div className="ws-help__rows">
                <div className="ws-help__row">
                  <span className="ws-note-row__dot" style={{ background: 'var(--status-inprogress)' }} />
                  <span className="ws-help__desc">Task — carries a status</span>
                </div>
                <div className="ws-help__row">
                  <span className="ws-note-row__square" />
                  <span className="ws-help__desc">Knowledge — reference</span>
                </div>
              </div>
            </div>
          </div>
          <div className="ws-help__divider" />
          <div className="ws-help__label">Connect a client</div>
          <div className="ws-help__endpoint">
            <span className="ws-help__endpoint-label">endpoint</span>
            <span className="ws-help__endpoint-url">{endpoint}</span>
            <button className="ws-help__copy" onClick={() => copy(endpoint, 'Endpoint')}>
              Copy
            </button>
          </div>
          <div className="ws-help__connect-line">
            <strong>Claude.ai (web):</strong> Settings → Connectors → “Add custom connector” → paste
            the endpoint → authorize.
          </div>
          <div className="ws-help__cli">
            <code className="ws-help__cli-code">{cliCmd}</code>
            <button className="ws-help__copy" onClick={() => copy(cliCmd, 'Command')}>
              Copy
            </button>
          </div>
          <div className="ws-help__connect-note">
            Claude Code, Desktop, ChatGPT and Cursor setups live on the connect screen.
          </div>
        </div>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- onboarding tour

function TourOverlay({
  steps,
  step,
  rootRef,
  onPrev,
  onNext,
  onSkip,
}: {
  steps: TourStep[]
  step: number
  rootRef: React.RefObject<HTMLDivElement | null>
  onPrev: () => void
  onNext: () => void
  onSkip: () => void
}) {
  const s = steps[step]
  const phone = usePhone()
  const tipRef = useRef<HTMLDivElement>(null)
  const [rect, setRect] = useState<{
    top: number
    left: number
    width: number
    height: number
    cw: number
    ch: number
    /** Height of the tip with the text of this step. */
    tip: number
  } | null>(null)

  useEffect(() => {
    const root = rootRef.current
    const measure = () => {
      const el = document.getElementById(s.id)
      if (!root || !el) {
        setRect(null)
        return
      }
      const cr = root.getBoundingClientRect()
      // On its side a phone has room for the tip only below the top of a pane.
      if (phone) el.scrollIntoView({ block: cr.height < 500 ? 'start' : 'nearest' })
      const r = el.getBoundingClientRect()
      setRect({
        top: r.top - cr.top,
        left: r.left - cr.left,
        width: r.width,
        height: r.height,
        cw: cr.width,
        ch: cr.height,
        tip: tipRef.current?.offsetHeight ?? 0,
      })
    }
    const id = requestAnimationFrame(measure)
    window.addEventListener('resize', measure)
    // The note a step points into may still be loading.
    const added = new MutationObserver(measure)
    if (root) added.observe(root, { childList: true, subtree: true })
    return () => {
      cancelAnimationFrame(id)
      window.removeEventListener('resize', measure)
      added.disconnect()
    }
  }, [s, phone, rootRef])

  // arrow keys walk the tour: → next / done, ← back, Esc skips
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
        e.preventDefault()
        onNext()
      } else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
        e.preventDefault()
        onPrev()
      } else if (e.key === 'Escape') {
        e.preventDefault()
        onSkip()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onNext, onPrev, onSkip])

  const W = 286
  let spotlight: React.CSSProperties = { display: 'none' }
  let tip: React.CSSProperties
  if (rect) {
    const pad = 6
    spotlight = {
      top: rect.top - pad,
      left: rect.left - pad,
      width: rect.width + pad * 2,
      height: rect.height + pad * 2,
    }
    let t: number
    let l: number
    if (s.place === 'right') {
      l = rect.left + rect.width + 16
      t = rect.top
    } else if (s.place === 'below-right') {
      t = rect.top + rect.height + 14
      l = rect.left + rect.width - W
    } else {
      t = rect.top + rect.height + 14
      l = rect.left
    }
    l = Math.max(14, Math.min(l, rect.cw - W - 14))
    t = Math.max(14, Math.min(t, rect.ch - rect.tip - 14))
    tip = { top: t, left: l, width: W }
  } else {
    tip = { top: '50%', left: '50%', transform: 'translate(-50%,-50%)', width: W }
  }

  return (
    <div className="ws-tour">
      <BackCloses onClose={onSkip} />
      <div className="ws-tour__spotlight" style={spotlight} />
      <div className="ws-tour__tip" style={tip} ref={tipRef}>
        <div className="ws-tour__index">
          <span>
            {step + 1} / {steps.length}
          </span>
          <span className="ws-tour__keys">← → keys</span>
        </div>
        <div className="ws-tour__title">{s.title}</div>
        <div className="ws-tour__body">{s.body}</div>
        <div className="ws-tour__actions">
          <span className="ws-tour__skip" onClick={onSkip}>
            Skip
          </span>
          <span style={{ flex: 1 }} />
          {step > 0 && (
            <button className="ws-tour__back" onClick={onPrev}>
              Back
            </button>
          )}
          <button className="ws-tour__next" onClick={onNext}>
            {step === steps.length - 1 ? 'Done' : 'Next'}
          </button>
        </div>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- palette

function PaletteOverlay({
  api,
  onClose,
  onOpen,
}: {
  api: ApiClient
  onClose: () => void
  onOpen: (path: string) => void
}) {
  const phone = usePhone()
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<SearchResult[]>([])
  const [selected, setSelected] = useState(0)
  const [searching, setSearching] = useState(false)
  // Monotonic sequence — a slow older response must never overwrite a newer one.
  const seqRef = useRef(0)

  useEffect(() => {
    if (!query.trim()) {
      seqRef.current++
      setResults([])
      setSearching(false)
      return
    }
    setSearching(true)
    const t = window.setTimeout(() => {
      const seq = ++seqRef.current
      const q = query.trim()
      const tags = q
        .split(/\s+/)
        .filter((w) => w.startsWith('#') && w.length > 1)
        .map((w) => w.slice(1))
      const text = q
        .split(/\s+/)
        .filter((w) => !w.startsWith('#'))
        .join(' ')
      void api
        .search(text, tags, 8)
        .then((r) => {
          if (seq !== seqRef.current) return
          setResults(r.slice(0, 8))
          setSelected(0)
        })
        .finally(() => {
          if (seq === seqRef.current) setSearching(false)
        })
    }, 180)
    return () => window.clearTimeout(t)
  }, [api, query])

  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setSelected((s) => Math.min(s + 1, results.length - 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setSelected((s) => Math.max(s - 1, 0))
    } else if (e.key === 'Enter' && results[selected]) {
      onOpen(results[selected].path)
    }
  }

  return (
    <div className="ws-overlay" onClick={onClose}>
      <BackCloses onClose={onClose} />
      <div onClick={(e) => e.stopPropagation()} onKeyDown={onKey}>
        <CommandPalette
          query={query}
          onQueryChange={setQuery}
          onClose={onClose}
          placeholder={phone ? 'Search notes or #tag' : undefined}
        >
          {searching && results.length === 0 && (
            <div className="ws-palette__searching">
              <span className="ws-spinner" />
              Searching…
            </div>
          )}
          {phone && !searching && results.length === 0 && query.trim() !== '' && (
            <div className="ws-palette__searching">No notes match.</div>
          )}
          {results.map((r, i) => (
            <PaletteItem
              key={r.path}
              title={r.title}
              path={r.path.includes('/') ? r.path.slice(0, r.path.lastIndexOf('/')) : ''}
              selected={i === selected}
              onClick={() => onOpen(r.path)}
              snippet={r.snippets?.[0] ? snippetWithHighlight(r.snippets[0]) : undefined}
            />
          ))}
        </CommandPalette>
      </div>
    </div>
  )
}

function snippetWithHighlight(s: { match: string; context: string }) {
  const line =
    s.context.split('\n').find((l) => l.toLowerCase().includes(s.match.toLowerCase())) ??
    s.context.split('\n')[0]
  const idx = line.toLowerCase().indexOf(s.match.toLowerCase())
  if (idx < 0) return <>{line}</>
  return (
    <>
      {line.slice(0, idx)}
      <Highlight>{line.slice(idx, idx + s.match.length)}</Highlight>
      {line.slice(idx + s.match.length)}
    </>
  )
}

// ---------------------------------------------------------------- MCP connections

function ConnectionsDrawer({
  data,
  agents,
  onClose,
  onRevoke,
  onOpenNote,
}: {
  data: ConnectionsData | null
  agents: AgentInfo[]
  onClose: () => void
  onRevoke: (id: string) => void
  onOpenNote: (path: string) => void
}) {
  // A client gets a new session with every new token, so one agent shows up
  // several times. Sessions that cannot be revoked anyway are folded into
  // the most recent one of the same agent and client.
  const seen = new Set<string>()
  const conns = (data?.connections ?? []).filter((c) => {
    if (c.revocable) return true
    const key = `${c.agent ?? ''}|${c.name}|${c.kind}`
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })
  // An agent with nothing on its plate is already in the list of sessions.
  const busy = agents.filter((a) => a.working.length + a.waiting.length > 0)
  return (
    <div className="ws-drawer-scrim" onClick={onClose}>
      <BackCloses onClose={onClose} />
      <div className="ws-drawer vscroll" onClick={(e) => e.stopPropagation()}>
        <div className="ws-drawer__head">
          <div className="ws-drawer__head-row">
            <div>
              <div className="ws-drawer__title">MCP connections</div>
              <div className="ws-drawer__sub">Sessions that called in the last hour, held in the server’s memory.</div>
            </div>
            <button className="ws-drawer__esc" aria-label="Close" onClick={onClose}>
              <EscMark />
            </button>
          </div>
          <div className="ws-conn__endpoint">
            <span className="ws-conn__endpoint-label">endpoint</span>
            <span className="ws-conn__endpoint-url">{data?.endpoint ?? ''}</span>
          </div>
          <div className="ws-conn__stats">
            <div className="ws-conn__stat">
              <div className="ws-conn__stat-n">{data?.connectedCount ?? 0}</div>
              <div className="ws-conn__stat-l">agents in the last hour</div>
            </div>
            <div className="ws-conn__stat-div" />
            <div className="ws-conn__stat">
              <div className="ws-conn__stat-n">{data?.activeCount ?? 0}</div>
              <div className="ws-conn__stat-l">calling now</div>
            </div>
            <div className="ws-conn__stat-div" />
            <div className="ws-conn__stat">
              <div className="ws-conn__stat-n">{data?.totalCalls ?? 0}</div>
              <div className="ws-conn__stat-l">tool calls today</div>
            </div>
          </div>
        </div>
        <div className="ws-drawer__body">
          {busy.length > 0 && (
            <div className="ws-agents">
              <div className="ws-agents__title">Who is working on what</div>
              {busy.map((a) => (
                <AgentCard key={a.name} a={a} onOpenNote={onOpenNote} />
              ))}
            </div>
          )}
          {conns.map((c) => (
            <ConnectionCard key={c.id} c={c} onRevoke={onRevoke} />
          ))}
          {conns.length === 0 && (
            <div className="ws-drawer__empty">
              <div className="ws-drawer__empty-glyph">∅</div>
              <div className="ws-drawer__empty-title">No active sessions</div>
              <div className="ws-drawer__empty-sub">Nothing is connected to the vault right now.</div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- agents room

/** A stable hue per agent name, so each agent keeps its colour. */
function agentHue(name: string): number {
  let h = 0
  for (const c of name) h = (h * 31 + c.charCodeAt(0)) % 360
  return h
}

/** The owner has a face of their own; agents pick theirs with whoami. */
const OWNER_ICON = '👤'

function AgentAvatar({
  name,
  icon,
  status,
  size = 'md',
}: {
  name: string
  icon?: string
  status?: AgentInfo['status']
  size?: 'sm' | 'md' | 'lg'
}) {
  const glyph = icon || (name === 'owner' ? OWNER_ICON : '')
  return (
    <span
      className={`ws-room-avatar ws-room-avatar--${size}${glyph ? ' ws-room-avatar--icon' : ''}`}
      style={{ '--agent-hue': agentHue(name) } as CSSProperties}
      title={`@${name}`}
    >
      {glyph || name.slice(0, 1)}
      {status && status !== 'offline' && <span className={`ws-room-avatar__dot ws-room-avatar__dot--${status}`} />}
    </span>
  )
}

const ROOM_SEEN_KEY = 'vellum_agents_seen'

/** The room a task's talk belongs to: its project, or its top folder. */
function roomOf(path: string): string {
  const parts = path.split('/')
  if (parts.length < 2) return 'vault'
  return parts[0] === 'projects' && parts.length > 2 ? parts[1] : parts[0]
}

/**
 * The agents room: who is connected, and what agents handed to each other
 * and reported, as one conversation across all tasks. The lines come from
 * the task notes' Progress sections, so the room shows nothing a note does
 * not hold.
 */
function AgentsRoom({
  agents,
  messages,
  onClose,
  onOpenNote,
}: {
  agents: AgentInfo[]
  messages: AgentMessage[] | null
  onClose: () => void
  onOpenNote: (path: string) => void
}) {
  // What was already seen when the room opened: newer lines get the divider.
  const [seenUntil] = useState(() => {
    try {
      return localStorage.getItem(ROOM_SEEN_KEY) ?? ''
    } catch {
      return ''
    }
  })
  const bodyRef = useRef<HTMLDivElement>(null)
  const count = messages?.length ?? 0
  const lastAt = count > 0 ? messages![count - 1].at : ''
  useEffect(() => {
    // Keep the newest line in view, like a chat does.
    const el = bodyRef.current
    if (el) el.scrollTop = el.scrollHeight
    if (!lastAt) return
    try {
      localStorage.setItem(ROOM_SEEN_KEY, lastAt)
    } catch {
      /* private mode: the divider just shows again */
    }
  }, [count, lastAt])
  const byName = new Map(agents.map((a) => [a.name, a]))
  // Rooms follow the work: one per project folder the tasks live in, so
  // nothing has to be set up and a task is always in exactly one room.
  const [room, setRoom] = useState('')
  const rooms = useMemo(() => {
    const by = new Map<string, { name: string; n: number; fresh: number; last: string }>()
    for (const m of messages ?? []) {
      const name = roomOf(m.path)
      const r = by.get(name) ?? { name, n: 0, fresh: 0, last: '' }
      r.n++
      if (seenUntil && m.at > seenUntil) r.fresh++
      if (m.at > r.last) r.last = m.at
      by.set(name, r)
    }
    return [...by.values()].sort((a, b) => (a.last < b.last ? 1 : a.last > b.last ? -1 : a.name.localeCompare(b.name)))
  }, [messages, seenUntil])
  const inRoom = rooms.some((r) => r.name === room) ? room : ''
  const shown = messages && inRoom ? messages.filter((m) => roomOf(m.path) === inRoom) : messages
  const firstNew = seenUntil && shown ? shown.findIndex((m) => m.at > seenUntil) : -1
  useEffect(() => {
    // Another room starts at its newest line too.
    const el = bodyRef.current
    if (el) el.scrollTop = el.scrollHeight
  }, [inRoom])
  const day = (iso: string) =>
    new Date(iso).toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' })
  const time = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  return (
    <div className="ws-drawer-scrim" onClick={onClose}>
      <BackCloses onClose={onClose} />
      <div className="ws-drawer ws-drawer--room" onClick={(e) => e.stopPropagation()}>
        <div className="ws-drawer__head">
          <div className="ws-drawer__head-row">
            <div>
              <div className="ws-drawer__title">Agents</div>
              <div className="ws-drawer__sub">What agents hand to each other, from the task notes.</div>
            </div>
            <button className="ws-drawer__esc" aria-label="Close" onClick={onClose}>
              <EscMark />
            </button>
          </div>
          {agents.length > 0 && (
            <div className="ws-room-roster">
              {agents.map((a) => (
                <div
                  key={a.name}
                  className={`ws-room-agent ws-room-agent--${a.status}`}
                  style={{ '--agent-hue': agentHue(a.name) } as CSSProperties}
                >
                  <AgentAvatar name={a.name} icon={a.icon} status={a.status} size="lg" />
                  <div className="ws-room-agent__col">
                    <div className="ws-room-agent__top">
                      <span className="ws-room-agent__name">@{a.name}</span>
                      <span className="ws-room-agent__state">
                        {AGENT_STATUS[a.status]}
                        {a.lastAgo && a.status !== 'active' ? ` · ${a.lastAgo} ago` : ''}
                      </span>
                    </div>
                    {a.about && (
                      <div className="ws-room-agent__about" title={a.about}>
                        {a.about}
                      </div>
                    )}
                    {(a.places.length > 0 || a.working.length > 0 || a.waiting.length > 0) && (
                      <div className="ws-room-agent__places">
                        {a.working.length > 0 && (
                          <span className="ws-room-agent__n ws-room-agent__n--working">{a.working.length} working</span>
                        )}
                        {a.waiting.length > 0 && <span className="ws-room-agent__n">{a.waiting.length} waiting</span>}
                        {a.places.map((p, i) => (
                          <span key={i} className="ws-room-agent__place" title={`${p.client}, last call ${p.lastAgo} ago`}>
                            <span className={`ws-room-agent__place-dot ws-room-agent__place-dot--${p.status}`} />
                            {p.where || p.client}
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
        {rooms.length > 1 && (
          <div className="ws-room-tabs" role="tablist" aria-label="Rooms">
            <button role="tab" aria-selected={!inRoom} className="ws-room-tab" onClick={() => setRoom('')}>
              All
            </button>
            {rooms.map((r) => (
              <button
                key={r.name}
                role="tab"
                aria-selected={inRoom === r.name}
                className="ws-room-tab"
                onClick={() => setRoom(r.name)}
                title={`${r.n} message${r.n === 1 ? '' : 's'}`}
              >
                <span className="ws-room-tab__hash">#</span>
                {r.name}
                {r.fresh > 0 && <span className="ws-room-tab__new">{r.fresh}</span>}
              </button>
            ))}
          </div>
        )}
        <div className="ws-room vscroll" ref={bodyRef}>
          {shown?.map((m, i) => {
            const prev = i > 0 ? shown[i - 1] : null
            const mine = m.agent === 'owner'
            const newDay = !prev || day(prev.at) !== day(m.at)
            const hue = { '--agent-hue': agentHue(m.agent) } as CSSProperties
            const divider = (
              <>
                {newDay && <div className="ws-room__day">{day(m.at)}</div>}
                {i === firstNew && (
                  <div className="ws-room__new">
                    <span>New messages</span>
                  </div>
                )}
              </>
            )
            // Taking a task or giving it back with nothing said is an event,
            // not a message: one quiet line.
            if (m.message === 'claimed' || m.message === 'released') {
              return (
                <Fragment key={`${m.path}#${i}`}>
                  {divider}
                  <div className="ws-room-event" style={hue}>
                    <AgentAvatar name={m.agent} icon={byName.get(m.agent)?.icon} size="sm" />
                    <span className="ws-room-event__who">@{m.agent}</span>
                    {m.message === 'claimed' ? 'started on' : 'gave back'}
                    <button className="ws-room-event__task" onClick={() => onOpenNote(m.path)} title={m.path}>
                      {m.title}
                    </button>
                    <span className="ws-room-msg__time">{time(m.at)}</span>
                  </div>
                </Fragment>
              )
            }
            const prevQuiet = !!prev && (prev.message === 'claimed' || prev.message === 'released')
            // The task is named where the talk turns to it, not on every line.
            const newTask = !prev || prev.path !== m.path || newDay || !!m.to
            const sameVoice =
              !!prev && !newDay && !newTask && !prevQuiet && prev.agent === m.agent && i !== firstNew
            const started = m.message.startsWith('claimed: ')
            const text = started ? m.message.slice('claimed: '.length) : m.message
            return (
              <Fragment key={`${m.path}#${i}`}>
                {divider}
                <div
                  className={`ws-room-msg${mine ? ' ws-room-msg--mine' : ''}${sameVoice ? ' ws-room-msg--cont' : ''}`}
                  style={hue}
                >
                  {sameVoice ? (
                    <span className="ws-room-avatar ws-room-avatar--md ws-room-avatar--gap" />
                  ) : (
                    <AgentAvatar name={m.agent} icon={byName.get(m.agent)?.icon} status={byName.get(m.agent)?.status} />
                  )}
                  <div className="ws-room-msg__col">
                    {!sameVoice && (
                      <div className="ws-room-msg__meta">
                        <span className="ws-room-msg__who">{mine ? 'You' : `@${m.agent}`}</span>
                        {m.to && (
                          <span
                            className="ws-room-msg__to"
                            style={{ '--agent-hue': agentHue(m.to) } as CSSProperties}
                          >
                            <span className="ws-room-msg__arrow">→</span>
                            <AgentAvatar name={m.to} icon={byName.get(m.to)?.icon} size="sm" />@{m.to}
                          </span>
                        )}
                        {started && <span className="ws-room-msg__tag">started</span>}
                        <span className="ws-room-msg__time">{time(m.at)}</span>
                      </div>
                    )}
                    <div className="ws-room-msg__bubble">
                      {newTask && (
                        <button className="ws-room-task" onClick={() => onOpenNote(m.path)} title={m.path}>
                          <span
                            className="ws-note-row__dot"
                            style={{ background: STATUS[m.status]?.dot ?? 'var(--status-backlog)' }}
                          />
                          <span className="ws-room-task__title">{m.title}</span>
                          <span className="ws-room-task__open">open</span>
                        </button>
                      )}
                      <div className="ws-room-msg__text">{text}</div>
                    </div>
                  </div>
                </div>
              </Fragment>
            )
          })}
          {messages !== null && count === 0 && (
            <div className="ws-drawer__empty">
              <div className="ws-drawer__empty-glyph">∅</div>
              <div className="ws-drawer__empty-title">Nothing handed over yet</div>
              <div className="ws-drawer__empty-sub">
                When an agent calls handoff_task or claim_task, what it says shows here.
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

const AGENT_STATUS: Record<AgentInfo['status'], string> = {
  active: 'live',
  idle: 'idle',
  offline: 'not connected',
}

function AgentCard({ a, onOpenNote }: { a: AgentInfo; onOpenNote: (path: string) => void }) {
  const row = (t: AgentInfo['working'][number], state: 'working' | 'waiting') => (
    <button key={t.path} className="ws-agent-task" onClick={() => onOpenNote(t.path)} title={t.path}>
      <span
        className="ws-note-row__dot"
        style={{ background: state === 'working' ? 'var(--status-inprogress)' : 'var(--status-backlog)' }}
      />
      <span className="ws-agent-task__title">{t.title}</span>
      <span className="ws-agent-task__state">
        {state === 'working' ? 'working' : t.from ? `from @${t.from}` : 'waiting'}
      </span>
    </button>
  )
  return (
    <div className="ws-agent-card">
      <div className="ws-agent-card__head">
        <span className="ws-agent-card__name">@{a.name}</span>
        <span className={`ws-conn-card__status ws-conn-card__status--${a.status}`}>
          <span className="ws-conn-card__status-dot" />
          {AGENT_STATUS[a.status]}
        </span>
        <span className="ws-conn-card__spacer" />
        {a.lastAgo && <span className="ws-conn-card__ago">{a.lastAgo} ago</span>}
      </div>
      {a.working.map((t) => row(t, 'working'))}
      {a.waiting.map((t) => row(t, 'waiting'))}
    </div>
  )
}

function ConnectionCard({ c, onRevoke }: { c: Connection; onRevoke: (id: string) => void }) {
  const live = c.status === 'active'
  return (
    <div className="ws-conn-card">
      <div className="ws-conn-card__top">
        <div className={`ws-conn-card__mono${live ? '' : ' ws-conn-card__mono--idle'}`}>{c.mono}</div>
        <div className="ws-conn-card__id">
          <div className="ws-conn-card__name-row">
            <span className="ws-conn-card__name">{c.name}</span>
            <span className={`ws-conn-card__status ws-conn-card__status--${c.status}`}>
              <span className="ws-conn-card__status-dot" />
              {live ? 'live' : 'idle'}
            </span>
          </div>
          <div className="ws-conn-card__kind">
            {c.agent && <span className="ws-conn-card__agent">@{c.agent}</span>}
            {c.kind}
          </div>
        </div>
      </div>
      <div className="ws-conn-card__divider" />
      <div className="ws-conn-card__meta">
        <span className="ws-conn-card__sid">{c.id}</span>
        <span className="ws-conn-card__mid-dot">·</span>
        <span>up {c.since}</span>
      </div>
      <div className="ws-conn-card__foot">
        {c.lastTool && <span className="ws-conn-card__tool">{c.lastTool}</span>}
        <span className="ws-conn-card__ago">{c.lastAgo} ago</span>
        <span className="ws-conn-card__spacer" />
        <span className="ws-conn-card__calls">{c.calls} calls</span>
        {c.revocable ? (
          <span className="ws-conn-card__revoke" onClick={() => onRevoke(c.id)}>
            Revoke
          </span>
        ) : (
          <span
            className="ws-conn-card__no-revoke"
            title="Revoking would not cut this client off: auth is off, or it holds the client secret"
          >
            Can't revoke
          </span>
        )}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- notifications

const NOTIF_DOT: Record<string, string> = {
  curator: 'var(--accent)',
  task: 'var(--status-inprogress)',
  mcp: 'var(--status-done)',
  digest: 'var(--accent)',
}

function NotificationsPopover({
  items,
  onClose,
  onMarkAllRead,
  onDismiss,
  onViewActivity,
}: {
  items: Notification[]
  onClose: () => void
  onMarkAllRead: () => void
  onDismiss: (id: string) => void
  onViewActivity: () => void
}) {
  return (
    <div className="ws-notif-scrim" onClick={onClose}>
      <BackCloses onClose={onClose} />
      <div className="ws-notif" onClick={(e) => e.stopPropagation()}>
        <div className="ws-notif__head">
          <span className="ws-notif__title">Notifications</span>
          <span className="ws-notif__markall" onClick={onMarkAllRead}>
            Mark all read
          </span>
          <SheetClose onClose={onClose} />
        </div>
        <div className="ws-notif__list vscroll">
          {items.map((n) => (
            <div key={n.id} className={`ws-notif__row${n.read ? '' : ' ws-notif__row--unread'}`}>
              <span className="ws-notif__dot" style={{ background: NOTIF_DOT[n.kind] ?? 'var(--accent)' }} />
              <div className="ws-notif__body">
                <div className="ws-notif__row-title">{n.title}</div>
                <div className="ws-notif__row-sub">{n.body}</div>
              </div>
              <div className="ws-notif__aside">
                <span className="ws-notif__time">{n.time}</span>
                <span className="ws-notif__x" onClick={() => onDismiss(n.id)}>
                  ×
                </span>
              </div>
            </div>
          ))}
          {items.length === 0 && <div className="ws-notif__empty">You’re all caught up.</div>}
        </div>
        <div className="ws-notif__foot" onClick={onViewActivity}>
          View all activity →
        </div>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- activity / curator

/** The curator's report: each finding opens to the notes or tags it means. */
/** One group of the curator's report: the count, what it means, the items. */
function CuratorGroup({
  n,
  label,
  hint,
  tone,
  total,
  shown,
  children,
}: {
  n: number
  label: string
  hint: string
  tone?: 'warn' | 'info'
  total?: number
  shown?: number
  children?: ReactNode
}) {
  const cls = n === 0 || tone === 'info' ? ' ws-curator__n--ok' : tone === 'warn' ? ' ws-curator__n--warn' : ''
  const rest = (total ?? n) - (shown ?? n)
  return (
    <details className="ws-curator__finding">
      <summary title={hint}>
        <span className={`ws-curator__n${cls}`}>{n}</span>
        <span className="ws-curator__label">{label}</span>
      </summary>
      <div className="ws-curator__hint">{n === 0 ? 'Nothing to do here.' : hint}</div>
      {children}
      {rest > 0 && <div className="ws-curator__more">and {rest} more</div>}
    </details>
  )
}

function CuratorFindings({
  report,
  agents,
  busy,
  onOpenNote,
  onFix,
}: {
  report: CuratorReport
  /** Names a finding can be handed to. */
  agents: string[]
  busy: boolean
  onOpenNote: (path: string) => void
  onFix: (fix: CuratorFix, done: string) => void
}) {
  const [agent, setAgent] = useState('')
  const to = agents.includes(agent) ? agent : (agents[0] ?? '')
  const note = (path: string, title: string) => (
    <button className="ws-curator__note" onClick={() => onOpenNote(path)} title={path}>
      {title || path}
    </button>
  )
  const act = (label: string, fix: CuratorFix, done: string, title?: string) => (
    <button className="ws-curator__act" disabled={busy} onClick={() => onFix(fix, done)} title={title}>
      {label}
    </button>
  )
  // Findings that need reading and a decision go to an agent as a task.
  const hand = (title: string, detail: string, paths: string[]) =>
    to ? act(`Hand to @${to}`, { action: 'handoff', agent: to, title, detail, paths }, `Task handed to @${to}`) : null
  const stem = (p: string) => p.replace(/\.md$/, '').split('/').pop() ?? p
  const plain: [string, string, CuratorReport['untagged']][] = [
    ['Notes without a tag', 'Agents find them by search only.', report.untagged],
    ['Notes with no links', 'Nothing points to them and they point nowhere.', report.orphans],
    ['Stale in the inbox', 'Untouched for two weeks: file or delete.', report.staleInbox],
    ['Folders without a description', 'An _index.md tells agents what the folder is for.', report.undescribedFolders],
  ]
  const skipped = (k: string) => report.skipped?.includes(k)
  return (
    <div className="ws-curator__report">
      {agents.length > 1 && (
        <label className="ws-curator__agent">
          Hand findings to
          <select value={to} onChange={(e) => setAgent(e.target.value)}>
            {agents.map((a) => (
              <option key={a} value={a}>
                @{a}
              </option>
            ))}
          </select>
        </label>
      )}
      <CuratorGroup
        n={report.secrets.count}
        shown={report.secrets.sample.length}
        tone="warn"
        label="Notes that may hold a secret"
        hint="A password, token or key in a note is readable by every agent. Keep only a pointer to where it lives."
      >
        {report.secrets.sample.map((f) => (
          <div key={f.path} className="ws-curator__row">
            {note(f.path, f.title)}
            <span className="ws-curator__detail">
              line {f.line}: {f.text}
              {f.count > 1 ? ` (+${f.count - 1})` : ''}
            </span>
            <div className="ws-curator__acts">
              {hand(
                `Move secrets out of ${f.title || stem(f.path)}`,
                `The curator found ${f.count} line(s) that look like a secret, the first on line ${f.line}. Replace each value with a pointer to where it is kept, and tell the owner to rotate it.`,
                [f.path],
              )}
            </div>
          </div>
        ))}
      </CuratorGroup>
      <CuratorGroup
        n={report.brokenLinks.count}
        shown={report.brokenLinks.sample.length}
        label="Links to notes that do not exist"
        hint="Usually left behind by a rename."
      >
        {report.brokenLinks.sample.map((f) => (
          <div key={f.path + f.link} className="ws-curator__row">
            {note(f.path, f.title)}
            <span className="ws-curator__detail">[[{f.link}]]</span>
            <div className="ws-curator__acts">
              {f.suggest &&
                act(
                  `Point to ${stem(f.suggest)}`,
                  {
                    action: 'fix-link',
                    path: f.path,
                    link: f.link,
                    to: f.suggest,
                  },
                  'Link fixed',
                  f.suggest,
                )}
              {act(
                'Remove link',
                { action: 'remove-link', path: f.path, link: f.link },
                'Link removed',
                'The text stays, the link goes',
              )}
            </div>
          </div>
        ))}
      </CuratorGroup>
      <CuratorGroup
        n={report.unknownStatus.count}
        shown={report.unknownStatus.sample.length}
        label="Tasks with a status vellum does not know"
        hint="They fall out of every task filter. The statuses are backlog, in-progress and done."
      >
        {report.unknownStatus.sample.map((f) => (
          <div key={f.path} className="ws-curator__row">
            {note(f.path, f.title)}
            <span className="ws-curator__detail">{f.status ? `status: ${f.status}` : 'no status'}</span>
            <div className="ws-curator__acts">
              {(['backlog', 'in-progress', 'done'] as const).map((st) => (
                <Fragment key={st}>
                  {act(`Set ${st}`, { action: 'set-status', path: f.path, status: st }, `Status set to ${st}`)}
                </Fragment>
              ))}
            </div>
          </div>
        ))}
      </CuratorGroup>
      <CuratorGroup
        n={report.abandoned.count}
        shown={report.abandoned.sample.length}
        label="Work an agent left behind"
        hint="In progress, but the agent's claim ran out and nobody took the task over."
      >
        {report.abandoned.sample.map((f) => (
          <div key={f.path} className="ws-curator__row">
            {note(f.path, f.title)}
            <span className="ws-curator__detail">was @{f.detail}</span>
            <div className="ws-curator__acts">
              {act(
                'Back to backlog',
                { action: 'set-status', path: f.path, status: 'backlog' },
                'Moved back to backlog',
              )}
            </div>
          </div>
        ))}
      </CuratorGroup>
      <CuratorGroup
        n={report.doneLingering.count}
        shown={report.doneLingering.sample.length}
        label="Done tasks not archived"
        hint="Done and untouched for a month."
      >
        {report.doneLingering.sample.map((f) => (
          <div key={f.path} className="ws-curator__row">
            {note(f.path, f.title)}
            <span className="ws-curator__detail">{f.detail}</span>
            <div className="ws-curator__acts">
              {act('Archive', { action: 'archive', path: f.path }, 'Moved to the archive')}
            </div>
          </div>
        ))}
      </CuratorGroup>
      {!skipped('similar') && (
        <CuratorGroup
          n={report.similar.count}
          shown={report.similar.sample.length}
          label="Notes that say nearly the same"
          hint="Most of their text is shared. Keep one, or say in each how they differ."
        >
          {report.similar.sample.map((f) => (
            <div key={f.a + f.b} className="ws-curator__row">
              {note(f.a, f.aTitle)}
              {note(f.b, f.bTitle)}
              <span className="ws-curator__detail">{f.percent}% the same</span>
              <div className="ws-curator__acts">
                {hand(
                  `Merge ${f.aTitle || stem(f.a)} and ${f.bTitle || stem(f.b)}`,
                  `These two notes share ${f.percent}% of their text. Keep one note with everything that is still true, and fix the links that pointed at the other. Do not delete a note without the owner's word: move the leftover to the archive.`,
                  [f.a, f.b],
                )}
              </div>
            </div>
          ))}
        </CuratorGroup>
      )}
      {!skipped('missingLinks') && (
        <CuratorGroup
          n={report.missingLinks.count}
          shown={report.missingLinks.sample.length}
          label="Notes that name another without linking it"
          hint="The title of one note appears in the text of the other."
        >
          {report.missingLinks.sample.map((f) => (
            <div key={f.path + f.target} className="ws-curator__row">
              {note(f.path, f.title)}
              <span className="ws-curator__detail">mentions</span>
              {note(f.target, f.targetTitle)}
              <div className="ws-curator__acts">
                {act(
                  'Add link',
                  { action: 'add-link', path: f.path, target: f.target },
                  'Link added under Related',
                  'Adds it under a Related heading',
                )}
              </div>
            </div>
          ))}
        </CuratorGroup>
      )}
      <CuratorGroup
        n={report.markers.count}
        shown={report.markers.sample.length}
        label="Notes with an open question"
        hint="TODO, FIXME or (ověřit) left in the text."
      >
        {report.markers.sample.map((f) => (
          <div key={f.path} className="ws-curator__row">
            {note(f.path, f.title)}
            <span className="ws-curator__detail">
              {f.text}
              {f.count > 1 ? ` (+${f.count - 1})` : ''}
            </span>
          </div>
        ))}
      </CuratorGroup>
      {plain.map(([label, hint, f]) => (
        <CuratorGroup key={label} n={f.count} shown={f.sample.length} label={label} hint={hint}>
          {f.sample.map((n) => (
            <Fragment key={n.path}>{note(n.path, n.title)}</Fragment>
          ))}
        </CuratorGroup>
      ))}
      <CuratorGroup
        n={report.tags.variants.length}
        label="Tags written several ways"
        hint="Merging retags the notes' frontmatter. Hashtags inside the text stay as they are."
      >
        {report.tags.variants.map((g) => (
          <div key={g[0].tag} className="ws-curator__tags">
            {g.map((t, i) => (
              <span key={t.tag} className={`ws-curator__tag${i === 0 ? ' ws-curator__tag--keep' : ''}`}>
                #{t.tag} <span className="ws-curator__tag-n">{t.count}</span>
              </span>
            ))}
            {act(
              `Merge into #${g[0].tag}`,
              {
                action: 'merge-tags',
                from: g.slice(1).map((t) => t.tag),
                tag: g[0].tag,
              },
              `Merged into #${g[0].tag}`,
            )}
          </div>
        ))}
      </CuratorGroup>
      <CuratorGroup
        n={report.tags.usedOnce}
        tone="info"
        label={`of ${report.tags.total} tags are on one note only`}
        hint="A tag on one note finds nothing a search would not. Worth keeping only where more notes will follow."
      >
        <div className="ws-curator__tags">
          {report.tags.once.map((t) => (
            <span key={t} className="ws-curator__tag">
              #{t}
            </span>
          ))}
          {report.tags.usedOnce > report.tags.once.length && (
            <span className="ws-curator__more">and {report.tags.usedOnce - report.tags.once.length} more</span>
          )}
        </div>
      </CuratorGroup>
      {report.skipped && report.skipped.length > 0 && (
        <div className="ws-curator__more">
          Similar notes and unlinked mentions are not checked in a vault this large.
        </div>
      )}
    </div>
  )
}

const ACT_DOT: Record<string, string> = {
  tag: 'var(--accent)',
  link: 'var(--accent)',
  organize: 'var(--accent)',
  check: 'var(--accent)',
  summary: 'var(--accent)',
  move: 'var(--accent)',
  archive: 'var(--status-backlog)',
  write: 'var(--status-inprogress)',
  read: 'var(--status-done)',
  search: 'var(--status-done)',
  delete: 'var(--danger)',
  error: 'var(--danger)',
}

function ActivityErrorRow({
  ev,
  onCopy,
}: {
  ev: ActivityEvent
  onCopy: (text: string, label: string) => void
}) {
  const [open, setOpen] = useState(false)
  const json = JSON.stringify(
    {
      id: ev.id,
      level: ev.level ?? 'error',
      tool: ev.tool,
      status: ev.status,
      message: ev.detail,
      actor: ev.actor,
      session: ev.session,
      time: ev.time,
    },
    null,
    2,
  )
  return (
    <div className={`ws-err${open ? ' ws-err--open' : ''}`}>
      <div className="ws-err__head" onClick={() => setOpen((o) => !o)}>
        <span className="ws-activity__dot" style={{ background: 'var(--danger)' }} />
        <div className="ws-err__main">
          <div className="ws-err__tags">
            <span className="ws-err__level">{ev.level ?? 'error'}</span>
            {ev.tool && <span className="ws-err__tool">{ev.tool}</span>}
            {ev.status ? <span className="ws-err__status">{ev.status}</span> : null}
          </div>
          <div className="ws-err__msg">{ev.detail}</div>
          <div className="ws-err__meta">
            {ev.actor} · {ev.session ?? 'server'}
          </div>
        </div>
        <div className="ws-err__aside">
          <span className="ws-activity__time">{ev.time}</span>
          <span className="ws-err__chev">{open ? '▾' : '▸'}</span>
        </div>
      </div>
      {open && (
        <div className="ws-err__body">
          <div className="ws-err__label">Details</div>
          <pre className="ws-err__pre vscroll">{ev.detail}</pre>
          <div className="ws-err__actions">
            <button className="ws-err__export" onClick={() => onCopy(json, 'Error JSON')}>
              ⤓ Export error → JSON
            </button>
            <button
              className="ws-err__fix"
              onClick={() =>
                onCopy(
                  `Fix this vellum MCP error — tool ${ev.tool ?? '?'}, status ${ev.status ?? '?'}: ${ev.detail}`,
                  'Fix prompt',
                )
              }
            >
              ✦ Fix with Claude Code
            </button>
          </div>
        </div>
      )}
    </div>
  )
}

function ActivityDrawer({
  data,
  filter,
  totalNotes,
  search,
  onSearch,
  onFilter,
  onRunCurator,
  agents,
  fixing,
  onFix,
  onClose,
  onOpenNote,
  showToast,
}: {
  agents: string[]
  fixing: boolean
  onFix: (fix: CuratorFix, done: string) => void
  data: ActivityData | null
  filter: 'all' | 'mcp' | 'curator' | 'errors'
  totalNotes: number
  search: string
  onSearch: (q: string) => void
  onFilter: (f: 'all' | 'mcp' | 'curator' | 'errors') => void
  onRunCurator: () => void
  onClose: () => void
  onOpenNote: (path: string) => void
  showToast: (text: string, tone?: 'ok' | 'danger') => void
}) {
  const cur = data?.curator
  const errorCount = data?.errorCount ?? 0
  const q = search.trim().toLowerCase()
  const events = (data?.events ?? []).filter((ev) => {
    if (!q) return true
    return [ev.actor, ev.verb, ev.target, ev.detail, ev.tool].some((s) => s?.toLowerCase().includes(q))
  })
  const copy = (text: string, label: string) => {
    void navigator.clipboard?.writeText(text).then(
      () => showToast(`${label} copied`),
      () => showToast('Copy failed', 'danger'),
    )
  }
  const TABS: [typeof filter, string][] = [
    ['all', 'All'],
    ['mcp', 'MCP'],
    ['curator', 'Curator'],
    ['errors', 'Errors'],
  ]
  return (
    <div className="ws-drawer-scrim" onClick={onClose}>
      <BackCloses onClose={onClose} />
      <div className="ws-drawer ws-drawer--wide vscroll" onClick={(e) => e.stopPropagation()}>
        <div className="ws-drawer__head">
          <div className="ws-drawer__head-row">
            <div>
              <div className="ws-drawer__title">Activity &amp; errors</div>
              <div className="ws-drawer__sub">Curator, client calls and anything that broke in MCP.</div>
            </div>
            <button className="ws-drawer__esc" aria-label="Close" onClick={onClose}>
              <EscMark />
            </button>
          </div>
          <div className="ws-curator">
            <div className="ws-curator__top">
              <div className="ws-curator__avatar">
                <Icon name="sparkle" size={18} />
              </div>
              <div className="ws-curator__id">
                <div className="ws-curator__name-row">
                  <span className="ws-curator__name">Curator</span>
                  <span className={`ws-curator__badge${cur?.enabled ? '' : ' ws-curator__badge--off'}`}>
                    <span className="ws-curator__badge-dot" />
                    {cur?.enabled ? 'on' : 'off'}
                  </span>
                </div>
                <div className="ws-curator__sub">Finds what needs tidying. It changes nothing on its own.</div>
              </div>
              <button className="ws-curator__run" onClick={onRunCurator}>
                Check now
              </button>
            </div>
            <div className="ws-curator__divider" />
            <div className="ws-curator__meta">
              <span>checked {cur?.lastRun && cur.lastRun !== 'never' ? `${cur.lastRun} ago` : 'on open'}</span>
              <span className="ws-curator__mid-dot">·</span>
              <span>{cur?.report?.findings ?? 0} to look at</span>
              <span className="ws-curator__mid-dot">·</span>
              <span>{cur?.watching ?? totalNotes} notes</span>
            </div>
            {cur?.report && (
              <CuratorFindings
                report={cur.report}
                agents={agents}
                busy={fixing}
                onOpenNote={onOpenNote}
                onFix={onFix}
              />
            )}
          </div>
          <div className="ws-activity__search">
            <Icon name="search" size={14} className="ws-activity__search-icon" />
            <input
              className="ws-activity__search-input"
              value={search}
              onChange={(e) => onSearch(e.target.value)}
              placeholder="Search activity, errors, tools…"
            />
            {search && (
              <span className="ws-activity__search-clear" onClick={() => onSearch('')}>
                ×
              </span>
            )}
          </div>
          <div className="ws-segmented ws-activity__filter">
            {TABS.map(([f, label]) => (
              <button
                key={f}
                className={`ws-segmented__item${filter === f ? ' ws-segmented__item--active' : ''}`}
                onClick={() => onFilter(f)}
              >
                {label}
                {f === 'errors' && errorCount > 0 && <span className="ws-activity__err-count">{errorCount}</span>}
              </button>
            ))}
          </div>
        </div>
        <div className="ws-drawer__body ws-activity__timeline">
          {events.map((ev) =>
            ev.isError ? (
              <ActivityErrorRow key={ev.id} ev={ev} onCopy={copy} />
            ) : (
              <div key={ev.id} className={`ws-activity__row${ev.pending ? ' ws-activity__row--pending' : ''}`}>
                <span className="ws-activity__dot" style={{ background: ACT_DOT[ev.kind] ?? 'var(--accent)' }} />
                <div className="ws-activity__main">
                  <div className="ws-activity__line">
                    <span
                      className={`ws-activity__actor${ev.source === 'curator' ? ' ws-activity__actor--curator' : ''}`}
                    >
                      {ev.actor}
                    </span>
                    <span className="ws-activity__verb"> {ev.verb} </span>
                    <span className="ws-activity__target">{ev.target}</span>
                  </div>
                  {ev.detail && <div className="ws-activity__detail">{ev.detail}</div>}
                  {ev.pending && <span className="ws-activity__review">needs review →</span>}
                </div>
                <span className="ws-activity__time">{ev.time}</span>
              </div>
            ),
          )}
          {events.length === 0 && (
            <div className="ws-drawer__empty">
              <div className="ws-drawer__empty-glyph">∅</div>
              <div className="ws-drawer__empty-title">Nothing yet</div>
              <div className="ws-drawer__empty-sub">No activity for this filter.</div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
