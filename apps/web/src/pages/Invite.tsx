import { useEffect, useState } from "react";
import { api, setCsrf, useApi } from "../api.js";
import { navigate } from "../App.js";
import { useToast } from "../components/ui.js";
import { AuthFrame } from "./Auth.js";

interface InviteInfo {
  valid: boolean;
  suggestedUsername?: string;
  expiresAt?: number;
}

/** Public setup-link page: the invitee chooses their own username and password. */
export function InvitePage({ token, onSuccess }: { token: string; onSuccess: () => void }) {
  const toast = useToast();
  const info = useApi<InviteInfo>(["invite", token], `/auth/invite/${encodeURIComponent(token)}`);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (info.data?.suggestedUsername && !username) setUsername(info.data.suggestedUsername);
  }, [info.data, username]);

  if (info.isLoading) return <AuthFrame title="Loading…" sub="Checking your setup link."><span className="spinner" /></AuthFrame>;
  if (!info.data?.valid) {
    return (
      <AuthFrame title="Link expired" sub="This setup link is no longer valid.">
        <p className="small muted">Ask your Whydah administrator for a fresh link.</p>
        <button className="btn" style={{ marginTop: 12 }} onClick={() => window.location.assign("/")}>Go to sign in</button>
      </AuthFrame>
    );
  }

  const submit = async () => {
    setError(null);
    if (username.trim().length < 3) return setError("Username must be at least 3 characters.");
    if (password.length < 8) return setError("Password must be at least 8 characters.");
    if (password !== confirm) return setError("Passwords do not match.");
    setBusy(true);
    try {
      const res = await api<{ csrfToken: string; sessionToken?: string }>(`/auth/invite/${encodeURIComponent(token)}`, {
        method: "POST",
        body: { username: username.trim(), password },
      });
      if (res.sessionToken) localStorage.setItem("whydah-session-fallback", res.sessionToken);
      setCsrf(res.csrfToken);
      toast("ok", "Account ready");
      navigate("/");
      onSuccess();
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <AuthFrame title="Set up your account" sub="Choose the username and password you will use to sign in to Whydah.">
      <form
        onSubmit={(event) => {
          event.preventDefault();
          void submit();
        }}
      >
        <div className="field">
          <label htmlFor="invite-username">Username</label>
          <input
            id="invite-username"
            className="input"
            autoFocus
            autoComplete="username"
            value={username}
            onChange={(event) => setUsername(event.target.value)}
          />
          <span className="hint">3–64 characters: letters, digits, dot, dash or underscore.</span>
        </div>
        <div className="field">
          <label htmlFor="invite-password">Password</label>
          <input
            id="invite-password"
            className="input"
            type="password"
            autoComplete="new-password"
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        </div>
        <div className="field">
          <label htmlFor="invite-confirm">Confirm password</label>
          <input
            id="invite-confirm"
            className="input"
            type="password"
            autoComplete="new-password"
            value={confirm}
            onChange={(event) => setConfirm(event.target.value)}
          />
        </div>
        {info.data.expiresAt && (
          <p className="hint" style={{ marginTop: -6, marginBottom: 12 }}>
            This link expires {new Date(info.data.expiresAt).toLocaleString()}.
          </p>
        )}
        {error && <div className="small" style={{ color: "var(--danger)", marginBottom: 12 }}>{error}</div>}
        <button className="btn primary" style={{ width: "100%", justifyContent: "center" }} disabled={busy || !username || !password || !confirm}>
          {busy ? "Preparing your account…" : "Create account"}
        </button>
      </form>
    </AuthFrame>
  );
}
