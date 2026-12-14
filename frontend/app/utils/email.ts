/** The one `local@domain.tld` shape check shared by forms, rules and settings. */
const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

export function isValidEmail(text: string): boolean {
  return EMAIL_PATTERN.test(text)
}
