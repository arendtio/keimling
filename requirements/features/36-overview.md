# Feature: Overview overlay

## REQ-OV-1 One overlay for recent chats and agents

- **Bin:** explicit requirement
- **Statement:** The UI shall open an overview overlay from a small button in the left sidebar next to the Keimling brand. It lists every chat and agent active in a selectable window from 1 minute to one week (default 48 hours) across all workspaces, grouped by workspace, with its state (running, waiting, needs you, idle). Choosing a row shall switch to that chat or agent in its workspace.
- **Origin:** User, 2026-12-24 (quote: "aus der Oberfläche heraus mit einem Klick eine Übersicht aufrufen", "ähnlich wie so ein Fokus-Overlay einmal drüberlegt", "alle Chats und Agenten, die in den letzten 48 Stunden aktiv waren", "in der Übersicht mit einem Klick auf den jeweiligen Chat im jeweiligen Workspace auch wieder wechseln"). Same day (quote: "links in die Navigation mitpacken … bei Keimling rechts einen Button … Overview", "Slider … am niedrigen Ende nur eine Minute … am höchsten Ende … eine ganze Woche, standardmäßig auf 48 Stunden", "nur die Hälfte der Breite einnehmen und sollte rechtsbündig am Close-Button sein").
- **Fit criterion:** A small button beside the Keimling brand and the brand logo itself both open the overlay. The dialog keeps one fixed height so the slider never shifts. A logarithmic slider in the header, about half the dialog width and right-aligned beside Close, ranges from 1 minute to 7 days with 48 hours as default and no focus outline. Chats and agents older than the chosen window drop out unless they are running or waiting for an approval. Rows keep their order while the overlay is open; only changing the slider re-sorts them. Workspace sections sit as a compact list at the top with a small gap between them, not stretched over the dialog height; long lists scroll. Each row shows the workspace, title/name, and state. Clicking a row closes the overlay and opens that chat or agent.
- **Priority:** shall
- **Status:** confirmed

## REQ-OV-2 Ask across past chats

- **Bin:** explicit requirement
- **Statement:** The overview shall let the user ask a natural-language question about past chats and receive a ranked result list with a match likelihood per chat. The search runs as a short ephemeral tool loop (search and read chats), shows progress while it runs, and must not create new chats or agents. Results replace the recent list until cleared.
- **Origin:** User, 2026-12-24 (quote: "eine Frage reinschreiben … In welchem Chat hatte ich zuletzt besonders viele Fehlermeldungen?", "Liste von Ergebnissen … mit so einem Indikator, wie wahrscheinlich er das für das richtige Ergebnis hält", "Variante 2 … suchjob darauf zu trimmen, dass er schnell ist", "will ja auch nicht lauter so Chats haben, nur wo ich irgendwelche Suchen drin habe").
- **Fit criterion:** Searching opens a progress state with the current stage; when finished, results appear best first with a percentage match score, workspace, chat title, reason and excerpt. Clicking a result opens that chat in its workspace. Clearing or closing returns to the recent list. The server searches all open workspaces in an in-memory corpus with bounded chats, snippets, tool rounds and a timeout, and writes no thread or agent.
- **Priority:** shall
- **Status:** confirmed
