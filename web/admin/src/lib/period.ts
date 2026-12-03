// 时长在接口里是只含年、月、周、日的 ISO 8601 写法（P1M、P7D、P1Y6M），规则见 billing 的 domain.ParsePeriod。
// 页面上一律换成"数字 + 单位"输入、"1 个月"这样显示，不让人读写 ISO 字符串。

export type PeriodUnit = "D" | "W" | "M" | "Y";

export const periodUnits: { value: PeriodUnit; label: string }[] = [
  { value: "D", label: "天" },
  { value: "W", label: "周" },
  { value: "M", label: "个月" },
  { value: "Y", label: "年" },
];

const unitLabel: Record<PeriodUnit, string> = { D: "天", W: "周", M: "个月", Y: "年" };

const pattern = /^P(?:(\d+)Y)?(?:(\d+)M)?(?:(\d+)W)?(?:(\d+)D)?$/;

function parts(value: string): [PeriodUnit, number][] | undefined {
  const m = pattern.exec(value);
  if (!m || value === "P") return undefined;
  const units: PeriodUnit[] = ["Y", "M", "W", "D"];
  const out: [PeriodUnit, number][] = [];
  units.forEach((u, i) => {
    if (m[i + 1] !== undefined) out.push([u, Number(m[i + 1])]);
  });
  return out.some(([, n]) => n <= 0) ? undefined : out;
}

// simplePeriod 把只有一个单位的时长拆成数量和单位；组合写法（P1Y6M）或不合法时返回 undefined。
export function simplePeriod(value: string): { count: string; unit: PeriodUnit } | undefined {
  const p = parts(value);
  if (!p || p.length !== 1) return undefined;
  return { count: String(p[0][1]), unit: p[0][0] };
}

// formatPeriod 把时长换成"1 年 6 个月"；空值返回空串，不合法的原样返回（让人看到存的是什么）。
export function formatPeriod(value: string | undefined): string {
  if (!value) return "";
  const p = parts(value);
  if (!p) return value;
  return p.map(([u, n]) => `${n} ${unitLabel[u]}`).join(" ");
}
