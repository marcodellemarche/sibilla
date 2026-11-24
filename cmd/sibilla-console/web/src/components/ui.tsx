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
			{eyebrow !== undefined && <p className="eyebrow">{eyebrow}</p>}
			<h1>{title}</h1>
			{actions !== undefined && <div className="actions">{actions}</div>}
		</header>
	)
}

/** Dialog traps the focus while it is open, gives it back, and closes on Escape. */
export function Dialog({
	title,
	onClose,
	children,
}: {
	title: string
	onClose: () => void
	children: ReactNode
}): ReactNode {
	const panel = useRef<HTMLDivElement>(null)
	const titleId = useId()

	useEffect(() => {
		const opened = document.activeElement as HTMLElement | null
		const first = panel.current?.querySelector<HTMLElement>('input, button, select, textarea, a[href]')
		first?.focus()

		const onKey = (event: KeyboardEvent): void => {
			if (event.key === 'Escape') {
				event.preventDefault()
				onClose()
				return
			}
			if (event.key !== 'Tab' || panel.current === null) return
			// The focus stays inside: the dialog is the whole page while it is open.
			const focusable = [...panel.current.querySelectorAll<HTMLElement>('input, button, select, textarea, a[href]')].filter(
				(element) => !element.hasAttribute('disabled'),
			)
			if (focusable.length === 0) return
			const firstOne = focusable[0]
			const lastOne = focusable[focusable.length - 1]
			if (firstOne === undefined || lastOne === undefined) return
			if (event.shiftKey && document.activeElement === firstOne) {
				event.preventDefault()
				lastOne.focus()
			} else if (!event.shiftKey && document.activeElement === lastOne) {
				event.preventDefault()
				firstOne.focus()
			}
		}

		document.addEventListener('keydown', onKey)
		return () => {
			document.removeEventListener('keydown', onKey)
			opened?.focus()
		}
	}, [onClose])

	return (
		<>
			<div className="dialog-backdrop" />
			<div className="dialog" role="dialog" aria-modal="true" aria-labelledby={titleId} ref={panel}>
				<h2 id={titleId}>{title}</h2>
				{children}
			</div>
		</>
	)
}
