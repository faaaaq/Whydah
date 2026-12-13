#!/usr/bin/env python3
import re

with open("packages/core/src/modules/registry.ts", "r") as f:
    c = f.read()

old = '''      } else {
        const override = overrides[manifest.id];
        const fallback = input.baseDefaults ? false : manifest.defaultEnabled;
        enabled = override ?? fallback;
        if (!enabled) reason = override === false ? "Disabled in Settings → Modules" : "Enable it in Settings → Modules";
      }'''

new = '''      } else {
        // Module was explicitly requested - enable it unless explicitly disabled in settings
        const override = overrides[manifest.id];
        if (override === undefined) {
          // If explicitly listed in requested set (e.g., "base,subtitles"), enable it
          // If requested is null (meaning "all"), use baseDefaults or defaultEnabled
          // If requested is a Set but module is not in it, it is handled by line 67-69 above
          if (requested !== null) {
            // Module was explicitly requested
            enabled = true;
          } else if (input.baseDefaults) {
            enabled = false;
            reason = "Enable it in Settings → Modules";
          } else {
            enabled = manifest.defaultEnabled;
            if (!enabled) reason = "Enable it in Settings → Modules";
          }
        } else {
          enabled = override;
          reason = override === false ? "Disabled in Settings → Modules" : "Enable it in Settings → Modules";
        }
      }'''

if old in c:
    c = c.replace(old, new)
    with open("packages/core/src/modules/registry.ts", "w") as f:
        f.write(c)
    print("Fixed registry.ts else block")
else:
    print("Could not find old block - checking current state")
    # Find the else block
    lines = c.split('\n')
    for i, line in enumerate(lines):
        if 'const fallback = input.baseDefaults' in line:
            print(f"Found fallback line at {i}")
            print('\n'.join(lines[max(0,i-3):i+5]))