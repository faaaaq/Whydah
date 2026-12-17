import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { IconNext, IconPause, IconPlay, IconPrevious, IconRepeat, IconRepeatOne, IconShuffle, IconVolume, IconX } from "./icons.js";
import { api as apiRequest } from "../api.js";

export interface PlayableTrack {
  /** Catalog file id used by the stream endpoint. */
  fileId: string;
  trackId?: string;
  title: string;
  artistName: string;
  albumTitle: string;
  albumId?: string;
  durationMs?: number;
  /** MediaMonkey-compatible 0–100 half-star rating. */
  rating?: number;
  format?: string;
  bitrate?: number;
}

type RepeatMode = "off" | "all" | "one";

interface PlayerState {
  queue: PlayableTrack[];
  index: number;
  playing: boolean;
  shuffle: boolean;
  repeat: RepeatMode;
  volume: number;
  error: string | null;
  loading: boolean;
}

interface PlayerApi extends PlayerState {
  current: PlayableTrack | null;
  /** Signed token for music stream and artwork URLs when cookies are unavailable. */
  streamToken: string | null;
  play(track: PlayableTrack, queue?: PlayableTrack[]): void;
  playQueue(queue: PlayableTrack[], startIndex: number, opts?: { shuffle?: boolean }): void;
  toggle(): void;
  next(): void;
  previous(): void;
  seek(seconds: number): void;
  setVolume(v: number): void;
  toggleShuffle(): void;
  cycleRepeat(): void;
  enqueue(track: PlayableTrack, playNext?: boolean): void;
  removeAt(index: number): void;
  clearQueue(): void;
  /** Stops playback, clears the persisted queue, and dismisses the bar. */
  closePlayer(): void;
  retry(): void;
  updateTrackRating(trackId: string, rating: number): void;
}

const STORAGE_KEY = "whydah-music-player:v1";
const MAX_QUEUE = 500;

function shuffleArray<T>(items: T[]): T[] {
  const copy = [...items];
  for (let i = copy.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [copy[i], copy[j]] = [copy[j]!, copy[i]!];
  }
  return copy;
}

function loadPersisted(): Partial<PlayerState> {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Partial<PlayerState>;
    const queue = Array.isArray(parsed.queue) ? parsed.queue.filter((t) => t && typeof t.fileId === "string").slice(-MAX_QUEUE) : [];
    return {
      queue,
      index: Math.min(Math.max(Number(parsed.index) || 0, 0), Math.max(queue.length - 1, 0)),
      shuffle: !!parsed.shuffle,
      repeat: parsed.repeat === "all" || parsed.repeat === "one" ? parsed.repeat : "off",
      volume: Math.min(1, Math.max(0, Number(parsed.volume ?? 0.8) || 0.8)),
    };
  } catch {
    return {};
  }
}

const MusicPlayerContext = createContext<PlayerApi | null>(null);

export function useMusicPlayer(): PlayerApi {
  const ctx = useContext(MusicPlayerContext);
  if (!ctx) throw new Error("useMusicPlayer must be used inside MusicPlayerProvider");
  return ctx;
}

function streamUrl(track: PlayableTrack, streamToken: string | null): string {
  const id = Math.random().toString(16).slice(2).padEnd(32, "0").slice(0, 32);
  const token = streamToken ? `&stream_token=${encodeURIComponent(streamToken)}` : "";
  return `/api/v1/music/files/${encodeURIComponent(track.fileId)}/stream?stream_id=${id}${token}`;
}

