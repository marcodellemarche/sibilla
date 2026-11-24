// The design system's small pieces: a status, a notice, a copy button, a dialog
// and the heading of a page.

import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { statusKind, statusWord } from '../status.ts'

/** Status is a colored dot and the word of a state, never the dot alone. */
export function Status({ status }: { status: string }): ReactNode {
	return (
		<span className={`status status-${statusKind(status)}`}>
			<i aria-hidden="true" />
			{statusWord(status)}
		</span>
	)
}

/** Notice says what happened, in the color of its kind and with its word. */
export function Notice({ kind, children }: { kind: 'info' | 'success' | 'warning' | 'danger'; children: ReactNode }): ReactNode {
	const word = { info: 'Info.', success: 'Success.', warning: 'Warning.', danger: 'Error.' }[kind]
	return (
		<div className={`notice notice-${kind}`} role={kind === 'danger' ? 'alert' : 'status'}>
			<b>{word}</b> {children}
		</div>
	)
}

/** CopyButton copies a value and says that it did, for a moment. */
export function CopyButton({ value, label }: { value: string; label: string }): ReactNode {
	const [copied, setCopied] = useState(false)
	useEffect(() => {
		if (!copied) return
		const timer = setTimeout(() => setCopied(false), 2000)
		return () => clearTimeout(timer)
	}, [copied])

	return (
		<button
			type="button"
			className="button button-secondary"
			onClick={() => {
				navigator.clipboard
					.writeText(value)
					.then(() => setCopied(true))
					.catch(() => setCopied(false))
			}}
		>
			{copied ? 'Copied' : label}
		</button>
	)
}

/** CopyRow is a value a person copies, with the button that copies it. */
export function CopyRow({ value, label }: { value: string; label: string }): ReactNode {
	return (
		<div className="copy-row">
			<span className="copy-value">{value}</span>
			<CopyButton value={value} label={label} />
		</div>
	)
}

/** PageHeader is the title of a page and the actions it offers. */
export function PageHeader({ title, eyebrow, actions }: { title: string; eyebrow?: string; actions?: ReactNode }): ReactNode {
	return (
		<header className="page-header">
			<div className="page-header-text">
				{eyebrow !== undefined && <p className="eyebrow">{eyebrow}</p>}
				<h1>{title}</h1>
			</div>
			{actions !== undefined && <div className="actions">{actions}</div>}
		</header>
	)
}

/**
 * Dialog is the platform's own modal: `showModal()` gives the focus trap, the
 * inert page behind it, Escape and the focus back, so there is no keyboard code
 * here. It is opened once, when it mounts.
 */
export function Dialog({
	title,
	onClose,
	children,
}: {
	title: string
	onClose: () => void
	children: ReactNode
}): ReactNode {
	const panel = useRef<HTMLDialogElement>(null)
	const titleId = useId()
	// The cleanup must not depend on the caller's inline onClose, or a render of
	// the page around the dialog would close and reopen it, taking the focus.
	const closing = useRef(onClose)
	closing.current = onClose

	useEffect(() => {
		const element = panel.current
		if (element === null) return
		if (!element.open) element.showModal()
		const onCancel = (event: Event): void => {
			event.preventDefault()
			closing.current()
		}
		element.addEventListener('cancel', onCancel)
		return () => {
			element.removeEventListener('cancel', onCancel)
			if (element.open) element.close()
		}
	}, [])

	return (
		<dialog className="dialog" aria-labelledby={titleId} ref={panel}>
			<h2 id={titleId}>{title}</h2>
			{children}
		</dialog>
	)
}

/**
 * ServerPage is a link to a page the Go server renders, which the router does not
 * own: it is a full navigation, not a client-side route.
 */
export function ServerPage({ href, className, children }: { href: string; className?: string; children: ReactNode }): ReactNode {
	return (
		<a className={className} href={href}>
			{children}
		</a>
	)
}
