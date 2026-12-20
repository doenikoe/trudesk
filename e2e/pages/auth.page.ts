import { type Page, expect } from '@playwright/test';
import { BasePage } from './base.page';

/**
 * Page Object for authentication screens (/login, /forgot-password, /reset-password).
 * Uses resilient locators (getByRole, getByLabel, getByTestId).
 */
export class AuthPage extends BasePage {
  constructor(page: Page) {
    super(page);
  }

  async gotoLogin(): Promise<void> {
    await this.page.goto('/login');
  }

  async gotoForgotPassword(): Promise<void> {
    await this.page.goto('/forgot-password');
  }

  async gotoResetPassword(token: string): Promise<void> {
    await this.page.goto(`/reset-password?token=${encodeURIComponent(token)}`);
  }

  async login(email: string, password: string): Promise<void> {
    await this.page.getByLabel(/email/i).fill(email);
    await this.page.getByLabel(/password/i).fill(password);
    await this.page.getByRole('button', { name: /sign in|log in/i }).click();
  }

  async logout(): Promise<void> {
    await this.page.getByRole('button', { name: /sign out|log out/i }).click();
  }

  async requestPasswordReset(email: string): Promise<void> {
    await this.page.getByLabel(/email/i).fill(email);
    await this.page.getByRole('button', { name: /send reset link|reset password/i }).click();
  }

  async submitNewPassword(password: string): Promise<void> {
    await this.page.getByLabel(/new password|password/i).first().fill(password);
    await this.page.getByRole('button', { name: /reset password|save|update/i }).click();
  }

  async expectGenericAuthError(): Promise<void> {
    await expect(this.page.getByText(/invalid email or password/i)).toBeVisible();
  }
}
