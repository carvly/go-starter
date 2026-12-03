import { describe, expect, it } from "vitest";

import type { Channel, Listing } from "../queries";
import { listingAvailability } from "./help";

const listing = { channel: "wechatpay", status: "active", audience: {} } as Listing;
const channel = { name: "wechatpay", title: "微信支付", enabled: true } as Channel;

describe("listingAvailability", () => {
  it("已上架但渠道没开通时，说明是哪个渠道、要做什么", () => {
    const got = listingAvailability(listing, { ...channel, enabled: false });
    expect(got).toMatchObject({ ok: false, short: "买不到：微信支付未开通" });
    expect(!got.ok && got.detail).toContain("配置收款账号");
  });

  it("状态和时间优先于渠道", () => {
    const now = new Date("2026-12-03T00:00:00Z");
    expect(listingAvailability({ ...listing, status: "draft" }, channel, now)).toMatchObject({ short: "用户看不到" });
    expect(listingAvailability({ ...listing, ends_at: "2026-01-01T00:00:00Z" }, channel, now)).toMatchObject({
      short: "买不到：已过下架时间",
    });
    expect(listingAvailability(listing, channel, now)).toEqual({ ok: true });
  });
});
