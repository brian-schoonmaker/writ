import { expect, type Page } from "@playwright/test";

export const phone = { width: 375, height: 740 };

/** Nothing sticks out of the page sideways, and every control can be seen. */
export async function expectFits(page: Page) {
  const outside = await page.evaluate(() => {
    const width = document.documentElement.clientWidth;
    const scrolls = (e: Element | null): boolean => e !== null && e !== document.body && (["auto", "scroll"].includes(getComputedStyle(e).overflowX) || scrolls(e.parentElement));
    return [...document.querySelectorAll("body *")]
      .filter((e) => {
        const r = e.getBoundingClientRect();
        return r.width > 0 && (r.right > width + 1 || r.left < -1) && !scrolls(e.parentElement);
      })
      .map((e) => `${e.tagName.toLowerCase()}.${e.className} ${(e.textContent ?? "").slice(0, 40)}`)
      .slice(0, 5);
  });
  expect.soft(outside, `sticks out of ${page.url()}`).toEqual([]);
  // Text can spill out of an element that fits.
  const spill = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect.soft(spill, `${page.url()} scrolls sideways`).toBeLessThanOrEqual(0);
}