export function MusicPlayerProvider({ children }: { children: ReactNode }) {
  const persisted = useMemo(loadPersisted, []);
  const [state, setState] = useState<PlayerState>({
    queue: persisted.queue ?? [],
    index: persisted.index ?? 0,
    playing: false,
    shuffle: persisted.shuffle ?? false,
    repeat: persisted.repeat ?? "off",
    volume: persisted.volume ?? 0.8,
    error: null,
    loading: false,
  });
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const playerBarRef = useRef<HTMLDivElement | null>(null);
  const current = state.queue[state.index] ?? null;
  const hasCurrent = Boolean(current);
  const [streamToken, setStreamToken] = useState<string | null>(null);
  const streamTokenRef = useRef<string | null>(null);
  const hasStreamToken = streamToken !== null;
  const currentRef = useRef<PlayableTrack | null>(null);
  currentRef.current = current;
  const stateRef = useRef(state);
  stateRef.current = state;

  useEffect(() => {
    try {
      // Closing the player intentionally forgets the queue.
      if (state.queue.length === 0) {
        localStorage.removeItem(STORAGE_KEY);
        return;
      }
      // Small queues persist whole; very large queues persist the current
      // track plus the next 499 entries (restored at index 0) so a "Play all"
      // queue restores onto the track that was playing.
      const windowed = state.queue.length > MAX_QUEUE;
      const queue = windowed
        ? state.queue.slice(Math.max(0, state.index), Math.max(0, state.index) + MAX_QUEUE)
        : state.queue;
      const snapshot = {
        queue,
        index: windowed ? 0 : state.index,
        shuffle: state.shuffle,
        repeat: state.repeat,
        volume: state.volume,
      };
      localStorage.setItem(STORAGE_KEY, JSON.stringify(snapshot));
    } catch {
      /* storage unavailable */
    }
  }, [state.queue, state.index, state.shuffle, state.repeat, state.volume]);

  const playIndex = useCallback((index: number, queue?: PlayableTrack[]): void => {
    setState((prev) => {
      const nextQueue = queue ?? prev.queue;
      if (nextQueue.length === 0) return prev;
      const bounded = Math.min(Math.max(index, 0), nextQueue.length - 1);
      return { ...prev, queue: nextQueue, index: bounded, playing: true, error: null, loading: true };
    });
  }, []);

  const api = useMemo<PlayerApi>(() => {
    const currentTrack = () => stateRef.current.queue[stateRef.current.index] ?? null;
    return {
      ...state,
      current,
      streamToken,
      play(track, queue) {
        const list = queue?.length ? queue : [track];
        const idx = Math.max(0, list.findIndex((item) => item.fileId === track.fileId));
        playIndex(idx, list);
      },
      playQueue(queue, startIndex, opts) {
        if (!queue.length) return;
        if (opts?.shuffle) {
          // Shuffle the entire passed collection: a random track starts and
          // the whole library is in the queue, not only the loaded page.
          const shuffled = shuffleArray(queue);
          setState((prev) => ({ ...prev, queue: shuffled, index: 0, shuffle: true, playing: true, error: null, loading: true }));
          return;
        }
        const start = queue[startIndex] ?? queue[0]!;
        setState((prev) => ({ ...prev, queue, index: Math.max(0, queue.indexOf(start)), playing: true, error: null, loading: true }));
      },
      toggle() {
        if (!currentTrack()) return;
        setState((prev) => ({ ...prev, playing: !prev.playing }));
      },
      next() {
        const s = stateRef.current;
        if (!s.queue.length) return;
        if (s.index + 1 < s.queue.length) {
          setState((prev) => ({ ...prev, index: prev.index + 1, playing: true, error: null, loading: true }));
        } else if (s.repeat === "all") {
          setState((prev) => ({ ...prev, index: 0, playing: true, error: null, loading: true }));
        } else {
          setState((prev) => ({ ...prev, playing: false }));
        }
      },
      previous() {
        const s = stateRef.current;
        const audio = audioRef.current;
        if (audio && audio.currentTime > 3) {
          audio.currentTime = 0;
          return;
        }
        if (s.index > 0) {
          setState((prev) => ({ ...prev, index: prev.index - 1, playing: true, error: null, loading: true }));
        } else {
          audio?.currentTime && (audio.currentTime = 0);
        }
      },
      seek(seconds) {
        const audio = audioRef.current;
        if (audio && Number.isFinite(seconds)) audio.currentTime = Math.max(0, seconds);
      },
      setVolume(v) {
        const clamped = Math.min(1, Math.max(0, v));
        setState((prev) => ({ ...prev, volume: clamped }));
        if (audioRef.current) audioRef.current.volume = clamped;
      },
      toggleShuffle() {
        setState((prev) => {
          if (prev.shuffle) return { ...prev, shuffle: false };
          const currentItem = prev.queue[prev.index];
          if (!currentItem) return { ...prev, shuffle: true };
          const before = prev.queue.slice(0, prev.index + 1);
          const after = shuffleArray(prev.queue.slice(prev.index + 1));
          return { ...prev, shuffle: true, queue: [...before, ...after] };
        });
      },
      cycleRepeat() {
        setState((prev) => ({ ...prev, repeat: prev.repeat === "off" ? "all" : prev.repeat === "all" ? "one" : "off" }));
      },
      enqueue(track, playNext) {
        setState((prev) => {
          if (prev.queue.some((item) => item.fileId === track.fileId)) return prev;
          const queue = [...prev.queue];
          const insertAt = playNext ? Math.min(prev.index + 1, queue.length) : queue.length;
          queue.splice(insertAt, 0, track);
          return { ...prev, queue };
        });
      },
      removeAt(index) {
        setState((prev) => {
          const queue = prev.queue.filter((_, i) => i !== index);
          let nextIndex = prev.index;
          if (index < prev.index) nextIndex = Math.max(0, prev.index - 1);
          else if (index === prev.index) nextIndex = Math.min(prev.index, Math.max(queue.length - 1, 0));
          return { ...prev, queue, index: Math.max(0, nextIndex), current: queue[Math.max(0, nextIndex)] ?? null, playing: queue.length > 0 ? prev.playing : false };
        });
      },
      clearQueue() {
        setState((prev) => ({ ...prev, queue: [], index: 0, playing: false, error: null, loading: false }));
      },
      closePlayer() {
        const audio = audioRef.current;
        if (audio) {
          audio.pause();
          audio.removeAttribute("src");
          audio.load();
        }
        localStorage.removeItem(STORAGE_KEY);
        setState((prev) => ({ ...prev, queue: [], index: 0, playing: false, error: null, loading: false }));
      },
      retry() {
        setState((prev) => ({ ...prev, error: null, loading: true, playing: true }));
        const audio = audioRef.current;
        if (audio && currentTrack()) {
          audio.load();
          void audio.play().catch(() => undefined);
        }
      },
      updateTrackRating(trackId, rating) {
        setState((prev) => ({
          ...prev,
          queue: prev.queue.map((track) => (track.trackId === trackId ? { ...track, rating } : track)),
        }));
      },
    };
  }, [state, current, streamToken, playIndex]);

  // Authorize <audio> requests independently of cookie behavior. API calls can
  // use the channel/session header fallback, but an audio element cannot.
  useEffect(() => {
    if (!hasCurrent) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = async () => {
      try {
        const auth = await apiRequest<{ token: string; expiresAt: number }>("/music/stream-token");
        if (cancelled) return;
        streamTokenRef.current = auth.token;
        setStreamToken(auth.token);
        const delay = Math.max(60_000, Math.min(auth.expiresAt - Date.now() - 5 * 60_000, 6 * 60 * 60 * 1000));
        timer = setTimeout(() => void refresh(), delay);
      } catch {
        if (cancelled) return;
        streamTokenRef.current = null;
        setStreamToken(null);
        setState((prev) => ({ ...prev, playing: false, loading: false, error: "Playback could not be authorized. Sign in again and retry." }));
        timer = setTimeout(() => void refresh(), 30_000);
      }
    };
    void refresh();
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
    };
  }, [hasCurrent]);

  // Load a new source whenever the current file changes.
  useEffect(() => {
    const audio = audioRef.current;
    if (!audio) return;
    if (!current) {
      audio.removeAttribute("src");
      audio.load();
      return;
    }
    if (!streamTokenRef.current) return;
    const url = streamUrl(current, streamTokenRef.current);
    audio.src = url;
    setState((prev) => (prev.error ? { ...prev, error: null } : prev));
    audio.volume = stateRef.current.volume;
    if (stateRef.current.playing) {
      void audio.play().catch((err: unknown) => {
        const name = (err as { name?: string } | null)?.name;
        if (name === "NotAllowedError") {
          setState((prev) => ({ ...prev, playing: false, error: "Playback was blocked by the browser. Press play to start." }));
        } else {
          setState((prev) => ({ ...prev, playing: false, error: "Playback could not start." }));
        }
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [current?.fileId, hasStreamToken]);

  useEffect(() => {
    const audio = audioRef.current;
    if (!audio) return;
    audio.volume = state.volume;
  }, [state.volume]);

  useEffect(() => {
    const audio = audioRef.current;
    if (!audio) return;
    if (state.playing) {
      void audio.play().catch(() => undefined);
    } else {
      audio.pause();
    }
  }, [state.playing, state.loading]);

  const progress = useProgress(audioRef, current);

  // Keep page content clear of the player at every width by measuring the
  // bar instead of guessing wrapped heights in CSS media queries.
  useEffect(() => {
    if (!hasCurrent) {
      document.documentElement.style.removeProperty("--whydah-player-h");
      return;
    }
    const bar = playerBarRef.current;
    if (!bar) return;
    const update = () => {
      const height = Math.ceil(bar.getBoundingClientRect().height);
      if (height > 0) document.documentElement.style.setProperty("--whydah-player-h", `${height}px`);
    };
    update();
    const observer = typeof ResizeObserver !== "undefined" ? new ResizeObserver(update) : null;
    observer?.observe(bar);
    window.addEventListener("resize", update);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", update);
    };
  }, [hasCurrent]);

  return (
    <MusicPlayerContext.Provider value={api}>
      {children}
      <audio
        ref={audioRef}
        preload="metadata"
        onLoadedMetadata={() => setState((prev) => ({ ...prev, loading: false, error: null }))}
        onPlay={() => setState((prev) => ({ ...prev, playing: true, loading: false, error: null }))}
        onPause={() => {
          const audio = audioRef.current;
          if (audio && !audio.ended) setState((prev) => ({ ...prev, playing: false }));
        }}
        onEnded={() => {
          const s = stateRef.current;
          if (s.repeat === "one") {
            const audio = audioRef.current;
            if (audio) {
              audio.currentTime = 0;
              void audio.play().catch(() => undefined);
            }
            return;
          }
          api.next();
        }}
        onError={() => {
          if (!currentRef.current) return;
          setState((prev) => ({ ...prev, playing: false, loading: false, error: "The audio file could not be played. It may be missing or unreadable." }));
        }}
      />
      {current && (
        <div ref={playerBarRef} className="music-player-bar global-music-player" role="region" aria-label="Music player">
          <div className="music-player-now">
            <div className="music-player-title">{current.title}</div>
            <div className="music-player-sub">{current.artistName}{current.albumTitle ? ` · ${current.albumTitle}` : ""}</div>
          </div>
          <div className="music-player-controls">
            <button className={`btn ghost sm player-toggle ${state.shuffle ? "active" : ""}`} onClick={() => api.toggleShuffle()} aria-label="Shuffle" title="Shuffle">
              <IconShuffle size={15} />
            </button>
            <button className="btn ghost sm" onClick={() => api.previous()} aria-label="Previous" title="Previous"><IconPrevious size={15} /></button>
            <button className="btn primary sm" onClick={() => api.toggle()} aria-label={state.playing ? "Pause" : "Play"}>
              {state.playing ? <IconPause size={14} /> : <IconPlay size={14} />}
            </button>
            <button className="btn ghost sm" onClick={() => api.next()} aria-label="Next" title="Next"><IconNext size={15} /></button>
            <button className={`btn ghost sm player-toggle ${state.repeat !== "off" ? "active" : ""}`} onClick={() => api.cycleRepeat()} aria-label="Repeat" title={`Repeat ${state.repeat}`}>
              {state.repeat === "one" ? <IconRepeatOne size={15} /> : <IconRepeat size={15} />}
            </button>
          </div>
          <div className="music-player-progress">
            <span className="small muted">{formatClock(progress.position)}</span>
            <input
              type="range"
              min={0}
              max={Math.max(progress.duration, 1)}
              step={1}
              value={Math.min(progress.position, progress.duration || 0)}
              onChange={(e) => api.seek(Number(e.target.value))}
              aria-label="Seek"
            />
            <span className="small muted">{formatClock(progress.duration)}</span>
          </div>
          <div className="music-player-extra">
            {state.error && (
              <span className="small music-player-error" title={state.error}>
                {state.error}{" "}
                <button className="btn ghost sm" onClick={() => api.retry()}>Retry</button>
              </span>
            )}
            <IconVolume size={15} />
            <input
              type="range"
              min={0}
              max={1}
              step={0.01}
              value={state.volume}
              onChange={(e) => api.setVolume(Number(e.target.value))}
              aria-label="Volume"
              style={{ width: 80 }}
            />
            <span className="small muted">{state.queue.length ? `${state.index + 1}/${state.queue.length}` : ""}</span>
            <button className="btn ghost sm" onClick={() => api.closePlayer()} aria-label="Close player and stop playback" title="Close player"><IconX size={14} /></button>
          </div>
        </div>
      )}
    </MusicPlayerContext.Provider>
  );
}

function useProgress(audioRef: React.RefObject<HTMLAudioElement | null>, current: PlayableTrack | null) {
  const [progress, setProgress] = useState({ position: 0, duration: 0 });
  useEffect(() => {
    const audio = audioRef.current;
    if (!audio) return;
    const update = () => {
      const duration = Number.isFinite(audio.duration) && audio.duration > 0 ? audio.duration : (current?.durationMs ?? 0) / 1000;
      setProgress({ position: audio.currentTime || 0, duration });
    };
    audio.addEventListener("timeupdate", update);
    audio.addEventListener("durationchange", update);
    audio.addEventListener("loadedmetadata", update);
    audio.addEventListener("ended", update);
    update();
    return () => {
      audio.removeEventListener("timeupdate", update);
      audio.removeEventListener("durationchange", update);
      audio.removeEventListener("loadedmetadata", update);
      audio.removeEventListener("ended", update);
    };
  }, [audioRef, current?.fileId, current?.durationMs]);
  return progress;
}

export function formatClock(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return "0:00";
  const total = Math.floor(seconds);
  const mins = Math.floor(total / 60);
  const secs = total % 60;
  return `${mins}:${String(secs).padStart(2, "0")}`;
}
