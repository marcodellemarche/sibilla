// The project switcher: a button that opens a menu of the person's projects, in
// the menu-button pattern of the ARIA practices (arrows, Home, End, Escape, typing).

import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { Link } from 'react-router'
import { healthy } from '../status.ts'
import { Status } from './ui.tsx'

export type SwitcherProject = { ref: string; name: string; status: string }

export function Switcher({
	current,
	name,
	projects,
	onPick,
}: {
	current: string
	/** The current project's name, or undefined while it is not known. */
	name: string | undefined
	projects: SwitcherProject[]
	onPick: (ref: string) => void
}): ReactNode {
	const [open, setOpen] = useState(false)
	const menuId = useId()
	const button = useRef<HTMLButtonElement>(null)
	const menu = useRef<HTMLDivElement>(null)
	// Where the focus goes when the menu opens: the current project, or the last
	// item when it was opened with the up arrow.
	const [start, setStart] = useState<'current' | 'last'>('current')

	const items = (): HTMLElement[] => Array.from(menu.current?.querySelectorAll<HTMLElement>('[role^="menuitem"]') ?? [])

	useEffect(() => {
		if (!open) return
		const all = items()
		const checked = all.find((item) => item.getAttribute('aria-checked') === 'true')
		;(start === 'last' ? all.at(-1) : (checked ?? all[0]))?.focus()
		const away = (event: PointerEvent): void => {
			const target = event.target as Node
			if (!menu.current?.contains(target) && !button.current?.contains(target)) setOpen(false)
		}
		document.addEventListener('pointerdown', away)
		return () => document.removeEventListener('pointerdown', away)
	}, [open, start])

	function close(focusButton: boolean): void {
		setOpen(false)
		if (focusButton) button.current?.focus()
	}

	function onButtonKey(event: KeyboardEvent<HTMLButtonElement>): void {
		if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
			event.preventDefault()
			setStart(event.key === 'ArrowUp' ? 'last' : 'current')
			setOpen(true)
		}
	}

	function onMenuKey(event: KeyboardEvent<HTMLDivElement>): void {
		const all = items()
		const at = all.indexOf(document.activeElement as HTMLElement)
		const move = (to: number): void => {
			event.preventDefault()
			all[(to + all.length) % all.length]?.focus()
		}
		switch (event.key) {
			case 'ArrowDown':
				return move(at + 1)
			case 'ArrowUp':
				return move(at - 1)
			case 'Home':
				return move(0)
			case 'End':
				return move(all.length - 1)
			case 'Escape':
				event.preventDefault()
				return close(true)
			case 'Tab':
				return close(false)
			default:
				if (event.key.length === 1 && /\S/.test(event.key)) {
					const typed = event.key.toLowerCase()
					const after = [...all.slice(at + 1), ...all.slice(0, at + 1)]
					after.find((item) => (item.textContent ?? '').trim().toLowerCase().startsWith(typed))?.focus()
				}
		}
	}

	return (
		<div className="switcher">
			<button
				ref={button}
				type="button"
				className="switcher-face"
				aria-haspopup="menu"
				aria-expanded={open}
				aria-controls={open ? menuId : undefined}
				onClick={() => {
					setStart('current')
					setOpen((was) => !was)
				}}
				onKeyDown={onButtonKey}
			>
				<span className="switcher-name">{name ?? <span className="skeleton" aria-hidden="true" />}</span>
				<span className="visually-hidden">, switch project</span>
				<svg aria-hidden="true" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5">
					<path d="M5 6 L8 3 L11 6 M5 10 L8 13 L11 10" />
				</svg>
			</button>
			{open && (
				<div ref={menu} id={menuId} className="switcher-menu" role="menu" aria-label="Projects" onKeyDown={onMenuKey}>
					{projects.map((project) => (
						<button
							key={project.ref}
							type="button"
							role="menuitemradio"
							aria-checked={project.ref === current}
							tabIndex={-1}
							className="switcher-item"
							onClick={() => {
								close(true)
								if (project.ref !== current) onPick(project.ref)
							}}
						>
							<span className="switcher-item-name">{project.name}</span>
							{!healthy(project.status) && <Status status={project.status} />}
						</button>
					))}
					<div className="switcher-rule" role="separator" />
					<Link role="menuitem" tabIndex={-1} className="switcher-item" to="/projects" onClick={() => setOpen(false)}>
						All projects
					</Link>
				</div>
			)}
		</div>
	)
}
