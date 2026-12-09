import { useEffect, useState } from "react";
import { api, setCsrf } from "../api.js";
import { useToast } from "../components/ui.js";

export function AuthFrame({
  title,
  sub,
  children,
  wide,
}: {
  title: string;
  sub: string;
  children: React.ReactNode;
  wide?: boolean;
}) {
  return (
    <div style={{ minHeight: "100%", display: "grid", placeItems: "center", padding: 24 }}>
      <div style={{ width: wide ? 520 : 380, maxWidth: "100%" }}>
        <div className="row" style={{ gap: 10, marginBottom: 24 }}>
          <svg width="30" height="30" viewBox="0 0 32 32" aria-hidden="true">
            <rect width="32" height="32" rx="7" fill="var(--surface-2)" />
            <path d="M8 22 L13 9 L17 18 L20 12 L24 22" stroke="var(--accent)" strokeWidth="2.4" fill="none" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
          <div>
            <div style={{ fontWeight: 650, fontSize: 18, letterSpacing: "0.01em" }}>Whydah</div>
            <div className="small dim">Unified media management</div>
          </div>
        </div>
        <div className="panel">
          <div className="panel-body" style={{ padding: 24 }}>
            <h2 style={{ fontSize: 17, marginBottom: 4 }}>{title}</h2>
            <p className="small muted" style={{ marginBottom: 20 }}>{sub}</p>
            {children}
          </div>
        </div>
      </div>
    </div>
  );
}

