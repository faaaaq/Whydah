import { MODULE_MANIFEST, type ModuleId, type ModuleManifest } from "./manifest.js";
import { libraryKindsForModules, type LibraryKindDescriptor, type LibraryKindId } from "./kinds.js";

export interface ModuleState {
  id: ModuleId;
  name: string;
  description: string;
  kind: ModuleManifest["kind"];
  dependsOn: ModuleId[];
  available: boolean;
  enabled: boolean;
  /**
   * Why the module cannot be enabled here (not deployed, excluded by
   * WHYDAH_MODULES, or a missing dependency). Null when enabled, or when it is
   * simply off by preference and the Settings toggle can turn it on.
   */
  reason: string | null;
}

export interface ModuleResolutionInput {
  /** Whether the module's code/packages/processes exist in this deployment. */
  available?: Partial<Record<ModuleId, boolean>>;
  /**
   * `WHYDAH_MODULES`:
   *   undefined / "all" → every available module may use its default/override
   *   "base"            → core only
   *   "a,b"             → exactly those modules (plus core)
   */
  requested?: string | null;
  /** Base profile keeps non-core modules opt-in instead of on by default. */
  baseDefaults?: boolean;
  /** Per-module enable/disable from Settings → Modules. */
  overrides?: Record<string, boolean>;
}

function parseRequested(value: string | null | undefined): Set<string> | null {
  const raw = (value ?? "").trim().toLowerCase();
  if (!raw || raw === "all") return null;
  if (raw === "base") return null;
  if (raw === "core") return new Set(["core"]);
  // Normalize "base" to "core" in comma-separated lists
  return new Set(raw.split(",").map((part) => part.trim()).filter(Boolean).map((part) => part === "base" ? "core" : part));
}

export class ModuleRegistry {
  private readonly byId = new Map<ModuleId, ModuleState>();
  private readonly requested: Set<string> | null;

  private constructor(states: ModuleState[], requested: Set<string> | null) {
    for (const state of states) this.byId.set(state.id, state);
    this.requested = requested;
  }

  static resolve(input: ModuleResolutionInput = {}): ModuleRegistry {
    const requested = parseRequested(input.requested);
    const overrides = input.overrides ?? {};
    const memo = new Map<ModuleId, ModuleState>();

    const resolveOne = (manifest: ModuleManifest, stack: Set<ModuleId>): ModuleState => {
      const existing = memo.get(manifest.id);
      if (existing) return existing;
      const available = input.available?.[manifest.id] ?? manifest.id === "core";
      let enabled = available;
      let reason: string | null = null;

      if (!available) {
        enabled = false;
        reason = "Not included in this deployment";
      } else if (manifest.kind === "core") {
        enabled = true;
      } else if (requested && !requested.has(manifest.id)) {
        enabled = false;
        reason = "Not selected by WHYDAH_MODULES";
      } else {
        // Module was explicitly requested - enable it unless explicitly disabled in settings
        const override = overrides[manifest.id];
        if (override === undefined) {
          // If explicitly listed in requested set (e.g., "base,subtitles"), enable it
          // If requested is null (meaning "all"), use baseDefaults or defaultEnabled
          // If requested is a Set but module is not in it, it's handled by line 67-69 above
          if (requested !== null) {
            // Module was explicitly requested
            enabled = true;
          } else if (input.baseDefaults) {
            enabled = false;
            reason = "Opt-in in the base profile";
          } else {
            // An optional module that is off by default: the Settings toggle is
            // the answer, so no "go to Settings" hint is needed.
            enabled = manifest.defaultEnabled;
          }
        } else {
          enabled = override;
        }
      }

      if (enabled && stack.has(manifest.id)) {
        enabled = false;
        reason = "Dependency cycle";
      }
      if (enabled) {
        const nextStack = new Set(stack).add(manifest.id);
        for (const dependency of manifest.dependsOn) {
          if (dependency === "core") continue;
          const depManifest = MODULE_MANIFEST.find((entry) => entry.id === dependency);
          if (!depManifest) continue;
          const dep = resolveOne(depManifest, nextStack);
          if (!dep.enabled) {
            enabled = false;
            reason = `Requires ${dep.name}`;
            break;
          }
        }
      }

      const state: ModuleState = {
        id: manifest.id,
        name: manifest.name,
        description: manifest.description,
        kind: manifest.kind,
        dependsOn: [...manifest.dependsOn],
        available,
        enabled,
        reason,
      };
      memo.set(manifest.id, state);
      return state;
    };

    for (const manifest of MODULE_MANIFEST) resolveOne(manifest, new Set());
    return new ModuleRegistry([...memo.values()], requested);
  }

  isEnabled(id: string): boolean {
    return this.byId.get(id as ModuleId)?.enabled ?? false;
  }

  state(id: string): ModuleState | undefined {
    return this.byId.get(id as ModuleId);
  }

  all(): ModuleState[] {
    return MODULE_MANIFEST.map((manifest) => this.byId.get(manifest.id)!).filter(Boolean);
  }

  enabled(): ModuleState[] {
    return this.all().filter((state) => state.enabled);
  }

  libraryKinds(): LibraryKindDescriptor[] {
    return libraryKindsForModules((id) => this.isEnabled(id));
  }

  libraryKindIds(): LibraryKindId[] {
    return this.libraryKinds().map((kind) => kind.id);
  }

  kindEnabled(kind: string): boolean {
    return this.libraryKindIds().includes(kind as LibraryKindId);
  }

  /** Whether the env allowlist explicitly selected a module (for diagnostics). */
  isRequested(id: string): boolean {
    return !this.requested || this.requested.has(id);
  }
}
