import { describe, expect, it } from "vitest";

import { Route } from "@/routes/_authed/users/$id/billing";

describe("用户详情的「会员」页签路由", () => {
  it("三个列表的页码都留在地址里", () => {
    const parse = Route.options.validateSearch as { parse: (v: unknown) => unknown };
    expect(parse.parse({ award_page: 2, segment_page: 3, change_page: 5 })).toEqual({ award_page: 2, segment_page: 3, change_page: 5 });
  });
});
