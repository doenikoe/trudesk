export interface MailpitAddress {
  Name: string;
  Address: string;
}

export interface MailpitMessageSummary {
  ID: string;
  MessageID: string;
  From: MailpitAddress;
  To: MailpitAddress[];
  Subject: string;
  Snippet: string;
  Created: string;
}

export interface MailpitMessageDetail extends MailpitMessageSummary {
  Text: string;
  HTML: string;
}

export interface MailpitSearchResponse {
  total: number;
  messages: MailpitMessageSummary[];
}

const defaultMailpitURL = process.env.MAILPIT_URL || 'http://127.0.0.1:8025';

/**
 * Clears all captured messages in Mailpit so tests start deterministically.
 */
export async function clearInbox(mailpitURL = defaultMailpitURL): Promise<void> {
  const res = await fetch(`${mailpitURL}/api/v1/messages`, { method: 'DELETE' });
  if (!res.ok) {
    throw new Error(`Mailpit clearInbox failed: ${res.status} ${res.statusText}`);
  }
}

/**
 * Lists captured messages in Mailpit.
 */
export async function listMessages(mailpitURL = defaultMailpitURL): Promise<MailpitMessageSummary[]> {
  const res = await fetch(`${mailpitURL}/api/v1/messages`);
  if (!res.ok) {
    throw new Error(`Mailpit listMessages failed: ${res.status} ${res.statusText}`);
  }
  const data = (await res.json()) as MailpitSearchResponse;
  return data.messages || [];
}

/**
 * Fetches full message details (plain-text and HTML body) by Mailpit message ID.
 */
export async function getMessage(id: string, mailpitURL = defaultMailpitURL): Promise<MailpitMessageDetail> {
  const res = await fetch(`${mailpitURL}/api/v1/message/${encodeURIComponent(id)}`);
  if (!res.ok) {
    throw new Error(`Mailpit getMessage(${id}) failed: ${res.status} ${res.statusText}`);
  }
  return (await res.json()) as MailpitMessageDetail;
}

/**
 * Waits until a message matching `to` and optional `subjectContains` arrives in Mailpit.
 */
export async function waitForMessage(
  opts: { to: string; subjectContains?: string; timeoutMs?: number },
  mailpitURL = defaultMailpitURL,
): Promise<MailpitMessageDetail> {
  const timeoutMs = opts.timeoutMs ?? 10_000;
  const deadline = Date.now() + timeoutMs;

  while (Date.now() < deadline) {
    const messages = await listMessages(mailpitURL);
    const match = messages.find((m) => {
      const toMatch = m.To?.some((addr) => addr.Address.toLowerCase() === opts.to.toLowerCase());
      const subjMatch = !opts.subjectContains || m.Subject.includes(opts.subjectContains);
      return toMatch && subjMatch;
    });
    if (match) {
      return getMessage(match.ID, mailpitURL);
    }
    await new Promise((resolve) => setTimeout(resolve, 250));
  }

  throw new Error(
    `Timed out after ${timeoutMs}ms waiting for email to ${opts.to}${opts.subjectContains ? ` matching "${opts.subjectContains}"` : ''}`,
  );
}
