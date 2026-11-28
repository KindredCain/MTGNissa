import { test, expect, type Page } from "@playwright/test";
import { mock_api } from "./mock-api";

async function hold_searches(page: Page) {
  await page.addInitScript(() => {
    const original = window.fetch.bind(window);
    const searches: { q: string; aborted: boolean }[] = [];
    Object.assign(window, { held_searches: searches });
    window.fetch = (input, options) => {
      const url = new URL(
        input instanceof Request ? input.url : String(input),
        location.href,
      );
      const q = url.searchParams.get("q") ?? "";
      if (
        (url.pathname.endsWith("/search") ||
          url.pathname === "/api/v1/cards") &&
        q.startsWith("hold-")
      ) {
        const search = { q, aborted: false };
        searches.push(search);
        return new Promise<Response>((_resolve, reject) => {
          const abort = () => {
            search.aborted = true;
            reject(new DOMException("Search canceled", "AbortError"));
          };
          options?.signal?.addEventListener("abort", abort, { once: true });
          if (options?.signal?.aborted) abort();
        });
      }
      return original(input, options);
    };
  });
}

async function held_searches(page: Page) {
  return page.evaluate(
    () =>
      (
        window as unknown as {
          held_searches: { q: string; aborted: boolean }[];
        }
      ).held_searches,
  );
}

test("global search cancels obsolete queries on replacement and navigation without errors", async ({
  page,
}) => {
  await mock_api(page);
  await hold_searches(page);
  await page.goto("/search?q=hold-first");
  await expect
    .poll(async () =>
      (await held_searches(page)).filter((item) => !item.aborted),
    )
    .toEqual([{ q: "hold-first", aborted: false }]);
  const input = page.getByRole("textbox", { name: "搜索卡牌或输入语法…" });
  await input.fill("hold-second");
  await input.press("Enter");
  await expect
    .poll(async () =>
      (await held_searches(page)).filter((item) => !item.aborted),
    )
    .toEqual([{ q: "hold-second", aborted: false }]);
  await page
    .getByRole("navigation", { name: "主导航" })
    .getByRole("link", { name: "卡组", exact: true })
    .click();
  await expect(page).toHaveURL("/decks");
  await expect
    .poll(async () =>
      (await held_searches(page)).filter((item) => !item.aborted),
    )
    .toEqual([]);
  await expect(page.getByRole("dialog", { name: "操作失败" })).toHaveCount(0);
});

for (const action of ["close", "navigate"] as const) {
  test(`add-card search cancels its imperative request on ${action} without errors`, async ({
    page,
  }) => {
    await mock_api(page);
    await hold_searches(page);
    await page.goto("/decks/1");
    await page.getByRole("link", { name: "编辑卡组", exact: true }).click();
    await page.getByRole("button", { name: "增加卡牌", exact: true }).click();
    const modal = page.getByRole("dialog", { name: "增加卡牌", exact: true });
    await modal
      .getByRole("textbox", { name: "搜索加入卡组的卡牌" })
      .fill("hold-first");
    await modal.getByRole("button", { name: "搜索", exact: true }).click();
    await expect
      .poll(() => held_searches(page))
      .toEqual([{ q: "hold-first", aborted: false }]);
    if (action === "close") {
      await modal.getByRole("button", { name: "×", exact: true }).click();
      await expect(modal).toHaveCount(0);
    } else {
      await page.goBack();
      await expect(page).toHaveURL("/decks/1");
    }
    await expect
      .poll(() => held_searches(page))
      .toEqual([{ q: "hold-first", aborted: true }]);
    await expect(page.getByRole("dialog", { name: "操作失败" })).toHaveCount(0);
    if (action === "close") {
      await page.getByRole("button", { name: "增加卡牌", exact: true }).click();
      await modal.getByRole("button", { name: "搜索", exact: true }).click();
      await expect(
        modal.getByRole("button", { name: "测试卡牌 2", exact: true }),
      ).toBeVisible();
      await expect(page.getByRole("dialog", { name: "操作失败" })).toHaveCount(
        0,
      );
    }
  });
}

test("Set card name search cancels replaced and abandoned imperative requests", async ({
  page,
}) => {
  await mock_api(page);
  await hold_searches(page);
  await page.goto("/sets/KLD/cards?language=en");
  const input = page.getByRole("textbox", { name: "按卡名关键字搜索" });
  await input.fill("accepted");
  await input.press("Enter");
  await expect(page).toHaveURL(/q=accepted/);
  const first_card = page.getByRole("link", {
    name: "查看测试卡牌 1",
    exact: true,
  });
  await expect(first_card).toBeVisible();
  await page.route("**/api/v1/cards?**", (route) => {
    if (new URL(route.request().url()).searchParams.get("q") !== "failure")
      return route.fallback();
    return route.fulfill({
      status: 503,
      json: {
        status: 503,
        data: null,
        error: { code: "dependency_unavailable", message: "Search failed" },
        request_id: "test",
      },
    });
  });
  await input.fill("failure");
  await input.press("Enter");
  const error = page.getByRole("dialog", { name: "操作失败" });
  await expect(error).toBeVisible();
  await expect(page).toHaveURL(/q=accepted/);
  await error.getByRole("button", { name: "关闭", exact: true }).click();
  await expect(first_card).toBeVisible();
  await input.fill("hold-first");
  await input.press("Enter");
  await expect
    .poll(() => held_searches(page))
    .toEqual([{ q: "hold-first", aborted: false }]);
  await input.fill("hold-second");
  await input.press("Enter");
  await expect
    .poll(() => held_searches(page))
    .toEqual([
      { q: "hold-first", aborted: true },
      { q: "hold-second", aborted: false },
    ]);
  await page
    .getByRole("navigation", { name: "主导航" })
    .getByRole("link", { name: "卡组", exact: true })
    .click();
  await expect(page).toHaveURL("/decks");
  await expect
    .poll(() => held_searches(page))
    .toEqual([
      { q: "hold-first", aborted: true },
      { q: "hold-second", aborted: true },
    ]);
  await expect(page.getByRole("dialog", { name: "操作失败" })).toHaveCount(0);
});
