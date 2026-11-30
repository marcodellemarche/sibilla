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
	if (status.base_backups.newest_at !== null) facts.push(['Base backup key', shortKey(status.base_backups.newest_key)])
	facts.push([
		'Restore window',
		status.window_from !== null && status.window_to !== null
			? `${utcTime(status.window_from)} to ${utcTime(status.window_to)}`
			: 'not yet',
	])
	if (status.wal.spooled > 0) facts.push(['Waiting to upload', `${status.wal.spooled} WAL ${status.wal.spooled === 1 ? 'segment' : 'segments'}`])
	const files = filesReport(backups.files, now)
	if (files.fact !== undefined) facts.push(['Storage files', files.fact])
	const problems = [...(status.state === 'failing' ? (status.problems ?? []) : []), ...files.problems]
	if (status.state === 'failing' || problems.length > 0) return { kind: 'danger', headline: 'Backups are failing.', problems, facts }
	if (status.state === 'starting' || files.starting) {
		return { kind: 'info', headline: 'Backups are starting: the first base backup, WAL and Storage files are on their way.', problems: [], facts }
	}
	return { kind: 'success', headline: 'Backups are working.', problems: [], facts }
}

/** backupSetting is the settings page's line on backups: on, or off and what that costs. */
export function backupSetting(backups: Backups): { value: 'On' | 'Off'; warning: string | null } {
	if (backups.enabled) return { value: 'On', warning: null }
	return { value: 'Off', warning: 'This platform keeps no backups: a lost disk loses this project.' }
}

/** filesReport reads the Storage files' sidecar: its newest manifest, and why it fails. */
function filesReport(files: Backups['files'], now: Date): { fact?: string; problems: string[]; starting: boolean } {
	if (files === undefined) return { problems: [], starting: false }
	const status = files.status
	if (!files.reachable || status === undefined) {
		return { problems: [`Storage files: ${files.problem ?? 'the backup sidecar does not answer'}`], starting: false }
	}
	const fact = status.manifest_at === null
		? 'not yet'
		: `${status.files} ${status.files === 1 ? 'file' : 'files'}, manifest ${relativeTime(status.manifest_at, now)}`
	return { fact, problems: status.state === 'failing' ? (status.problems ?? []) : [], starting: status.state === 'starting' }
}

/** shortKey is gpg's long key ID, the last sixteen digits of the fingerprint, in fours. */
export function shortKey(fingerprint: string | undefined): string {
	if (fingerprint === undefined || fingerprint === '') return 'not recorded'
	return (fingerprint.slice(-16).match(/.{1,4}/g) ?? []).join(' ')
}
