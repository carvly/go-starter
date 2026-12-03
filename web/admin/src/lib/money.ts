// 金额在接口里是整数"分"，页面上是"元"。转换只做字符串处理，不经过浮点数：
// 0.1 + 0.2 这类误差在金额上不能出现。

// formatCents 把分格式化成"¥1,234.50"。
export function formatCents(cents: number): string {
  const sign = cents < 0 ? "-" : "";
  const abs = Math.abs(cents);
  const yuan = Math.trunc(abs / 100).toLocaleString("zh-CN");
  return `${sign}¥${yuan}.${String(abs % 100).padStart(2, "0")}`;
}

// centsToYuan 把分换成可编辑的元字符串（"1234.5" → 表单里显示 "1234.50"）。
export function centsToYuan(cents: number): string {
  return `${Math.trunc(cents / 100)}.${String(Math.abs(cents) % 100).padStart(2, "0")}`;
}

// parseYuan 把用户输入的元（最多两位小数，不带符号）换成分；格式不对时返回 undefined。
export function parseYuan(input: string): number | undefined {
  const m = /^(\d+)(?:\.(\d{1,2}))?$/.exec(input.trim());
  if (!m) return undefined;
  const cents = Number(m[1]) * 100 + Number((m[2] ?? "").padEnd(2, "0"));
  return Number.isSafeInteger(cents) ? cents : undefined;
}

// formatMoney 按币种格式化接口里的整数金额。金额是该币种的最小单位（ISO 4217 的小数位：CNY、USD 是分，JPY 是円），
// 和服务端换算商店金额的规则一致；人民币显示成"¥1,234.50"，其它币种显示币种代码，如"USD 9.99""JPY 1,000"。
// 没有币种（渠道没给出金额时）按人民币显示。
export function formatMoney(amount: number, currency?: string): string {
  if (!currency || currency === "CNY") return formatCents(amount);
  const digits = minorDigits(currency);
  const base = 10 ** digits;
  const sign = amount < 0 ? "-" : "";
  const abs = Math.abs(amount);
  const major = Math.trunc(abs / base).toLocaleString("zh-CN");
  const minor = digits > 0 ? `.${String(abs % base).padStart(digits, "0")}` : "";
  return `${sign}${currency} ${major}${minor}`;
}

function minorDigits(currency: string): number {
  try {
    return new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
  } catch {
    return 2;
  }
}
