/** Bytes of randomness in a generated webhook secret: 64 hex characters, well above the server's minimum (its `min_secret`, 24). */
const SECRET_BYTES = 32;

/** A fresh secret from the browser's own random source, as hex. Never Math.random: this is a credential. */
export function generateSecret(bytes = SECRET_BYTES): string {
  const raw = new Uint8Array(Math.max(bytes, SECRET_BYTES));
  crypto.getRandomValues(raw);
  return Array.from(raw, (b) => b.toString(16).padStart(2, '0')).join('');
}

/** A time as a person in `zone` reads it, or undefined when the browser does not know the zone. */
export function formatInZone(ms: number, zone: string): string | undefined {
  try {
    return new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone: zone || 'UTC' }).format(new Date(ms));
  } catch {
    return undefined;
  }
}

/** The curl call that fires a webhook, with a placeholder where the secret goes. */
export function curlExample(url: string): string {
  return `curl -X POST '${url}' \\\n  -H 'Authorization: Bearer YOUR_SECRET' \\\n  -H 'Content-Type: application/json' \\\n  -d '{"hello": "world"}'`;
}
