import { test, expect } from '@playwright/test';
import { AuthPage } from '../pages/auth.page';

const adminEmail = process.env.ADMIN_EMAIL || 'admin@example.com';
const adminPassword = process.env.ADMIN_PASSWORD || 'E2eTestPassword!123';
const customerAEmail = process.env.E2E_CUSTOMER_A_EMAIL || '';
const customerAPassword = process.env.E2E_CUSTOMER_A_PASSWORD || '';
const agentEmail = process.env.E2E_AGENT_EMAIL || '';
const agentPassword = process.env.E2E_AGENT_PASSWORD || '';

test.describe('E2E-06 Dashboard, PDF Report & Notices (UAT-09, UAT-10)', () => {
  test('admin dashboard summary returns live counts and exports valid PDF report (UAT-09)', async ({
    page,
  }) => {
    const auth = new AuthPage(page);
    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);
    await expect(page).not.toHaveURL(/\/login/);

    const summaryRes = await page.request.get('/reports/summary');
    expect(summaryRes.status()).toBe(200);
    const summary = (await summaryRes.json()) as {
      total: number;
      open: number;
      pending: number;
      resolved: number;
      closed: number;
    };
    expect(typeof summary.total).toBe('number');
    expect(typeof summary.open).toBe('number');
    expect(typeof summary.pending).toBe('number');
    expect(typeof summary.resolved).toBe('number');
    expect(typeof summary.closed).toBe('number');
    expect(summary.total).toBeGreaterThanOrEqual(summary.open);

    const pdfRes = await page.request.get('/reports/export.pdf');
    expect(pdfRes.status()).toBe(200);
    expect(pdfRes.headers()['content-type']).toContain('application/pdf');
    const pdfBytes = await pdfRes.body();
    expect(pdfBytes.byteLength).toBeGreaterThan(0);
    expect(pdfBytes.subarray(0, 8).toString('utf8')).toContain('%PDF-1.');
  });

  test('customer and support agent cannot access management reports (403 Forbidden)', async ({
    browser,
  }) => {
    const nonManagers = [
      { role: 'customer', email: customerAEmail, password: customerAPassword },
      { role: 'support_agent', email: agentEmail, password: agentPassword },
    ].filter((u) => u.email && u.password);

    test.skip(
      nonManagers.length === 0,
      'E2E_CUSTOMER_A_* or E2E_AGENT_* credentials not configured',
    );

    for (const user of nonManagers) {
      const ctx = await browser.newContext();
      const page = await ctx.newPage();
      const auth = new AuthPage(page);
      await auth.gotoLogin();
      await auth.login(user.email, user.password);
      await expect(page).not.toHaveURL(/\/login/);

      const summaryRes = await ctx.request.get('/reports/summary');
      expect(summaryRes.status()).toBe(403);

      const pdfRes = await ctx.request.get('/reports/export.pdf');
      expect(pdfRes.status()).toBe(403);
      await ctx.close();
    }
  });

  test('admin activates and deactivates internal notice immediately without restart (UAT-10)', async ({
    page,
  }) => {
    const auth = new AuthPage(page);
    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);
    await expect(page).not.toHaveURL(/\/login/);

    const title = `E2E-06 Notice ${Date.now()}`;
    const message = 'Scheduled maintenance window verification.';

    const createRes = await page.request.post('/admin/notices', {
      data: {
        title,
        message,
        is_active: true,
      },
    });
    expect(createRes.status()).toBe(201);
    const created = (await createRes.json()) as { id: string; is_active: boolean };
    expect(created.id).toBeTruthy();
    expect(created.is_active).toBe(true);

    // Active notice appears immediately
    const activeRes = await page.request.get('/notices/active');
    expect(activeRes.status()).toBe(200);
    const activeList = (await activeRes.json()) as Array<{ id: string; title: string }>;
    expect(activeList.some((n) => n.id === created.id && n.title === title)).toBe(true);

    // Deactivate notice -> disappears immediately
    const deactRes = await page.request.post(`/admin/notices/${created.id}/deactivate`);
    expect(deactRes.status()).toBe(200);

    const activeAfterRes = await page.request.get('/notices/active');
    expect(activeAfterRes.status()).toBe(200);
    const activeAfterList = (await activeAfterRes.json()) as Array<{ id: string }>;
    expect(activeAfterList.some((n) => n.id === created.id)).toBe(false);

    // Clean up test notice
    const delRes = await page.request.delete(`/admin/notices/${created.id}`);
    expect(delRes.status()).toBe(204);
  });
});
