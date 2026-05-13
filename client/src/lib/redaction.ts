const SECRET_KEYS = [
  "authorization",
  "api_key",
  "apiKey",
  "access_token",
  "refresh_token",
  "secret",
  "token",
  "password",
  "keyMaterial",
];

const SECRET_VALUE_PATTERNS = [
  /sk-[A-Za-z0-9_-]{8,}/g,
  /Bearer\s+[A-Za-z0-9._-]+/gi,
  /AIza[A-Za-z0-9_-]{16,}/g,
];

export const REDACTION_MARKER = "[REDACTED]";
const LARGE_TEXT_LIMIT = 8_000;
const LARGE_ARRAY_LIMIT = 60;
const BASE64_PATTERN = /^[A-Za-z0-9+/]+={0,2}$/;

export function redactText(value: string): string {
  return SECRET_VALUE_PATTERNS.reduce((text, pattern) => text.replace(pattern, REDACTION_MARKER), value);
}

function byteLength(value: string): number {
  return new TextEncoder().encode(value).length;
}

function compactLargeText(value: string): string {
  const redacted = redactText(value);
  const dataUrlMatch = redacted.match(/^data:([^;,]+)?;base64,(.*)$/s);
  if (dataUrlMatch) {
    return `[BASE64_DATA_URL:${dataUrlMatch[1] || "application/octet-stream"}:${byteLength(dataUrlMatch[2])} bytes]`;
  }
  const trimmed = redacted.replace(/\s+/g, "");
  if (trimmed.length >= 500 && trimmed.length % 4 === 0 && BASE64_PATTERN.test(trimmed)) {
    return `[BASE64:${byteLength(trimmed)} bytes]`;
  }
  if (redacted.length <= LARGE_TEXT_LIMIT) {
    return redacted;
  }
  return `${redacted.slice(0, 4096)}\n...[TRUNCATED:${byteLength(redacted)} bytes]...\n${redacted.slice(-1024)}`;
}

export function redactEvidence<T>(value: T): T {
  if (typeof value === "string") {
    return compactLargeText(value) as T;
  }

  if (Array.isArray(value)) {
    const entries = value.slice(0, LARGE_ARRAY_LIMIT).map((entry) => redactEvidence(entry));
    if (value.length > LARGE_ARRAY_LIMIT) {
      entries.push(`[TRUNCATED_ARRAY:${value.length - LARGE_ARRAY_LIMIT} items omitted]`);
    }
    return entries as T;
  }

  if (value && typeof value === "object") {
    return Object.fromEntries(
      Object.entries(value as Record<string, unknown>).map(([key, entry]) => {
        if (SECRET_KEYS.some((secretKey) => secretKey.toLowerCase() === key.toLowerCase())) {
          return [key, REDACTION_MARKER];
        }
        return [key, redactEvidence(entry)];
      }),
    ) as T;
  }

  return value;
}

export function formatJsonEvidence(value: unknown): string {
  return JSON.stringify(redactEvidence(value), null, 2);
}
