# Feature: Sidebar

The side area is the place for what the user looks at beside the chat. Artifacts are one kind of content there. The records below are the stakeholder ask. Tab names, layout, and how a rate is computed are not decided here.

## REQ-SB-1 One side area for the things beside the chat

- **Bin:** explicit requirement
- **Statement:** The product shall show artifacts, the current context, the autopilot instructions, the agent's current plan and its status, live performance, and the MCP connections in one side area. Each of these shall be viewable beside the chat, as a focus overlay, and fullscreen. Closing the area shall leave the chat in place.
- **Origin:** User, 2026-11-08 (paraphrase of using the artifact sidebar more generally, moving Context and Autopilot instructions out of More, and using Focus, Fullscreen, and Close for all of that content: "alle Sachen, die ich gerade aufgezählt hab, sowohl in der Sidebar anzeigen könnte, als auch … als Fullscreen oder als Focus Overlay").
- **Rationale:** Those views are the same job as the artifact panel: look at something next to the chat, and give it more room when the chat column is too narrow.
- **Fit criterion:** Context, autopilot instructions, a plan, the performance line, and the MCP connections each open in the side area. Each can be switched to a focus overlay and to fullscreen, and back beside the chat. Close hides the area and the chat remains. An artifact can still be opened outside the app.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-2 The entry is the sidebar

- **Bin:** explicit requirement
- **Statement:** The product shall replace the More entry with an entry named Sidebar that opens this side area. Whether that area is open, which view is selected, and how wide it is beside the chat shall be restored when the app is opened again.
- **Origin:** User, 2026-11-08 (quote: "diesen More-Button … generischer darstellen und den irgendwie Sidebar nennen" and "die ganzen Dinge, die da jetzt drin sind, dann eben in die Sidebar verfrachten"). Same day (quote: "Können wir auch speichern, ob die Sidebar geöffnet oder geschlossen ist und welcher Tab selektiert war und wie breit die Sidebar war?").
- **Rationale:** More is a list of unrelated dialogs. The user thinks of them as one side area.
- **Fit criterion:** The toolbar control is named Sidebar. Choosing it opens the side area on the view last used. Context, artifacts, and autopilot instructions are no longer separate entries under a More menu. After the app is opened again, the side area is open or closed as it was, shows the same view, and has the same width beside the chat.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-3 The plan and the performance share a view

- **Bin:** explicit constraint
- **Statement:** The side area should not give every topic its own tab. The current plan and the live performance should be seen together. Other topics should be split or combined by how much room they need and whether the user looks at them at the same time.
- **Origin:** User, 2026-11-08 (quote: "nicht sinnvoll jetzt für jedes der Themen … 'n eigenen Tab" and "Manche Sachen lassen sich vielleicht auch kombinieren, wie der Plan … und die Performance-Daten" and "wie gut es inhaltlich zusammenpasst, ob das aus User-Sicht gemeinsam betrachtet werden sollte").
- **Rationale:** A tab per meter makes the user hunt. The plan and the pulse of the run are read together while waiting.
- **Fit criterion:** With a plan present and a run in progress, the plan's steps and the performance figures are visible without changing tabs. Context is not squeezed into that same view. Autopilot instructions are not edited on that same view.
- **Priority:** should
- **Status:** confirmed

## REQ-SB-4 The current plan and its status stay visible

- **Bin:** explicit requirement
- **Statement:** While the agent has a plan, the side area shall show that plan and the status of each part, and shall keep showing it for the rest of the run.
- **Origin:** User, 2026-11-08 (quote: "dauerhaft sehen könnte, welchen Plan der Agent gerade abarbeitet … und wo welchen Status der hat"). User, 2026-11-11 (quote: "für den plan auch die unicode zeichen nutzen die wir in der cli nutzen in ggf. noch das halbvolle für in progress").
- **Rationale:** The plan is the answer to what the agent is doing, and it is lost when it only exists inside the model context.
- **Fit criterion:** After the agent records a plan with one part in progress and one part pending, both parts and those statuses are visible in the side area without asking the agent. Pending is an empty ring, in progress is a half mark, and done is a check, the same family as the command-line plan. When a part later becomes done, the side area shows the check. With no plan, the view says there is no plan.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-5 Live performance of the model

