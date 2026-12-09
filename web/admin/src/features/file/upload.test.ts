import { describe, expect, it, vi } from "vitest";

import { ApiError } from "@/api/errors";

import { uploadFile } from "./upload";

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

type Sent = { url: string; method: string; body: unknown; credentials?: RequestCredentials };

// openapi-fetch 在创建客户端时取 globalThis.fetch，所以在 import 之前换成转发到 handler 的函数。
const mock = vi.hoisted(() => {
  const m = { handler: (_input: RequestInfo | URL, _init?: RequestInit): Promise<Response> => Promise.reject(new Error("no handler")) };
  globalThis.fetch = (input, init) => m.handler(input, init);
  return m;
});

function mockFetch(storageStatus = 204) {
  const sent: Sent[] = [];
  mock.handler = async (input: RequestInfo | URL, init?: RequestInit) => {
    const req = input instanceof Request ? input : new Request(input, init);
    const url = req.url;
    if (url.startsWith("https://up.example.com")) {
      sent.push({ url, method: init?.method ?? "GET", body: init?.body, credentials: init?.credentials });
      return new Response(null, { status: storageStatus });
    }
    sent.push({ url, method: req.method, body: req.method === "POST" ? await req.clone().text() : undefined });
    if (url.endsWith("/files/uploads")) {
      return json(201, {
        file_id: "f1",
        upload: { url: "https://up.example.com/", fields: { key: "staging/f1", policy: "p" } },
        expires_at: "2026-12-09T00:10:00Z",
      });
    }
    return json(200, {
      id: "f1",
      purpose: "cms_picture",
      status: "ready",
      mime: "image/png",
      size: 3,
      url: "https://files.example.com/a.png",
    });
  };
  return sent;
}

describe("uploadFile", () => {
  it("申请、直传、确认，文件放在表单最后", async () => {
    const sent = mockFetch();
    const file = new File(["abc"], "banner.png", { type: "image/png" });
    const got = await uploadFile("cms_picture", file);
    expect(got.url).toBe("https://files.example.com/a.png");
    expect(sent.map((s) => s.url.replace(/^https?:\/\/[^/]+/, ""))).toEqual([
      "/admin/v1/files/uploads",
      "/",
      "/admin/v1/files/f1/complete",
    ]);
    expect(JSON.parse(sent[0].body as string)).toEqual({
      purpose: "cms_picture",
      content_type: "image/png",
      size: 3,
      filename: "banner.png",
    });
    const form = sent[1].body as FormData;
    expect([...form.keys()]).toEqual(["key", "policy", "file"]);
    expect(sent[1].credentials).toBe("omit");
  });

  it("直传失败时不确认", async () => {
    const sent = mockFetch(403);
    await expect(uploadFile("cms_picture", new File(["abc"], "a.png", { type: "image/png" }))).rejects.toBeInstanceOf(ApiError);
    expect(sent).toHaveLength(2);
  });
});
