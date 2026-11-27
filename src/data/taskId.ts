const ALPHABET = 'abcdefghijklmnopqrstuvwxyz0123456789';
const ID_LENGTH = 15;

/**
 * A fresh PocketBase record id a client may send in a create: 15 chars of
 * [a-z0-9], the vandag_tasks id pattern (vandag-pb-schema.json). Sending it
 * makes a create idempotent: a replay of one that already reached the server
 * is answered "id not unique" and can be adopted instead of duplicated.
 */
export function newTaskId(): string {
  let out = '';
  const buf = new Uint8Array(32);
  while (out.length < ID_LENGTH) {
    crypto.getRandomValues(buf);
    for (const b of buf) {
      if (b >= 252) continue; // 252 = 7*36: reject the tail so every char is equally likely
      out += ALPHABET[b % 36];
      if (out.length === ID_LENGTH) break;
    }
  }
  return out;
}
