import { describe, expect, it } from "vitest";

import { formatPeriod, simplePeriod } from "./period";

describe("formatPeriod", () => {
  it("换成中文", () => {
    expect(formatPeriod("P1M")).toBe("1 个月");
    expect(formatPeriod("P7D")).toBe("7 天");
    expect(formatPeriod("P2W")).toBe("2 周");
    expect(formatPeriod("P1Y6M")).toBe("1 年 6 个月");
  });

  it("空值为空串，不合法的原样显示", () => {
    expect(formatPeriod(undefined)).toBe("");
    expect(formatPeriod("")).toBe("");
    expect(formatPeriod("P")).toBe("P");
    expect(formatPeriod("1M")).toBe("1M");
    expect(formatPeriod("P0D")).toBe("P0D");
    expect(formatPeriod("PT1H")).toBe("PT1H");
  });
});

describe("simplePeriod", () => {
  it("只有一个单位时拆成数量和单位", () => {
    expect(simplePeriod("P30D")).toEqual({ count: "30", unit: "D" });
    expect(simplePeriod("P1Y")).toEqual({ count: "1", unit: "Y" });
  });

  it("组合写法和不合法的不拆", () => {
    expect(simplePeriod("P1Y6M")).toBeUndefined();
    expect(simplePeriod("")).toBeUndefined();
    expect(simplePeriod("abc")).toBeUndefined();
  });
});
