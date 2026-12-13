#!/usr/bin/env python3
import re

# Fix container.ts - remove apiKey from SubtitleService constructor
with open("apps/server/src/container.ts", "r") as f:
    c = f.read()

# Find and fix the SubtitleService constructor
c = c.replace(
    '''  const subtitles = new SubtitleService({
    apiKey: process.env.WHYDAH_OPENSUBTITLES_KEY,
    downloadDir: "/config/subtitles",
  });''',
    '''  const subtitles = new SubtitleService({
    downloadDir: "/config/subtitles",
  });'''
)

with open("apps/server/src/container.ts", "w") as f:
    f.write(c)
print("Fixed container.ts")