- **Bin:** explicit requirement
- **Statement:** The side area shall show how many tokens per second are being processed, how long it has been since the model last responded, and how long the model has been thinking. Token speed shall be read against a typical rate, and a model that stays faster than that typical rate shall read as faster. A single opening figure that is far above the speeds which follow shall not set that scale. Recent speeds shall be visible as columns about as wide as two capital letters, as many as fit across the side area. While the model is thinking, a light shall travel from one side to the other and back, under the speed columns, in the same green as the rest of the interface, as a thin solid bar that meets both ends. A long quiet stretch while the user is waiting shall read as the model still working. The time since the model last checked in shall increase only while the user is waiting for the model. When the model has finished and the run is waiting for the user, that time shall stay still, the finished mark beside the heading shall show, and the speed columns shall remain, with one zero-height column at the end. The word Done is not shown. Speed above the typical rate shall show as a taller column in the same colour.
- **Origin:** User, 2026-11-08 (quote: "so und so viel Token pro Sekunde werden gerade verarbeitet, so und so lange ist es her, dass … das Model sich zuletzt zurückgemeldet hat, so und so lange ist es gerade schon am Denken"). Same day, after seeing the first figures (quote: "kleines Dashboard in Miniaturansicht … jetzt gibt er richtig Gas" and "wenn das Model fertig gearbeitet hat und auf User Input wartet, dann muss die Zeit … nicht weiterlaufen"). Same day, after seeing the first dashboard (quote: "häufig in der ersten Sekunde … ein absurd hoher Token per Second Wert" and "nur normalisierte Token" and "ein Maximum irgendwo bei 90 Token pro Sekunde oder 120 oder 200" and "sehen, wenn das Modell quasi extrem schnell ist, weil es schneller ist als sonst" and "eher 'n Balkendiagramm, was so durchläuft … die aktuellsten 20 Balken" and "bei Thinking … Knight Rider … Zyklon von Battlestar Galactica"). Same day, after seeing the bar chart (quote: "Statt quiet vielleicht eher done" and "den thinking teil würde ich eher unter dem token/s diagramm anzeigen" and "ohne farbeverläuft, etwas dünner und in dem gleichen grün"). Same day (quote: "auf der linken Seite geht er mal bis zur Hälfte weg und auf der rechten geht er gar nicht bis zum Rand" and "da braucht man gar keine extra Farbe" and "die Performance Daten sind dann ja einfach weg" and "ein Balken … der quasi die Höhe null hat"). Same day (quote: "ein Balken ungefähr so breit ist wie zwei Buch, Großbuchstaben, und dann aber so viele Balken angezeigt werden, wie reinpassen"). User, 2026-11-11 (quote: "ganz oben die Performance" and "eine Baseline" and "hinter der Überschrift irgendwie so ein kleines Icon, was den Status berichtet"). Same day (quote: "das Done unter dem performance graphen brauchen wir nicht mehr. und die Linie darunter dann auch nicht mehr. Visuell reicht dann glaube ich die baseline des charts."). Same day (quote: "das layout etwas unruhig, wenn die neuen elemente erscheinend und wieder verschwinden" and "der platz den es einnimmt sich nicht verändert zwischen stop, thinking und so weiter"). Same day (quote: "die token per second und thinking text anzeige würde ich noch nach rechts schieben, weil dort immer der aktuelle stand kommt"). User, 2026-11-15, on the macOS web view (quote: "die Animation, die … im Now-Tab läuft, wenn das Modell am Thinking ist, dort wo immer der Balken so hin und her geht, unter macOS steht die einfach nur, die animiert sich nicht").
- **Rationale:** A quiet run looks stuck. An opening spike makes every later speed look tiny, and a line does not show the last moments as clearly as a run of columns. The sweep is how a long think looks alive without pretending tokens are arriving.
- **Fit criterion:** While tokens arrive steadily below a typical rate, the columns stay under a visible mark for that typical rate. While the model is thinking, the light's position changes over a second in the macOS web view as well as in a browser. A model that stays faster than the mark draws columns past it. One opening sample far above the speeds that follow does not raise the mark and is not the tall column. Each column is about as wide as two capital letters. A wider side area shows more of the latest speeds and a narrower one shows fewer, newest at one end. While the model is thinking, a thin solid light in the interface green travels under the columns and meets both ends, and a duration increases. Columns above the typical rate stay the same colour and are taller. When the run is idle and waiting for the user, the finished mark shows beside the heading, the word Done is not shown, the columns remain with a zero-height column at the end, that duration does not increase, and the speed is not shown as a live rate. The columns stand on a baseline. There is no extra line under the performance block. The performance block keeps the same height when the run is finished, thinking, or producing tokens. The token rate and the thinking line sit on the right, under the latest column. A mark beside the Performance heading shows finished, still working, tokens arriving, or faster than the usual rate. Performance is the first block in that view.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-6 MCP connections are visible and can be made ready