export function LoginPage({ onSuccess, oidcEnabled, oidcLabel }: { onSuccess: () => void; oidcEnabled?: boolean; oidcLabel?: string }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(() => {
    const oidcError = new URLSearchParams(window.location.search).get("oidc_error");
    return oidcError ? `Single sign-on failed: ${oidcError}` : null;
  });
  const [busy, setBusy] = useState(false);
  return (
    <AuthFrame title="Sign in" sub="Enter your Whydah credentials.">
      <form
        onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true);
          setError(null);
          try {
            const res = await api<{ csrfToken: string; sessionToken?: string }>("/auth/login", { method: "POST", body: { username, password } });
            if (res.sessionToken) {
              // Fallback for embedded browsers that do not persist Set-Cookie:
              // send the session as a header on every request instead.
              localStorage.setItem("whydah-session-fallback", res.sessionToken);
            }
            setCsrf(res.csrfToken);
            onSuccess();
          } catch (err) {
            setError((err as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      >
        <div className="field">
          <label htmlFor="username">Username</label>
          <input id="username" className="input" autoFocus autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} />
        </div>
        <div className="field">
          <label htmlFor="password">Password</label>
          <input id="password" className="input" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
        </div>
        {error && <div className="small" style={{ color: "var(--danger)", marginBottom: 12 }}>{error}</div>}
        <button className="btn primary" style={{ width: "100%", justifyContent: "center" }} disabled={busy || !username || !password}>
          {busy ? "Signing in…" : "Sign in"}
        </button>
        {oidcEnabled && (
          <>
            <div className="row small dim" style={{ gap: 8, margin: "14px 0" }}>
              <span style={{ flex: 1, height: 1, background: "var(--border)" }} />
              or
              <span style={{ flex: 1, height: 1, background: "var(--border)" }} />
            </div>
            <a className="btn" href="/api/v1/auth/oidc/login" style={{ width: "100%", justifyContent: "center" }}>
              {oidcLabel || "Sign in with single sign-on"}
            </a>
          </>
        )}
      </form>
    </AuthFrame>
  );
}

interface SetupModule {
  id: string;
  name: string;
  description: string;
  kind: string;
  dependsOn: string[];
  available: boolean;
  enabled: boolean;
  selectable: boolean;
  lockReason: string | null;
}

/** Keep dependency selections consistent when a module is toggled. */
function applyToggle(
  id: string,
  next: boolean,
  modules: SetupModule[],
  current: Record<string, boolean>,
): Record<string, boolean> {
  const state = { ...current, [id]: next };
  if (next) {
    const queue = [id];
    while (queue.length) {
      const currentId = queue.pop()!;
      const module = modules.find((entry) => entry.id === currentId);
      for (const dependency of module?.dependsOn ?? []) {
        if (dependency === "core" || state[dependency]) continue;
        const dependencyModule = modules.find((entry) => entry.id === dependency);
        if (dependencyModule?.selectable) state[dependency] = true;
        queue.push(dependency);
      }
    }
  } else {
    let changed = true;
    while (changed) {
      changed = false;
      for (const module of modules) {
        if (state[module.id] && module.dependsOn.some((dependency) => dependency !== "core" && !state[dependency])) {
          state[module.id] = false;
          changed = true;
        }
      }
    }
  }
  return state;
}

export function SetupPage({ onSuccess }: { onSuccess: () => void }) {
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [modules, setModules] = useState<SetupModule[] | null>(null);
  const [moduleError, setModuleError] = useState(false);
  const [selected, setSelected] = useState<Record<string, boolean>>({});
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const toast = useToast();
  const valid = username.length >= 3 && password.length >= 8 && password === confirm;

  useEffect(() => {
    let cancelled = false;
    api<{ modules: SetupModule[] }>("/auth/setup/modules")
      .then((res) => {
        if (cancelled) return;
        setModules(res.modules);
        setSelected(Object.fromEntries(res.modules.map((module) => [module.id, module.enabled])));
      })
      .catch(() => {
        if (!cancelled) setModuleError(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const selectable = (modules ?? []).filter((module) => module.selectable);
  const modulesDirty = selectable.some((module) => !!selected[module.id] !== module.enabled);

  return (
    <AuthFrame
      wide
      title="Welcome to Whydah"
      sub="Create the administrator account and choose which modules this instance should run."
    >
      <form
        onSubmit={async (e) => {
          e.preventDefault();
          if (!valid) return;
          setBusy(true);
          setError(null);
          try {
            const choices = Object.fromEntries(selectable.map((module) => [module.id, !!selected[module.id]]));
            const res = await api<{ csrfToken: string }>("/auth/setup", {
              method: "POST",
              body: { username, password, ...(selectable.length ? { modules: choices } : {}) },
            });
            setCsrf(res.csrfToken);
            toast(
              "ok",
              modulesDirty ? "Administrator account created — restart Whydah to apply module changes" : "Administrator account created",
            );
            onSuccess();
          } catch (err) {
            setError((err as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      >
        <div className="field">
          <label htmlFor="u">Username</label>
          <input id="u" className="input" autoFocus autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} />
        </div>
        <div className="field">
          <label htmlFor="p">Password</label>
          <input id="p" className="input" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          <span className="hint">At least 8 characters.</span>
        </div>
        <div className="field">
          <label htmlFor="c">Confirm password</label>
          <input id="c" className="input" type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
          {confirm && password !== confirm && <span className="hint" style={{ color: "var(--danger)" }}>Passwords do not match.</span>}
        </div>

        <div className="field" style={{ marginTop: 20 }}>
          <label>Modules</label>
          <span className="hint" style={{ marginBottom: 6 }}>
            Core is always on; embedded engines and VPN come from the container image. Feature module choices are saved now and take effect after Whydah restarts; you can change them later in Settings → Modules.
          </span>
          {moduleError ? (
            <span className="small muted">Module options are unavailable right now — the deployment defaults will be used.</span>
          ) : !modules ? (
            <span className="small muted">Loading module options…</span>
          ) : (
            <div className="stack" style={{ gap: 0 }}>
              {modules
                .filter((module) => module.kind !== "core")
                .map((module) => (
                  <label
                    key={module.id}
                    className="row"
                    style={{
                      alignItems: "flex-start",
                      gap: 10,
                      padding: "8px 0",
                      borderTop: "1px solid var(--border)",
                      cursor: module.selectable ? "pointer" : "not-allowed",
                      opacity: module.selectable ? 1 : 0.6,
                    }}
                  >
                    <input
                      type="checkbox"
                      checked={!!selected[module.id]}
                      disabled={!module.selectable || busy}
                      onChange={(e) => setSelected((prev) => applyToggle(module.id, e.target.checked, modules, prev))}
                      style={{ marginTop: 3 }}
                    />
                    <span style={{ flex: 1 }}>
                      <span className="row" style={{ gap: 6, alignItems: "center" }}>
                        <strong className="small">{module.name}</strong>
                        {!module.selectable && module.lockReason && <span className="small dim">· {module.lockReason}</span>}
                      </span>
                      <span className="small muted" style={{ display: "block", marginTop: 2 }}>{module.description}</span>
                    </span>
                  </label>
                ))}
            </div>
          )}
          {modulesDirty && (
            <span className="hint" style={{ color: "var(--warn)" }}>
              Restart the Whydah container after setup to apply these module changes.
            </span>
          )}
        </div>

        {error && <div className="small" style={{ color: "var(--danger)", marginBottom: 12 }}>{error}</div>}
        <button className="btn primary" style={{ width: "100%", justifyContent: "center", marginTop: 16 }} disabled={!valid || busy}>
          {busy ? "Creating account…" : "Create account"}
        </button>
      </form>
    </AuthFrame>
  );
}
