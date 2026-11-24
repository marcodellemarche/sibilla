# 0021: A React console with the stock Studio inside it

Date: 2026-11-24. Status: accepted by Marco, to build after milestone 3.

## Decision

- **One application.** The console has its own shell and menu (App, Backend, Project). Projects, Overview, Site and Settings are our pages. Database, Authentication, Storage, Functions and Realtime show the project's stock Studio in a frame, with Studio's own header, menu and logo hidden and the dark theme set.
- **React, built to static files.** Vite and React, served by the Go console, which keeps the session and the access token on the server (decision 0014 still holds for that). Node is needed to build, not to run. Not Next.js: it brings a server of its own next to the one we have, and what it adds (server rendering, search engines) is worth little behind a sign-in.
- **Studio's image stays untouched.** The proxy in the API adds one stylesheet and the theme to Studio's HTML, and opens the page the menu asked for.
- **Studio whole, one click away.** Every section in the frame has an "Open in Studio" link: the same page in a tab of its own, with Studio's own header, menu and colors. The proxy tells the two apart by the `Sec-Fetch-Dest` header of the page request: it adds the stylesheet for `iframe` only, and answers with `Vary: Sec-Fetch-Dest`. Both tabs share one Studio session.
- **From Platform Kit, the secrets page only.** The rest of it does less than Studio.
- **Replaceable one section at a time.** Every menu entry can point at Studio or at a page of ours, so a section that bothers us can be rewritten without touching the others.

## Why

The spike (`../../spikes/console-react/FINDINGS.md`) showed that it works in Chromium and Firefox. The alternatives were Studio in a tab of its own (two products, what Marco does not want), Platform Kit plus writing what it lacks (creating tables, adding rows, policies, files), writing everything, and a build of Studio of our own (decision 0003 says why not). All but the first would spend months on what Studio already does.

## Consequences

- The proxy answers `frame-ancestors https://console.<domain>` on Studio hosts. It never just removes the directive: a project's own site is on the same domain and runs tenant code.
- The address that opens a Studio page takes a path only, never an address of another host.
- The theme lives in Studio's `localStorage`, shared by the frame and the tab, so both are dark until the person changes it.
- A browser that sends no `Sec-Fetch-Dest` gets Studio unchanged in the frame: less pretty, still working.
- The stylesheet depends on Studio's markup, so it belongs to the pinned version, and the e2e suite checks that the header and the menu are hidden. A failing check blocks an upgrade of the image.
- Each section opened loads Studio again: 2.5 to 4 s to a table's rows on a development machine, once the proxy stops reading the Envoy credential on every request (it takes 27 s before that).
- The container image build gains a Node stage and a lockfile.