- **Bin:** explicit requirement
- **Statement:** The side area shall list the MCP connections and whether each one is usable. When a connection needs an action before it can run, including starting authentication, the user shall be able to start that action from this list. The list shall not be where a connection is edited. A control on this list shall open Manage MCP servers for that.
- **Origin:** User, 2026-11-08 (quote: "welche MCP-Connections es gibt und ob die alle healthy sind, also ob da irgendwie Authentifizierung notwendig ist"). Confirmed the same day (quote: "primär read-only" and "authentifizierung starten sollte darüber auch gehen, also aktionen die man machen muss, damit er läuft" and "Zum anpassen sollte es einen button richtung Manage MCP Servers geben").
- **Rationale:** The user needs to see why a tool is missing and to unblock it, without a second place that edits the server definition.
- **Fit criterion:** A connected server is shown as usable. A server that needs authentication is shown as needing it, and starting authentication from that row begins the existing sign-in. The row does not rename the server, change its command, or change its address. The Manage MCP servers control opens the existing management screen.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-7 An artifact the agent opens comes forward

- **Bin:** explicit requirement
- **Statement:** When the agent shows or opens an artifact, that artifact shall become the visible content of the side area, including when the user was looking at something else there.
- **Origin:** User, 2026-11-08 (quote: "ein neues Artifact sollte nach vorne kommen, wenn der agent es zeigen/öffnen möchte").
- **Rationale:** The agent opens an artifact so the user sees it. Leaving the side area on another view hides that.
- **Fit criterion:** With the side area showing the plan, an agent request to show an artifact opens the side area on that artifact. A later request to show a second artifact replaces the visible one. The plan remains available without being the visible content.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-8 The chat keeps its width

- **Bin:** explicit requirement
- **Statement:** The chat shall keep a width of its own. A long message shall not make the chat wider. While the side area is open beside the chat, widening that area shall leave the chat at least about 600 pixels wide.
- **Origin:** User, 2026-11-12 (quote: "die Breite von unserem Gesprächs-Chat irgendwie wachsen kann" and "der soll nicht breiter werden, nur weil da irgendwie lange Nachrichten reinkommen" and "wenn man die Sidebar öffnet, dann kann man sie quasi so weit öffnen, wie man will, der Gesprächs-Chat hat keine Mindestbreite" and "so 'ne Mindestbreite von 600 Pixeln").
- **Rationale:** The chat is the place the user reads. A long line or a wide side area should not push that place out of shape.
- **Fit criterion:** A message with a very long line leaves the chat column the same width, and the line scrolls or wraps inside it. Dragging the side area wider stops while the chat is still about 600 pixels wide. On a window too narrow for that floor plus the side area, the chat keeps the room it can.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-10 A chat table may use the paper

- **Bin:** explicit requirement
- **Statement:** A table in a chat message shall use as much width as it needs, up to the width available in the chat paper, and shall be centered there. It shall not stay in the narrower text measure. When the table is wider than the paper, it shall scroll sideways inside itself. The text around it shall stay in the text measure, and the chat column shall not grow.
- **Origin:** User, 2026-11-15 (quote: "Wenn im Chat eine Tabelle dargestellt wird, dann ist diese auch in der Breite beschränkt genauso wie der Text. […] Bei Tabellen ist es anders. Dort sollte man der Tabelle so viel Platz geben wie sie braucht, auch wenn es deutlich breiter ist als der Text, bis hin zu maximal verfügbaren Breite und dann ist ein inline scrolling ggf. sinnvoll. Tabellen sollten dementsprechend aber immer zentriert sein und nicht linksbündig wie der Text.").
- **Rationale:** The text measure keeps lines readable. A table is read across columns, so squeezing it into that measure hides the columns.
- **Fit criterion:** A short paragraph stays within the text measure. A table narrower than the paper is centered on the paper and wider than that measure when its columns need the room. A table wider than the paper scrolls sideways inside the table and leaves the chat column the same width.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-9 The context view is the last chat request

