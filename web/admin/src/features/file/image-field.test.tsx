import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/api/errors";
import { uploadFile } from "./upload";

import { onFormSubmit, useAppForm } from "@/components/form";

import { ImageField } from "./image-field";

vi.mock("./upload", () => ({ uploadFile: vi.fn() }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function Harness({ onSubmit, url, initial = "" }: { onSubmit: (v: { cover: string }) => void; url?: string; initial?: string }) {
  const form = useAppForm({ defaultValues: { cover: initial }, onSubmit: ({ value }) => onSubmit(value) });
  return (
    <form onSubmit={onFormSubmit(form)}>
      <form.AppField name="cover">{() => <ImageField label="封面" purpose="cms_picture" url={url} />}</form.AppField>
      <button type="button" onClick={() => form.reset({ cover: initial })}>
        重置
      </button>
    </form>
  );
}

function choose(file: File) {
  const input = document.querySelector<HTMLInputElement>('input[type="file"]')!;
  Object.defineProperty(input, "files", { value: [file], configurable: true });
  input.dispatchEvent(new Event("change", { bubbles: true }));
}

function render(props: Parameters<typeof Harness>[0]) {
  const root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() => root.render(<Harness {...props} />));
  return root;
}

afterEach(() => {
  document.body.innerHTML = "";
  vi.mocked(uploadFile).mockReset();
});

describe("ImageField", () => {
  it("选中文件后上传，字段的值是文件 ID，显示预览", async () => {
    vi.mocked(uploadFile).mockResolvedValue({
      id: "f1",
      purpose: "cms_picture",
      status: "ready",
      mime: "image/png",
      size: 3,
      url: "https://files.example.com/a.png",
    });
    const onSubmit = vi.fn();
    const root = render({ onSubmit });
    const file = new File(["abc"], "a.png", { type: "image/png" });
    await act(async () => choose(file));
    expect(uploadFile).toHaveBeenCalledWith("cms_picture", file);
    expect(document.querySelector("img")?.getAttribute("src")).toBe("https://files.example.com/a.png");
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenCalledWith({ cover: "f1" });
    act(() => root.unmount());
  });

  it("上传失败时显示原因，值不变", async () => {
    vi.mocked(uploadFile).mockRejectedValue(new ApiError(403, "permission_denied", "没有权限"));
    const onSubmit = vi.fn();
    const root = render({ onSubmit, initial: "old", url: "https://files.example.com/old.png" });
    await act(async () => choose(new File(["abc"], "a.png", { type: "image/png" })));
    expect(document.body.textContent).toContain("没有权限");
    expect(document.querySelector("img")?.getAttribute("src")).toBe("https://files.example.com/old.png");
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenCalledWith({ cover: "old" });
    act(() => root.unmount());
  });

  it("移除后值为空", async () => {
    const onSubmit = vi.fn();
    const root = render({ onSubmit, initial: "old", url: "https://files.example.com/old.png" });
    await act(async () => document.querySelector<HTMLElement>('button[aria-label="移除图片"]')!.click());
    expect(document.querySelector("img")).toBeNull();
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenCalledWith({ cover: "" });
    act(() => root.unmount());
  });

  it("上传后重置表单，预览回到已保存的图片，与提交的值一致", async () => {
    vi.mocked(uploadFile).mockResolvedValue({
      id: "f1",
      purpose: "cms_picture",
      status: "ready",
      mime: "image/png",
      size: 3,
      url: "https://files.example.com/new.png",
    });
    const onSubmit = vi.fn();
    const root = render({ onSubmit, initial: "old", url: "https://files.example.com/old.png" });
    await act(async () => choose(new File(["abc"], "a.png", { type: "image/png" })));
    expect(document.querySelector("img")?.getAttribute("src")).toBe("https://files.example.com/new.png");
    await act(async () => [...document.querySelectorAll("button")].find((b) => b.textContent === "重置")!.click());
    expect(document.querySelector("img")?.getAttribute("src")).toBe("https://files.example.com/old.png");
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenCalledWith({ cover: "old" });
    act(() => root.unmount());
  });

  it("父组件换了已保存图片的地址，预览跟着换", () => {
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Harness onSubmit={vi.fn()} initial="old" url="https://files.example.com/v1.png" />));
    act(() => root.render(<Harness onSubmit={vi.fn()} initial="old" url="https://files.example.com/v2.png" />));
    expect(document.querySelector("img")?.getAttribute("src")).toBe("https://files.example.com/v2.png");
    act(() => root.unmount());
  });
});
