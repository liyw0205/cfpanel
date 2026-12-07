export type AppAccount = {
  id: string
  name: string
  accountId?: string
  configured: boolean
  revision: number
  source: 'global' | 'override' | 'missing'
  override: boolean
  verifiedService?: string
  checkedAt: string
}
export type AppAccounts = { items: AppAccount[]; global: AppAccount }
export type CloudApplication = { name: string; provider: string; modifiedAt?: string; createdAt?: string; domains?: string[]; url?: string; deployment?: string; source?: string }
export type AppSnapshot = { items: CloudApplication[]; checkedAt: string; stale: boolean; cacheMiss: boolean }
