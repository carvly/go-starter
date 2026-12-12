import { describe, expect, it } from "vitest";

import { currencyUnit, formatMoney, minorDigits, moneyToInput, parseMoney } from "./money";

describe("formatMoney", () => {
  it("人民币：分 → ¥元，带千分位和两位小数", () => {
    expect(formatMoney(19900)).toBe("¥199.00");
    expect(formatMoney(123456789)).toBe("¥1,234,567.89");
    expect(formatMoney(5)).toBe("¥0.05");
    expect(formatMoney(0)).toBe("¥0.00");
    expect(formatMoney(-5)).toBe("-¥0.05");
  });

  it("按币种的最小单位格式化：JPY 没有小数，人民币和没有币种时显示 ¥", () => {
    expect(formatMoney(1000, "JPY")).toBe("JPY 1,000");
    expect(formatMoney(999, "USD")).toBe("USD 9.99");
    expect(formatMoney(19900, "CNY")).toBe("¥199.00");
    expect(formatMoney(19900)).toBe("¥199.00");
    expect(formatMoney(1234, "BHD")).toBe("BHD 1.234");
  });
});

describe("minorDigits / currencyUnit", () => {
  it("小数位按 ISO 4217，不传币种按人民币", () => {
    expect(minorDigits()).toBe(2);
    expect(minorDigits("JPY")).toBe(0);
    expect(minorDigits("BHD")).toBe(3);
  });

  it("输入框后缀：人民币是元，其它币种写币种代码", () => {
    expect(currencyUnit("CNY")).toBe("元");
    expect(currencyUnit()).toBe("元");
    expect(currencyUnit("USD")).toBe("USD");
  });
});

describe("moneyToInput / parseMoney", () => {
  it("互相转换，不经过浮点误差", () => {
    expect(moneyToInput(19950)).toBe("199.50");
    expect(parseMoney("199.5")).toBe(19950);
    expect(parseMoney(" 0.1 ")).toBe(10);
    expect(parseMoney("0.29")).toBe(29); // 0.29 * 100 = 28.999999999999996
    expect(parseMoney("12")).toBe(1200);
    expect(parseMoney(moneyToInput(7))).toBe(7);
  });

  it("按币种的小数位换算：JPY 没有小数，BHD 三位", () => {
    expect(moneyToInput(1000, "JPY")).toBe("1000");
    expect(parseMoney("1000", "JPY")).toBe(1000);
    expect(parseMoney("1.5", "JPY")).toBeUndefined();
    expect(moneyToInput(1234, "BHD")).toBe("1.234");
    expect(parseMoney("1.234", "BHD")).toBe(1234);
  });

  it("格式不对返回 undefined", () => {
    for (const bad of ["", "abc", "1.234", "-1", "1e3", ".5", "1,000"]) expect(parseMoney(bad)).toBeUndefined();
  });
});
