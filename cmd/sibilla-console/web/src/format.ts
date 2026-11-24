// Times and sizes as a person reads them: in UTC, so the same deploy reads the
// same in every browser, and in the units the design system names.

/** relativeTime is how long ago a time was, from a clock the caller gives. */
export function relativeTime(iso: string, now: Date): string {
	const then = new Date(iso)
	if (Number.isNaN(then.getTime())) return 'unknown'
	const seconds = Math.round((now.getTime() - then.getTime()) / 1000)
	if (seconds < 0) return 'just now'
	if (seconds < 45) return 'just now'
	const minutes = Math.round(seconds / 60)
	if (minutes < 60) return `${minutes} ${plural(minutes, 'minute')} ago`
	const hours = Math.round(minutes / 60)
	if (hours < 24) return `${hours} ${plural(hours, 'hour')} ago`
	const days = Math.round(hours / 24)
	if (days < 31) return `${days} ${plural(days, 'day')} ago`
	const months = Math.round(days / 30)
	if (months < 12) return `${months} ${plural(months, 'month')} ago`
	const years = Math.round(days / 365)
	return `${years} ${plural(years, 'year')} ago`
}

/** utcTime is a time as a person reads it, saying the zone it is in. */
export function utcTime(iso: string): string {
	const at = new Date(iso)
	if (Number.isNaN(at.getTime())) return 'unknown'
	const pad = (value: number): string => String(value).padStart(2, '0')
	return `${at.getUTCFullYear()}-${pad(at.getUTCMonth() + 1)}-${pad(at.getUTCDate())} ${pad(at.getUTCHours())}:${pad(at.getUTCMinutes())} UTC`
}

/** formatSize is a byte count in B, KiB or MiB, with one decimal at most. */
export function formatSize(bytes: number): string {
	const kib = 1024
	const mib = 1024 * kib
	if (bytes >= mib) return `${trimZero((bytes / mib).toFixed(1))} MiB`
	if (bytes >= kib) return `${trimZero((bytes / kib).toFixed(1))} KiB`
	return `${bytes} B`
}

function trimZero(value: string): string {
	return value.replace(/\.0$/, '')
}

function plural(count: number, one: string): string {
	return count === 1 ? one : `${one}s`
}
