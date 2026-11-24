// A Studio page in a frame is dark, the way the console is, before Studio reads
// its own theme. A tab of its own keeps whatever the person chose there.
try {
	if (window.localStorage.getItem('theme') === null) {
		window.localStorage.setItem('theme', 'dark');
	}
} catch (error) {
	// A browser that refuses the storage shows Studio in its own theme, which
	// still works.
}
