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

// pick 在 PickerField 里按名称或编码搜，点选搜索结果。
async function pick(page: Page, label: string, search: string, option: string) {
  await page.getByLabel(label, { exact: true }).fill(search);
  await page.getByRole("button", { name: option }).click();
}

// expectToastOnTop 断言提示出现并且在最上层：对话框打开时，提示不能被对话框挡住。
async function expectToastOnTop(page: Page, text: string) {
  const toast = page.locator("[data-slot=toast]").filter({ hasText: text });
  await expect(toast).toBeVisible();
  const box = (await toast.boundingBox())!;
  const onTop = await page.evaluate(
    ([x, y]) => document.elementFromPoint(x, y)?.closest("[data-slot=toast]") !== null,
    [box.x + box.width / 2, box.y + box.height / 2],
  );
  expect(onTop, "提示被对话框挡住了").toBe(true);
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
    `INSERT INTO users (id, display_name, last_login_at, signup_client) VALUES ('${userID}', '计费 E2E', now(), 'web');`,
  ]);

  const productCode = `e2e_month_${suffix}`;
  await test.step("新建月卡、添加上架项并发布", async () => {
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
    await page.getByLabel("名称", { exact: true }).fill("E2E 月卡");
    await page.getByLabel("计费周期", { exact: true }).fill("1");
    // 会员、积分是业务能力清单（internal/app/capabilities_billing.go）预置的。
    await choose(page, "grants[0].group", "会员");
    await choose(page, "grants[0].level", "专业版");
    await page.getByRole("button", { name: "添加权益" }).click();
    await choose(page, "grants[1].type", "额度");
    await choose(page, "grants[1].key", "积分");
    await page.locator('[id="grants[1].amount"]').fill("5000");
    await page.locator('[id="grants[1].per"]').fill("1");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByText("这个商品还是草稿")).toBeVisible();

    await page.getByRole("button", { name: "添加上架项" }).click();
    await page.locator('[id="channel"]').click();
    await page.getByRole("option", { name: /^微信支付/ }).click();
    await page.getByLabel("金额", { exact: true }).fill("58");
    await choose(page, "status", "已上架");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByRole("cell", { name: "已上架" })).toBeVisible();

    await page.getByRole("button", { name: "编辑商品" }).click();
    await choose(page, "status", "已发布");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByText("已发布", { exact: true }).first()).toBeVisible();
  });

  await test.step("新建商品用了已有的编码：报错提示显示在对话框上面", async () => {
    await menu(page, "商品").click();
    await page.getByRole("button", { name: "新建商品" }).click();
    await page.getByLabel("编码", { exact: true }).fill(productCode);
    await page.getByLabel("名称", { exact: true }).fill("重复编码");
    await page.getByLabel("计费周期", { exact: true }).fill("1");
    await choose(page, "grants[0].group", "会员");
    await choose(page, "grants[0].level", "基础版");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    // 提示也是 role=dialog，按名称找表单对话框：保存失败后它还开着。
    await expect(page.getByRole("dialog", { name: "新建商品" })).toBeVisible();
    await expectToastOnTop(page, "商品编码已被使用");
    await page.keyboard.press("Escape");
  });

  await test.step("给种子用户授予、查看权益并收回", async () => {
    await menuButton(page, "订单与售后").click();
    await menu(page, "用户权益与授予").click();
    await page.getByLabel("用户 ID").fill(userID);
    await page.getByRole("button", { name: "查看", exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/billing/users/${userID}$`));
    await page.getByRole("button", { name: "发放权益" }).click();
    await pick(page, "商品", productCode, `E2E 月卡（${productCode}）`);
    await page.getByLabel("发放原因", { exact: true }).fill("E2E 补偿");
    await page.getByRole("button", { name: "发放", exact: true }).click();
    await expect(page.getByRole("cell", { name: "会员 · 专业版" }).first()).toBeVisible();

    await page.getByRole("button", { name: "收回授予" }).click();
    await page.getByLabel("原因", { exact: true }).fill("E2E 收回");
    await page.getByRole("dialog").getByRole("button", { name: "收回授予" }).click();
    await expect(page.getByText(/原因：收回授予/)).toBeVisible();
    await expect(page.getByRole("cell", { name: "有效期提前结束" }).first()).toBeVisible();
  });

  await test.step("新建五个兑换码并下载一次 CSV", async () => {
    await menu(page, "兑换码").click();
    const inputBox = (await page.getByLabel("兑换码", { exact: true }).boundingBox())!;
    const buttonBox = (await page.getByRole("button", { name: "查询", exact: true }).boundingBox())!;
    expect(inputBox.width).toBeGreaterThan(300);
    expect(buttonBox.width).toBeLessThan(100);
    expect(Math.abs(inputBox.y + inputBox.height - buttonBox.y - buttonBox.height)).toBeLessThanOrEqual(1);
    await page.getByRole("button", { name: "新建批次" }).click();
    await pick(page, "商品", productCode, `E2E 月卡（${productCode}）`);
    await page.getByLabel("名称", { exact: true }).fill("E2E 活动码");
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
});
