import { describe, expect, it } from "vitest";

import { redeemCSV } from "./csv";

describe("redeemCSV", () => {
  it("带 BOM，按 CSV 转义引号、逗号和换行", () => {
    const csv = redeemCSV(["AAAA-BBBB", 'QUOTE,"COMMA"', "LINE\nBREAK"]);
    expect(csv.startsWith("\uFEFFcode\r\n")).toBe(true);
    expect(csv).toContain('"QUOTE,""COMMA"""');
    expect(csv).toContain('"LINE\nBREAK"');
    expect(csv.endsWith("\r\n")).toBe(true);
  });
});
