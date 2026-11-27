// What the overview says about a project's backups, from the API's answer.

import type { Backups } from './api.ts'
import { relativeTime, utcTime } from './format.ts'

export type BackupSummary = {
	kind: 'info' | 'success' | 'warning' | 'danger'
	headline: string
	problems: string[]
	facts: Array<[string, string]>
}

/** backupSummary turns the sidecar's report into a headline and a few facts. */
export function backupSummary(backups: Backups, now: Date): BackupSummary {
	if (!backups.enabled) {
		return { kind: 'info', headline: 'Backups are off on this platform.', problems: [], facts: [] }
	}
	const status = backups.status
	if (!backups.reachable || status === undefined) {
		return { kind: 'danger', headline: `Backups are not working: ${backups.problem ?? 'the backup sidecar does not answer'}.`, problems: [], facts: [] }
	}
	const facts: Array<[string, string]> = []
	const when = (iso: string | null): string => (iso === null ? 'not yet' : relativeTime(iso, now))
	facts.push(['Newest WAL on S3', when(status.wal.closed_at)])
	facts.push(['Newest base backup', when(status.base_backups.newest_at)])
	facts.push([
		'Restore window',
		status.window_from !== null && status.window_to !== null
			? `${utcTime(status.window_from)} to ${utcTime(status.window_to)}`
			: 'not yet',
	])
	if (status.wal.spooled > 0) facts.push(['Waiting to upload', `${status.wal.spooled} WAL ${status.wal.spooled === 1 ? 'segment' : 'segments'}`])
	switch (status.state) {
		case 'ok':
			return { kind: 'success', headline: 'Backups are working.', problems: [], facts }
		case 'starting':
			return { kind: 'info', headline: 'Backups are starting: the first base backup and WAL are on their way.', problems: [], facts }
		default:
			return { kind: 'danger', headline: 'Backups are failing.', problems: status.problems ?? [], facts }
	}
}