- **Bin:** explicit requirement
- **Statement:** The Context view shall show the last chat request that was sent to the model, and nothing that was not in that request. Before a request has been sent in this session, the view shall not show tool definitions. A tool definition shall appear there only when that request included it.
- **Origin:** User, 2026-11-12 (quote: "ich hätte aber gerne genau das sichtbar, was ans Modell geht in dieser Sidebar in dem Context-Tab"). Same day (quote: "warum gibt es 'ne Liste Tools on the request? Also sind die jetzt da drin oder sind die nicht drin?" and "Mich interessiert nur der Kontext, der wirklich zum Model geschickt wird" and "Ich möchte dort den aktuellen Stand des Kontextes haben, der zuletzt an das Model geschickt wurde" and "wenn die Liste nicht an das Model geht, dann möchte ich sie dort auch nicht sehen").
- **Rationale:** A separate tool list reads as a catalog of what the model could receive. The user is checking what the last request actually contained.
- **Fit criterion:** After a chat request, the Context view shows that request's instructions, tool definitions, and transcript. A tool that was not in the request does not appear. Before any request in the session, no tool schema is shown. There is no tool list apart from the definitions inside that request.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-10 The side area follows the open chat

- **Bin:** explicit requirement
- **Statement:** The side area shall show the open chat. Switching to another thread, opening an agent, or starting a new thread shall change that content at that moment.
- **Origin:** User, 2026-11-12 (quote: "der Inhalt der Sidebar nicht immer wechselt, wenn man den Chat wechselt, also den Thread oder zum Agenten hin" and "der Inhalt der Sidebar immer zum aktuell geöffneten Chatverlauf und sollte sich dementsprechend auch in dem Moment ändern, wo ich den Chat wechsel"). Same day (quote: "wenn ich jetzt auf Neu, also New Thread drücke, dann erscheint zwar im Chatfenster erstmal 'ne neue, 'ne leere Liste" and "der Kontext in der Sidebar bleibt immer noch die alte").
- **Rationale:** The side area is read as belonging to the conversation on screen. Leaving the previous chat's context up makes that conversation look current.
- **Fit criterion:** With the side area open, switching threads replaces the context, the plan, the instructions, and the artifacts with those of the thread now open. Starting a new thread does that at the click, before a message is sent. Switching to an agent does the same for that agent. Switching back shows the chat that is open then.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-11 Focus, Fullscreen, and Close sit above the tabs

- **Bin:** explicit requirement
- **Statement:** In the side area, Focus, Fullscreen, and Close shall sit above the tabs. The tabs shall sit under those controls.
- **Origin:** User, 2026-11-15 (quote: "die großen Buttons für Focus, Fullscreen und Close, dass die unter den Tabs sind. Aus meiner Sicht gehören die über die Tabs und die Tabs gehören da drunter.").
- **Rationale:** The controls change the whole side area. The tabs choose a page inside it. The controls belong with the frame, and the tabs with the page.
- **Fit criterion:** With the side area open, the top of Focus, Fullscreen, and Close is above the top of the Now tab. The tabs are still the way to change the page.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-12 A narrow window opens the side areas over the chat

