import { test, expect } from '@playwright/test';
import { AuthPage } from '../pages/auth.page';
import { TicketPage } from '../pages/ticket.page';
import { clearInbox, listMessages, waitForMessage } from '../helpers/mailpit';

const adminEmail = process.env.ADMIN_EMAIL || 'admin@example.com';
const adminPassword = process.env.ADMIN_PASSWORD || 'E2eTestPassword!123';
const customerAEmail = process.env.E2E_CUSTOMER_A_EMAIL || '';
const customerAPassword = process.env.E2E_CUSTOMER_A_PASSWORD || '';

test.describe('E2E-05 Full-Text Search & SMTP Alerts (UAT-06, UAT-08)', () => {
  test.beforeEach(async () => {
    await clearInbox();
  });

  test('keyword search and combined filters return exact matching tickets (UAT-06)', async ({
    page,
  }) => {
    const auth = new AuthPage(page);
    const tickets = new TicketPage(page);
    const uniqueToken = `wireguard_${Date.now()}`;
    const subject = `E2E-05 Search ${uniqueToken}`;

    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);
    await expect(page).not.toHaveURL(/\/login/);

    await tickets.gotoNew();
    await tickets.fillTicketForm({
      subject,
      description: `Detailed network diagnostic containing keyword ${uniqueToken}.`,
      priority: 'High',
    });
    await tickets.submitForm();
    await tickets.expectNumericTicketID();

    await tickets.gotoList();
    const searchInput = page.getByLabel(/search/i).or(page.getByPlaceholder(/search/i));
    await searchInput.fill(uniqueToken);

    const priorityFilter = page.getByLabel(/priority/i);
    if (await priorityFilter.isVisible()) {
      await priorityFilter.selectOption({ label: 'High' });
    }

    const statusFilter = page.getByLabel(/status/i);
    if (await statusFilter.isVisible()) {
      await statusFilter.selectOption({ label: 'Open' });
    }

    const searchBtn = page.getByRole('button', { name: /search|filter/i });
    if (await searchBtn.isVisible()) {
      await searchBtn.click();
    } else {
      await searchInput.press('Enter');
    }

    await expect(page.getByText(subject)).toBeVisible();
  });

  test('customer search never leaks internal notes text or other tickets (UAT-04, UAT-06)', async ({
    browser,
  }) => {
    test.skip(!customerAEmail || !customerAPassword, 'E2E_CUSTOMER_A_* credentials not configured');

    const staffCtx = await browser.newContext();
    const staffPage = await staffCtx.newPage();
    const staffAuth = new AuthPage(staffPage);
    const staffTickets = new TicketPage(staffPage);
    const secretNote = `CONFIDENTIAL_NOTE_${Date.now()}`;

    await staffAuth.gotoLogin();
    await staffAuth.login(adminEmail, adminPassword);
    await staffTickets.gotoNew();
    await staffTickets.fillTicketForm({
      subject: `E2E-05 Private Note Check ${Date.now()}`,
      description: 'Public ticket description.',
    });
    await staffTickets.submitForm();
    await staffTickets.expectNumericTicketID();

    const noteTab = staffPage.getByRole('tab', { name: /internal note/i });
    if (await noteTab.isVisible()) {
      await noteTab.click();
    }
    await staffPage.getByLabel(/internal note|note/i).fill(secretNote);
    await staffPage.getByRole('button', { name: /add note|save note|post note/i }).click();
    await expect(staffPage.getByText(secretNote)).toBeVisible();
    await staffCtx.close();

    const custCtx = await browser.newContext();
    const custPage = await custCtx.newPage();
    const custAuth = new AuthPage(custPage);
    const custTickets = new TicketPage(custPage);
    await custAuth.gotoLogin();
    await custAuth.login(customerAEmail, customerAPassword);
    await custTickets.gotoList();

    const searchInput = custPage.getByLabel(/search/i).or(custPage.getByPlaceholder(/search/i));
    await searchInput.fill(secretNote);
    await searchInput.press('Enter');
    await expect(custPage.locator('body')).not.toContainText(secretNote);
    await custCtx.close();
  });

  test('public reply triggers Mailpit email alert while internal note does not email customer (UAT-08)', async ({
    page,
  }) => {
    test.skip(!customerAEmail || !customerAPassword, 'E2E_CUSTOMER_A_* credentials not configured');

    const auth = new AuthPage(page);
    const tickets = new TicketPage(page);
    const publicText = `Public update for email alert ${Date.now()}`;
    const internalText = `Internal secret no email ${Date.now()}`;

    await auth.gotoLogin();
    await auth.login(customerAEmail, customerAPassword);
    await tickets.gotoNew();
    await tickets.fillTicketForm({
      subject: `E2E-05 Email Alert ${Date.now()}`,
      description: 'Verifying SMTP alert via Mailpit.',
    });
    await tickets.submitForm();
    const uidText = await tickets.expectNumericTicketID();
    const ticketUrl = page.url();

    // Clear creation emails before testing replies
    await clearInbox();

    // Switch to Admin/Staff and post a public reply + internal note
    await auth.logout();
    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);
    await page.goto(ticketUrl);

    const publicTab = page.getByRole('tab', { name: /public reply/i });
    if (await publicTab.isVisible()) {
      await publicTab.click();
    }
    await page.getByLabel(/reply|comment/i).fill(publicText);
    await page.getByRole('button', { name: /post reply|send reply|add comment/i }).click();

    const replyMail = await waitForMessage({
      to: customerAEmail,
      subjectContains: uidText.replace('#', ''),
      timeoutMs: 10_000,
    });
    expect(replyMail.Text).toContain(publicText);

    // Clear inbox, post internal note, and verify NO email is sent to Customer
    await clearInbox();
    const noteTab = page.getByRole('tab', { name: /internal note/i });
    if (await noteTab.isVisible()) {
      await noteTab.click();
    }
    await page.getByLabel(/internal note|note/i).fill(internalText);
    await page.getByRole('button', { name: /add note|save note|post note/i }).click();
    await expect(page.getByText(internalText)).toBeVisible();

    const messagesAfterNote = await listMessages();
    const leakedToCustomer = messagesAfterNote.filter((m) =>
      m.To?.some((addr) => addr.Address.toLowerCase() === customerAEmail.toLowerCase()),
    );
    expect(leakedToCustomer).toHaveLength(0);
  });
});
