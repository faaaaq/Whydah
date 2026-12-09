import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { formatRelative } from "../api.js";

// ── Toasts ──────────────────────────────────────────────────────────────────

type Toast = { id: number; kind: "info" | "ok" | "error"; message: string };
const ToastContext = createContext<(kind: Toast["kind"], message: string) => void>(() => undefined);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const push = useCallback((kind: Toast["kind"], message: string) => {
    const id = Date.now() + Math.random();
    setToasts((t) => [...t, { id, kind, message }]);
    setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), 6000);
  }, []);
  return (
    <ToastContext.Provider value={push}>
      {children}
      <div className="toast-stack" role="status" aria-live="polite">
        {toasts.map((t) => (
          <div key={t.id} className={`toast ${t.kind}`} onClick={() => setToasts((x) => x.filter((y) => y.id !== t.id))}>
            {t.message}
          </div>
        ))}
      </div>
    </ToastContext.Provider>
  );
}

export const useToast = () => useContext(ToastContext);

// ── Layout primitives ──────────────────────────────────────────────────────

export function PageHead({ title, sub, actions }: { title: ReactNode; sub?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="page-head">
      <div className="col">
        <h1 className="page-title">{title}</h1>
        {sub && <div className="page-sub">{sub}</div>}
      </div>
      {actions && <div className="row page-head-actions">{actions}</div>}
    </div>
  );
}

export function Panel({
  title,
  actions,
  children,
  flush,
  className,
}: {
  title?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  flush?: boolean;
  className?: string;
}) {
  return (
    <section className={`panel ${className ?? ""}`}>
      {(title || actions) && (
        <header className="panel-head">
          <span className="panel-title">{title}</span>
          <div className="spacer" />
          {actions}
        </header>
      )}
      <div className={`panel-body ${flush ? "flush" : ""}`}>{children}</div>
    </section>
  );
}

export function Stat({ label, value, detail, tone }: { label: string; value: ReactNode; detail?: ReactNode; tone?: "ok" | "warn" | "danger" }) {
  return (
    <div className="panel stat">
      <div className="stat-label">{label}</div>
      <div className="stat-value" style={tone ? { color: `var(--${tone})` } : undefined}>
        {value}
      </div>
      {detail && <div className="stat-detail">{detail}</div>}
    </div>
  );
}

export function Badge({ children, tone }: { children: ReactNode; tone?: "ok" | "warn" | "danger" | "info" | "accent" }) {
  return <span className={`badge ${tone ?? ""}`}>{children}</span>;
}

export function StatusDot({ tone, label }: { tone: "ok" | "warn" | "danger" | "accent" | "idle"; label?: string }) {
  return (
    <span className="row" title={label}>
      <span className={`dot ${tone === "idle" ? "" : tone}`} />
      {label && <span className="small muted">{label}</span>}
    </span>
  );
}

export function Progress({ value, tone }: { value: number; tone?: "warn" | "danger" }) {
  return (
    <div className={`progress ${tone ?? ""}`}>
      <span style={{ width: `${Math.round(Math.min(1, Math.max(0, value)) * 100)}%` }} />
    </div>
  );
}

export function Empty({ title, children, action }: { title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty">
      <h3>{title}</h3>
      {children && <p>{children}</p>}
      {action && <div style={{ marginTop: 16 }}>{action}</div>}
    </div>
  );
}

export function Spinner() {
  return <span className="spinner" />;
}

export function Loading({ rows = 3 }: { rows?: number }) {
  return (
    <div className="col" style={{ gap: 8, padding: 16 }}>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="skeleton" style={{ height: 28, width: `${90 - i * 12}%` }} />
      ))}
    </div>
  );
}

// ── Modal ──────────────────────────────────────────────────────────────────

export function Modal({
  title,
  children,
  onClose,
  footer,
  wide,
}: {
  title: ReactNode;
  children: ReactNode;
  onClose: () => void;
  footer?: ReactNode;
  wide?: boolean;
}) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  return (
    <div className="modal-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className={`modal ${wide ? "wide" : ""}`} role="dialog" aria-modal="true">
        <div className="modal-head">
          <h2 style={{ fontSize: 16 }}>{title}</h2>
          <div className="spacer" />
          <button className="btn ghost icon" onClick={onClose} aria-label="Close">
            ×
          </button>
        </div>
        <div className="modal-body">{children}</div>
        {footer && <div className="modal-foot">{footer}</div>}
      </div>
    </div>
  );
}

// ── Tabs ───────────────────────────────────────────────────────────────────

export function Tabs<T extends string>({ tabs, value, onChange }: { tabs: { id: T; label: string }[]; value: T; onChange: (v: T) => void }) {
  return (
    <div className="tabs" role="tablist">
      {tabs.map((t) => (
        <button key={t.id} role="tab" aria-selected={value === t.id} className={`tab ${value === t.id ? "active" : ""}`} onClick={() => onChange(t.id)}>
          {t.label}
        </button>
      ))}
    </div>
  );
}

// ── Reasons (explainability) ───────────────────────────────────────────────

const MARKS = { pass: "✓", fail: "✕", info: "•", skip: "–" } as const;

export function Reasons({ reasons }: { reasons: { rule: string; status: keyof typeof MARKS; detail: string; scoreDelta?: number }[] }) {
  return (
    <div className="reasons">
      {reasons.map((r, i) => (
        <div key={i} className={`reason ${r.status}`}>
          <span className="mark">{MARKS[r.status]}</span>
          <span>
            <strong style={{ fontWeight: 600 }}>{r.rule}</strong>
            <span className="muted"> — {r.detail}</span>
          </span>
        </div>
      ))}
    </div>
  );
}

// ── Confirm dialog ─────────────────────────────────────────────────────────

export function ConfirmDialog({
  title,
  message,
  confirmLabel = "Confirm",
  danger,
  secondaryLabel,
  secondaryDanger,
  onSecondary,
  onConfirm,
  onCancel,
}: {
  title: string;
  message: ReactNode;
  confirmLabel?: string;
  danger?: boolean;
  /** Optional third action, shown between Cancel and the primary confirmation. */
  secondaryLabel?: string;
  secondaryDanger?: boolean;
  onSecondary?: () => void;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  return (
    <Modal
      title={title}
      onClose={onCancel}
      footer={
        <>
          <button className="btn" onClick={onCancel}>
            Cancel
          </button>
          {secondaryLabel && onSecondary && (
            <button className={`btn ${secondaryDanger ? "danger" : ""}`} onClick={onSecondary}>
              {secondaryLabel}
            </button>
          )}
          <button className={`btn ${danger ? "danger" : "primary"}`} onClick={onConfirm}>
            {confirmLabel}
          </button>
        </>
      }
    >
      <div style={{ fontSize: 14 }}>{message}</div>
    </Modal>
  );
}

export function TimeAgo({ ts }: { ts: number | null | undefined }) {
  return <span title={ts ? new Date(ts).toLocaleString() : undefined}>{formatRelative(ts)}</span>;
}

/** Debounced value helper for search inputs. */
export function useDebounced<T>(value: T, ms = 250): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setDebounced(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return useMemo(() => debounced, [debounced]);
}
