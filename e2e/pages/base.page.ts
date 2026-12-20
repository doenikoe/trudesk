import { type Page, expect } from '@playwright/test';

/**
 * Base Page Object enforcing resilient locators (getByRole, getByLabel, getByTestId).
 * Avoid fragile CSS/XPath selectors in subclasses.
 */
export class BasePage {
  constructor(protected readonly page: Page) {}

  async goto(path = '/'): Promise<void> {
    await this.page.goto(path);
  }

  async expectHealthyHeading(): Promise<void> {
    await expect(this.page.getByRole('heading', { level: 1 })).toBeVisible();
  }
}
