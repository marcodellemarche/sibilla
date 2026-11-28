// The access tokens page's rules: the state a token is in, and the expiries the
// dialog offers as the API's own `expires_in_hours`.

import type { AccessToken } from './api.ts'

/** TokenState is what a token is doing right now. */
export type TokenState = 'revoked' | 'expired' | 'valid'

/** tokenState reads a token's state from the clock the caller gives. */
export function tokenState(token: AccessToken, now: Date): TokenState {
	if (token.revoked_at !== null) return 'revoked'
	if (token.expires_at !== null && new Date(token.expires_at).getTime() <= now.getTime()) return 'expired'
	return 'valid'
}

/** retired is the tokens that work no more, which the page hides until asked. */
export function retired(tokens: AccessToken[], now: Date): AccessToken[] {
	return tokens.filter((token) => tokenState(token, now) !== 'valid')
}

/** Expiry is one choice of the create dialog. */
export type Expiry = { label: string; hours: number }

/** expiries are the three the dialog offers, in the order it offers them. */
export const expiries: Expiry[] = [
	{ label: 'Never', hours: 0 },
	{ label: '30 days', hours: 30 * 24 },
	{ label: '90 days', hours: 90 * 24 },
]
