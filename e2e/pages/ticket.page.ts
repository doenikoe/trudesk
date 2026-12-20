import { type Page, expect } from '@playwright/test';
import { BasePage } from './base.page';

/**
 * Page Object for ticket list, creation, metadata editing, attachments, and template selection.
 * Uses resilient Playwright locators (getByRole, getByLabel, getByTestId).
 */
export class TicketPage extends BasePage {
  constructor(page: Page) {
    super(page);
  }

  async gotoList(): Promise<void> {
    await this.page.goto('/tickets');
  }

  async gotoNew(): Promise<void> {
    await this.page.goto('/tickets/new');
  }

  async gotoDetail(ticketID: string): Promise<void> {
    await this.page.goto(`/tickets/${encodeURIComponent(ticketID)}`);
  }

  async fillTicketForm(opts: {
    subject: string;
    description: string;
    type?: string;
    priority?: string;
    department?: string;
    tags?: string;
  }): Promise<void> {
    await this.page.getByLabel(/subject/i).fill(opts.subject);
    await this.page.getByLabel(/description|issue/i).fill(opts.description);
    if (opts.type) {
      await this.page.getByLabel(/type/i).selectOption({ label: opts.type });
    }
    if (opts.priority) {
      await this.page.getByLabel(/priority/i).selectOption({ label: opts.priority });
    }
    if (opts.department) {
      await this.page.getByLabel(/department/i).selectOption({ label: opts.department });
    }
    if (opts.tags) {
      await this.page.getByLabel(/tags/i).fill(opts.tags);
    }
  }

  async submitForm(): Promise<void> {
    await this.page.getByRole('button', { name: /create ticket|submit|save/i }).click();
  }

  async selectTemplate(templateName: string): Promise<void> {
    await this.page.getByLabel(/template/i).selectOption({ label: templateName });
  }

  async uploadAttachment(file: { name: string; mimeType: string; buffer: Buffer }): Promise<void> {
    await this.page.getByLabel(/attachment|upload/i).setInputFiles(file);
    await this.page.getByRole('button', { name: /upload/i }).click();
  }

  async expectNumericTicketID(): Promise<string> {
    const badge = this.page.getByTestId('ticket-uid').or(this.page.getByText(/#\d{4,}/).first());
    await expect(badge).toBeVisible();
    return (await badge.textContent())?.trim() || '';
  }
}
