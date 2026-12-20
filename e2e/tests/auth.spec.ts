import { test, expect } from '@playwright/test';
import { AuthPage } from '../pages/auth.page';
import { clearInbox, waitForMessage } from '../helpers/mailpit';

const adminEmail = process.env.ADMIN_EMAIL || 'admin@example.com';
const adminPassword = process.env.ADMIN_PASSWORD || 'E2eTestPassword!123';

test.describe('E2E-01 Auth, Password Reset & Rate Limit (UAT-07)', () => {
  test.beforeEach(async () => {
    await clearInbox();
  });

  test('valid local login sets HttpOnly SameSite=Lax cookie and redirects', async ({ page, context }) => {
    const auth = new AuthPage(page);
    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);

    await expect(page).not.toHaveURL(/\/login/);

    const cookies = await context.cookies();
    const session = cookies.find((c) => c.name === 'trudesk_session');
    expect(session).toBeDefined();
    expect(session?.httpOnly).toBe(true);
    expect(session?.sameSite).toBe('Lax');
  });

  test('invalid credentials show generic error without user enumeration', async ({ page }) => {
    const auth = new AuthPage(page);
    await auth.gotoLogin();
    await auth.login('nonexistent@example.com', 'WrongPassword!123');
    await auth.expectGenericAuthError();
  });

  test('logout invalidates session and redirects protected routes to /login', async ({ page }) => {
    const auth = new AuthPage(page);
    await auth.gotoLogin();
    await auth.login(adminEmail, adminPassword);
    await expect(page).not.toHaveURL(/\/login/);

    await auth.logout();
    await expect(page).toHaveURL(/\/login/);

    await page.goto('/tickets');
    await expect(page).toHaveURL(/\/login/);
  });

  test('password reset delivers single-use token email via Mailpit', async ({ page }) => {
    const auth = new AuthPage(page);
    await auth.gotoForgotPassword();
    await auth.requestPasswordReset(adminEmail);

    const msg = await waitForMessage({
      to: adminEmail,
      subjectContains: 'Password Reset',
      timeoutMs: 10_000,
    });
    const tokenMatch = msg.Text.match(/token=([A-Za-z0-9\-_]+)/);
    expect(tokenMatch?.[1]).toBeTruthy();

    const token = tokenMatch![1];
    await auth.gotoResetPassword(token);
    await auth.submitNewPassword(adminPassword);

    // Reusing the same single-use token must fail
    await auth.gotoResetPassword(token);
    await auth.submitNewPassword('AnotherPass!456');
    await expect(page.getByText(/invalid or expired/i)).toBeVisible();
  });

  test('repeated failed login attempts trigger 429 Too Many Requests', async ({ request }) => {
    let saw429 = false;
    for (let i = 0; i < 20; i++) {
      const res = await request.post('/login', {
        form: {
          email: 'ratelimit-test@example.com',
          password: 'WrongPassword!123',
        },
      });
      if (res.status() === 429) {
        saw429 = true;
        break;
      }
    }
    expect(saw429).toBe(true);
  });
});