- **Bin:** explicit requirement
- **Statement:** On a narrow window, the left column and the side area shall each open over the chat instead of stacking above or below it. Each shall be about 80 percent of the screen width and the full screen height, and shall scroll inside itself. A menu control in the header shall open and close the left column. The control that opens the side area shall be an icon. Focus, Fullscreen, Close, and Dock inside the side area shall be icons. On a narrow window, Focus shall cover the whole page, including the header, the way Settings does. Dock shall return that page to the side. Chapters shall be a tab in the side area, and the header shall not show a separate Chapters control. The header shall sit at the top of the screen, with no gap above it. The left column shall sit above the side area, and both shall sit above the chat. On a wide window the left column stays beside the chat, Chapters and Sidebar stay words in the header, and the side area stays beside the chat.
- **Origin:** User, 2026-11-21 (paraphrase: on a phone, Chapters should be a tab in the sidebar; the Chapters button should become a menu icon that opens the left sidebar over the content; the right sidebar should also open over the content; the left sidebar is in front, then the right sidebar, then the chat). Same day (paraphrase: both sidebars should open at about 80 percent of the width and the full screen height, scrolling inside; the gap above the header on the desktop is not wanted on a phone). Same day (paraphrase: the Sidebar control should be an icon like the menu, and Focus, Fullscreen, and Close should be icons; on the desktop, Sidebar and Chapters stay words for now). Same day (paraphrase: Focus should cover the whole page the way Settings does, because turning it on changes nothing; the Dock button that then appears needs an icon).
- **Rationale:** A phone has no room to keep both columns in the page flow. A narrow drawer or a short panel hides the lists the user opened them for. The desktop gap above the paper is empty space on a phone.
- **Fit criterion:** At a narrow width the chat is the page and the header starts at the top of the screen. The header menu control opens the workspaces column over the chat and the same control closes it. That column is about 80 percent of the screen width, the full screen height, and scrolls inside. Chapters is a tab in the side area and is not a header button. The Sidebar control is an icon. Sidebar opens the side area over the chat at the same width and height, scrolling inside, and the same control closes it. Focus, Fullscreen, Close, and Dock in that area are icons. Focus covers the whole page, including the header. Dock leaves that full-page layer and the side area is the side drawer again. With both open, the workspaces column is in front of the side area. At a wide width the workspaces column and the side area sit beside the chat, and Chapters and Sidebar are words in the header.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-13 The Now view carries the context meter

- **Bin:** explicit requirement
- **Statement:** The Now view shall show how full the context is, as the Context tab shows it at the top: the same figures with the same wording, and a bar in the same shape that turns to the warning colour when the limit is passed. Both places shall be fed from one answer about the context, not from a second request.
- **Origin:** User, 2026-11-21 (paraphrase: the Now tab should carry the context usage between the performance block and the plan, and it should look and read exactly like the meter in the Context tab).
- **Rationale:** The user watches the run in the Now view. Whether the context is filling up is part of that, and having to change tabs for it splits one question in two.
- **Fit criterion:** With the side area on the Now tab, used, limit, percentage, remaining, and source are shown, together with a filled bar. The figures match the Context tab at that moment. A context above its limit shows the warning colour in both places. The two places keep separate elements, and one refresh of the context fills both.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-14 The Now view lists the agents that are working

- **Bin:** explicit requirement
- **Statement:** The Now view shall list the agents that are running, on a call, or waiting for a message or a watch, under the plan. An agent that is idle shall not take a place in that list. With nothing running, the view shall say so in one short line and stay quiet. A row shall open that agent the way the Agents view opens it, and shall be drawn as the same card as the Agents view, from the same code.
- **Origin:** User, 2026-11-21 (paraphrase: the Now tab should show below the plan which agents are currently active, meaning running, busy, or waiting, but not the idle ones; clicking a row should open that agent). User, 2026-12-04 (paraphrase: the agent list in the Now tab should use the same formatting as the list in the Agents tab).
- **Rationale:** A fan-out run has several agents. Noticing that someone is still working belongs with the plan and the performance, not in a second tab. One shape for an agent keeps the same object recognizable in both views.
- **Fit criterion:** With one agent running and one waiting for a watch, both are listed with their name, their definition, and their state, in the card used by the Agents view. An idle agent does not appear. With only idle agents, the list is empty and the view says there is no active agent. Choosing a listed agent opens its chat. The list is only rebuilt while the Now view is visible.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-15 The Now view carries what waits for the user

- **Bin:** explicit requirement
- **Statement:** Above the list of working agents, the Now view shall list the approvals that wait for the user, from every agent and from the workspace threads of the open workspace, whichever chat is on screen. Each row shall name who waits and what is asked, and shall offer Allow and Deny there. Choosing a row shall open that chat. A row shall not disappear when the user changes the chat. A count on the Now tab shall show how many are waiting.
- **Origin:** User, 2026-11-25 (quote: "über der Liste mit den Agenten hätte ich gerne, dass dort eine Liste mit aktuellen Anfragen von Agenten auftaucht, wo man dann draufklicken kann" and "wenn man jetzt agentisch arbeitet und hat ganz viele Agenten und da taucht irgendwo eine Freigabeanforderung auf, das sieht man eben nicht").
- **Rationale:** A question in a chat is lost the moment the user looks elsewhere. With many agents running, the user needs one place that says who is stuck.
- **Fit criterion:** With two agents waiting for approval in different chats, both rows are listed in the Now view; Allow on one lets that call run without opening its chat, and the row disappears. Switching the chat does not remove a row. Choosing a row opens the chat of the agent that waits. With nothing waiting, the list is empty and says so.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-16 The Timings view says where a turn spends its time

