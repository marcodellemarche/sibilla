// The Site page's rules: the button each row earns, and what a rollback reads.

import { ApiError, type Deploy, type Site } from './api.ts'
import { formatSize } from './format.ts'

/** siteLimit is how many deploys the API lists: the newest ones only. */
export const siteLimit = 100

/**
 * serving says whether the site answers: the live deploy may be older than the
 * ones the API lists, so the list alone does not say.
 */
export function serving(site: Site | undefined): boolean {
	return site !== undefined && site.live !== null
}

/** A row of the deploys' table: one deploy and the button that moves to it. */
export type DeployRow = { deploy: Deploy; label: string | null }

/**
 * deployRows pairs every deploy with the button it earns: the live one has
 * none, one below it is a way back, one above it is the one to make live.
 */
export function deployRows(deploys: Deploy[], live: number | null): DeployRow[] {
	return deploys.map((deploy) => {
		if (deploy.live) return { deploy, label: null }
		if (live !== null && deploy.number < live) return { deploy, label: `Roll back to deploy ${deploy.number}` }
		return { deploy, label: `Make deploy ${deploy.number} live` }
	})
}

/** contentOf is what a deploy holds, in the words of the design system. */
export function contentOf(deploy: Deploy): string {
	return `${deploy.files} ${deploy.files === 1 ? 'file' : 'files'}, ${formatSize(deploy.bytes)}`
}

/** truncated says the API answered its whole limit, so older deploys are not shown. */
export function truncated(deploys: Deploy[]): boolean {
	return deploys.length >= siteLimit
}

/** unconfirmedRollback is what a rollback reads when the platform did not confirm it. */
export const unconfirmedRollback =
	'the platform did not confirm the rollback, so it may have happened. The list below says which deploy is live.'

/** RollbackOutcome is what a person is told once the answer is in. */
export type RollbackOutcome =
	| { kind: 'confirmed'; number: number }
	| { kind: 'refused'; message: string }
	| { kind: 'unconfirmed' }
	| { kind: 'signed-out' }

/**
 * rollbackOutcome reads one attempt: a refusal is the API's own message, and a
 * 5xx, no answer or a 2xx about another deploy all leave the same doubt.
 */
export function rollbackOutcome(asked: number, result: { deploy: Deploy | null } | { error: unknown }): RollbackOutcome {
	if ('deploy' in result) {
		if (result.deploy?.number === asked) return { kind: 'confirmed', number: asked }
		return { kind: 'unconfirmed' }
	}
	const failure = result.error
	if (failure instanceof ApiError) {
		if (failure.status === 401) return { kind: 'signed-out' }
		if (failure.status >= 400 && failure.status < 500) return { kind: 'refused', message: failure.message }
	}
	return { kind: 'unconfirmed' }
}
