// newIdempotencyKey 生成一次提交的幂等键（UUID v4 格式）。不用 crypto.randomUUID：它只在安全上下文（HTTPS、localhost）里有，
// 后台部署在明文 HTTP 上时没有；crypto.getRandomValues 在任何上下文都可用。
export function newIdempotencyKey(): string {
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const hex = Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
