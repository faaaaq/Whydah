import { Modal } from "./ui.js";
import type { NavChord, NavSection } from "../navigation.js";

/** A `g` chord that works for this account right now. */
export interface Chord extends NavChord {}

const SECTION_ORDER: NavSection[] = ["today", "library", "calendar", "discover", "requests", "music", "people", "manage"];

/** The `g` chords that work right now, grouped in navigation order. */
export function groupChords(chords: Chord[]): { section: NavSection; chords: Chord[] }[] {
  return SECTION_ORDER.map((section) => ({ section, chords: chords.filter((chord) => chord.section === section) })).filter((group) => group.chords.length > 0);
}

/** Cheat-sheet opened with `?`: the keys that always work plus the `g` chords. */
export function ShortcutHelp({ onClose, chords }: { onClose: () => void; chords: Chord[] }) {
  const mod = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘" : "Ctrl";
  const keyLabel = (key: string) => (key === "," ? "," : key.toUpperCase());
  return (
    <Modal
      title="Keyboard shortcuts"
      onClose={onClose}
      className="shortcuts-modal"
      footer={<button className="btn primary" onClick={onClose}>Done</button>}
    >
      <div className="shortcut-list">
        <div className="shortcut-row">
          <span className="shortcut-keys"><kbd>{mod}</kbd><kbd>K</kbd><span className="shortcut-or">or</span><kbd>/</kbd></span>
          <span>Search the library, pages and actions</span>
        </div>
        <div className="shortcut-row">
          <span className="shortcut-keys"><kbd>G</kbd><span className="shortcut-then">then a key</span></span>
          <span>Go straight to a page, listed below</span>
        </div>
        <div className="shortcut-row">
          <span className="shortcut-keys"><kbd>?</kbd></span>
          <span>Show this help</span>
        </div>
        <div className="shortcut-row">
          <span className="shortcut-keys"><kbd>Esc</kbd></span>
          <span>Close the open dialog or menu</span>
        </div>
      </div>
      <div className="shortcut-section-title">Go to</div>
      <div className="shortcut-groups">
        {groupChords(chords).map((group) => (
          <div key={group.section} className="shortcut-group">
            {group.chords.map((chord) => (
              <div key={chord.key} className="shortcut-row">
                <span className="shortcut-keys"><kbd>G</kbd><kbd>{keyLabel(chord.key)}</kbd></span>
                <span>{chord.label}</span>
              </div>
            ))}
          </div>
        ))}
      </div>
    </Modal>
  );
}
