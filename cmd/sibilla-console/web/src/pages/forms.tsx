// What the settings and the mail pages share: a form whose fields are the auth
// config's, and the one guard that asks before a change nobody saved is left.

import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { useBlocker } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, authConfig, patchAuthConfig, type AuthConfig, type AuthConfigChange } from '../api.ts'
import { Dialog } from '../components/ui.tsx'

/** projectDeleted is the state of the navigation away from a deleted project, which has nothing left to save. */
export const projectDeleted = 'project deleted'

/** MarkUnsaved is how a card tells the page whether it holds a change nobody saved. */
export type MarkUnsaved = (card: string, unsaved: boolean) => void

// useUnsavedGuard asks before a page with an unsaved change is left: the router
// owns the pages, and the browser owns a reload or a closed tab. A router has
// one blocker, so the page holds it for every card. It answers the dialog.
export function useUnsavedGuard(unsaved: boolean): ReactNode {
	const blocker = useBlocker(
		({ currentLocation, nextLocation }) =>
			unsaved && currentLocation.pathname !== nextLocation.pathname && nextLocation.state !== projectDeleted,
	)
	useEffect(() => {
		if (!unsaved) return
		const warn = (event: BeforeUnloadEvent): void => event.preventDefault()
		window.addEventListener('beforeunload', warn)
		return () => window.removeEventListener('beforeunload', warn)
	}, [unsaved])

	if (blocker.state !== 'blocked') return null
	return (
		<Dialog title="Leave without saving?" onClose={() => blocker.reset?.()}>
			<p>The settings you changed were not saved. Leaving loses them.</p>
			<div className="dialog-actions">
				<button type="button" className="button button-secondary" onClick={() => blocker.reset?.()}>
					Stay
				</button>
				<button type="button" className="button button-danger" onClick={() => blocker.proceed?.()}>
					Leave
				</button>
			</div>
		</Dialog>
	)
}

// useSettingsForm is what the sign-in addresses and the mail share: the fields
// are the API's answer until a person types, a save sends only what changed,
// and the answer of the save is the new saved state.
export function useSettingsForm<Fields extends object>(
	ref: string,
	card: string,
	markUnsaved: MarkUnsaved,
	read: (config: AuthConfig) => Fields,
	changes: (saved: AuthConfig, typed: Fields) => AuthConfigChange,
	refused: string,
) {
	const client = useQueryClient()
	const config = useQuery({ queryKey: ['auth-config', ref], queryFn: () => authConfig(ref), retry: false })
	const [typed, setTyped] = useState<Partial<Fields>>({})
	const [error, setError] = useState<string | null>(null)
	const [saved, setSaved] = useState(false)
	const [busy, setBusy] = useState(false)

	const savedFields = config.data === undefined ? null : read(config.data)
	const fields = savedFields === null ? null : { ...savedFields, ...typed }
	const dirty = config.data !== undefined && fields !== null && Object.keys(changes(config.data, fields)).length > 0
	useEffect(() => markUnsaved(card, dirty), [markUnsaved, card, dirty])
	useEffect(() => () => markUnsaved(card, false), [markUnsaved, card])

	function edit(change: Partial<Fields>): void {
		setTyped((now) => ({ ...now, ...change }))
		setSaved(false)
	}

	async function save(event: FormEvent<HTMLFormElement>): Promise<void> {
		event.preventDefault()
		if (config.data === undefined || fields === null || busy) return
		const body = changes(config.data, fields)
		if (Object.keys(body).length === 0) return
		setBusy(true)
		setError(null)
		setSaved(false)
		try {
			const answer = await patchAuthConfig(ref, body)
			client.setQueryData(['auth-config', ref], answer)
			// What was typed while the save was on its way is not saved yet.
			setTyped((now) => (now === typed ? {} : now))
			setSaved(true)
		} catch (failure) {
			// The refusal is the API's own, and what was typed stays where it is.
			setError(failure instanceof ApiError ? failure.message : refused)
		} finally {
			setBusy(false)
		}
	}

	return { config, fields, dirty, error, saved, busy, edit, save }
}
