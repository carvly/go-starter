import { describe, expect, it } from "vitest";

import { selection, toggleSelection } from "./selection";

describe("selection", () => {
  it("取消再勾回同一项，值和原来一样，与勾选先后、原来的顺序无关", () => {
    const initial = selection(["b", "a", "c"]);
    const off = toggleSelection(initial, ["a"], false);
    expect(off).toEqual(["b", "c"]);
    expect(toggleSelection(off, ["a"], true)).toEqual(initial);
  });

  it("整组勾选去重", () => {
    expect(toggleSelection(["a"], ["a", "b"], true)).toEqual(["a", "b"]);
  });
});
