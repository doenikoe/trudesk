import { test, expect } from '@playwright/test';
import { AuthPage } from '../pages/auth.page';

const oidcEnabled = process.env.AUTH_OIDC_ENABLED === 'true';
const oidcProviderName = process.env.OIDC_PROVIDER_NAME || 'SSO';
const ldapEnabled = process.env.AUTH_LDAP_ENABLED === 'true';

test.describe('E2E-07 Optional OIDC / LDAP Verification (UAT-12)', () => {
  test('only local auth UI is displayed when OIDC and LDAP are disabled', async ({ page }) => {
    test.skip(oidcEnabled || ldapEnabled, 'External SSO is enabled in this environment');

    const auth = new AuthPage(page);
    await auth.gotoLogin();

    await expect(page.getByLabel(/email/i)).toBeVisible();
    await expect(page.getByLabel(/password/i)).toBeVisible();
    await expect(page.getByRole('button', { name: new RegExp(`sign in with ${oidcProviderName}`, 'i') })).toHaveCount(0);
    await expect(page.getByRole('link', { name: new RegExp(`sign in with ${oidcProviderName}|sso|oidc`, 'i') })).toHaveCount(0);
  });

  test('login page displays configured OIDC_PROVIDER_NAME button when OIDC is enabled', async ({ page }) => {
    test.skip(!oidcEnabled, 'AUTH_OIDC_ENABLED is false; skipping optional OIDC check');

    const auth = new AuthPage(page);
    await auth.gotoLogin();

    const ssoControl = page
      .getByRole('link', { name: new RegExp(oidcProviderName, 'i') })
      .or(page.getByRole('button', { name: new RegExp(oidcProviderName, 'i') }));
    await expect(ssoControl.first()).toBeVisible();
  });

  test('OIDC callback rejects missing or invalid state parameter', async ({ request }) => {
    test.skip(!oidcEnabled, 'AUTH_OIDC_ENABLED is false; skipping optional OIDC callback check');

    const res = await request.get('/auth/oidc/callback?code=invalid&state=bad-state');
    expect([400, 401, 403]).toContain(res.status());
  });
});
