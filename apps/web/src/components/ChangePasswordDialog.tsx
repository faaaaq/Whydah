import { useState, type FormEvent } from "react";
import { api, duringAuthTransition, setCsrf } from "../api.js";
import { Modal, useToast } from "./ui.js";

/**
 * Self-service password change. The server revokes every session on a password
 * change, so this signs straight back in with the new password instead of
 * leaving the person staring at the login page.
 */
export function ChangePasswordDialog({ username, onClose }: { username: string; onClose: () => void }) {
  const toast = useToast();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const mismatch = confirm.length > 0 && confirm !== next;

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy) return;
    if (next.length < 8) return setError("The new password must be at least 8 characters.");
    if (next !== confirm) return setError("The two new passwords don't match.");
    setBusy(true);
    setError("");
    try {
      await duringAuthTransition(async () => {
        await api("/auth/password", { method: "POST", body: { current, next } });
        const session = await api<{ csrfToken: string; sessionToken?: string }>("/auth/login", { method: "POST", body: { username, password: next } });
        if (session.sessionToken) localStorage.setItem("whydah-session-fallback", session.sessionToken);
        setCsrf(session.csrfToken);
      });
      toast("ok", "Password changed");
      onClose();
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      title="Change password"
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose} disabled={busy}>Cancel</button>
          <button className="btn primary" type="submit" form="change-password-form" disabled={busy || !current || next.length < 8 || mismatch}>
            {busy ? "Changing…" : "Change password"}
          </button>
        </>
      }
    >
      <form id="change-password-form" className="col" style={{ gap: 12 }} onSubmit={(event) => void submit(event)}>
        <p className="small muted" style={{ margin: 0 }}>
          Changing your password signs out every other device signed in as {username}.
        </p>
        <div className="field">
          <label htmlFor="password-current">Current password</label>
          <input id="password-current" className="input" type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} autoFocus required />
        </div>
        <div className="field">
          <label htmlFor="password-new">New password</label>
          <input id="password-new" className="input" type="password" autoComplete="new-password" minLength={8} value={next} onChange={(e) => setNext(e.target.value)} required />
          <span className="hint">At least 8 characters.</span>
        </div>
        <div className="field">
          <label htmlFor="password-confirm">Repeat new password</label>
          <input
            id="password-confirm"
            className="input"
            type="password"
            autoComplete="new-password"
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
            aria-invalid={mismatch}
            required
          />
          {mismatch && <span className="small" style={{ color: "var(--danger)" }}>The passwords don't match yet.</span>}
        </div>
        {error && <div className="small" role="alert" style={{ color: "var(--danger)" }}>{error}</div>}
      </form>
    </Modal>
  );
}
