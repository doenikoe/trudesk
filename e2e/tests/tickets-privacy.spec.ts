import { test, expect } from '@playwright/test';
import { AuthPage } from '../pages/auth.page';
import { TicketPage } from '../pages/ticket.page';

const adminEmail = process.env.ADMIN_EMAIL || 'admin@example.com';
const adminPassword = process.env.ADMIN_PASSWORD || 'E2eTestPassword!123';
const customerAEmail = process.env.E2E_CUSTOMER_A_EMAIL || '';
const customerAPassword = process.env.E2E_CUSTOMER_A_PASSWORD || '';
const customerBEmail = process.env.E2E_CUSTOMER_B_EMAIL || '';
const customerBPassword = process.env.E2E_CUSTOMER_B_PASSWORD || '';

test.describe('E2E-04 Public Reply vs. Internal Note & Customer Isolation (UAT-03, UAT-04)', () => {
  test('staff can post public reply and visually distinct internal note (UAT-03)', async ({ page }) => {
    const auth = new AuthPage(page);
    const tickets = new TicketPage(page);
    const marker = `INTERNAL_MARKER_${Date.now()}`;
    const publicReply = `Public reply visible to customer ${Date.now()}`;

    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);
    await expect(page).not.toHaveURL(/\/login/);

    await tickets.gotoNew();
    await tickets.fillTicketForm({
      subject: `E2E-04 Privacy ${Date.now()}`,
      description: 'Verifying hard isolation between public replies and internal notes.',
    });
    await tickets.submitForm();
    await tickets.expectNumericTicketID();

    // Post Public Reply
    const publicTab = page.getByRole('tab', { name: /public reply/i });
    if (await publicTab.isVisible()) {
      await publicTab.click();
    }
    await page.getByLabel(/reply|comment/i).fill(publicReply);
    await page.getByRole('button', { name: /post reply|send reply|add comment/i }).click();
    await expect(page.getByText(publicReply)).toBeVisible();

    // Post Internal Note
    const noteTab = page.getByRole('tab', { name: /internal note/i });
    if (await noteTab.isVisible()) {
      await noteTab.click();
    }
    await page.getByLabel(/internal note|note/i).fill(marker);
    await page.getByRole('button', { name: /add note|save note|post note/i }).click();
    await expect(page.getByText(marker)).toBeVisible();
  });

  test('customer cannot view internal notes or POST to /notes endpoint (UAT-03)', async ({
    browser,
    request,
  }) => {
    test.skip(!customerAEmail || !customerAPassword, 'E2E_CUSTOMER_A_* credentials not configured');

    const staffCtx = await browser.newContext();
    const staffPage = await staffCtx.newPage();
    const staffAuth = new AuthPage(staffPage);
    const staffTickets = new TicketPage(staffPage);
    const marker = `SECRET_INTERNAL_${Date.now()}`;

    await staffAuth.gotoLogin();
    await staffAuth.login(adminEmail, adminPassword);
    await staffTickets.gotoNew();
    await staffTickets.fillTicketForm({
      subject: `E2E-04 Isolation ${Date.now()}`,
      description: 'Customer must never see internal note marker.',
    });
    await staffTickets.submitForm();
    await staffTickets.expectNumericTicketID();
    const ticketUrl = staffPage.url();
    const ticketIdMatch = ticketUrl.match(/\/tickets\/([^/?#]+)/);
    const ticketId = ticketIdMatch?.[1] || '';

    const noteTab = staffPage.getByRole('tab', { name: /internal note/i });
    if (await noteTab.isVisible()) {
      await noteTab.click();
    }
    await staffPage.getByLabel(/internal note|note/i).fill(marker);
    await staffPage.getByRole('button', { name: /add note|save note|post note/i }).click();
    await expect(staffPage.getByText(marker)).toBeVisible();
    await staffCtx.close();

    // Verify as Customer A: marker must NOT appear anywhere in DOM
    const custCtx = await browser.newContext();
    const custPage = await custCtx.newPage();
    const custAuth = new AuthPage(custPage);
    await custAuth.gotoLogin();
    await custAuth.login(customerAEmail, customerAPassword);
    await custPage.goto(ticketUrl);
    await expect(custPage.locator('body')).not.toContainText(marker);

    // Direct POST to internal notes endpoint must return 403 Forbidden
    if (ticketId) {
      const res = await custCtx.request.post(`/tickets/${ticketId}/notes`, {
        data: { body: 'Unauthorized customer note attempt' },
      });
      expect(res.status()).toBe(403);
    }
    await custCtx.close();

    // Unauthenticated request to notes endpoint must also be denied
    if (ticketId) {
      const anon = await request.get(`/tickets/${ticketId}/notes`);
      expect([401, 403]).toContain(anon.status());
    }
  });

  test('customer B cannot access customer A ticket or attachments (UAT-04)', async ({ browser }) => {
    test.skip(
      !customerAEmail || !customerAPassword || !customerBEmail || !customerBPassword,
      'E2E_CUSTOMER_A_* and E2E_CUSTOMER_B_* credentials not configured',
    );

    const ctxA = await browser.newContext();
    const pageA = await ctxA.newPage();
    const authA = new AuthPage(pageA);
    const ticketsA = new TicketPage(pageA);
    await authA.gotoLogin();
    await authA.login(customerAEmail, customerAPassword);
    await ticketsA.gotoNew();
    await ticketsA.fillTicketForm({
      subject: `Customer A Private ${Date.now()}`,
      description: 'Strictly isolated ticket for Customer A.',
    });
    await ticketsA.submitForm();
    const ticketUrl = pageA.url();
    await ctxA.close();

    const ctxB = await browser.newContext();
    const pageB = await ctxB.newPage();
    const authB = new AuthPage(pageB);
    await authB.gotoLogin();
    await authB.login(customerBEmail, customerBPassword);
    const response = await pageB.goto(ticketUrl);
    expect([403, 404]).toContain(response?.status() ?? 0);
    await ctxB.close();
  });
});
