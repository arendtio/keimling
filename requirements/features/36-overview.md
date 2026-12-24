# Feature: Overview overlay

## REQ-OV-1 One overlay for recent chats and agents

- **Bin:** explicit requirement
- **Statement:** The UI shall open an overview overlay from a small button in the left sidebar next to the Keimling brand. It lists every chat and agent active in a selectable window (last 1, 6, 12, 24, or 48 hours, default 48) across all workspaces, grouped by workspace, with its state (running, waiting, needs you, idle). Choosing a row shall switch to that chat or agent in its workspace.
- **Origin:** User, 2026-12-24 (quote: "aus der Oberfläche heraus mit einem Klick eine Übersicht aufrufen", "ähnlich wie so ein Fokus-Overlay einmal drüberlegt", "alle Chats und Agenten, die in den letzten 48 Stunden aktiv waren", "in der Übersicht mit einem Klick auf den jeweiligen Chat im jeweiligen Workspace auch wieder wechseln"). Same day (quote: "links in die Navigation mitpacken … bei Keimling rechts einen Button … Overview", "Auswahlfeld … 48, 24, 12, 6, eine Stunde").
- **Fit criterion:** A small button beside the Keimling brand in the sidebar opens the overlay. A range select in the header switches between 1, 6, 12, 24, and 48 hours. Chats and agents older than the window drop out unless they are running or waiting for an approval. Each row shows the workspace, title/name, and state. Clicking a row closes the overlay and opens that chat or agent.
- **Priority:** shall
- **Status:** confirmed
