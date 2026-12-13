import { useApi } from "../api.js";
import { Badge, Panel } from "../components/ui.js";
import { useModuleEnabled } from "../modules.js";

interface SubtitleProvider {
  id: string;
  name: string;
  enabled: boolean;
}

export function SubtitlesPage() {
  const subtitlesEnabled = useModuleEnabled("subtitles");

  const { data: providers } = useApi<SubtitleProvider[]>(["subtitle-providers"], "/api/v1/subtitles/providers");

  return (
    <Panel title="Subtitles">
      {!subtitlesEnabled ? (
        <p>The subtitles module is not enabled. Enable it in Settings → Modules.</p>
      ) : (
        <>
          <h3 style={{ fontSize: 15, marginBottom: 12 }}>Subtitle Providers</h3>

          {providers?.length === 0 ? (
            <p className="small muted">No subtitle providers configured.</p>
          ) : (
            <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
              {providers?.map((provider) => (
                <div key={provider.id} className="row" style={{ justifyContent: "space-between", alignItems: "center", padding: "8px 0", borderBottom: "1px solid var(--border)" }}>
                  <div>
                    <strong>{provider.name}</strong>
                    <Badge tone={provider.enabled ? "ok" : "warn"}>{provider.enabled ? "Enabled" : "Disabled"}</Badge>
                  </div>
                  <label className="checkbox">
                    <input type="checkbox" defaultChecked={provider.enabled} />
                    Enable
                  </label>
                </div>
              ))}
            </div>
          )}

          <p className="hint" style={{ marginTop: 16 }}>
            Subtitles are automatically downloaded during import when available from configured providers.
          </p>
        </>
      )}
    </Panel>
  );
}