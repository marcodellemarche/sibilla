// A project's sign-in mail: the sender, then one mail at a time with its subject,
// its template and a preview of it with sample data.

import { useCallback, useEffect, useId, useRef, useState, type ChangeEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Link, useParams, useSearchParams } from 'react-router'
import { ApiError, type MailKind } from '../api.ts'
import { previewDocument, fill, mailPath, sampleData } from '../mail.ts'
import { useProject } from '../queries.ts'
import { isARef } from '../ref.ts'
import { applying, changedMailFields, mailFieldsOf, mailKinds, type MailFields } from '../settings.ts'
import { healthy } from '../status.ts'
import { useTitle } from '../useTitle.ts'
import { ProjectPage } from '../components/ProjectPage.tsx'
import { Notice, Status } from '../components/ui.tsx'
import { useSession } from '../session.tsx'
import { UnknownProjectPage } from './NotFound.tsx'
import { useSettingsForm, useUnsavedGuard, type MarkUnsaved } from './forms.tsx'

export function MailPage(): ReactNode {
	const { ref = '' } = useParams()
	if (!isARef(ref)) return <UnknownProjectPage />
	return <Mail key={ref} ref={ref} />
}

function Mail({ ref }: { ref: string }): ReactNode {
	const shown = useProject(ref)
	const [unsaved, setUnsaved] = useState(false)
	const markUnsaved = useCallback<MarkUnsaved>((_card, value) => setUnsaved(value), [])
	const leaving = useUnsavedGuard(unsaved)
	useTitle(shown.data === undefined ? 'Mail' : `Mail of ${shown.data.name}`)

	return (
		<ProjectPage ref={ref} shown={shown} page="Mail" backend>
			{(project) =>
				healthy(project.status) ? (
					<>
						<MailForm ref={ref} markUnsaved={markUnsaved} />
						{leaving}
					</>
				) : (
					<section className="card">
						<p className="muted">
							The mail is here once the project is healthy: it is <Status status={project.status} />.
						</p>
					</section>
				)
			}
		</ProjectPage>
	)
}

