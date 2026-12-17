import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";

import { type Page, expect, test } from "@playwright/test";

const repository = path.resolve(process.cwd(), "../..");

function compose(args: string[]) {
  return execFileSync("docker", ["compose", "-f", "deploy/docker-compose.yml", ...args], {
    cwd: repository,
    encoding: "utf8",
  });
}

function sql(statement: string) {
  compose([
    "exec",
    "-T",
    "postgres",
    "psql",
    "-U",
    process.env.POSTGRES_USER ?? "app",
    "-d",
    process.env.POSTGRES_DB ?? "app",
    "-v",
    "ON_ERROR_STOP=1",
    "-c",
    statement,
  ]);
}

const menu = (page: Page, name: string) => page.locator("[data-slot=sidebar]").getByRole("link", { name });
const menuButton = (page: Page, name: string) => page.locator("[data-slot=sidebar]").getByRole("button", { name });

async function firstLogin(page: Page, username: string, temp: string, password: string) {
  await page.goto("/login");
  await page.getByLabel("用户名").fill(username);
  await page.getByLabel("密码").fill(temp);
  await page.getByRole("button", { name: "登录" }).click();
  await expect(page).toHaveURL(/\/change-password/);
  await page.getByLabel("临时密码").fill(temp);
  await page.getByLabel("新密码", { exact: true }).fill(password);
  await page.getByLabel("再次输入新密码").fill(password);
  await page.getByRole("button", { name: "保存" }).click();
  await expect(page).toHaveURL("/");
}

async function choose(page: Page, id: string, option: string) {
  await page.locator(`[id="${id}"]`).click();
  await page.getByRole("option", { name: option, exact: true }).click();
}

// chooseLevel 选第一个会员级别并返回它的名称：级别由业务项目的业务能力清单登记，每个项目都有第 1 级，名称各不相同。
async function chooseLevel(page: Page): Promise<string> {
  await page.locator('[id="level"]').click();
  const option = page.getByRole("option").first();
  const title = (await option.textContent())!.trim();
  await option.click();
  return title;
}

// expectToastOnTop 断言提示出现并且在最上层：表单打开时，提示不能被抽屉或对话框挡住。
async function expectToastOnTop(page: Page, text: string) {
  const toast = page.locator("[data-slot=toast]").filter({ hasText: text });
  await expect(toast).toBeVisible();
  const box = (await toast.boundingBox())!;
  const onTop = await page.evaluate(
    ([x, y]) => document.elementFromPoint(x, y)?.closest("[data-slot=toast]") !== null,
    [box.x + box.width / 2, box.y + box.height / 2],
  );
  expect(onTop, "提示被表单挡住了").toBe(true);
}

