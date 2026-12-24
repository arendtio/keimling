# Feature: Overview overlay

## REQ-OV-1 One overlay for recent chats and agents

- **Bin:** explicit requirement
- **Statement:** The UI shall open an overview overlay with one click that lists every chat and agent active in the last 48 hours across all workspaces, grouped by workspace, with its state (running, waiting, needs you, idle). Choosing a row shall switch to that chat or agent in its workspace.
- **Origin:** User, 2026-12-24 (quote: "aus der Oberfläche heraus mit einem Klick eine Übersicht aufrufen", "ähnlich wie so ein Fokus-Overlay einmal drüberlegt", "alle Chats und Agenten, die in den letzten 48 Stunden aktiv waren", "in der Übersicht mit einem Klick auf den jeweiligen Chat im jeweiligen Workspace auch wieder wechseln").
- **Fit criterion:** A toolbar button opens the overlay. Chats and agents older than 48 hours drop out unless they are running or waiting for an approval. Each row shows the workspace, title/name, and state. Clicking a row closes the overlay and opens that chat or agent.
- **Priority:** shall
- **Status:** confirmed
