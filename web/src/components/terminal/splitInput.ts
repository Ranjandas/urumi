const CHUNK_BYTES = 16 * 1024;

/**
 * Encodes terminal input and splits it into small pieces, so that a long paste stays below the
 * server's message limit. The shell sees one byte stream, so a piece may end inside a character.
 */
export function splitInput(data: string): Uint8Array<ArrayBuffer>[] {
  const bytes = new TextEncoder().encode(data);
  const chunks: Uint8Array<ArrayBuffer>[] = [];
  for (let i = 0; i < bytes.length; i += CHUNK_BYTES) {
    chunks.push(bytes.slice(i, i + CHUNK_BYTES));
  }
  return chunks;
}
