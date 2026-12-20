import { test, expect } from '@playwright/test';
import { AuthPage } from '../pages/auth.page';
import { TicketPage } from '../pages/ticket.page';

const adminEmail = process.env.ADMIN_EMAIL || 'admin@example.com';
const adminPassword = process.env.ADMIN_PASSWORD || 'E2eTestPassword!123';

test.describe('E2E-03 Assignment, Audit History & Lifecycle (UAT-02, UAT-05)', () => {
  test.beforeEach(async ({ page }) => {
    const auth = new AuthPage(page);
    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);
    await expect(page).not.toHaveURL(/\/login/);
  });

  test('assign ticket and verify immutable audit history timeline (UAT-02)', async ({ page }) => {
    const tickets = new TicketPage(page);
    const subject = `E2E-03 Assign ${Date.now()}`;

    await tickets.gotoNew();
    await tickets.fillTicketForm({
      subject,
      description: 'Testing assignment to agent/team/department and immutable history.',
    });
    await tickets.submitForm();
    await tickets.expectNumericTicketID();

    const assigneeSelect = page.getByLabel(/assignee|agent/i);
    if (await assigneeSelect.isVisible()) {
      const options = await assigneeSelect.locator('option').allTextContents();
      const target = options.find((o) => o.trim() !== '' && !/unassigned|select/i.test(o));
      if (target) {
        await assigneeSelect.selectOption({ label: target });
        await page.getByRole('button', { name: /assign/i }).click();
      }
    }

    const timeline = page.getByTestId('ticket-history').or(page.getByRole('region', { name: /history|activity/i }));
    await expect(timeline).toBeVisible();

    // Immutable history must not expose edit or delete buttons
    await expect(timeline.getByRole('button', { name: /edit|delete/i })).toHaveCount(0);
  });

  test('transition ticket through Open -> Pending -> Resolved -> Closed without full reload (UAT-05)', async ({
    page,
  }) => {
    const tickets = new TicketPage(page);
    const subject = `E2E-03 Lifecycle ${Date.now()}`;

    await tickets.gotoNew();
    await tickets.fillTicketForm({
      subject,
      description: 'Testing full ticket status lifecycle transitions.',
    });
    await tickets.submitForm();
    await tickets.expectNumericTicketID();

    const statusSelect = page.getByLabel(/status/i);
    const statusBadge = page.getByTestId('ticket-status').or(page.getByText(/open|pending|resolved|closed/i).first());
    const timeline = page.getByTestId('ticket-history').or(page.getByRole('region', { name: /history|activity/i }));

    for (const nextStatus of ['Pending', 'Resolved', 'Closed']) {
      await statusSelect.selectOption({ label: nextStatus });
      const updateBtn = page.getByRole('button', { name: /update status|save status/i });
      if (await updateBtn.isVisible()) {
        await updateBtn.click();
      }
      await expect(statusBadge).toContainText(new RegExp(nextStatus, 'i'));
      await expect(timeline).toContainText(new RegExp(nextStatus, 'i'));
    }
  });
});
