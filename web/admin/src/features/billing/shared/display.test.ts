import { describe, expect, it } from "vitest";

import { billingIssueKindMeta } from "@/api/meta.gen";

import { allowanceEnded, allowanceText, issueHelp, paymentSceneText } from "./display";

describe("订单与售后的显示换算", () => {
  it("每种待处理都有处理说明", () => {
    for (const kind of billingIssueKindMeta.values) expect(issueHelp[kind], kind).toBeTruthy();
  });

  it("发放计划写成一句话，时长不显示编码", () => {
    expect(allowanceText({ amount: 100, per: "P1M", issued: 3 })).toBe("每 1 个月发 100，已发 3 期");
    expect(allowanceText({ amount: 5, per: "P7D", issued: 0, suspended: true })).toBe("每 7 天发 5，已发 0 期（已暂停）");
  });

  it("支付方式换成白话，不认识的原样显示", () => {
    expect(paymentSceneText("native")).toBe("扫码支付");
    expect(paymentSceneText("")).toBe("—");
    expect(paymentSceneText("new_scene")).toBe("new_scene");
  });
});

describe("allowanceEnded", () => {
  it("结束时间已过算已停止，没有结束时间一直发放", () => {
    const now = new Date("2026-06-01T00:00:00Z").getTime();
    expect(allowanceEnded({ ends_at: "2026-05-31T00:00:00Z" }, now)).toBe(true);
    expect(allowanceEnded({ ends_at: "2026-07-01T00:00:00Z" }, now)).toBe(false);
    expect(allowanceEnded({}, now)).toBe(false);
  });
});
