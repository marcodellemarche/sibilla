// The app a person deploys: sign in with a magic link, then read and write a row
// of the project's table. Plain script, no bundler, and the only client is the
// supabase-js bundle next to it.
;(function () {
	const config = window.SIBILLA_SITE
	const client = window.supabase.createClient(config.url, config.key, {
		auth: {
			// The app reads the session out of the address it lands on, below,
			// so nothing has to guess at the URL's shape.
			detectSessionInUrl: false,
			persistSession: true,
			autoRefreshToken: true,
		},
	})

	function element(id) {
		return document.getElementById(id)
	}

	function say(id, text) {
		const found = element(id)
		if (found !== null) found.textContent = text
	}

	async function showWho() {
		const { data } = await client.auth.getUser()
		if (data !== null && data.user !== null && data.user !== undefined) {
			say('who', 'signed in as ' + data.user.email)
			return data.user
		}
		say('who', 'nobody is signed in')
		return null
	}

	async function showNotes() {
		const { data, error } = await client.from('notes').select('id, body, owner').order('id')
		const list = element('notes')
		if (list === null) return
		list.innerHTML = ''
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

	// The magic link lands on the site with the session in the fragment, so the
	// app takes it from there and clears it, which is what a browser app does.
	async function takeSessionFromTheAddress() {
		const fragment = location.hash.startsWith('#') ? location.hash.slice(1) : location.hash
		if (fragment === '') return
		const params = new URLSearchParams(fragment)
		const accessToken = params.get('access_token')
		const refreshToken = params.get('refresh_token')
		if (accessToken === null || refreshToken === null) return
		const { error } = await client.auth.setSession({ access_token: accessToken, refresh_token: refreshToken })
		if (error !== null) {
			say('status', 'the link could not be used: ' + error.message)
			return
		}
		history.replaceState(null, '', location.pathname + location.search)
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
		say('status', 'note saved')
		await showNotes()
	}

	element('sign-in').addEventListener('submit', function (event) {
		event.preventDefault()
		const email = element('email').value
		say('status', 'asking for a link')
		signIn(email)
	})

	element('note').addEventListener('submit', function (event) {
		event.preventDefault()
		saveNote(element('body').value)
	})

	// What the suite waits for: the address has been read and the app has said
	// who is signed in.
	window.sibillaAppReady = (async function () {
		await takeSessionFromTheAddress()
		const user = await showWho()
		if (user !== null) await showNotes()
		return true
	})()
})()
