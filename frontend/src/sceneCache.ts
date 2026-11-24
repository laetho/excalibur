/**
 * A fast path for warm reopening of a collaborative board: the last serialized
 * scene per document, held in memory so a board reopened within the warm window
 * can mount Excalidraw from it instead of fetching the snapshot from the store.
 *
 * This is never authoritative. A miss, an expired entry, or any mismatch must
 * fall back to the cold open.
 */

export type CachedScene = { json: string; sequence: string; bytes: number; at: number }

const MAX_BYTES = 64 << 20
const TTL_MS = 10 * 60 * 1000

const scenes = new Map<string, CachedScene>()

export function cacheScene(documentId: string, json: string, sequence: string): void {
  // json.length * 2 is an upper bound on the UTF-8 byte length: a JS string's
  // backing store is UTF-16 code units, so every code unit is at most 2 bytes.
  // Measuring with TextEncoder would allocate a second full copy of the scene
  // on every board switch, which is exactly the large-board case this cache
  // targets, so the small over-count is worth avoiding that allocation.
  const bytes = json.length * 2
  // Re-insert so Map iteration order stays LRU access order.
  scenes.delete(documentId)
  scenes.set(documentId, { json, sequence, bytes, at: Date.now() })
  evict()
}

export function takeScene(documentId: string): CachedScene | null {
  const entry = scenes.get(documentId)
  if (!entry || Date.now() - entry.at >= TTL_MS) {
    scenes.delete(documentId)
    return null
  }
  // Re-insert for LRU order.
  scenes.delete(documentId)
  scenes.set(documentId, entry)
  return entry
}

export function dropScene(documentId: string): void {
  scenes.delete(documentId)
}

function evict(): void {
  const now = Date.now()
  for (const [documentId, entry] of scenes) {
    if (now - entry.at >= TTL_MS) {
      scenes.delete(documentId)
    }
  }
  let total = 0
  for (const entry of scenes.values()) total += entry.bytes
  while (total > MAX_BYTES && scenes.size > 0) {
    const oldest = scenes.keys().next().value as string
    const entry = scenes.get(oldest)
    if (!entry) break
    scenes.delete(oldest)
    total -= entry.bytes
  }
}
