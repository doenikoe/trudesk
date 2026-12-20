import { test, expect } from '@playwright/test';
import { AuthPage } from '../pages/auth.page';
import { TicketPage } from '../pages/ticket.page';

const adminEmail = process.env.ADMIN_EMAIL || 'admin@example.com';
const adminPassword = process.env.ADMIN_PASSWORD || 'E2eTestPassword!123';

test.describe('E2E-02 Core Ticketing, Attachments & Templates (UAT-01, UAT-11)', () => {
  test.beforeEach(async ({ page }) => {
    const auth = new AuthPage(page);
    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);
    await expect(page).not.toHaveURL(/\/login/);
  });

  test('missing required fields show validation error while preserving input', async ({ page }) => {
    const tickets = new TicketPage(page);
    await tickets.gotoNew();
    await tickets.fillTicketForm({
      subject: '',
      description: 'Preserve this description text during validation.',
    });
    await tickets.submitForm();

    await expect(page.getByText(/subject is required/i)).toBeVisible();
    await expect(page.getByLabel(/description|issue/i)).toHaveValue(
      'Preserve this description text during validation.',
    );
  });

  test('create ticket with plain numeric UID, edit metadata, and verify persistence (UAT-01)', async ({
    page,
  }) => {
    const runId = Date.now();
    const subject = `E2E-02 Ticket ${runId}`;
    const updatedSubject = `E2E-02 Updated ${runId}`;
    const tickets = new TicketPage(page);

    await tickets.gotoNew();
    await tickets.fillTicketForm({
      subject,
      description: 'Automated Playwright ticket creation flow.',
    });
    await tickets.submitForm();

    const uidText = await tickets.expectNumericTicketID();
    expect(uidText).toMatch(/#?\d{4,}/);

    // Edit subject inline without full page reload
    await page.getByLabel(/subject/i).fill(updatedSubject);
    await page.getByRole('button', { name: /save|update/i }).click();
    await expect(page.getByText(updatedSubject)).toBeVisible();
  });

  test('upload valid log attachment and reject disallowed HTML upload', async ({ page }) => {
    const tickets = new TicketPage(page);
    await tickets.gotoNew();
    await tickets.fillTicketForm({
      subject: `E2E-02 Attachment ${Date.now()}`,
      description: 'Attachment validation test.',
    });
    await tickets.submitForm();
    await tickets.expectNumericTicketID();

    // Valid plain-text log upload
    await tickets.uploadAttachment({
      name: 'diagnostic.log',
      mimeType: 'text/plain',
      buffer: Buffer.from('error=timeout\nstatus=504\n'),
    });
    await expect(page.getByText('diagnostic.log')).toBeVisible();

    // Disallowed HTML upload must be rejected
    await tickets.uploadAttachment({
      name: 'payload.html',
      mimeType: 'text/html',
      buffer: Buffer.from('<html><script>alert(1)</script></html>'),
    });
    await expect(page.getByText(/disallowed file type/i)).toBeVisible();
  });

  test('selecting a ticket template populates subject and body fields (UAT-11)', async ({ page }) => {
    const tickets = new TicketPage(page);
    await tickets.gotoNew();

    const templateSelect = page.getByLabel(/template/i);
    await expect(templateSelect).toBeVisible();
    const options = await templateSelect.locator('option').allTextContents();
    const firstTemplate = options.find((o) => o.trim() !== '' && !/select|none/i.test(o));
    test.skip(!firstTemplate, 'No seeded ticket template available in test database');

    await tickets.selectTemplate(firstTemplate!);
    await expect(page.getByLabel(/subject/i)).not.toHaveValue('');
    await expect(page.getByLabel(/description|issue/i)).not.toHaveValue('');
  });
});
