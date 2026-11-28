// The one line the tour adds to every page: it is a demo, and where the real thing is.

import type { ReactNode } from 'react'
import './demo.css'

const repository = 'https://github.com/marcodellemarche/sibilla'

export function DemoBar(): ReactNode {
	return (
		<div className="demo-bar" role="note">
			<b>Demo</b>
			<a href={repository} target="_blank" rel="noreferrer">
				Repository
			</a>
			<a href={`${repository}/blob/main/docs/install.md`} target="_blank" rel="noreferrer">
				Install
			</a>
		</div>
	)
}