function MailForm({ ref, markUnsaved }: { ref: string; markUnsaved: MarkUnsaved }): ReactNode {
	const { config, fields, dirty, error, saved, busy, edit, save } = useSettingsForm<MailFields>(
		ref,
		'mail',
		markUnsaved,
		mailFieldsOf,
		changedMailFields,
		'the mail was not saved',
	)
	const [search] = useSearchParams()
	const kind = mailKinds.find((one) => one.kind === search.get('mail')) ?? mailKinds[0]!
	const [unreadable, setUnreadable] = useState<string | null>(null)

	if (config.isError) {
		return (
			<Notice kind="danger">
				{config.error instanceof ApiError ? config.error.message : 'the mail could not be read'}{' '}
				<button type="button" className="button button-plain" onClick={() => void config.refetch()}>
					Try again
				</button>
			</Notice>
		)
	}
	if (fields === null || config.data === undefined) return null

	const was = mailFieldsOf(config.data)
	const changed = (one: MailKind): boolean =>
		fields.subjects[one] !== was.subjects[one] || fields.templates[one] !== was.templates[one]

	function editKind(part: 'subjects' | 'templates', value: string): void {
		if (fields === null) return
		edit({ [part]: { ...fields[part], [kind.kind]: value } })
	}

	async function load(event: ChangeEvent<HTMLInputElement>): Promise<void> {
		const file = event.target.files?.[0]
		event.target.value = ''
		if (file === undefined) return
		try {
			setUnreadable(null)
			editKind('templates', await file.text())
		} catch {
			setUnreadable(`${file.name} could not be read`)
		}
	}

	const data = sampleData(config.data.site_url)
	const subject = fields.subjects[kind.kind]
	const template = fields.templates[kind.kind]

	return (
		<form className="mail-form" onSubmit={(event) => void save(event)}>
			{error !== null && <Notice kind="danger">{error}</Notice>}
			{unreadable !== null && <Notice kind="danger">{unreadable}</Notice>}
			{saved && <Notice kind="success">{applying}</Notice>}

			<section className="card">
				<h2>Sender</h2>
				<div className="field-row">
					<div className="field">
						<label htmlFor="mail-sender-email">Address</label>
						<input
							id="mail-sender-email"
							name="smtp_admin_email"
							type="email"
							autoComplete="off"
							placeholder="Platform default"
							value={fields.senderEmail}
							onChange={(event) => edit({ senderEmail: event.target.value })}
						/>
					</div>
					<div className="field">
						<label htmlFor="mail-sender-name">Name</label>
						<input
							id="mail-sender-name"
							name="smtp_sender_name"
							type="text"
							autoComplete="off"
							placeholder="Platform default"
							value={fields.senderName}
							onChange={(event) => edit({ senderName: event.target.value })}
						/>
					</div>
				</div>
			</section>

			<nav className="section-tabs mail-tabs" aria-label="Mails">
				{mailKinds.map((one) => (
					<Link
						key={one.kind}
						className="section-tab"
						to={mailPath(ref, one.kind)}
						replace
						aria-current={one.kind === kind.kind ? 'page' : undefined}
					>
						{one.label}
						{changed(one.kind) && (
							<>
								<i className="unsaved-dot" aria-hidden="true" />
								<span className="visually-hidden">, not saved</span>
							</>
						)}
					</Link>
				))}
			</nav>

			<section className="card mail-kind" data-kind={kind.kind} aria-label={kind.label}>
				<div className="mail-editor">
					<div className="field">
						<label htmlFor="mail-subject">Subject</label>
						<input
							id="mail-subject"
							name={`mailer_subjects_${kind.kind}`}
							type="text"
							autoComplete="off"
							placeholder="Platform default"
							value={subject}
							onChange={(event) => editKind('subjects', event.target.value)}
						/>
					</div>
					<div className="field">
						<label htmlFor="mail-template">Template</label>
						<textarea
							id="mail-template"
							name={`mailer_templates_${kind.kind}_content`}
							className="mono"
							rows={14}
							placeholder="Platform default"
							spellCheck={false}
							value={template}
							onChange={(event) => editKind('templates', event.target.value)}
						/>
					</div>
					<div className="mail-file">
						<input id="mail-file" className="visually-hidden" type="file" accept=".html,.htm,text/html" onChange={(event) => void load(event)} />
						<label htmlFor="mail-file" className="button button-secondary">
							Load from file
						</label>
					</div>
				</div>
				<figure className="mail-preview">
					<figcaption>
						<span className="muted">Preview</span>
						<span className="mail-preview-subject">{subject === '' ? 'Platform default' : fill(subject, data)}</span>
					</figcaption>
					{template === '' ? (
						<p className="mail-preview-default muted">Platform default</p>
					) : (
						<PreviewFrame title={`Preview of ${kind.label}`} html={previewDocument(template, data)} />
					)}
				</figure>
			</section>

			<div>
				<button type="submit" className="button button-primary" disabled={!dirty || busy}>
					{busy ? 'Saving' : 'Save mail'}
				</button>
			</div>
		</form>
	)
}

function PreviewFrame({ title, html }: { title: string; html: string }): ReactNode {
	// The tour has no console to post to and no policy to escape, so the mail is the frame's own document.
	if (import.meta.env.MODE === 'demo') {
		return <iframe className="mail-preview-frame" title={title} sandbox="" srcDoc={html} />
	}
	return <PostedPreviewFrame title={title} html={html} />
}

// PostedPreviewFrame posts the mail to the console, which answers it as a document of
// its own: a frame of the page's origin would inherit the page's policy, which
// refuses the inline styles a mail is written with.
function PostedPreviewFrame({ title, html }: { title: string; html: string }): ReactNode {
	const { session } = useSession()
	const form = useRef<HTMLFormElement>(null)
	const name = `mail-preview-${useId().replace(/[^a-z0-9]/gi, '')}`
	// Typing is posted once it pauses. Each post goes to a new frame, whose first
	// page replaces its blank one, so a preview never adds to the browser's history.
	const [posted, setPosted] = useState({ html, round: 0 })
	useEffect(() => {
		const timer = setTimeout(() => setPosted((was) => (was.html === html ? was : { html, round: was.round + 1 })), 250)
		return () => clearTimeout(timer)
	}, [html])
	useEffect(() => form.current?.submit(), [posted])

	return (
		<>
			{/* Outside the mail's own form, which a form cannot be nested in. */}
			{createPortal(
				<form ref={form} method="post" action="/_console/mail-preview" target={name} hidden>
					<input type="hidden" name="csrf" value={session?.csrf ?? ''} />
					<textarea name="html" value={posted.html} readOnly />
				</form>,
				document.body,
			)}
			<iframe key={posted.round} className="mail-preview-frame" name={name} title={title} sandbox="" referrerPolicy="no-referrer" />
		</>
	)
}