- **Bin:** explicit requirement
- **Statement:** The side area shall carry a Timings view that covers one turn, from the moment the user sends a message until the agent is idle again, and shall show how that wall clock was spent. The view shall name the buckets: the wait for the first token, streamed thinking, the answer, streamed tool arguments, tool execution for every tool including MCP calls and their network time, output filtering, the automatic tool check, the wait for the user's approval, autopilot, and compaction. Whatever no bucket explains shall be shown as rest rather than hidden. The numbers shall update while the turn runs, shall be shown as a sum over the turns of the chat, and shall be expandable per turn. They shall survive a reload of the chat.
- **Origin:** User, 2026-11-30 (quote: "in der rechten Sidebar einen zusätzlichen Tab … Timings. Und darin soll quasi aufgeführt werden von dem Moment an, wo der User eine Nachricht abschickt, bis zu dem Moment, wo der Agent wieder idle geht, womit er jeweils die Zeit verbringt" and later "gerne live und sowohl in der Summe über mehrere Turns hinweg, als auch, dass ich dann irgendwie aufblättern kann und sagen kann, zeig mir das pro Turn an" and "wenn ich auf das Ganze gucke, Rest … machen 80 Prozent aus. Und das ist natürlich sehr wenig informativ").
- **Rationale:** The chat shows what the agent did, not what it cost in time. Without the split a slow turn cannot be told apart from a slow provider, a slow tool, or the user's own approval.
- **Fit criterion:** A turn that calls a local tool and an MCP tool shows both under tool execution. A turn where the provider took seconds to answer shows that under the wait for the first token instead of inflating thinking. Summing the buckets plus rest yields the turn length. Reloading the chat keeps every finished turn. Rest only carries what no bucket explains.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-17 The Now view lists the watches of the open chat

- **Bin:** explicit requirement
- **Statement:** Above the list of working agents, the Now view shall list the **active** watches of the chat on screen — those that can still fire — each as one compact row that says when or on what the watch fires and what its message is, plus one control that switches that watch off. A watch that is switched off, whose process ended, or whose one-shot moment is past the replay window is **inactive**: it is not a row, it is counted in one line below the list and listed only when the user asks for it, where it can be switched on again or deleted. With no watch set, the view shall say so in one short line. The list shall follow the chat on screen, so a watch armed in another chat is not shown here.
- **Origin:** User, 2026-11-30 (quote: "unmittelbar darüber hätte ich aber gerne auch noch eine Liste an Watches, die aktuell relevant sind, also die in dem aktuellen Chat angezeigt werden oder dort hinterlegt sind" and "es sagt dann, okay, ich bin idle … aber er hat sich eben einen Alarm gestellt, um dann später wieder geweckt zu werden" and "gerne in einer kompakten Ansicht"), 2026-12-05 (quote: "Aus meiner Sicht gibt es zwei arten von watches: aktive und inaktive … Ich möchte in der Liste nur aktive sehen" and "wäre es auch super, wenn man in der rechten sidebar die möglichkeit hätte manuell ein watch zu deaktivieren").
- **Rationale:** An idle agent that armed a wake looks the same as one that has nothing planned. Without the list the user cannot see what will wake the chat later, and cannot judge whether a wake is still wanted. A row that can never fire again is noise in exactly the list the user reads to decide whether something will wake the chat.
- **Fit criterion:** A chat with a time watch in two hours and a file watch lists both: the first with its remaining time, the second with its path. A recurring watch shows its interval as well. Choosing Off on a row files that watch as inactive, and the row leaves the list at once. An inactive watch is counted in one line below the list; expanding it shows the rows with On and ×, which switch the watch on again or delete it. An ended command watch is inactive, and On starts its process again on the next pump (docs/watches.md). With no watch the list is empty and says so. Switching the chat changes the list. The rows stay one line each and truncate rather than wrap.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-18 A chat with active watches shows waiting in the navigation