test("billing 运营主路径与无权限菜单", async ({ page, browser, baseURL }) => {
  test.setTimeout(180_000);
  const suffix = Date.now().toString();
  const rootUser = `billing-root-${suffix}`;
  const output = compose(["run", "--rm", "api", "staff", "create", "-username", rootUser]);
  const rootTemp = output.match(/临时密码.*：(\S+)/)?.[1];
  expect(rootTemp, "从 CLI 输出取得独立超级管理员的临时密码").toBeTruthy();
  await firstLogin(page, rootUser, rootTemp!, "billing-root-password");

  const userID = randomUUID();
  const orderID = randomUUID();
  // 种子：一位用户和他一笔已关闭的订单（订单详情里的用户链接要用）。
  sql(
    `INSERT INTO users (id, display_name, last_login_at, signup_client) VALUES ('${userID}', '计费 E2E', now(), 'web');` +
      `INSERT INTO orders (id, user_id, product_id, product_code, listing_id, channel, quantity, list_amount_cents, amount_cents, ` +
      `currency, status, idempotency_key, expires_at, closed_at) VALUES ('${orderID}', '${userID}', '${randomUUID()}', 'e2e-order', ` +
      `'${randomUUID()}', 'wechatpay', 1, 100, 100, 'CNY', 'closed', 'e2e-${suffix}', now(), now());`,
  );

  const productCode = `e2e_month_${suffix}`;
  await test.step("新建会员卡、添加上架项并发布", async () => {
    await expect(menu(page, "商品")).toHaveCount(0);
    await menuButton(page, "商品与价格").click();
    await expect(menu(page, "商品")).toBeVisible();
    await menuButton(page, "商品与价格").click();
    await expect(menu(page, "商品")).toHaveCount(0);
    await menuButton(page, "商品与价格").click();
    await page.locator("[data-slot=sidebar-trigger]").click();
    await expect(menu(page, "商品")).not.toBeVisible();
    await menuButton(page, "商品与价格").click();
    await expect(menu(page, "商品")).toBeVisible();
    await menu(page, "商品").click();
    await page.getByRole("button", { name: "新建商品" }).click();
    await page.getByLabel("编码", { exact: true }).fill(productCode);
    await page.getByLabel("名称", { exact: true }).fill("E2E 会员卡");
    await chooseLevel(page);
    await page.getByLabel("每件时长", { exact: true }).fill("1");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByText("这个商品还是草稿")).toBeVisible();

    await page.getByRole("button", { name: "添加上架项" }).click();
    await page.locator('[id="channel"]').click();
    await page.getByRole("option", { name: /^微信支付/ }).click();
    await page.getByLabel("价格", { exact: true }).fill("58");
    await choose(page, "status", "已上架");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByRole("cell", { name: "已上架" })).toBeVisible();

    await page.getByRole("button", { name: "编辑商品" }).click();
    await choose(page, "status", "已发布");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByText("已发布", { exact: true }).first()).toBeVisible();
  });

  await test.step("表单抽屉：宽度、成对字段换行、长表单、冲突提示和出错字段都在视口内", async () => {
    // 另一个页面用地址直接打开；本页在应用里跳转，不整页刷新（侧边栏分组的展开状态在内存里，后面的步骤要用）。
    const productURL = page.url();
    const drawer = page.locator("[data-slot=form-drawer]");
    const body = drawer.locator("[data-slot=form-body]");
    const box = async (selector: string) => (await page.locator(`[id="${selector}"]`).boundingBox())!;
    const discard = async () => {
      await page.keyboard.press("Escape");
      await page.getByRole("button", { name: "放弃修改" }).click();
      await expect(drawer).toHaveCount(0);
    };

    // 1280px（Desktop Chrome 的默认宽度）：抽屉 672px 贴着右边；会员卡的级别和时长成对，在同一行。
    await menu(page, "商品").click();
    await page.getByRole("button", { name: "新建商品" }).click();
    await page.getByLabel("编码", { exact: true }).fill(`${productCode}_draft`);
    // 滑入动画结束后再量；宽度有亚像素误差。
    await expect.poll(async () => Math.round((await drawer.boundingBox())!.x)).toBe(1280 - 672);
    expect((await drawer.boundingBox())!.width).toBeCloseTo(672, 0);
    expect(Math.abs((await box("level")).y - (await box("duration")).y)).toBeLessThanOrEqual(1);
    // 点抽屉左边的遮罩：有修改（填了编码），先确认。
    await page.mouse.click(100, 400);
    await expect(page.getByText("放弃未保存的修改？")).toBeVisible();
    await page.getByRole("button", { name: "继续编辑" }).click();
    await expect(drawer).toBeVisible();

    // 375px：抽屉占满宽度，成对的字段上下排。
    await page.setViewportSize({ width: 375, height: 800 });
    expect((await drawer.boundingBox())!.width).toBeCloseTo(375, 0);
    const level = await box("level");
    expect((await box("duration")).y).toBeGreaterThan(level.y + level.height);
    await discard();
    await page.setViewportSize({ width: 1280, height: 720 });

    // 无关的字段不并排：商品的类型和状态各占一行。
    await page.goto(productURL);
    await page.getByRole("button", { name: "编辑商品" }).click();
    expect((await box("status")).y).toBeGreaterThan((await box("kind")).y + (await box("kind")).height);
    await page.keyboard.press("Escape");
    await expect(drawer).toHaveCount(0);

    // 长表单（优惠）：滚到底部时标题和保存栏仍在视口内；靠上的必填字段没填，保存后它被滚回视口并聚焦。
    await menu(page, "优惠").click();
    await page.getByRole("button", { name: "新建优惠" }).click();
    await page.locator('[id="code"]').fill("E2E");
    await body.evaluate((el) => el.scrollTo(0, el.scrollHeight));
    await expect(drawer.getByRole("heading", { name: "新建优惠" })).toBeInViewport();
    await expect(drawer.getByRole("button", { name: "保存", exact: true })).toBeInViewport();
    await drawer.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.locator('[id="name"]')).toBeFocused();
    await expect(page.locator('[id="name"]')).toBeInViewport();
    await discard();

    // 冲突：打开编辑后，别人在另一个页面改了这个商品；滚到底部保存，冲突提示在视口内，表单换成最新内容。
    await menu(page, "商品").click();
    await page.getByRole("row").filter({ hasText: productCode }).getByRole("link", { name: "E2E 会员卡" }).click();
    await page.getByRole("button", { name: "编辑商品" }).click();
    await page.getByLabel("名称", { exact: true }).fill("E2E 会员卡（我改的）");
    const other = await page.context().newPage();
    await other.goto(productURL);
    await other.getByRole("button", { name: "编辑商品" }).click();
    await other.getByLabel("名称", { exact: true }).fill("E2E 会员卡");
    await other.locator(`[id="description"]`).fill("别人改的说明");
    await other.getByRole("button", { name: "保存", exact: true }).click();
    await expect(other.locator("[data-slot=form-drawer]")).toHaveCount(0);
    await other.close();
    await body.evaluate((el) => el.scrollTo(0, el.scrollHeight));
    await drawer.getByRole("button", { name: "保存", exact: true }).click();
    await expect(drawer.getByText("表单已换成最新内容")).toBeInViewport();
    await expect(page.locator(`[id="description"]`)).toHaveValue("别人改的说明");
    await page.keyboard.press("Escape");
    await expect(drawer).toHaveCount(0);
  });

  await test.step("新建商品用了已有的编码：报错提示显示在抽屉上面", async () => {
    await menu(page, "商品").click();
    await page.getByRole("button", { name: "新建商品" }).click();
    await page.getByLabel("编码", { exact: true }).fill(productCode);
    await page.getByLabel("名称", { exact: true }).fill("重复编码");
    await chooseLevel(page);
    await page.getByLabel("每件时长", { exact: true }).fill("1");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    // 提示也是 role=dialog，按名称找表单抽屉：保存失败后它还开着。
    await expect(page.getByRole("dialog", { name: "新建商品" })).toBeVisible();
    await expectToastOnTop(page, "商品编码已被使用");
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "放弃修改" }).click();
  });

  await test.step("从用户列表按用户 ID 找到种子用户，在用户详情的「会员」里发放、查看并收回", async () => {
    await menuButton(page, "用户管理").click();
    await menu(page, "用户").click();
    // 从工单里贴来的 ID：大写、带空白，按 ID 精确查找。
    await page.getByLabel("按昵称或用户 ID 搜索").fill(`  ${userID.toUpperCase()} `);
    await page.getByRole("button", { name: "搜索" }).click();
    // 以前的运行留下了同名用户：按 ID 查找只剩这一位。
    await expect(page.getByRole("link", { name: "计费 E2E" })).toHaveCount(1);
    await page.getByRole("link", { name: "计费 E2E" }).click();
    await expect(page).toHaveURL(new RegExp(`/users/${userID}$`));
    await page.getByRole("link", { name: "会员", exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/users/${userID}/billing$`));
    // 动作用居中的对话框：窄屏上左右各留 16px。
    await page.setViewportSize({ width: 375, height: 800 });
    await page.getByRole("button", { name: "发放会员" }).click();
    // 打开时有放大动画，等它结束再量。
    await expect.poll(async () => Math.round((await page.getByRole("dialog", { name: "发放会员" }).boundingBox())!.width)).toBe(343);
    await page.keyboard.press("Escape");
    await page.setViewportSize({ width: 1280, height: 720 });
    // 跨过窄屏断点时侧边栏重新挂载，手动展开的分组会收起；后面的步骤要用"商品与价格"里的菜单。
    await menuButton(page, "商品与价格").click();
    await page.getByRole("button", { name: "发放会员" }).click();
    const level = await chooseLevel(page);
    await page.getByLabel("时长", { exact: true }).fill("7");
    await page.getByLabel("发放原因", { exact: true }).fill("E2E 补偿");
    await page.getByRole("button", { name: "发放", exact: true }).click();
    await expect(page.getByRole("cell", { name: `${level} · 7 天` })).toBeVisible();
    await expect(page.getByRole("cell", { name: "加入" })).toBeVisible();

    await page.getByRole("button", { name: "收回授予" }).click();
    await page.getByLabel("原因", { exact: true }).fill("E2E 收回");
    await page.getByRole("dialog").getByRole("button", { name: "收回授予" }).click();
    await expect(page.getByRole("cell", { name: "收回授予" })).toBeVisible();
    await expect(page.getByRole("cell", { name: "收回", exact: true })).toBeVisible();
    await expect(page.getByText("不是会员").first()).toBeVisible();
  });

  await test.step("免费试用：编辑设置、启用、保存，页面显示级别和时长", async () => {
    // 全项目一份设置，以前的运行可能已经启用、填过别的单位：显式启用并选单位。
    await menu(page, "免费试用").click();
    await expect(page).toHaveURL(/\/billing\/trial$/);
    await page.getByRole("button", { name: "编辑设置" }).click();
    const enabled = page.getByRole("dialog").getByRole("switch", { name: "启用" });
    if ((await enabled.getAttribute("aria-checked")) !== "true") await enabled.click();
    await expect(enabled).toHaveAttribute("aria-checked", "true");
    const level = await chooseLevel(page);
    await page.getByLabel("试用时长", { exact: true }).fill("5");
    await page.getByLabel("试用时长的单位").click();
    await page.getByRole("option", { name: "天", exact: true }).click();
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.locator("[data-slot=form-drawer]")).toHaveCount(0);
    const settings = page.locator("dl");
    await expect(settings.getByRole("definition").filter({ hasText: /^启用$/ })).toBeVisible();
    await expect(settings.getByRole("definition").filter({ hasText: new RegExp(`^${level}$`) })).toBeVisible();
    await expect(settings.getByRole("definition").filter({ hasText: /^5 天$/ })).toBeVisible();
  });

  await test.step("新建五个兑换码并下载一次 CSV", async () => {
    await menu(page, "兑换码").click();
    const inputBox = (await page.getByLabel("兑换码", { exact: true }).boundingBox())!;
    const buttonBox = (await page.getByRole("button", { name: "查询", exact: true }).boundingBox())!;
    expect(inputBox.width).toBeGreaterThan(300);
    expect(buttonBox.width).toBeLessThan(100);
    expect(Math.abs(inputBox.y + inputBox.height - buttonBox.y - buttonBox.height)).toBeLessThanOrEqual(1);
    await page.getByRole("button", { name: "新建批次" }).click();
    await page.getByLabel("名称", { exact: true }).fill("E2E 活动码");
    await chooseLevel(page);
    await page.getByLabel("码数量", { exact: true }).fill("5");
    await page.getByRole("button", { name: "生成兑换码" }).click();
    const downloaded = page.waitForEvent("download");
    await page.getByRole("button", { name: "下载 CSV" }).click();
    const download = await downloaded;
    const csv = readFileSync((await download.path())!, "utf8");
    expect(csv.startsWith("\uFEFFcode\r\n")).toBe(true);
    expect(csv.trimEnd().split("\r\n")).toHaveLength(6);
    await page.getByRole("button", { name: "关闭", exact: true }).click();
  });

  await test.step("订单详情里的用户链接直达用户详情的「会员」", async () => {
    await page.goto(`/billing/orders/${orderID}`);
    await page.getByRole("link", { name: userID }).click();
    await expect(page).toHaveURL(new RegExp(`/users/${userID}/billing$`));
    await expect(page.getByRole("heading", { name: /^会员/ })).toBeVisible();
  });

  await test.step("没有权限的员工看不到计费菜单", async () => {
    const staff = `billing-staff-${suffix}`;
    await page.goto("/accounts");
    await page.getByRole("button", { name: "新建员工" }).click();
    await page.getByLabel("用户名").fill(staff);
    await page.getByRole("button", { name: "创建并生成临时密码" }).click();
    const temp = (await page.locator("code").last().innerText()).trim();
    const context = await browser.newContext({ baseURL });
    const other = await context.newPage();
    await firstLogin(other, staff, temp, "billing-staff-password");
    await expect(menuButton(other, "订单与售后")).toHaveCount(0);
    await expect(menuButton(other, "商品与价格")).toHaveCount(0);
    await expect(menu(other, "订单")).toHaveCount(0);
    await expect(menu(other, "商品")).toHaveCount(0);
    await expect(menu(other, "优惠")).toHaveCount(0);
    await expect(menu(other, "兑换码")).toHaveCount(0);
    await other.goto("/billing/products");
    await expect(other).toHaveURL(/\/forbidden/);
    await context.close();
  });

  await test.step("「会员」页签要同时有用户查看和会员查看权限", async () => {
    // 每位员工一个角色，经 psql 直接授予：组合出缺一个权限、两个都有的情况。
    const cases = [
      { name: "user", permissions: ["user:read"] },
      { name: "membership", permissions: ["billing_membership:read"] },
      { name: "order", permissions: ["billing_order:read", "billing_membership:read"] },
      { name: "both", permissions: ["user:read", "billing_membership:read"] },
    ];
    const temps: Record<string, string> = {};
    for (const c of cases) {
      const username = `billing-${c.name}-${suffix}`;
      await page.goto("/accounts");
      await page.getByRole("button", { name: "新建员工" }).click();
      await page.getByLabel("用户名").fill(username);
      await page.getByRole("button", { name: "创建并生成临时密码" }).click();
      temps[c.name] = (await page.locator("code").last().innerText()).trim();
      await page.keyboard.press("Escape");
      const role = randomUUID();
      sql(
        `INSERT INTO staff_roles (id, name) VALUES ('${role}', 'E2E ${c.name} ${suffix}');` +
          c.permissions.map((p) => `INSERT INTO staff_role_permissions (role_id, permission) VALUES ('${role}', '${p}');`).join("") +
          `INSERT INTO staff_account_roles (staff_id, role_id) SELECT id, '${role}' FROM staff_accounts WHERE username = '${username}';`,
      );
    }
    const login = async (name: string) => {
      const context = await browser.newContext({ baseURL });
      const other = await context.newPage();
      await firstLogin(other, `billing-${name}-${suffix}`, temps[name], `billing-${name}-password`);
      return { context, other };
    };

    const onlyUser = await login("user");
    await onlyUser.other.goto(`/users/${userID}`);
    await expect(onlyUser.other.getByText("计费 E2E").first()).toBeVisible();
    await expect(onlyUser.other.getByRole("link", { name: "会员", exact: true })).toHaveCount(0);
    await onlyUser.other.goto(`/users/${userID}/billing`);
    await expect(onlyUser.other).toHaveURL(/\/forbidden/);
    await onlyUser.context.close();

    const onlyMembership = await login("membership");
    await onlyMembership.other.goto(`/users/${userID}/billing`);
    await expect(onlyMembership.other).toHaveURL(/\/forbidden/);
    await onlyMembership.context.close();

    const orders = await login("order");
    await orders.other.goto(`/billing/orders/${orderID}`);
    await expect(orders.other.getByText(userID).first()).toBeVisible();
    await expect(orders.other.getByRole("link", { name: userID })).toHaveCount(0);
    await orders.context.close();

    const both = await login("both");
    await both.other.goto(`/users/${userID}/billing`);
    await expect(both.other.getByRole("heading", { name: /^会员/ })).toBeVisible();
    await both.context.close();
  });
});
