// The app a person deploys: sign in with a magic link, then read and write a row
// of the project's table. Plain script, no bundler, and the only client is the
// supabase-js bundle next to it.
;(function () {
	const config = window.SIBILLA_SITE
	// The library's own defaults, which is what a real app gets: it reads the
	// session out of the address it lands on and keeps it.
	const client = window.supabase.createClient(config.url, config.key)

	function element(id) {
		return document.getElementById(id)
	}

	function say(id, text) {
		const found = element(id)
		if (found !== null) found.textContent = text
	}

	function signedInAs(user) {
		say('who', 'signed in as ' + user.email)
	}

	function signedOut() {
		say('who', 'nobody is signed in')
	}

	async function showWho() {
		const { data } = await client.auth.getSession()
		if (data !== null && data.session !== null && data.session.user !== null) {
			signedInAs(data.session.user)
			return data.session.user
		}
		signedOut()
		return null
	}

	// A sign-in and a save both read the notes, and the answers can cross: only the
	// read that started last is shown.
	let lastRead = 0

	async function showNotes() {
		const read = ++lastRead
		const { data, error } = await client.from('notes').select('id, body, owner').order('id')
		const list = element('notes')
		if (list === null || read !== lastRead) return
		list.replaceChildren()
		if (error !== null) {
			say('status', 'cannot read the notes: ' + error.message)
			return
		}
		for (const note of data ?? []) {
			const item = document.createElement('li')
			item.setAttribute('data-note', String(note.id))
			item.textContent = note.body
			list.appendChild(item)
		}
	}

	async function signIn(email) {
		const { error } = await client.auth.signInWithOtp({ email, options: { shouldCreateUser: true } })
		if (error !== null) {
			say('status', 'the link was not sent: ' + error.message)
			return
		}
		say('status', 'the link is on its way to ' + email)
	}

	async function saveNote(body) {
		const user = await showWho()
		if (user === null) {
			say('status', 'sign in first')
			return
		}
		const { error } = await client.from('notes').insert({ body })
		if (error !== null) {
			say('status', 'the note was not saved: ' + error.message)
			return
		}
		// The list comes first, so "note saved" is said once what was saved is
		// already on the page.
		await showNotes()
		say('status', 'note saved')
	}

	element('sign-in').addEventListener('submit', function (event) {
		event.preventDefault()
		say('status', 'asking for a link')
		signIn(element('email').value)
	})

	element('note').addEventListener('submit', function (event) {
		event.preventDefault()
		saveNote(element('body').value)
	})

	// A session the library found in the address, or one it kept, says who is
	// signed in and shows that user's notes.
	client.auth.onAuthStateChange(function (_event, session) {
		if (session !== null && session.user !== null) {
			signedInAs(session.user)
			showNotes()
			return
		}
		signedOut()
	})

	// What the suite waits for: the address has been read and the app has said
	// who is signed in.
	window.sibillaAppReady = (async function () {
		const user = await showWho()
		if (user !== null) await showNotes()
		return true
	})()
})()