- **Bin:** explicit requirement
- **Statement:** The left navigation thread list shall show the same run/waiting/idle state per chat that the agent list shows per agent: a running chat keeps the green lamp (`thread-status running`) even when it has watches; a chat with no run but at least one active watch that can still wake it shows the yellow lamp (`thread-status waiting`) with the tooltip "Waiting for a watch"; a chat with no run and no active watch stays grey (Idle). The watch flag is derived from the chat's watch file per `GET /api/threads` request (a response-only `waiting` map of thread id to `"watch"`, never persisted in `thread.json`), on the workspace and host paths alike. The shown state refreshes on the existing poll/refresh rhythm, so creating, disabling or removing a watch or a watch ending does not need a reload.
- **Origin:** User, 2027-01-01 (quote: "In der linken Navigation zeigen Chats mit noch aktiven Watches trotzdem den Zustand „Idle". Das soll wie bei den Agenten „Waiting for a watch" (gelb) anzeigen, solange aktive Watches den Chat wecken können; ohne aktive Watches bleibt es grau/Idle, läuft ein Run, bleibt es grün/Running.").
- **Rationale:** The agent list already distinguishes an idle agent waiting for a watch from one with nothing planned. A chat with an armed wake looks the same in the navigation, so the user cannot tell which chats will come back on their own.
- **Fit criterion:** An idle chat with a pending time watch or a running process watch shows the yellow lamp and the tooltip "Waiting for a watch". Switching that watch off, deleting it, an ended command watch, or a one-shot past the replay window turns the lamp grey without a reload. While a run is active the lamp stays green even with active watches. A chat with no watch file stays grey. Stopping keeps its own lamp. `GET /api/threads` returns the `waiting` field on both the workspace and host paths, and the thread JSON on disk carries no watch flag.
- **Priority:** shall
- **Status:** confirmed

## REQ-SB-19 The Focus overlay fills about 92vh and is centred

- **Bin:** explicit requirement
- **Statement:** On a desktop-size window, the side area switched to Focus overlay shall be about 92 percent of the viewport height and 90 percent of its width, centred horizontally and vertically with a visible backdrop and the panel's border and shadow, and its height shall not depend on which tab is open or how tall that tab's content is. The overlay pane shall state its own definite height (`height: 92vh` with `inset: 4vh 5vw`), and the artifact content area (`.artifact-paper`) shall keep its own height floor in the overlay instead of having it reset to `0` by the dock rule. Dock beside the chat (100vh grid column, resizable, width restored) and the narrow/mobile mode (full-height overlay, hidden resize handle) shall stay as they are.
- **Origin:** User, 2027-01-01 (quote: "Wenn man die rechte Sidebar per Focus-Button als Overlay öffnet, ist die Höhe viel zu gering.").
- **Rationale:** On main the pane box already measured ~92vh: `inset: 4vh 5vw` on a fixed, `height: auto` box stretches to 100vh - 4vh - 4vh = 92vh (CSS 2.1 §10.6.4). What was broken in the cascade was the content area's height floor: `.artifact-pane.mode-overlay .artifact-paper { min-height: calc(92vh - 7rem) }` was overridden by the later, higher-specificity `.artifact-pane.mode-overlay #side-artifacts .artifact-paper { min-height: 0; ... }` rule, which was written for the docked tab and also matched `mode-overlay` (and the 7rem value predates the tab strip: the chrome above the paper takes ~7.375rem, so it overflowed the pane by ~8px). The pane now states its height explicitly and the overlay paper keeps a fitting floor (`calc(92vh - 8rem)`).
- **Fit criterion:** In Focus overlay on a desktop viewport the pane is ~92vh tall (≥ 80 % of the viewport), sits 4vh from the top and bottom and 5vw from the sides, shows the backdrop, border and shadow; the artifact paper's effective `min-height` resolves to a vh-based floor that is ≥ 70 % of the viewport and fits under the overlay chrome, with `flex: 1 1 auto` so it fills the pane; every tab's `.side-panel` fills the pane. Opening Focus via `#artifact-mode-overlay` sets `mode-overlay` on `#artifact-pane` and removes `artifact-open` / sets `artifact-overlay` on the shell; Dock (`#artifact-mode-dock`) and closing restore the dock/open state, and narrow windows keep the full-height (`100dvh`, `inset: 0`) overlay and drawer.
- **Priority:** shall
- **Status:** confirmed
