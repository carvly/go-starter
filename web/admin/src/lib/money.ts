// 金额在接口里是整数的最小货币单位，小数位按 ISO 4217（CNY、USD 两位，JPY 没有小数，BHD 三位），和服务端换算商店金额的
// 规则一致。显示、表单的输入和回填都经 minorDigits 换算，不在别处写死"两位小数""元"；只做字符串处理，不经过浮点数：
// 0.1 + 0.2 这类误差在金额上不能出现。不传币种（渠道没给出金额的币种、生成的表单没有传）按人民币。

const defaultCurrency = "CNY";

// minorDigits 是币种的最小单位有几位小数。认不出的币种按两位。
export function minorDigits(currency = defaultCurrency): number {
  try {
    return new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
  } catch {
    return 2;
  }
}

// currencyUnit 是金额输入框后面的单位：人民币写"元"，其它币种写币种代码，如"USD"。
export function currencyUnit(currency = defaultCurrency): string {
  return currency === "CNY" ? "元" : currency;
}

// formatMoney 按币种格式化接口里的整数金额：人民币显示成"¥1,234.50"，其它币种显示币种代码，如"USD 9.99""JPY 1,000"。
export function formatMoney(amount: number, currency = defaultCurrency): string {
  const sign = amount < 0 ? "-" : "";
  const major = toMajor(Math.abs(amount), minorDigits(currency));
  const [whole, fraction] = major.split(".");
  const text = Number(whole).toLocaleString("zh-CN") + (fraction === undefined ? "" : `.${fraction}`);
  return currency === "CNY" ? `${sign}¥${text}` : `${sign}${currency} ${text}`;
}

// moneyToInput 把接口里的金额换成表单里可编辑的字符串（CNY 的 19950 → "199.50"，JPY 的 1000 → "1000"）。
// 名字是 tools/gen/resource 生成的表单引用的，不带币种时按人民币。
export function moneyToInput(amount: number, currency?: string): string {
  return (amount < 0 ? "-" : "") + toMajor(Math.abs(amount), minorDigits(currency));
}

// parseMoney 把用户输入的金额（不带符号，小数不超过币种的位数）换成最小单位；格式不对时返回 undefined。
export function parseMoney(input: string, currency?: string): number | undefined {
  const digits = minorDigits(currency);
  const m = (digits > 0 ? new RegExp(`^(\\d+)(?:\\.(\\d{1,${digits}}))?$`) : /^(\d+)$/).exec(input.trim());
  if (!m) return undefined;
  const amount = Number(m[1]) * 10 ** digits + Number((m[2] ?? "").padEnd(digits, "0") || "0");
  return Number.isSafeInteger(amount) ? amount : undefined;
}

function toMajor(abs: number, digits: number): string {
  if (digits === 0) return String(abs);
  const base = 10 ** digits;
  return `${Math.trunc(abs / base)}.${String(abs % base).padStart(digits, "0")}`;
}
