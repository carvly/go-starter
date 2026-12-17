import { afterEach, describe, expect, it, vi } from "vitest";

import { copyText } from "./clipboard";

describe("copyText", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    document.body.innerHTML = "";
  });

  it("有剪贴板时写入剪贴板", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("isSecureContext", true);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    await copyText("密码");
    expect(writeText).toHaveBeenCalledWith("密码");
  });

  it("明文 HTTP 上没有 navigator.clipboard 时退回 execCommand，复制完把焦点还回去", async () => {
    vi.stubGlobal("isSecureContext", false);
    vi.stubGlobal("navigator", {});
    let copied = "";
    document.execCommand = vi.fn(() => {
      copied = (document.activeElement as HTMLTextAreaElement).value;
      return true;
    });
    const button = document.body.appendChild(document.createElement("button"));
    button.focus();
    await copyText("密码");
    expect(copied).toBe("密码");
    expect(document.querySelector("textarea")).toBeNull();
    expect(document.activeElement).toBe(button);
  });

  it("退路也不行时返回失败，不抛同步异常", async () => {
    vi.stubGlobal("isSecureContext", false);
    vi.stubGlobal("navigator", {});
    document.execCommand = vi.fn(() => false);
    let p: Promise<void> | undefined;
    expect(() => {
      p = copyText("x");
    }).not.toThrow();
    await expect(p).rejects.toThrow();
  });
});
