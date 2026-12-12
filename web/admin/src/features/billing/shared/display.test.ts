import { describe, expect, it } from "vitest";

import { billingIssueKindMeta } from "@/api/meta.gen";

import { issueHelp, paymentSceneText } from "./display";

describe("订单与售后的显示换算", () => {
  it("每种待处理都有处理说明", () => {
    for (const kind of billingIssueKindMeta.values) expect(issueHelp[kind], kind).toBeTruthy();
  });

  it("支付方式换成白话，不认识的原样显示", () => {
    expect(paymentSceneText("native")).toBe("扫码支付");
    expect(paymentSceneText("")).toBe("—");
    expect(paymentSceneText("new_scene")).toBe("new_scene");
  });
});
