import { useEffect } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconPlus } from "./icons.js";
import { Badge, Loading, Panel, useToast } from "./ui.js";

interface TidalStatus {
  available: boolean;
  loggedIn: boolean;
  tokenPresent: boolean;
  quality: string;
  verificationState: string;
  verifiedAt?: number;
  detail?: string;
  login?: { phase: string; result?: string; error?: string; lines: string[] };
}

/** TIDAL account connection and quality, shared by Settings → Music and Music → Discover. */
export function TidalSettings() {
  const toast = useToast();
  const tidal = useApi<TidalStatus>(["music", "tidal"], "/music/tidal/status");
  const tidalLogin = useApi<{ login: { phase: string; result?: string; error?: string; lines: string[] } }>(
    ["music", "tidal-login"],
    tidal.data && !tidal.data.loggedIn ? "/music/tidal/login" : null,
    { refetchInterval: 3000 },
  );
  const startTidal = useMutate(() => api("/music/tidal/login", { method: "POST", body: {} }), {
    invalidate: [["music", "tidal-login"]],
    onSuccess: () => {
      void tidalLogin.refetch();
      toast("ok", "Open the TIDAL link and enter the code");
    },
    onError: (e) => toast("error", e.message),
  });
  const disconnectTidal = useMutate(() => api("/music/tidal/disconnect", { method: "POST", body: {} }), {
    invalidate: [["music", "tidal"], ["music", "tidal-login"]],
    onSuccess: () => toast("ok", "TIDAL disconnected"),
    onError: (e) => toast("error", e.message),
  });
  const setQuality = useMutate((quality: string) => api("/music/tidal/quality", { method: "POST", body: { quality } }), {
    invalidate: [["music", "tidal"], ["music", "preferences"]],
    onError: (e) => toast("error", e.message),
  });

  const loginState = tidalLogin.data?.login ?? tidal.data?.login;
  useEffect(() => {
    if (loginState?.phase === "done" && loginState.result === "success") {
      void tidal.refetch();
    }
  }, [loginState?.phase, loginState?.result, tidal]);

  return (
    <Panel
      title="TIDAL source"
      actions={
        <div className="row" style={{ gap: 8 }}>
          <Badge tone={tidal.data?.loggedIn ? "ok" : tidal.data?.tokenPresent ? "warn" : undefined}>
            {tidal.data?.loggedIn ? "Connected" : tidal.data?.tokenPresent ? "Session needs verification" : "Not connected"}
          </Badge>
          {tidal.data?.tokenPresent && (
            <button className="btn sm" disabled={disconnectTidal.isPending} onClick={() => disconnectTidal.mutate(undefined)}>
              Disconnect
            </button>
          )}
        </div>
      }
    >
      {tidal.isLoading ? (
        <Loading rows={1} />
      ) : tidal.isError ? (
        <div className="small" style={{ color: "var(--danger)" }}>TIDAL status could not be loaded. Try refreshing the page.</div>
      ) : (
        <div className="col" style={{ gap: 10 }}>
          <div className="small muted">
            {tidal.data?.detail ?? "TIDAL is the primary download source; YouTube is the fallback. Connect the TIDAL account used for downloads."}
          </div>
          {tidal.data?.loggedIn && (
            <div className="small">
              TIDAL is connected{tidal.data.verifiedAt ? ` and verified (${new Date(tidal.data.verifiedAt).toLocaleString()})` : ""}.
            </div>
          )}
          <div className="row" style={{ gap: 10, flexWrap: "wrap", alignItems: "center" }}>
            <label className="small">Quality</label>
            <select
              className="select"
              value={tidal.data?.quality ?? "HI_RES_LOSSLESS"}
              onChange={(e) => setQuality.mutate(e.target.value)}
              style={{ width: 190 }}
            >
              <option value="HI_RES_LOSSLESS">Hi-Res Lossless</option>
              <option value="LOSSLESS">Lossless</option>
              <option value="HIGH">High</option>
              <option value="LOW">Low</option>
            </select>
            {!tidal.data?.loggedIn && (
              <button className="btn primary sm" disabled={startTidal.isPending} onClick={() => startTidal.mutate(undefined)}>
                <IconPlus size={13} /> {startTidal.isPending ? "Starting…" : "Connect TIDAL"}
              </button>
            )}
          </div>
          {!tidal.data?.loggedIn && (!loginState || loginState.phase === "idle") && (
            <div className="small muted">
              Press <strong>Connect TIDAL</strong>: Whydah asks TIDAL for a device code, then shows a link to open and a short code to enter on TIDAL's page.
            </div>
          )}
          {loginState && loginState.phase !== "idle" && (
            <div className="panel" style={{ padding: 12, background: "var(--surface-2)" }}>
              {loginState.phase === "waiting" && <div className="small">Waiting for TIDAL authorization… Open the link and enter the code:</div>}
              {loginState.phase === "done" && loginState.result === "success" && <div className="small">TIDAL connected. Verifying the session…</div>}
              {loginState.phase === "done" && loginState.result !== "success" && (
                <div className="small" style={{ color: "var(--danger)" }}>{loginState.error ?? "TIDAL login did not complete."}</div>
              )}
              {(loginState.lines ?? []).map((line, index) => {
                const open = /^Open:\s*(\S+)$/.exec(line);
                if (open) {
                  const href = /^https?:\/\//i.test(open[1]!) ? open[1]! : `https://${open[1]!}`;
                  return (
                    <div key={index} className="small" style={{ marginTop: 4 }}>
                      Open:{" "}
                      <a href={href} target="_blank" rel="noreferrer" className="mono" style={{ wordBreak: "break-all" }}>{href}</a>
                    </div>
                  );
                }
                const isCode = /^Code:\s*/i.test(line);
                return (
                  <div key={index} className="small mono" style={{ marginTop: 4, wordBreak: "break-all", fontWeight: isCode ? 650 : undefined, fontSize: isCode ? 16 : undefined }}>
                    {line}
                  </div>
                );
              })}
            </div>
          )}
          {!tidal.data?.loggedIn && (
            <div className="small muted">
              Until TIDAL is connected, downloads use the YouTube fallback. The TIDAL session is stored encrypted with your Whydah configuration and is never shown in the API or logs.
            </div>
          )}
        </div>
      )}
    </Panel>
  );
}
