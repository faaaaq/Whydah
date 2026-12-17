import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { formatRelative } from "../api.js";
import { IconCheck, IconInfo, IconX } from "./icons.js";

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

export function PageHead({ title, sub, actions, eyebrow }: { title: ReactNode; sub?: ReactNode; actions?: ReactNode; eyebrow?: ReactNode }) {
  return (
    <div className="page-head">
      <div className="col">
        {eyebrow && <div className="page-eyebrow">{eyebrow}</div>}
        <h1 className="page-title">{title}</h1>
        {sub && <div className="page-sub">{sub}</div>}
      </div>
      {actions && <div className="row page-head-actions">{actions}</div>}
    </div>
  );
}

export function Toolbar({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={`toolbar ${className ?? ""}`}>{children}</div>;
}

export function SegmentedControl<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: { id: T; label: string; icon?: ReactNode; title?: string }[];
  value: T;
  onChange: (value: T) => void;
}) {
  return (
    <div className="segmented" role="group" aria-label={label}>
      {options.map((option) => (
        <button
          key={option.id}
          type="button"
          className={`segment ${value === option.id ? "active" : ""}`}
          aria-pressed={value === option.id}
          title={option.title ?? option.label}
          onClick={() => onChange(option.id)}
        >
          {option.icon}
          <span>{option.label}</span>
        </button>
      ))}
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

const dialogStack: symbol[] = [];
let bodyOverflowBeforeModal = "";

function focusableElements(node: HTMLElement): HTMLElement[] {
  return [...node.querySelectorAll<HTMLElement>(
    'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
  )].filter((element) => element.getAttribute("aria-hidden") !== "true");
}

export function Modal({
  title,
  children,
  onClose,
  footer,
  wide,
  className,
}: {
  title: ReactNode;
  children: ReactNode;
  onClose: () => void;
  footer?: ReactNode;
  wide?: boolean;
  className?: string;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const titleId = useId();
  const token = useRef(Symbol("modal"));
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    const dialogToken = token.current;
    const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    if (dialogStack.length === 0) bodyOverflowBeforeModal = document.body.style.overflow;
    dialogStack.push(dialogToken);
    document.body.style.overflow = "hidden";

    const dialog = dialogRef.current;
    const initialFocus = dialog?.querySelector<HTMLElement>("[data-autofocus]")
      ?? dialog?.querySelector<HTMLElement>("input:not([disabled]), select:not([disabled]), textarea:not([disabled])")
      ?? focusableElements(dialog ?? document.body)[0]
      ?? dialog;
    initialFocus?.focus();

    const onKey = (event: KeyboardEvent) => {
      if (dialogStack[dialogStack.length - 1] !== dialogToken || !dialog) return;
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopImmediatePropagation();
        onCloseRef.current();
        return;
      }
      if (event.key !== "Tab") return;
      const focusable = focusableElements(dialog);
      if (focusable.length === 0) {
        event.preventDefault();
        dialog.focus();
        return;
      }
      const first = focusable[0]!;
      const last = focusable[focusable.length - 1]!;
      if (event.shiftKey && (document.activeElement === first || document.activeElement === dialog)) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && (document.activeElement === last || document.activeElement === dialog)) {
        event.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKey, true);
    return () => {
      document.removeEventListener("keydown", onKey, true);
      const index = dialogStack.lastIndexOf(dialogToken);
      if (index >= 0) dialogStack.splice(index, 1);
      if (dialogStack.length === 0) document.body.style.overflow = bodyOverflowBeforeModal;
      if (previousFocus?.isConnected) previousFocus.focus();
    };
  }, []);

  return (
    <div
      className="modal-backdrop"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget && dialogStack[dialogStack.length - 1] === token.current) onClose();
      }}
    >
      <div ref={dialogRef} className={`modal ${wide ? "wide" : ""} ${className ?? ""}`} role="dialog" aria-modal="true" aria-labelledby={titleId} tabIndex={-1}>
        <div className="modal-head">
          <h2 id={titleId}>{title}</h2>
          <div className="spacer" />
          <button className="btn ghost icon" onClick={onClose} aria-label="Close">
            <IconX size={17} />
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
    <div
      className="tabs"
      role="tablist"
      onKeyDown={(event) => {
        if (event.key !== "ArrowLeft" && event.key !== "ArrowRight" && event.key !== "Home" && event.key !== "End") return;
        event.preventDefault();
        const index = tabs.findIndex((tab) => tab.id === value);
        const nextIndex = event.key === "Home"
          ? 0
          : event.key === "End"
            ? tabs.length - 1
            : (index + (event.key === "ArrowRight" ? 1 : -1) + tabs.length) % tabs.length;
        const next = tabs[nextIndex];
        if (!next) return;
        onChange(next.id);
        const buttons = event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]');
        buttons[nextIndex]?.focus();
      }}
    >
      {tabs.map((t) => (
        <button
          key={t.id}
          role="tab"
          aria-selected={value === t.id}
          tabIndex={value === t.id ? 0 : -1}
          className={`tab ${value === t.id ? "active" : ""}`}
          onClick={() => onChange(t.id)}
        >
          {t.label}
        </button>
      ))}
    </div>
  );
}

// ── Reasons (explainability) ───────────────────────────────────────────────

type ReasonStatus = "pass" | "fail" | "info" | "skip";

function ReasonMark({ status }: { status: ReasonStatus }) {
  if (status === "pass") return <IconCheck size={14} />;
  if (status === "fail") return <IconX size={14} />;
  if (status === "info") return <IconInfo size={14} />;
  return <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true"><path d="M5 12h14" /></svg>;
}

export function Reasons({ reasons }: { reasons: { rule: string; status: ReasonStatus; detail: string; scoreDelta?: number }[] }) {
  return (
    <div className="reasons">
      {reasons.map((r, i) => (
        <div key={i} className={`reason ${r.status}`}>
          <span className="mark"><ReasonMark status={r.status} /></span>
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
      <div className="dialog-copy">{message}</div>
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
