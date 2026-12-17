import type { AudioCandidate, AudioFile, AudioInspection, AudioSource } from "./types.js";

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/**
 * Tidal-primary / YouTube-fallback chain. Fallback runs only when the primary
 * search errors or returns zero candidates. A candidate-selection failure or a
 * primary download failure is never rerouted to the fallback.
 */
export class PriorityAudioSource implements AudioSource {
  readonly name = "Automatic source chain";

  constructor(
    private readonly primary: AudioSource,
    private readonly fallback?: AudioSource,
  ) {}

  async available(): Promise<boolean> {
    if (await this.primary.available()) return true;
    return this.fallback ? this.fallback.available() : false;
  }

  owns(id: string): boolean {
    return this.primary.owns(id) || (this.fallback?.owns(id) ?? false);
  }

  async search(query: string, limit: number): Promise<AudioCandidate[]> {
    let primaryError: unknown = null;
    try {
      const candidates = await this.primary.search(query, limit);
      if (candidates.length > 0) return candidates;
    } catch (err) {
      primaryError = err;
    }
    if (!this.fallback) {
      if (primaryError) throw primaryError;
      return [];
    }
    try {
      return await this.fallback.search(query, limit);
    } catch (fallbackError) {
      if (primaryError) {
        throw new Error(
          `${this.primary.name} search: ${errorText(primaryError)}; ${this.fallback.name} search: ${errorText(fallbackError)}`,
        );
      }
      throw fallbackError;
    }
  }

  private sourceOwns(id: string): AudioSource {
    if (this.primary.owns(id)) return this.primary;
    if (this.fallback?.owns(id)) return this.fallback;
    return this.fallback ?? this.primary;
  }

  async download(id: string, directory: string, format?: string): Promise<AudioFile> {
    const source = this.sourceOwns(id);
    return source.download(id, directory, format);
  }

  async inspect(rawUrl: string): Promise<AudioInspection> {
    const source = this.sourceOwns(rawUrl);
    if (!source.inspect) throw new Error(`${source.name} cannot inspect links`);
    return source.inspect(rawUrl);
  }
}
