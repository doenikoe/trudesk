import { test, expect } from '@playwright/test';
import { BasePage } from '../pages/base.page';
import { clearInbox, listMessages } from '../helpers/mailpit';

test.describe('E2E-00 Smoke', () => {
  test('home page renders and health endpoint responds OK', async ({ page, request }) => {
    const home = new BasePage(page);
    await home.goto('/');
    await home.expectHealthyHeading();

    const health = await request.get('/healthz');
    expect(health.status()).toBe(200);
  });

  test('mailpit REST API is reachable and inbox can be cleared', async () => {
    await clearInbox();
    const messages = await listMessages();
    expect(Array.isArray(messages)).toBe(true);
    expect(messages.length).toBe(0);
  });
});
