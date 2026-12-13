import { navigate } from "../App.js";
import { useApi } from "../api.js";
import { Badge, Empty, Panel } from "../components/ui.js";
import { useModuleEnabled } from "../modules.js";

interface SubtitleProvider {
  id: string;
  name: string;
  enabled: boolean;
}

export function SubtitlesPage() {
  const subtitlesEnabled = useModuleEnabled("subtitles");

  const { data } = useApi<{ providers: SubtitleProvider[] }>(["subtitle-providers"], "/api/v1/subtitles/providers", {
    enabled: subtitlesEnabled,
  });

  if (!subtitlesEnabled) {
    return (
      <Panel title="Subtitles">
        <Empty title="Subtitles module is off" action={<button className="btn sm" onClick={() => navigate("/settings/modules")}>Open Modules settings</button>}>
          Turn on the optional Subtitles module in Settings → Modules, then restart Whydah to load it.
        </Empty>
      </Panel>
    );
  }

  const providers = data?.providers ?? [];

  return (
    <Panel title="Subtitles">
      <h3 style={{ fontSize: 15, marginBottom: 12 }}>Subtitle Providers</h3>

      {providers.length === 0 ? (
        <Empty title="No provider configured">
          Set <code>WHYDAH_OPENSUBTITLES_KEY</code> in the container environment and restart Whydah, then OpenSubtitles
          appears here.
        </Empty>
      ) : (
        <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
          {providers.map((provider) => (
            <div key={provider.id} className="row" style={{ justifyContent: "space-between", alignItems: "center", padding: "8px 0", borderBottom: "1px solid var(--border)" }}>
              <strong>{provider.name}</strong>
              <Badge tone={provider.enabled ? "ok" : "warn"}>{provider.enabled ? "Available" : "Disabled"}</Badge>
            </div>
          ))}
        </div>
      )}

      <p className="hint" style={{ marginTop: 16 }}>
        Subtitles are downloaded automatically during import when a provider matches the title by IMDb/TMDB id or filename hash.
      </p>
    </Panel>
  );
}
