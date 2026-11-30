// The statuses the platform API answers, as the design system words them, and
// the few things a page does differently because of one.

/** The word a person reads for a status, the one docs/design/system.md lists. */
export function statusWord(status: string): string {
	switch (status) {
		case 'ACTIVE_HEALTHY':
			return 'healthy'
		case 'COMING_UP':
			return 'coming up'
		case 'UPGRADING':
			return 'upgrading'
		case 'GOING_DOWN':
			return 'going down'
		case 'INIT_FAILED':
			return 'failed'
		case 'REMOVED':
			return 'removed'
		case 'INACTIVE':
			return 'site only'
		case 'PAUSING':
			return 'removing backend'
		case 'RESTORING':
			return 'waiting for restore'
		// Not a project's status: the state of a deploy that is serving, which the
		// design system words like the rest of them.
		case 'LIVE':
			return 'live'
		default:
			return status.toLowerCase()
	}
}

/** The class of a status' dot color, one rule each in app.css. */
export function statusKind(status: string): string {
	switch (status) {
		case 'ACTIVE_HEALTHY':
			return 'healthy'
		case 'COMING_UP':
			return 'coming-up'
		case 'UPGRADING':
			return 'upgrading'
		case 'GOING_DOWN':
			return 'going-down'
		case 'INIT_FAILED':
			return 'failed'
		case 'INACTIVE':
			return 'site-only'
		case 'PAUSING':
			return 'removing-backend'
		case 'RESTORING':
			return 'waiting-for-restore'
		case 'LIVE':
			return 'live'
		// A custom domain's states, which the API answers in the words already.
		case 'ready':
			return 'ready'
		case 'waiting':
			return 'waiting'
		case 'failed':
			return 'failed'
		// An image deploy on its way to live.
		case 'pending':
			return 'pending'
		default:
			return 'removed'
	}
}

/** resting says whether a project has stopped moving by itself. */
export function resting(status: string): boolean {
	return (
		status === 'ACTIVE_HEALTHY' ||
		status === 'INIT_FAILED' ||
		status === 'REMOVED' ||
		status === 'INACTIVE' ||
		status === 'RESTORING'
	)
}

/** healthy says whether a project's backend can be used: only a healthy one has keys. */
export function healthy(status: string): boolean {
	return status === 'ACTIVE_HEALTHY'
}

/** deleted says a project was deleted: the API still answers it while its stack goes. */
export function deleted(status: string): boolean {
	return status === 'GOING_DOWN' || status === 'REMOVED'
}

/** siteOnly says a project has no backend: its site, and nothing in the cluster. */
export function siteOnly(status: string): boolean {
	return status === 'INACTIVE'
}

/** backendAway says a project's backend is not there to use while the project stays: being removed, or waiting for a restore. */
export function backendAway(status: string): boolean {
	return status === 'PAUSING' || status === 'RESTORING'
}

/** siteOpen says a project's site can be read: in every status of a project that is there. */
export function siteOpen(status: string): boolean {
	return status !== '' && !deleted(status)
}

/** removable says a project's backend can be removed now: the API refuses it while it upgrades. */
export function removable(status: string): boolean {
	return status === 'ACTIVE_HEALTHY' || status === 'COMING_UP' || status === 'INIT_FAILED'
}
