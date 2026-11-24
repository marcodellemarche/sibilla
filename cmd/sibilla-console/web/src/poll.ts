// How often a page asks the platform again, and whether it asks at all.

import { resting } from './status.ts'

/** Every 3 seconds while a project is moving, every 30 while it is not. */
export const MOVING_INTERVAL = 3000
export const RESTING_INTERVAL = 30000

/** How often a page asks again, or false when nothing is watching it. */
export function pollInterval(status: string, hidden: boolean): number | false {
	if (hidden) return false
	return resting(status) ? RESTING_INTERVAL : MOVING_INTERVAL
}
