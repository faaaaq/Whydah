#!/usr/bin/env python3
import sys

# Fix registry.ts - normalize "base" to "core" in parseRequested
with open(sys.argv[1], "r") as f:
    content = f.read()
content = content.replace(
    'return new Set(raw.split(",").map((part) => part.trim()).filter(Boolean));',
    '''// Normalize "base" to "core" in comma-separated lists
  return new Set(raw.split(",").map((part) => part.trim()).filter(Boolean).map((part) => part === "base" ? "core" : part));'''
)
with open(sys.argv[1], "w") as f:
    f.write(content)
print(f"Fixed {sys.argv[1]}")