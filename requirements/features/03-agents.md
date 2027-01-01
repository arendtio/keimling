# Feature: Agents (definitions and instances)

## Intent

An **agent** is a reusable **definition** that can be **instantiated**. Instances are independent of workspaces: a definition lives globally; an instance may be granted access to one or more workspaces and runs with its own main thread and message queue, in the same process as the window (REQ-WS-7).

Human workspace **threads** stay as they are. Agents are created explicitly (no default instance).

## Concepts

| Term | Meaning |
| --- | --- |
| **Definition** | Reusable agent recipe: name, instructions/prompt, optional model defaults, optional contact definitions. Config store. (API: `recipes`.) |
| **Instance** | Embodiment: ACL (workspaces + peer instances), main thread, inbound queue, alarms. Data store. |
| **Main thread** | Single conversation journal for an instance. |
| **Idle / Busy** | Legacy shorthand for the activity state below: busy = active (green), idle = neither active nor waiting. |
| **Activity state** | One shared three-way state of a unit (chat thread or agent instance): **active** = a turn runs or a background job started by the unit still runs; **waiting** = nothing runs but a queued message, due alarm, wake-capable watch, or pending approval will wake it; **inactive** = neither. Precedence active > waiting > inactive; wakes held (paused) stays distinguishable and is inactive. See REQ-AG-51. |
| **Alarm** | Relative (`in 2m`) or absolute (`at 15:04` / RFC3339) wake; persists; injects a user wake message and starts a run if idle. |
| **Peer ACL** | Instance ids this agent may message via `message_agent`. A spawn may name instances explicitly; contacts declared by a definition apply to all its instances and follow later definition edits. |
| **Inbound queue** | Durable messages (human, peer, alarm) while busy; drained when idle. |
| **Team** | Named set of definition ids with an optional initial instance count per definition (missing means 1, 0 spawns none); spawning creates that many instances per definition in the current workspace. Spawned instances belong to that team; a later spawn inherits the spawner's team unless another team or none is named. Instances of one team can address and control each other. |
| **Stop / Delete** | Stop cancels run; delete instance removes data. Delete definition removes recipe (blocked if instances remain, or cascade-none). |

## Storage (XDG)

```
~/.config/keimling/
  agents/<definition-id>.json
  agent-teams/<team-id>.json

~/.local/share/keimling/
  agent-instances/<instance-id>/
    meta.json          # recipe_id, workspaces[], peers[], …
    watches.json
    queue.jsonl
    thread/session.jsonl
```

## Process model

- One process with the window (REQ-WS-7).
- `change_workspace` among ACL roots. The session directory follows that root (REQ-WS-8).
- Peer delivery is a filesystem enqueue to the target’s `queue.jsonl`, then a run in this process when the instance is idle.

## Lifecycle

1. Create/edit/delete **definitions**; optional **teams**.
2. Create **instance** from definition (or spawn team).
3. Messages / peer messages / watches → queue → run when idle. A peer message
   that arrives during a run wakes the thread once that run ends, one run for
   all of them.
4. Stop cancels; delete instance removes its data.

## UI

- Threads then Agents (stable thread list when an agent is open).
- New agent: pick/create definition → instance name, optional contacts.
- Definitions manager in the same dialog: edit + delete, including contact definitions.
- Teams: list/create/spawn (optional section in dialog).
- Green status only while busy.

## Tools (agent-instance only)

| Tool | Purpose |
| --- | --- |
| `change_workspace` | Switch CWD within workspace ACL |
| `create_watch` | Wake this agent. A time and no condition is the former alarm. A condition, a tool chain, or an event source runs without the model until it matches. See REQ-WC-6. |
| `list_watches` / `cancel_watch` | Inspect / remove |
| `list_agents` | Discover instances that share a workspace, and which contacts the user allowed |
| `message_agent` | Enqueue text on a contact’s main channel. Contact is set by the user and works both ways |

## API (host)

| Method | Path | Notes |
| --- | --- | --- |
| `GET`/`POST` | `/api/agents/recipes` | List / create |
| `PUT`/`POST` | `/api/agents/recipes/update` | Update definition |
| `POST` | `/api/agents/recipes/delete` | Delete definition (fail if instances use it) |
| `GET`/`POST` | `/api/agents/instances` | List / create. POST `path` starts the instance in that directory; POST `spawner_id` makes the new instance and that agent contacts of each other; POST `team` inherits the spawner's team when empty, names another team, or `none` starts without a team |
| `POST` | `/api/agents/instances/attach\|stop\|delete` | Lifecycle |
| `POST` | `/api/agents/instances/message` | Enqueue+wake `{ id, text, from? }` |
| `GET`/`POST` | `/api/agents/instances/access` | Workspaces, tools, and contacts. POST `peers` omitted leaves contacts unchanged; a list replaces them in both directions |
| `GET`/`POST` | `/api/agents/teams` | List / create team |
| `POST` | `/api/agents/teams/spawn` | Spawn instances for team. Members and the agent named in `spawner_id` become contacts |
| `POST` | `/api/agents/teams/delete` | Delete team |

## Non-goals

- Definition marketplace
- Cross-machine peer messaging

## Access and the main channel

Added 2026-10-31 from the user. The tables above are the earlier design. These records are the ask. A matrix control, and how a sent line is drawn, are not decided here.

The earlier text grants an instance workspace and peer access. It does not say the user chooses which tools an instance may use. That choice is REQ-AG-2.

### REQ-AG-1 Workspaces an instance may use

- **Bin:** explicit requirement
- **Statement:** The user shall choose, for each agent instance, which of the existing workspaces that instance may use. An instance shall be able to work in more than one workspace when more than one is granted. A workspace that was not granted shall not be usable by that instance.
- **Origin:** User, 2026-10-31 (quote: "es soll auch Agents geben können, die Workspace übergreifend arbeiten können" and "für jede Agent-Instanz genau sagen kann, du hast Zugriff auf folgende Workspaces. Im Sinne von, es gibt diese Workspaces und da hast du Zugriff").
- **Rationale:** Some agents should work across workspaces. The user wants to see the workspaces that exist and mark which of them this instance may use.
- **Fit criterion:** Workspaces W1, W2, and W3 exist. The user grants an instance W1 and W2. The instance can work in W1 and in W2. It cannot work in W3. The user can see that W1 and W2 are granted and W3 is not.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-2 Tools an instance may use

- **Bin:** explicit requirement
- **Statement:** The user shall choose, for each agent instance, which tools that instance may use. A tool that was not granted shall not be available to that instance.
- **Origin:** User, 2026-10-31 (quote: "dass man genau sagen kann … auf welche … Workspaces und … Tools ein Agent Zugriff haben soll" and "so wie eine Form Matrix").
- **Rationale:** Not every agent should have every tool. The user wants the same kind of explicit grant as for workspaces.
- **Fit criterion:** The user grants an instance a subset of the tools. A run of that instance can call a granted tool and cannot call a tool that was not granted. The user can see, against the tools that exist, which ones this instance may use.
- **Priority:** shall
- **Status:** superseded by REQ-AG-5
- **Open:** Closed 2026-11-22 by the user: a definition must name its tools when it is created, and an empty list grants nothing. No tool choice never means "all tools".

### REQ-AG-5 Definition tools, instance workspaces, instance may only narrow tools

- **Bin:** explicit requirement
- **Statement:** A definition shall say which tools that kind of agent may use, and shall state it when the definition is created. An empty list grants nothing. A definition shall not name workspaces. An instance shall choose which existing workspaces it may use. An instance should be able to use fewer of the definition’s tools. An instance shall not gain a tool the definition does not grant. When the instance has not narrowed tools, it uses the definition’s tools.
- **Origin:** User, 2026-10-31 (quote: "die Definition, sollte auch grundsätzlich Access Rights zu Tools beispielsweise definieren" and "die Instanz … diese Access Rights für die einzelne Instanz überschreiben" and "welche Workspaces relevant sind … die Agenten-Definition muss jetzt nicht Workspaces enthalten" and "der Zugriff auf bestimmte Tools … einschränkbar … je nachdem, in welchem Kontext").
- **Rationale:** The definition says what this kind of agent can do. The instance says where it is used, and may be trusted with less in that place. This is the same shape as a thread model that follows settings until it has its own choice.
- **Fit criterion:** Creating a definition without a tool list is rejected. A definition grants tools T. A new instance of it can call a tool in T and cannot call a tool outside T. The user narrows that instance to a subset S of T. The instance can call S and cannot call T−S or anything outside T. Saving the instance with T again makes it follow the definition. The user grants the instance workspaces W1 and W2. It appears in both. The definition has no workspace list.
- **Priority:** shall for the definition’s tools, the instance’s workspaces, and the ban on widening. should for the instance narrowing tools.
- **Status:** confirmed

### REQ-AG-6 One place to manage definitions, instances, and teams

- **Bin:** explicit requirement
- **Statement:** The user shall have one place to manage definitions, teams, and instances, including creating an instance, setting its workspaces and tool narrowing, and deleting an instance. The sidebar list of agents in the current workspace shall open an agent’s main channel and shall be able to stop a run. Creating, deleting, and access choices shall not be actions on that sidebar row.
- **Origin:** User, 2026-10-31 (quote: "irgendwo eine Liste … hier kann ich meine Agenten verwalten … die Definitionen" and "den Button neben Agents nicht New nennen sollte, sondern vielleicht Manage" and "löschens eines Agenten … nur über den Manage Agents Dialog … in der Sidebar … den Agenten stoppen").
- **Rationale:** Definitions, teams, and instances are maintenance. The sidebar is for opening the channel that is relevant in this workspace.
- **Fit criterion:** From the agents section the user opens management and can edit a definition’s tools, delete a definition from the definitions list, see every instance, set an instance’s workspaces and narrower tools, create an instance, and delete an instance. The sidebar row for an agent in the current workspace can stop a run and does not offer delete or access.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-7 Tool access grouped by kind of work, read separate from write

- **Bin:** explicit requirement
- **Statement:** The user should see tool access grouped by the kind of work, and should choose reading and writing separately. For files, editing and writing should be one writing choice, separate from reading. For alarms, listing should be separate from setting and cancelling. Beside a choice, the user should see which tools that choice turns on.
- **Origin:** User, 2026-10-31 (quote: "die Tools sind nach Thema sortiert und dann kann ich lesende und schreibende Operationen nochmal unterteilen" and "Dateien lesen, editieren, schreiben, dass das alles ein Block ist" and "editieren und schreiben ist beides eigentlich die Schreibberechtigung" and "List Alarm ist was Lesendes, Set und Cancel sind schreibende Operationen" and "wenn ich bei schreiben die Checkbox setze, dass dann gleich dran steht, welche Tools das jeweils betrifft").
- **Rationale:** Granting tools one by one is slow, and edit and write are the same kind of change. The user wants to decide by topic and by whether the agent may only look or may also change.
- **Fit criterion:** On a definition and on an instance, file reading is a different choice from file editing and file writing, and those two change together. Listing alarms is a different choice from setting and cancelling alarms, and those two change together. The writing choice shows the tool names it covers. An instance still cannot gain a tool the definition does not grant.
- **Priority:** should
- **Status:** confirmed

### REQ-AG-8 MCP access is per server

- **Bin:** explicit requirement
- **Statement:** MCP access should be chosen per server, not as one choice for every MCP tool. The user should be able to include or leave out a whole server. Beside that choice, the user should see that server’s tools. The product should not ask the user to mark those tools as reading or writing.
- **Origin:** User, 2026-10-31 (quote: "bei den MCP-Servern bin ich mir nicht sicher, ob das sinnvoll ist, alles in einen zu packen" and "eine zweite Tabelle, wo dann die ganzen MCP-Server-Tools drin sind" and "da wissen wir ja nicht, welche davon schreibend, welche davon lesend sind" and "pro MCP-Server eine Liste von Tools und man kann dann den ganzen MCP-Server reinnehmen oder rausnehmen").
- **Rationale:** MCP servers do different jobs. One switch for all of them is too coarse, and the app cannot honestly sort those tools into reading and writing.
- **Fit criterion:** Two MCP servers are configured. The user can include one and leave the other out, on a definition and, more narrowly, on an instance. The included server’s tools are listed beside that choice. The other server’s tools are not available. There is no read/write split for those tools. An instance cannot include a server the definition does not include.
- **Priority:** should
- **Status:** confirmed

### REQ-AG-9 The human sets who may contact whom, in both directions

- **Bin:** explicit requirement
- **Statement:** The user shall choose, for an agent instance, which other instances it may contact. That choice shall allow both instances to message each other, so the receiver can reply. An instance shall not message an instance the user has not included. The user sets this while managing instances.
- **Origin:** User, 2026-10-31 (quote: "dieser Agent soll Zugriff auf den Agent haben" and "ich würde das immer beim sendenden Agent aktuell machen" and "eigentlich ist es interessanter zu sagen, ein empfangender Agent akzeptiert die Nachrichten" and "der Mensch festlegt, welcher Agent zu wem Kontakt aufnehmen darf" and "es muss ja eigentlich immer eine bidirektionale Erlaubnis sein … der Empfänger was zurückschreiben darf" and "das kann man da irgendwie auch bei dem Manage Agent mit eintragen" and "obwohl ich in manage agents es eingestellt habe bekommt der agent nur: message_agent error: the user has not allowed contact with this agent").
- **Rationale:** Without a human-set boundary, any agent could message any other. A one-way grant leaves the receiver unable to answer when something goes wrong.
- **Fit criterion:** Instances A, B, and C exist. The user includes B on A. A can message B, and B can message A. A cannot message C, and C cannot message A. The user can see and change that set while managing instances. If A passes its own id, the reply says that id is A and names the other id to pass. It does not say the user has not allowed contact.
- **Priority:** shall
- **Status:** confirmed
- **Open:** Whether a team template stores a contact pattern before spawn is not stated. Spawn today connects every instance created in that spawn with every other.

### REQ-AG-3 One main channel, listed in every granted workspace

- **Bin:** explicit requirement
- **Statement:** An agent instance shall have one main channel. That channel shall be the agent's ongoing process, and the user shall be able to put requests into it. When the instance may use more than one workspace, the user shall be able to open that same channel from each of those workspaces.
- **Origin:** User, 2026-10-31 (quote: "wenn ein Agent in mehreren Workspaces Zugriffsrechte hat, dann sollte auch in beiden sein Hauptkanal auftauchen" and "der Hauptkanal eines Agents ist eigentlich sein Denkprozess, in dem man Anfragen reinschmeißen kann").
- **Rationale:** The user moves between workspaces and still wants the same agent conversation, including what they sent and what agents sent each other.
- **Fit criterion:** An instance may use W1 and W2. The user opens its main channel from W1 and sends a request. The user opens the same instance from W2. The channel shows that request and the same later messages. It is not a second conversation.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-4 A message between agents is visible in both main channels

- **Bin:** explicit requirement
- **Statement:** When one agent sends a message to another, the product should show that exchange in both main channels. The sender's channel should show that this agent sent that text to the other agent. The receiver's channel should show that the text came from the sender. A person reading either channel should be able to see the exchange without opening the other agent.
- **Origin:** User, 2026-10-31 (quote: "Agent A hat in seinem Hauptkanal stehen, dass er grade folgende Nachricht an Agent B geschickt hat und bei Agent B steht dann die Nachricht in dem Hauptkanal, dass sie von Agent A kommt. Ich glaube, sowas wäre sinnvoll").
- **Rationale:** The main channel is the agent's process. A message to another agent is part of that process, and the receiver's process should show where the request came from.
- **Fit criterion:** Agent A sends a text to agent B. A's main channel shows that A sent that text to B. B's main channel shows that same text as coming from A. Both remain visible when the user later opens either channel from a workspace that agent may use.
- **Priority:** should
- **Status:** confirmed

### REQ-AG-10 Identifiers a model copies do not contain a full stop

- **Bin:** explicit requirement
- **Statement:** A newly created agent instance id and definition id shall not contain a full stop. A model that is asked to copy the id shall not be able to treat the stop as the end of the id.
- **Origin:** User, 2026-10-31 (quote: "Having a full stop/point in the ID confuses some models... not such a good idea, why not use another dash?").
- **Rationale:** The id is something the model passes to tools. A period in the middle is read as the end of the token.
- **Fit criterion:** A new instance id and a new definition id contain no `.`. An id created before this change still opens.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-11 Leave a running channel without stopping it

- **Bin:** explicit requirement
- **Statement:** While a run continues, the user shall change thread, agent, or workspace, open settings and other dialogs, and queue a message in any thread. The run shall continue on the channel where it started. A message queued in a different thread of that workspace shall wait there and run when that thread is free.
- **Origin:** User, 2026-10-31 (quote: "Während ein Agent denk oder was anders tut, kann man teilweise nicht in andere thread oder agents oder den manage agent thread wechseln" and "ich will doch jederzeit den thread, agent oder workspace ändern können und auch jederzeit in settings oder andere dialoge wechseln und auch jederzeit in einem beliebigen thread nachrichten queuen können").
- **Rationale:** Waiting until the run finishes blocks looking at another conversation, changing access, or leaving a message for another thread.
- **Fit criterion:** A workspace thread is running. The user opens another thread of that workspace, another agent, another workspace, and settings. The first run is still going. Send stays available on the other thread. A message sent there is queued on that thread and is not written into the running thread. It runs when that thread is free. Settings can be saved while the run continues.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-12 An opened message stays open when a later message arrives

- **Bin:** explicit requirement
- **Statement:** When the user has opened a message, adding a later message shall leave that message open.
- **Origin:** User, 2026-10-31 (quote: "wenn jedes mal wenn ein Nachricht zum Thread hinzugefügt wird, alle aufgeklappten NAChrichten wieder zugeklappt werden... obwohl ja nur eine nachricht hinzukommt").
- **Rationale:** Rebuilding the whole transcript closes what the user just opened and makes the thread jump.
- **Fit criterion:** The user opens a tool line or a folded stretch. A new message arrives. That opened line is still open. Messages above it are not rebuilt.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-13 The definition model offers known model ids

- **Bin:** explicit requirement
- **Statement:** When the user sets the model on a definition, the product shall offer the model ids already configured, so the saved id is one the product knows.
- **Origin:** User, 2026-10-31 (quote: "beim setzen des models in der agent definition sinnvoll vorschläge zu bekommen, damit man auch wirklich die richtige id einfügt").
- **Rationale:** A mistyped id fails later, when the agent process starts, not while the user is looking at the field.
- **Fit criterion:** The model field lists configured model ids. The user can still leave it empty. Saving stores the chosen id.
- **Priority:** should
- **Status:** confirmed

### REQ-AG-14 Manage agents tabs are readable in the dark theme

- **Bin:** explicit requirement
- **Statement:** The tab titles in Manage agents shall stay readable in the dark theme. Theme colors shall come from the shared color variables.
- **Origin:** User, 2026-10-31 (quote: "Die Tab-Überschriften im Manage Agents Dialog sind im Dark Theme nicht lesbar (dunkle Schrift auf dunklem Grund). Sollte sowas nicht grundsätzlich über CSS variable gelöst sein?!?").
- **Rationale:** A control the user cannot read cannot be used. A one-off dark color breaks when the theme changes.
- **Fit criterion:** In the dark theme, Definitions, Instances, and Teams are readable on the dialog background. Their color is a theme variable, not a fixed dark ink.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-15 Address an agent from a workspace thread

- **Bin:** explicit requirement
- **Statement:** From a normal thread of a workspace, the user shall send a message to an agent instance that may use that same workspace. The user shall be able to start from the agent's name and choose the instance when the name alone does not identify it.
- **Origin:** User, 2026-10-31 (quote: "I would like to be able to send messages to agents from every normal thread (where the agent is part of the same workspace) for example by writing @ and then the name of the agent like \"Entertainer 4\" and a small selection dialog should help with finding the correct instance ID." and "das Menü … ist dann leider abgeschnitten" and "es kommt als Nachricht eben auch das @ mit an, also nicht nur die Nachricht").
- **Rationale:** The user is already in the workspace conversation and wants to hand that agent a message without leaving the thread or copying an id.
- **Fit criterion:** A workspace thread is open. Entertainer 4 may use that workspace. The user addresses Entertainer 4 from that thread and the message is delivered to that instance. An instance that may not use the workspace is not offered. When more than one instance fits the name, the user sees each instance id and chooses one before the message is sent. The choice list is fully visible, not clipped by the chat. A message is not delivered to an instance the user did not choose when the name matches more than one. The text that arrives is the message the user wrote after the name. The name used to choose the instance is not part of that text.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-16 A reply goes back to the sender

- **Bin:** explicit requirement
- **Statement:** When an agent chooses to answer a message, that answer shall go back to the sender. The sender may be another agent or a workspace thread. Writing in the agent's own channel shall not be how that answer is delivered. The agent shall be able to address one recipient at a time. The agent does not have to answer every message.
- **Origin:** User, 2026-10-31 (quote: "ich hätte erwartet, dass er mir dann an meinen Thread zurück antwortet" and "wenn der Instructor dem Entertainer eine Nachricht schickt, dann kriegt der Entertainer die Nachricht, er antwortet aber einfach nur in seinem normalen Chat" and "nicht alles, was sie in ihren normalen Chat schreiben, geht an alle Empfänger" and "empfängerspezifisch kommunizieren" and "an Threads schreiben oder an andere Agents" and "er muss ja nicht antworten" and "FROM THREAD NEW THREAD THREAD_ID=… WORKSPACE_ID=… Feels a bit complicated. I think FROM THREAD_ID=… should suffice" and "the Agent did not respond to the thread" and "I think the thread ID is wrong, because that message was sent by a different thread").
- **Rationale:** The agent's own channel is a conversation with the user. A sender who is waiting in a thread, or another agent who asked something, never sees an answer that stays in that channel. A long sender line makes the thread id easy to copy wrong.
- **Fit criterion:** A workspace thread sends a message to an agent. The line the agent sees names that same workspace thread by its thread id. That id is not the agent instance's own thread id. The line does not add the thread title or the workspace id. The agent answers that sender. The answer shows up in that thread. An agent sends a message to another agent. The reply the second agent addresses to the first shows up for the first agent. Text the agent only writes in its own channel stays there. An agent that does not answer leaves the sender without a reply.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-17 An agent knows who it is

- **Bin:** explicit requirement
- **Statement:** Every agent shall know that it is an agent, its name, its instance id, and the task from its definition. It shall know that a message names the sender and that sender's id, and that answering that sender is done by addressing that id, whether the sender is an agent or a thread.
- **Origin:** User, 2026-10-31 (quote: "Die Agents haben anscheinend keine richtige Vorstellung davon, wer sie sind" and "das ist mein Name … das ist meine ID und das und das ist meine Aufgabe" and "dass er überhaupt weiß, dass er ein Agent ist" and "wenn mir jemand schreibt, dann kann ich ihm über das Tool antworten" and "wissen, wem sie antworten, ob sie einem anderen Agenten antworten oder ob sie einem Thread antworten" and "Agents still not respond to other agents via the tooling, but only in their own chat" and "instruct the LLM to always respond via the message_agent tool, if they are responding to a message they received via message_agent" and "does an agent see when a message came from message_agent?").
- **Rationale:** Without its own id and the sender's id, the agent cannot address a reply, and it treats every incoming message as part of its chat with the user. A reply written as chat text never reaches the sender.
- **Fit criterion:** The instructions an agent receives name it as an agent and include its name, its instance id, and its definition task. An incoming message from an agent includes that agent's instance id and says it arrived via message_agent. An incoming message from a thread includes that thread's id and the same marker. The instructions say that an answer to that line is a message_agent call, and that an assistant message in this chat does not deliver it. Those instructions do not also tell the agent that it is the workspace assistant.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-26 The reply flow is shown by example

- **Bin:** explicit requirement
- **Statement:** When a sender asks an agent to get something from someone else and bring it back, the result shall go back to that sender through message_agent. Writing the result in the agent's own chat shall not count as bringing it back. When the sender names the other agent only roughly, the agent shall call list_agents before messaging them. An answer shall be the answer, not a copy of the request.
- **Origin:** User, 2026-10-31 (quote: "Das weniger intelligente Model hat aber 'n Problem, genau es so auszuführen, dass wenn man ihm über Message Agent eine Nachricht schickt, dann diese auch zu beantworten" and "Wenn man aber erst das intelligente Model einsetzt und dann auf das weniger intelligente wechselt, dann sieht das weniger intelligente Model quasi, wie das intelligente Model den Flow gemacht hat … ich frage den anderen Agent, er antwortet mir" and "ob unsere Instruktion nicht konkret genug, nicht greifbar genug sind, sondern zu abstrakt" and "ob wir unsere Instruktionen im Agent Prompt vielleicht noch klarer dahingehend auch mit Beispielen ausschmücken sollten" and "dass ein Agent, der eine Anfrage über dieses Message Agent Tool bekommt, dass der auch wieder dann zu dem korrespondierenden Thread oder Agent antwortet" and "dass der User mit einer groben Beschreibung des anderen Agent die anweisung gibt und zunächst list_agents aufgerufen werden muss" and "Why are there things in curly brackets?!?" and "Why did it write that square bracket stuff?!?" and "I dont get it why does it (Entertainer 14) send the same message back?!?" and "Iam not sure if the examples are too complicated, but it still does not work completely." and "Did you tell me the joke?" and "I think those changes were a regression and that we should change our approach.").
- **Rationale:** A weaker model treats a message_agent line as the human in its own chat, so it writes the result there. A worked example in the instructions gets copied, including the request sent back as the answer. The same model does call message_agent when that turn states the recipient id and the text.
- **Fit criterion:** A direct "Tell me a joke" from another agent is not answered in the agent chat. The model input for that turn names that sender as the message_agent recipient. A first request to ask some other agent by a rough name does not name a recipient yet, so the next call can be list_agents. After that list returns, the model input names the matched agent and the request to pass on. When that agent's answer arrives, the model input names the original sender and the answer text. A later question from the original sender is sent back with message_agent. The instructions do not contain a sample sender line or a sample JSON object. A workspace thread's instructions do not include these rules.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-23 An agent prompt is not a workspace-thread prompt

- **Bin:** explicit requirement
- **Statement:** The instructions an agent instance receives shall be its own: who it is, the task from its definition, where it is working, and how its tools work. They shall not open by saying it is the workspace assistant, and they shall not impose that assistant's voice.
- **Origin:** User, 2026-10-31 (quote: "For agent the prompt is a bit weird. First this is being told: You are keimling, a careful Linux CLI assistant. Later: You are an agent instance named \"Instructor 8\". So now thats confusing even to me and there are probably more examples. I think you should better organize the prompt and make sure the context you build for the agent, actually makes sense. I think currently you jjust dump the system prompt of a normal thread in the context, but that is probably the reason why the agents are confused and have trouble following instructions.").
- **Rationale:** Two identities in one prompt fight each other. The definition is the task. The workspace-thread voice tells the model to be a different assistant and to stay almost silent.
- **Fit criterion:** An agent instance's instructions start from its name and instance id, then its definition task, and do not contain "You are keimling, a careful Linux CLI assistant" or the workspace thread's "EXTREMELY SHORT" voice. A workspace thread's instructions still contain that assistant identity.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-18 A message stands on its own

- **Bin:** explicit requirement
- **Statement:** An agent shall know that another agent or a workspace thread does not share its context. When it sends a message, that message shall carry what the recipient needs in order to understand it.
- **Origin:** User, 2026-10-31 (quote: "wenn sie einen anderen Agenten zu irgendetwas fragen, dass dieser nicht den gleichen Kontext hat" and "der Alarm ist losgegangen und deswegen frage ich dich jetzt. Das ist aber natürlich was, was der Empfänger überhaupt nicht einordnen weiß" and "sie in ihrem eigenen Kontext arbeiten" and "diese nicht den gleichen Kontext haben und in ihrer eigenen Welt leben" and "Sender-Empfänger-Problem, was sie eigentlich jetzt genau schicken").
- **Rationale:** The recipient has its own chat, its own alarms, and its own tools. A reference to "the alarm" or "what just happened" is empty there.
- **Fit criterion:** The instructions an agent receives say that another agent or a thread does not see this chat, these alarms, or these recent events, and that a message has to name the thing it is about so the recipient can place it.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-19 Stop one channel without locking the rest

- **Bin:** explicit requirement
- **Statement:** Stopping shall apply to the agent or thread the user stopped, and it shall take effect at once. That run shall not consume further tokens and shall not start another command. A command that run still has running, including one left in the background, shall be cancelled. The rest of the app shall stay usable: change agent, thread, or workspace, and stop another one. Another agent or thread shall not keep that stopping state.
- **Origin:** User, 2026-10-31 (quote: "wenn ich dann aber den Agenten wechsel zu einem anderen, dann steht da immer noch Stopping" and "das scheint nicht direkt immer sich an dem aktuellen Thread oder Agenten zu orientieren" and "ich will ihn ja nicht die ganze Zeit blockiert sein" and "ich möchte, dass das dann möglichst schnell für mich einfach wie ein normales, benutzbares System ist und ich auch andere Agenten stoppen kann" and "dass wir vielleicht einen Moment brauchen, um endgültig zu stoppen" and "nicht, dass dauerhaft mein Chatfenster da blockiert ist" and "in der Seitenleiste kann ich auch auf den Stopp-Button drücken, aber auch der scheint irgendwie nicht richtig was auszulösen" and "the chat still allows to press Interrupt and the agents just keeps working" and "First there is stopping in the chat history, but then it just disappears and the agent continues" and "does a stop also pause the alarms?" and "When I say Stop I want it to stop immediately, like in not further token consumption and no more command executions, in fact it should cancel any active commands (also background commands)").
- **Rationale:** Stop means abort that run. Letting the model finish a reply, or leaving a command running, is the run continuing.
- **Fit criterion:** After stop, that run starts no further model request and leaves no command running, including a command whose shell already returned. Switching to another agent does not leave that other chat saying Stopping. The sidebar stop and the chat interrupt stop that same run. A due alarm does not start a new run after that stop. The alarm is still there. Sending a message to that agent lets it run again.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-20 Reset an instance to a fresh context

- **Bin:** explicit requirement
- **Statement:** The user shall reset an agent instance so its context is that of a fresh instance of the same agent type. The instance itself shall remain.
- **Origin:** User, 2026-10-31 (quote: "the ability to reset any agent instance by giving it a context like a fresh instance of that agent type").
- **Rationale:** The instance already has a name, contacts, and tools. The user wants the conversation forgotten, not a second copy of the agent.
- **Fit criterion:** An instance has a conversation. The user resets it. The conversation and its durable summary are gone. The same instance id, name, contacts, tools, and alarms remain. A new message is answered without the old conversation.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-21 See the raw context

- **Bin:** explicit requirement
- **Statement:** The user shall be able to read the raw context that the token count is measuring, not only the short charter summary.
- **Origin:** User, 2026-10-31 (quote: "I would love it to have the ability to take a look at the raw context" and "when I open the context dialog I sometimes see just one sentence and at the same time it shows 8000 Token usage. WTH are those 8000 tokens?").
- **Rationale:** The charter can be one sentence while the request that was counted also contains the instructions, the tool definitions, and the transcript.
- **Fit criterion:** The context view shows the charter and the raw parts that were sent: instructions, tool definitions, and the transcript items. Each part shows its size. The token number is identified as the full request, not as the charter sentence alone.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-24 An agent chat does not choose its model

- **Bin:** explicit requirement
- **Statement:** In an agent chat, the user shall not be able to choose a different model. The model that answers in that chat shall be the model on the definition. When the definition has no model, that chat shall use the model from Settings.
- **Origin:** User, 2026-10-31 (quote: "in agent chats it should not be possible to change the model" and "in general the model should be defined in the definition of an agent").
- **Rationale:** A model picked in the chat is easy to confuse with the model the definition names, and it is not obvious which one will answer next.
- **Fit criterion:** An agent chat shows the model that will answer and does not offer a way to change it. A model choice stored earlier from that chat does not change which model answers. The next message uses the definition’s model, or the Settings model when the definition has none. A workspace thread still lets the user choose that thread’s model.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-25 One instance may use another model

- **Bin:** explicit requirement
- **Statement:** The user shall be able to set a model on one instance. When that instance has no model of its own, it shall use the definition’s model. Setting a model on one instance shall not change the definition or any other instance.
- **Origin:** User, 2026-10-31 (quote: "maybe we should allow changing the model in the instance editor, because sometimes it can be helpful but in general the model should be defined in the definition of an agent").
- **Rationale:** The definition is the usual model. One instance sometimes needs a different one, without changing every instance of that definition.
- **Fit criterion:** The instance editor can save a configured model id, or clear it. After it is saved, that instance’s next message uses it. Another instance of the same definition still uses the definition’s model. Clearing the instance model makes the next message use the definition’s model again.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-22 A schedule and a reply stay with the agent that owns them

- **Bin:** explicit requirement
- **Statement:** When the user tells an agent to ask another agent for something on a schedule, that agent shall set its own alarm and shall ask the other agent for the thing. The other agent shall not be asked to set that alarm. A reply shall go back to the agent who asked. It shall not be rewritten as a delivery to the user.
- **Origin:** User, 2026-10-31 (quote: "alle fünf Minuten sollst du dem Entertain Agent auffordern, dir einen Witz zu schicken" and "How stupid is that to set an alarms yourself and also let the other agent set an alarms?!?" and "Please deliver a joke to the user" and "the joke should be just an exchange between the agents. Why do they decide it should be for the user?!?").
- **Rationale:** The user named who asks, who answers, and where the answer goes. Turning that into two alarms and a delivery to the user drops the request.
- **Fit criterion:** The instructions say that create_watch wakes only this agent, that another agent is not asked to create that watch, and that a reply to another agent goes back to that agent rather than to the user. A watch line is described as this agent's own reminder. The tool name follows REQ-WC-6.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-27 An agent definition chooses ask, auto, or yolo

- **Bin:** explicit requirement
- **Statement:** The user shall choose the approval mode for an agent definition. The modes are ask, auto, and yolo. An instance shall use its definition's mode and shall not have a mode of its own. Workspace threads shall keep the mode they already use.
- **Origin:** User, 2026-11-04 (quote: "man will natürlich auch den Modus auswählen, ne? Also man kann das auch auf Ask oder was anderes stellen oder auf YOLO" and "bei der Instanz braucht man es ehrlicherweise nicht, sondern nur in der Definition").
- **Rationale:** An agent is meant to keep working when nobody is sitting in its channel. The mode of an ordinary conversation is the wrong switch for that.
- **Fit criterion:** A definition saved as auto makes every instance of it use auto, including an instance that already existed. There is no mode field on the instance. A second definition saved as ask does not change the first. A workspace thread stays on the mode set for conversations. Changing the definition to yolo makes the next tool call of its instances use yolo.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-28 The auto review prompt is set on the definition and can be reset

- **Bin:** explicit requirement
- **Statement:** When a definition's mode is auto, the user shall be able to replace the whole factory review prompt with a text on that definition. Reset shall drop that text so the definition is bound to the factory prompt again. An instance shall not have a review prompt of its own. An empty text shall not be saveable.
- **Origin:** User, 2026-11-04 (quote: "wir brauchen für jeden Agenten die Möglichkeit, den Autoprompt standardmäßig anzupassen. das sehe ich sogar in der Definition des Agenten, nicht nur bei den Instanzen" and "bei der Instanz braucht man es ehrlicherweise nicht" and "wenn ich auf Auto stelle, will ich auch den Prompt anpassen können. Mit einer ähnlichen Mechanik, wie wir es an anderen Stellen haben, also dass ich den Prompt von Auto wieder zurücksetzen kann und er dann wieder an den Systemprompt gebunden ist").
- **Rationale:** The factory review stance is right for ordinary work and wrong for an agent whose job is a standing exception. The instance would only repeat the definition.
- **Fit criterion:** With no saved text, a review for that definition sends exactly the factory prompt. After a distinctive sentence is saved, the next review sends exactly that sentence and does not contain the factory prompt. Reset removes the saved sentence, and the next review sends exactly the factory prompt again. Saving an empty or whitespace-only text is refused and leaves the previous text in effect. Two instances of the definition use the same text. The review model stays the one from Settings.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-29 Auto refuses instead of asking, and ask warns that it can block

- **Bin:** explicit requirement
- **Statement:** For an agent in auto, a tool call that still needs a decision shall be judged by that definition's review prompt. If the judgment is to ask the user, or no judgment can be obtained, the call shall be refused and the run shall continue. The agent shall not wait. For an agent in ask, that question shall be asked in the agent's main channel. Where the user sets an agent definition's mode to ask, the product shall say that ask can block the agent.
- **Origin:** User, 2026-11-04 (quote: "wenn bei einem Agent im Automodus die Frage aufkommt, ob er etwas tun sollte, dann sollte es standardmäßig abgelehnt werden. Im Automodus. Im Ask-Modus darf er gerne in seinem Hauptkanal die Frage stellen" and "in den Einstellungen und der Definition von Agenten drauf hinweisen, dass, wenn ich im Agenten Ask auswähle, dass das den blockieren kann").
- **Rationale:** An agent in auto has nobody sitting on a prompt. Waiting there stalls the run. Ask is still available, and it should be obvious that the run then stops until the main channel answers.
- **Fit criterion:** An agent in auto proposes a tool call that is not already cleared. The review prompt approves it and the tool runs, with no question shown. The same kind of call is judged as ask and does not run; the channel shows the refusal; the run continues to the next step. A review that cannot be completed refuses the call the same way. An agent in ask shows the question in its main channel and waits there. The definition's mode control, when set to ask, shows that this can block the agent. A workspace thread in auto still asks the user and still keeps the floor the review prompt cannot override.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-30 A conversation can read the instructions a new agent starts from

- **Bin:** explicit requirement
- **Statement:** A conversation shall be able to read the instructions a new agent definition starts from, so a later save can change that text instead of beginning from an empty prompt.
- **Origin:** User, 2026-11-04 (quote: "der Standard, äh, Prompt von 'nem Agenten auch irgendwie dem System bekannt sein. Ähm, damit man darauf aufbauen kann und den vielleicht modifizieren, weiterentwickeln, damit man nicht immer bei null anfängt").
- **Rationale:** Developing an agent prompt inside a conversation needs a known starting text. An empty field makes every new agent begin from nothing.
- **Fit criterion:** The read returns the same instructions that a new definition stores when no instructions are given. A definition saved with empty instructions contains that text.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-31 A conversation can save an agent definition

- **Bin:** explicit requirement
- **Statement:** A workspace thread and an agent instance shall be able to create an agent definition and to replace its instructions later. A new definition's mode is auto. Replacing the instructions leaves the mode as it is. An empty instruction text on a later save leaves the saved instructions.
- **Origin:** User, 2026-11-04 (quote: "ein Tool, mit dem man Agenten und Teams sowohl anlegen" and "aus einem Chat heraus direkt … den Prompt vom Agenten zu entwickeln" and "das Werkzeug zum Anlegen und Instanzieren von Agenten kann von überall aus ausgeführt werden, so wie das andere Werkzeug auch").
- **Rationale:** The prompt is developed in the conversation that is already open. The same action has to be available on a workspace thread and on an agent.
- **Fit criterion:** A workspace thread creates a definition whose instructions are the text it supplied, or the starting text when it supplied none, and whose mode is auto. The same call from an agent instance does this. A later call with new instructions changes the instructions and leaves the mode. A later call with empty instructions leaves the instructions.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-32 A conversation can start an agent in the current workspace

- **Bin:** explicit requirement
- **Statement:** A workspace thread and an agent instance shall be able to start an agent instance from a definition in the workspace the call is running in. An agent shall not start one in a workspace it cannot use.
- **Origin:** User, 2026-11-04 (quote: "Agenten und Teams sowohl anlegen, instanzieren" and "eventuell gibt es auch Use Cases, wo es interessant ist, dass ein Agent einen anderen instanziert, so ähnlich wie man ja auch Delegate oder Submodelle nutzen kann").
- **Rationale:** Starting an agent is a step in the same conversation, including when one agent needs another the way a thread uses a delegate.
- **Fit criterion:** A call from a workspace thread creates an instance of the named definition bound to that thread's workspace. A call from an agent instance creates an instance bound to that agent's current workspace when the agent may use it. A call for a workspace the agent may not use creates no instance.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-33 A conversation can save and start a team

- **Bin:** explicit requirement
- **Statement:** A workspace thread and an agent instance shall be able to save a team of definitions and to start that team in the workspace the call is running in, one instance per definition.
- **Origin:** User, 2026-11-04 (quote: "genauso würde ich auch Teams von Agenten, ähm, ähnlich persistieren wollen" and "ein Tool, mit dem man Agenten und Teams sowohl anlegen, instanzieren").
- **Rationale:** A team is the set of agents that should start together. The conversation that defines them is the place that starts them.
- **Fit criterion:** A call saves a team that names existing definitions. A later call in a workspace starts one instance of each definition in that workspace. The same calls work from an agent instance that may use the workspace.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-34 The existing tool grant decides who may do this

- **Bin:** explicit constraint
- **Statement:** Creating and starting agents and teams shall be native tools, available wherever the other native tools are available. A definition that grants every tool shall include them. A definition with a fixed tool list shall include them only when that list grants them.
- **Origin:** User, 2026-11-04 (quote: "kann von überall aus ausgeführt werden, so wie das andere Werkzeug auch" and "Agenten haben ja bereits eine Mechanik, mit der man Tools abschalten kann, wenn man das möchte oder anschalten und die können wir ganz normal nutzen").
- **Rationale:** Agents already have a per-definition tool switch. A second switch for this action would split the same decision.
- **Fit criterion:** A workspace thread is offered the tools. An agent whose definition grants every tool is offered them. An agent whose definition lists tools and omits these is not offered them. Adding them to that list offers them.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-35 A workspace thread can reach and stop an instance

- **Bin:** explicit requirement
- **Statement:** A workspace thread shall be able to message an agent instance in that workspace, stop that instance, and delete that instance. Stopping shall not ask for confirmation. Deleting an instance shall ask for confirmation. In yolo, neither shall ask.
- **Origin:** User, 2026-11-07 (quote: "der Thread selber konnte dann nicht den Agenten, den er eben gestartet hat, kontaktieren" and "ein Thread sollte die Fähigkeit bekommen, auch Agenten zu stoppen" and "Agenten Instanzen stoppen sollte ein Thread ohne Bestätigung können" and "auch im Modus Ask nicht" and "Agenten löschen sollte eine Bestätigung haben" and "nur im Modus YOLO … braucht er für keine dieser Sachen irgend eine Bestätigung. Also auch fürs Agenten löschen dann nicht").
- **Rationale:** The thread that started an instance is the place the user says to stop or change that work. Asking again for a stop blocks that. Deleting the instance removes it, so that step stays a confirmation except when the mode asks for nothing.
- **Fit criterion:** From a workspace thread, `list_agents` shows instances that may use that workspace. `message_agent` delivers the text to one of those instances as a message from this thread. `stop_agent` holds that instance in ask, auto, and yolo without a confirmation. `delete_agent` asks in ask and auto, and does not ask in yolo. An instance outside the workspace is not addressed.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-36 Auto allows a call the confirmed purpose already names

- **Bin:** explicit requirement
- **Statement:** When an agent runs in auto, a tool call whose concrete action is named in the job the user confirmed shall be allowed. The check shall see the command inside a watch, not only the tool name. A job that does not name the action shall not allow it. The job shall be the definition instructions followed by the newest task the instance was given, cut to 4000 characters; a task an instance receives from another agent with `message_agent` counts as a task, and so does one that arrives before any human message. A file write or edit shall be checked by its path. A call that names a different command or target shall not be allowed by that job.
- **Origin:** User, 2026-11-07 (quote: "wenn die Befehle dem Zweck entsprechen, dann kann der Auto-Modus es automatisch freigeben" and "dafür muss er sich aber natürlich auch angucken, was da bei CreateWatch genau ausgeführt wird" and "die transitiven Freigaben noch nicht zuverlässig genug funktionieren").
- **Rationale:** The user already confirmed the job by starting the agent. Asking again, and then refusing because an agent cannot wait, blocks the job that was just confirmed. An instance that a coordinator tasks by message is stuck the same way when that order is not its job.
- **Fit criterion:** An agent in auto whose job names `ping -c 1 -W 2 192.168.0.101` is allowed to create a watch that runs that command, with no review and no refusal. A watch whose command is not in that job is still reviewed. A vague job does not allow the ping. A workspace thread gets no such grant. An agent whose task names a path such as `src/policy.go` is allowed to write or edit that file; the purpose contains the instructions word for word, followed by an `AUFTRAG:` section with the newest task of the instance thread, where an order that arrives as `[From <name>] …` counts as a task and its prefix is only a label. An instance the user tasks a second time is judged by that second task, not by the first one it has already finished; internal turns (steering, autopilot nudges, watch reports, compaction memory) and assistant turns are never the task, and a compacted thread still yields the newest task rather than the oldest. The chapter view keeps its own rule and still reads a `[From …` turn as not human.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-37 A quiet refresh leaves the chat where it is

- **Bin:** explicit requirement
- **Statement:** A background refresh of the agent list shall not move the chat. The page shall be rewritten only when the refresh reports a change the user can see.
- **Origin:** User, 2026-11-15 (quote: "wenn ich ganz nach unten scrolle dauert es einen kleinen Augenblick und dann ruckt der Hauptbereich wieder ein paar Pixel zurück und ich kann erneut nach unten scrollen. […] fühlt sich auf jeden Fall unruhig an und sollte so nicht sein").
- **Rationale:** The agent list is fetched on a timer. Rebuilding the sidebar and the composer when nothing changed shifts the scroll anchor, so the bottom of the chat slips by a few pixels.
- **Fit criterion:** With the chat scrolled to the bottom and no agent changing state, the next background refresh leaves the scroll position at the bottom. A change of who is running still shows in the list.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-38 A started agent does not take the view

- **Bin:** explicit requirement
- **Statement:** Starting an agent or a team shall not move the user's open chat to the new instance. The response to the start shall report that nothing was attached. The new instance shall be listed in the sidebar and shall open when the user clicks it. The tool result of a start shall tell the calling model that the instance runs in the background.
- **Origin:** User, 2026-11-21 (quote: "Ein neu gestarteter Agent darf die laufende Chat-Ansicht nicht mehr übernehmen. Der User bleibt in dem Chat, in dem er gerade ist; der neue Agent läuft im Hintergrund, erscheint in der linken Sidebar und ist dort auf Klick erreichbar.").
- **Rationale:** A start happens from the chat the user is already reading. Taking that chat away hides the work that asked for the agent, and the calling model then describes a switch that did not happen.
- **Fit criterion:** A start from a workspace thread leaves the open chat where it is and the host attached to its previous target. The sidebar lists the new instance at the next refresh. A click on that row opens the instance. A team start behaves the same. The tool result names the background run and the sidebar.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-39 A peer message wakes its chat once, whether or not anyone watches

- **Bin:** explicit requirement
- **Statement:** A peer message shall be delivered to the chat it names. When that chat is idle, the delivery shall start one run whose text names the sender, so the run shows a peer message and not user text. When that chat is already running, the message shall wait for that run to end and shall then start one run; a second run shall never start beside the first. Whether any client shows that chat shall not decide whether the run happens. One peer wake per chat until a human writes in that chat. Delivery shall not move any client's view. A wake that cannot start shall keep the message and shall not report an error to the sender.
- **Origin:** User, 2026-11-21 (paraphrase: a peer message to a thread shall wake that thread instead of waiting for the user, and two agents shall not answer each other forever). User, 2026-12-06 (quote: "Natürlich sollen die Chats im Hintergrund laufen, wenn sie eine Nachricht bekommen. Entweder laufen sie schon oder die Nachricht weckt sie. Es soll ganz klar unabhängig davon sein, ob der User hinschaut oder nicht."). The 2026-11-21 record had made the wake depend on the one thread the process showed; the user named that rule as the cause of behaviour he had treated as a defect.
- **Rationale:** A chat is a work item, not a screen. A delivered message that only sits in the journal leaves the sender waiting for a user who is not there. The bound that stops two agents from answering each other forever is one peer wake per human turn, and that bound belongs to the chat, not to a view.
- **Fit criterion:** A peer message arrives for an idle chat that no client shows: one run starts, its text is `[From <name>] <body>`, and no client's view changes. The same message arrives while that chat runs: the running turn does not see it, it is picked up once after that run ends, and two runs never overlap in that chat. Repeating the delivery, or delivering another peer message before a human writes in that chat, starts no further run. After the human sends in that chat, the next peer message starts a run again. The sender receives a success response in every case.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-40 A reviewer outage asks the human instead of refusing

- **Bin:** explicit requirement
- **Statement:** When the review call fails, Keimling shall ask the reviewer up to two more times, pausing briefly, and a canceled run shall not wait out that pause. When every attempt fails, the call shall become a question to the user whenever a human can answer it, and shall be refused only when nobody can be asked. A live realtime call and a run without an approval channel, an attached terminal, or a reader shall count as nobody who can be asked.
- **Origin:** User, 2026-11-22 (paraphrase: an HTTP hiccup in the review shall not refuse a work plan; the decision shall go to the human, and a run with nobody present shall still end safely).
- **Rationale:** A reviewer outage once refused a call twice in one plan and stopped work that the user had already approved. A refusal is the wrong answer when a human can simply decide, and the right answer only when no human is there.
- **Fit criterion:** With a reviewer that fails the first two calls, the third answer decides the call. With a reviewer that always fails, the call is asked from the user in a workspace thread and in an agent run whose thread shows the question. The same outage refuses the call in a live realtime call, and in a run with no approval channel, no terminal, and no reader, with a reason that starts `review unavailable`. yolo still never reviews.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-41 A spawn links the agent that started it and the instances it started

- **Bin:** explicit requirement
- **Statement:** Starting an agent instance shall make the spawning agent and the new instance contacts of each other, listed on both sides. Starting a team shall make every member of that spawn a contact of every other member, and shall make the spawning agent a contact of every member. The contact shall be in place before the instance receives its task. A spawn whose contact cannot be written shall report the failure and shall not deliver an instance that cannot answer. A start with no spawning agent, such as one the user triggers on the host, shall write no contact. Added contacts shall be visible to the user and removable one by one, as any other contact is.
- **Origin:** User, 2026-11-22 (paraphrase: an instance started with `spawn_agent` could not answer the agent that started it because it had no contacts, and a team spawn dropped a failed contact without telling anyone).
- **Rationale:** The two agents that work together need the way back, and it has to exist before the new instance starts working. An instance that nobody can reach, or that cannot reach the agent that gave it the job, looks started and is useless.
- **Fit criterion:** An agent instance A starts B with `spawn_agent`. A lists B, B lists A, both report `peer_allowed=true` for the other in `list_agents`, and each can send to the other with `message_agent`. A team spawn creates members that list each other, and an agent that starts the team lists every member and every member lists it. An instance outside the spawn gains no contact, and so does an instance that shares the workspace, the definition, or the team without being part of this spawn. A spawn whose contact write fails answers with an error, and the instances it created are not left behind. The same holds for the host path of a single start and of a team start. Removing the contact in Manage removes it on both sides.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-42 An instance controls the instances it starts

- **Bin:** explicit requirement
- **Statement:** A start shall record which instance or thread started the new instance. An instance shall be able to stop and delete another instance when it may talk to it (a saved contact or the spawn line between the two) or when both work in a shared workspace. An instance it can neither talk to nor share a workspace with shall not be stoppable or deletable by it. The instance started shall be able to reach the instance that started it with `message_agent`, and shall appear in that instance's `list_agents`, marked as its spawner. A start from the user's own chat controls what its workspace lists. Deleting an instance shall leave no dangling contact and no dangling spawn record.
- **Origin:** User, 2026-11-22 (quote: "derjenige, der einen Agenten instanziiert, sollte immer die volle Kontrolle haben, ihn zu stoppen oder ihn wieder zu löschen. Und der Agent, der instanziiert wurde, auch der sollte die Möglichkeit haben, seinen Parent … zu kontaktieren").
- **Rationale:** Control follows who made the instance, not which workspace it happens to work in. Today an instance started into a worktree is invisible and unreachable from the agent that started it.
- **Fit criterion:** Agent A starts B with `spawn_agent` and a `path` outside A's workspace. A lists B with `relation=child` and can stop and delete it; B lists A with `relation=parent` and can message A without a saved contact. A third role C that shares a workspace with B can also stop and delete B (this is how the optimizer removes developers it did not start). An instance D in another workspace, with no contact and no shared workspace, cannot even be resolved by B. Deleting B removes B from A's contacts and clears A as B's spawner on any instance that named B.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-43 The supervisor can raise an escalation for the human

- **Bin:** explicit requirement
- **Statement:** An agent instance shall be able to raise one escalation entry: its instance id, its name, a text, and the time. The entries shall be listed in a sidebar tab named Escalations, newest first. In this setup only the supervisor definition shall grant the tool. A call without an agent instance or with an empty text shall be refused and shall write nothing. The entries shall survive a restart and shall not be editable from the tab.
- **Origin:** User, 2026-11-22 (quote: "der Supervisor ein Tool hat, über das er eskalieren kann … und dieses Tool würde ich sagen, dass wir es in der Sidebar mit anzeigen als eigenen Tab … Eskalations").
- **Rationale:** A blocked role needs a place that is not the chat: the chat scrolls, escalations must stay visible until someone acts. The tab also names who raised it, which the chat does not.
- **Fit criterion:** The supervisor raises an entry; the Escalations tab shows agent name, time, and text, newest first. A developer without the grant cannot call the tool. An empty text raises nothing. After a restart the entry is still listed.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-44 Tool schemas are strict and list every parameter as required

- **Bin:** explicit requirement
- **Statement:** Every built-in tool schema shall be sent with `strict: true` and shall list every property of every object in `required` with `additionalProperties: false`. A parameter whose absence would have meant "use the default" shall still be sent by the model; the tool description shall say so and shall name the value that means "not used" (for example an empty string or `null` where the schema allows it).
- **Origin:** User, 2026-11-22 (quote: "wir haben mehrere Tool-Definitionen, wo optionale Parameter drin definiert sind, die aber als strict markiert sind, und das funktioniert wohl nicht miteinander. Das heißt, ich möchte, dass alle optionalen Parameter mandatory werden").
- **Rationale:** A strict schema with an optional property is rejected by a proxy such as LiteLLM before the request reaches the model, so one optional field costs the whole turn.
- **Fit criterion:** A walk over `definitions` finds no object whose property is missing from `required` and no schema that allows extra properties. `save_agent` receives `tools` as an array or `null`; the three tools that used to omit `path` or `tools` state the value that means "keep" or "workspace of this call". A proxy that validates strict schemas accepts the request.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-45 The user can inspect one direction between two agents

- **Bin:** explicit requirement
- **Statement:** The sidebar shall offer a Gateways tab that lists every direction in which one agent instance may message another, and shall let the user turn inspection on or off for that direction alone. With inspection on, a peer message in that direction shall not reach the recipient until the user allows or blocks it, and the sender's tool call shall answer only after that decision. A blocked message shall write nothing to the recipient and shall answer the sender with an error. Allowed and blocked entries shall leave the waiting list. A held message shall survive a restart of the app in the list until it is decided. The rule and the list shall be global, because agents work across workspaces. Thread messages, alarms, watches, and messages the user writes shall not be inspected.
- **Origin:** User, 2026-11-25 (quote: "Ich hätte gern auch in der rechten Sidebar einen Tab, wo ich steuern kann, welche Nachrichten unmittelbar von einem Agenten zum anderen zugestellt werden und welche Nachrichten erst eine Freigabe des Nutzers brauchen" and "wenn ein Agent eine Escalation wirft, für welchen Workspace tut er das denn? … vielleicht ist es auch sinnvoll, das irgendwie global zu machen").
- **Rationale:** A fan-out run talks to itself faster than the user can read. When one link runs badly, the user wants to stop that link alone and keep the rest moving.
- **Fit criterion:** With Ada → Bea on inspect, a message from Ada to Bea waits in the Gateways tab and reaches Bea only after Allow; Block leaves Bea without the message and tells Ada's tool call that it was blocked. The reverse direction still delivers at once. Escalations and thread messages are unaffected. The rule and the waiting message are still there after a restart.

### REQ-AG-46 An agent has a spend ceiling the spawner can set

- **Bin:** explicit requirement
- **Statement:** Each agent instance shall have a spend ceiling for the life of that instance. The user, and an agent that starts it, shall be able to set a token ceiling, a dollar ceiling, or both. The ceiling shall not reset each day. Spend by an instance this one started shall not count against this ceiling. The human's own chat shall have no ceiling. When a set ceiling is reached the instance shall stop making further model calls, and one escalation shall be raised for that instance, with its id, its name, a text that says the ceiling was reached, and the time. The started instance shall not be able to raise or clear its own ceiling.
- **Origin:** User, 2026-11-25 (quote: "pro Agent gerne ein Spend Limit … wie viel Token oder auch wie viel Dollar" and "ein blockierter Agent automatisch eine Escalation auslösen" and "wenn man einen Agenten spawnt … das festlegt"). Same day, later (quote: "das Spendlimit sollte für die gesamte Lebenszeit des Agenten, also der Agenteninstanz gelten" and "die Kinder würde ich nicht mit reinrechnen" and "Mein eigener Chat hat keinen … ausgenommen … Agenteninstanzen").
- **Rationale:** One running agent can keep calling models until the account is gone. The ceiling belongs to that instance for as long as it exists. Counting children against the parent would hide which instance spent the money. A blocked agent cannot be relied on to call the escalation tool itself.
- **Fit criterion:** An instance with a dollar ceiling of 1 and a known price stops after the next call that would pass 1 dollar, including on a later day, and the Escalations tab shows one new entry for that instance. An instance with a token ceiling stops the same way on tokens. When both are set, the first one reached stops it. A child that spends its own ceiling leaves the parent's remaining unchanged. A workspace chat with no agent instance is never stopped by a ceiling. A spawn that sets a ceiling starts an instance that stops at that ceiling. A later attempt by that instance to set a higher ceiling leaves the ceiling unchanged. An instance with no ceiling still runs. The entry survives a restart.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-47 Who may change an instance's spend ceiling

- **Bin:** explicit requirement
- **Statement:** The user shall be able to change an instance's spend ceiling in the place where that instance is edited. An agent that may spawn an instance may set that new instance's ceiling at the start, and the spawn grant shall be enough for that. An agent that may edit an instance may change that instance's ceiling later. The grant to delete an instance shall not by itself allow either change. The instance shall not change its own ceiling.
- **Origin:** User, 2026-11-25 (quote: "das Limit von einem Agenten sollte man sowohl … über die UI bearbeiten können, als auch der Agent" and "orientieren, wer eben Agenten löschen, Spawn oder editieren darf" and "Wenn jemand nur spawnen oder editieren darf, dann wäre das schon ausreichend" and "löschen ist … noch 'n anderes Recht" and "spawnen ausreichen und das editieren eigentlich das Recht, was man dazu braucht, um das Limit anzupassen").
- **Rationale:** The ceiling is part of looking after an instance, the same work as starting it or changing it. Deleting it is a different decision. The instance must not be able to lift its own ceiling.
- **Fit criterion:** In instance management the user sets a dollar ceiling, reopens the instance, and the ceiling is still that number. An agent granted spawn and not delete starts an instance with a ceiling and that instance stops at it. An agent granted edit changes that ceiling, and the next call uses the new one. An agent granted delete and not spawn or edit leaves the ceiling unchanged and is told it cannot change it. The instance's own attempt to raise or clear its ceiling leaves it unchanged.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-48 A team stores how many instances of each role spawn initially

- **Bin:** explicit requirement
- **Statement:** A team shall store, per definition, how many instances a team spawn creates initially. A definition without a stored count shall spawn one instance. A count of zero shall keep the definition in the team without spawning it initially. The count shall be settable when a team is saved (tool, API, and Manage teams form) and shall persist in global, workspace, and project (`.agents/<team>/TEAM.md`) team storage. Spawning a team whose stored counts start no instance shall fail with an error instead of silently doing nothing.
- **Origin:** User, 2026-12-01 (quote: "ich habe mich eher gefragt, ob man einem Team vielleicht beibringen muss, wie viele Instanzen einer Rolle ist initial spawned. Und dann würde man vielleicht sagen, die elastischen Gruppen werden nicht mit gespawnt." and "ich frage mich eher, ob wir unsere Software, also Keimling selbst, noch mal dahingehend anpassen müssen, dass sie eben ja auch dynamischere Teamkonstellationen ermöglicht.").
- **Rationale:** Elastic roles belong to the workflow team but should only be started on demand, while fixed roles start with the team. Starting always exactly one instance per definition cannot express that.
- **Fit criterion:** A team with definitions A and B and counts A=2, B=0 spawns two instances of A and none of B; the instances of A are contacts of each other. A team saved without counts still spawns one instance per definition. A negative count or a count for a definition outside the team is rejected. A project team file keeps the counts across a reload. Spawning a team with all counts zero returns an error and creates no instance.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-49 Spawned instances belong to the spawner's team by default

- **Bin:** explicit requirement
- **Statement:** An agent instance shall store the team it belongs to, if any. A team spawn shall put every instance it starts into that team. A single spawn (`spawn_agent` and the instance-create API) shall inherit the spawner's team by default, and shall allow naming a different team (id or unique name) or `none` to start without a team. An instance without a team shall spawn instances without a team unless a team is named. Instances of the same team shall be able to address and control each other (list, message, stop, delete) without a saved contact or shared workspace. A named team that does not exist, or a spawner that cannot be read, shall fail the spawn with an error and create no instance.
- **Origin:** User, 2026-12-01 (quote: "Aber dann könnte der Supervisor diese Teammitglieder ja gar nicht steuern... Also ich denke gestartete Instanzen sollten per default zum gleichen TEam gehören, aberes sollte auch die möglichkeit geben sie in einem anderen team zu spawnen oder komplett ohne team zu spawnen.").
- **Rationale:** A team is the workflow unit the supervisor is responsible for. A member that starts another role for the workflow stays in that team, and the supervisor can still reach and stop it wherever it works. Some starts deliberately leave the team, so the team must be selectable or explicitly absent.
- **Fit criterion:** A member of team T spawns an instance without a `team` value and the new instance has team T. With `team` naming team U it has U; with `team` equal to `none` it has no team. Spawning a team sets its team on every started instance. A team member in another workspace still appears in `list_agents` and can be stopped by a member of the same team. An unknown team name fails with an error and leaves no instance behind. An instance started by a spawner without a team has no team unless one is named.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-50 Open escalations show under "Needs you" in the Now tab

- **Bin:** explicit requirement
- **Statement:** The Now tab's "Needs you" section shall list pending approvals and open escalations (`done == false`) together: approvals first with their Allow/Deny actions, then open escalations newest first, each as the same row as in the Escalations tab (agent name with fallback to the instance id, time, text as Markdown, click opens the agent) plus a Done button that marks the escalation done. The Now tab counter shall count approvals plus open escalations. Done escalations shall stay in the Escalations tab, which keeps the full list including done entries, its Done/Reopen toggle, and its own counter over open escalations only. A done escalation shall stay visible for 5 minutes after `done_at` (server clock, boundary: exactly 5 minutes counts as expired) and then be hidden from the list; hiding shall only filter the read/API answer, entries stay in `escalations.jsonl` (including expired done entries, which a Done/Reopen of another entry must not drop), and the newest-50 limit shall apply to the visible list. A done entry without `done_at` and open entries shall stay visible forever; reopening inside the window shall clear `done_at` and bring the entry back to "Needs you". The thread and agent overview's needs-you marking shall stay unchanged.
- **Origin:** User, 2026-12-31 (quote: "Im Tab 'Now' gibt es den Abschnitt 'Needs You'. Konzeptionell sollten dort auch Escalationen auftauchen; der User hat den Eindruck, dass das aktuell nicht so ist."); amended by User, 2027-01-01 (done escalations disappear from the list 5 minutes after they were worked off; reopen window).
- **Rationale:** Escalations are the other thing that waits for the human. Seeing them beside approvals in the Now tab means one place shows everything that needs a decision, instead of a separate tab the user has to remember. Done entries stay for a short reopen window and then get out of the way without losing history.
- **Fit criterion:** With an open escalation and no approval, the Now tab lists it under "Needs you" with the empty hint hidden and the tab reads `Now (1)`. With both present, approvals come first (Allow/Deny unchanged), open escalations after, and the counter is the sum. Clicking Done on an escalation row in "Needs you" posts `done: true`, removes the row from "Needs you", drops the Now counter by one, keeps the entry as done in the Escalations tab, and drops `Escalations (n)` by one. Done escalations do not appear under "Needs you". A done escalation whose `done_at` is less than 5 minutes old is still listed in the Escalations tab with its Reopen button; after 5 minutes `GET /api/escalations` no longer returns it, the file still holds it, and a Done/Reopen of another entry keeps it in the file. Reopening inside the window makes the entry open again and returns it to "Needs you". With neither present the "Nothing waiting." hint shows and the tab reads plain `Now`. An escalation raised while the Now tab is open appears through the existing poll without a manual reload.
- **Priority:** shall
- **Status:** confirmed

### REQ-AG-51 One activity state for a chat thread and an agent instance

- **Bin:** explicit requirement
- **Statement:** There shall be one shared computation of the activity state of a unit — a chat thread or an agent instance — with the three values `active`, `waiting` and `inactive` (precedence active > waiting > inactive). A unit shall be `active` while a turn runs for it (model or tool step) or while a background job started by that unit still runs; a background job of another unit shall not count. A unit shall be `waiting` while nothing runs but something will wake it: a queued message, a due alarm, a wake-capable watch, or a pending approval (Needs-you). A unit with none of these shall be `inactive`; an agent instance whose wakes are held (paused) shall stay distinguishable as paused and shall not count as waiting. Every consumer shall derive from this one computation instead of keeping its own busy/waiting rule: `/api/health` (state, plus additive `activity` and `waiting`), `/api/session` (state, busy, background_busy, plus additive `activity` and `waiting`; `background_busy` keeps its meaning "another chat is active"), `/api/threads` (state and the waiting map on the workspace, host and agent-instance paths, with waiting naming message, alarm, watch or approval), `/api/agents/instances` (busy, running, phase, waiting and a new additive per-instance `state` field with the three values), the host worker pulse, the overview and the web UI lamps and labels. Existing JSON field names and shapes shall stay unchanged; the state field on `/api/agents/instances` and the `activity`/`waiting` fields on `/api/health` and `/api/session` are additive. A running chat shall keep `busy=true`, an idle instance `inactive`, a paused instance paused, the sidebar lamp green only while a run holds the thread and yellow while it waits, and `running_threads`, `call`, stopping, `awaiting_approval` and search shall keep their existing behaviour.
- **Origin:** User, 2027-01-01 (decision Option 1 of proposal `2027-01-01-reconciler-busy-false-negative.md` plus its 15:18Z addendum: an agent that ended its turn while a background job runs read `busy=false` and the supervisor reconciler sent duplicate wakes and false escalations).
- **Rationale:** One vocabulary in one function ends the drift between the thread lamp, the agent board, health and the reconciler. A unit that waits for its background job is working, not idle; a unit with a pending wake is waiting, not idle.
- **Fit criterion:** A unit with a running background job reads `active` (`busy=true`, `state=active`), also after its turn ended; a finished job no longer makes it active; another unit's job does not make it active. A unit with a queued message, due alarm, wake-capable watch or pending approval reads `waiting` with that reason. An idle chat and an idle instance stay `inactive`; a paused instance stays `paused` and is not waiting. `/api/agents/instances` returns the new `state` field beside the unchanged `busy`, `running`, `phase` and `waiting` fields.
- **Priority:** shall
- **Status:** confirmed

## Design notes (not requirements)
A definition must name its tools when it is created; the create call is rejected without a list, and an empty list grants no tools. Saving stores the checked tools. An instance with no narrower set uses that definition. An instance may only narrow, never widen. Saving the definition’s own set again clears the instance override. REQ-AG-2’s unanswered default is decided here: no choice means no tools.

Tool choices are shown as a topic table with a read column and a write column. The stored grant is still the individual tool names. A cell that is only partly granted stays mixed until the user clicks it, so saving does not silently add the rest. An instance cell lists only the tools the definition allows.

MCP servers are a second table: one checkbox per server, and that server’s tool names beside it. The stored choice is the server, so tools it exposes later stay included. A saved `mcp` choice from before this table still means every server until the user saves again.

Contacts are set by the user on the instance. Saving the set writes the same link on both instances. A message is allowed when either instance lists the other, so an older one-way link still lets the other side reply. The model is not offered a tool that adds contacts. A spawn is the one place the product adds a contact itself: between the spawning agent and each instance it started, and among the members of one team spawn, never for the human and never to an instance outside that spawn (REQ-AG-41). Instances of one team reach and control each other through their stored team id without adding a contact (REQ-AG-49). A definition may store a model id. Empty means Settings. An instance may store its own model id. Empty means the definition. The agent chat shows that model and does not open a picker. The choice is read again for each new message. A run already started keeps the model it started with. Compaction, autopilot, and the review model stay on Settings. The review prompt for an agent definition is REQ-AG-28. A call that is already cleared (routine work inside the workspace, a whitelisted MCP tool, or a tool that never asks) does not go through that prompt. For an agent in auto, every other call does, including file edits and MCP calls that a workspace thread would still force onto the user. Approve runs the tool. Ask refuses it. A missing review is retried twice, then asks the user when one can answer and refuses an unattended run (REQ-AG-40). The factory prompt still says to ask for privileged, destructive, and secret-sensitive commands, so those are refused unless the saved prompt says otherwise. A saved prompt replaces the factory text in full, as an autopilot prompt does. yolo asks nothing and does not use the prompt. The ask warning sits on the definition's mode control. Reset of the review prompt discards typed text; a confirm belongs on that control as a design default. The refusal is visible on the tool line in the main channel. An unknown id is rejected when saving. If one is already stored and no longer configured, the chat uses Settings and says so. When the same id exists on more than one provider, the Settings provider wins if it has that id.

A message from A to B is a line in A’s channel ("To B") and, when B’s worker runs, a line in B’s channel ("From A"). The host starts B’s worker when a message is waiting. The checkbox screen is the take-back: uncheck and save again. Delete of an instance asks by name and is not beside Save. There is no restore after that confirm.

A conversation reads the starting instructions, saves a definition, and starts an instance with native tools (`agent_instructions`, `save_agent`, `spawn_agent`, `save_team`, `spawn_team`). The stored definition stays the JSON recipe. The saved text is the job; identity and tool rules are still wrapped around it at run time. Empty instructions on create store the starting text. Empty instructions on update keep the saved text. The mode of a new definition is auto, and an update does not change it. Start takes an optional `path` that names an existing directory, for example a git worktree: that directory becomes a workspace of the instance and its current workspace, so the file tools write there, and the workspace the call came from stays in the ACL so the sidebar entry and contact discovery keep working. Without `path` start uses the workspace the call is running in. An agent whose current workspace is outside its ACL gets an error and no instance. When a host is reachable the host creates the instance; its worker starts when the first queued task, watch, or message needs it. With no host the instance is saved and does not run. A start does not attach the client's view (REQ-AG-38). A team start creates one instance per definition unless the team stores an initial count for that definition; a count of 0 keeps the definition in the team without spawning it, and a team with no initially spawned instances is rejected; those instances are contacts of each other, and the agent that started the team is a contact of every member (REQ-AG-41). The grant table has a Define agents row: read is the starting prompt, write is save and start for agents and teams. Reading the starting prompt does not ask. Save and start follow ask, auto, and yolo like other tools that are not cleared in advance: ask asks, workspace auto reviews, agent auto reviews and refuses when that review would ask, yolo runs. The way back is the existing definition and instance delete in Manage. A definition that still has an instance is still not deleted.

Typing `@` in a workspace thread opens a list of instances that may use that workspace. The list is positioned over the page so the chat's overflow does not clip it. Each row shows the name and the instance id. Choosing one inserts the name into the draft and remembers that id. Nothing is sent until the user sends the draft. Escape or editing the draft drops the choice. A name that matches one instance is enough; a name that matches several is not sent until one id is chosen. The workspace model does not run for that send. The thread shows who received it. The addressed instance is woken with the message text after the name is removed. The wake line is `[From thread_id=<id> via message_agent]`, so the id can be copied exactly and the agent can see the line arrived through message_agent. That id is the workspace thread the message was recorded on. An agent instance keeps its own thread id on the instance. It does not create a workspace thread with that id, and the workspace thread list does not show it. The chat shows the sender without that marker. A call that prefixes `agent-` onto that thread id still reaches the thread. `message_agent` accepts another agent's instance id or a thread id in a workspace this agent may use. A reply into a thread is a line in that thread, not a new run of the workspace model. The agent's own instructions include its name, instance id, and that its chat with the user is not a broadcast. They also include a worked example of answering a thread, answering another agent, and receiving that agent's reply, with sample ids marked as samples. When the user names another agent only roughly, the example calls list_agents before message_agent. set_alarm wakes only that agent. A schedule the user gave it is its own alarm, not a request that the other agent create one. A reply to another agent goes back to that agent. An `[Alarm]` line is a reminder that agent wrote for itself.

Stopping is remembered per agent id and, for a workspace run, per thread id. The chat interrupt and the sidebar stop both cancel that agent's running worker: the model request is aborted, and every command process group that run still has, including one left behind by a shell that already returned, is killed. The chat button says Stopping only until that abort has landed, and it does not offer a second Interrupt. A user stop sets a hold so due alarms and queued peer wakes do not start another run. The alarms stay on the instance. A message the user sends to that agent, from its chat or from a thread, lifts the hold. Reset archives the transcript, clears the charter and the pending queue, and leaves contacts, tools, and alarms. The context dialog's raw section is the instructions, the tool definitions, and the transcript items, with a size on each part.

New ids use a dash before the nanosecond fraction. Ids that already contain a period stay valid. While a workspace run is busy, the user can open another thread, queue a message there, and open settings. The running journal stays the one the run is writing. Opened tool lines and chapter folds stay in the page when a later message is appended. The definition model field suggests ids from the configured providers. Manage tabs use `--fg` on a transparent background, because the default button color `--accent-ink` is the ink for a filled accent button and is dark in the dark theme. Dialog text uses `--fg`. `--ink` is not a theme variable.

## Agent grants, host API capabilities and `host_api` (2026-01-01, otter-012)

- **REQ-AG-50 One capability table.** `apiCapabilityTable()` in `src/agent_access.go` maps each catalog tool grant to the host API routes (method + path) it unlocks. HTTP authorization on the host, the `host_api` allowlist and its description are derived from that table; there is no second route-permission list. The definition's `tools` list stays the only grant source per agent.
- **REQ-AG-51 Per-caller credential.** Every agent instance and every workspace worker receives its own random credential from the host (`X-Keimling-Agent-Token`), handed over in process, never via the process environment. The host resolves the token to the instance (id, definition, team, workspaces) and checks the route's capability against the effective instance grant (`effectiveInstanceTools` / `toolNameGranted`). Missing or unknown tokens are 401, a valid token without the capability or a route without a table entry is 403. The access secret keeps full rights for UI/ops.
- **REQ-AG-52 Workspace tools for agents.** `create_workspace` and `remove_workspace` are catalog tools in the `workspace` group, offered to agent instances as well as chats, mapped to `POST /api/workspaces` and `POST /api/workspaces/hide`. An instance without the grant cannot run them in-process or over HTTP.
- **REQ-AG-53 `host_api(method, path, body)`.** The tool is offered to agents and chats, lists only routes allowed by the caller's grants (generated from the capability table), and runs in-process through the host handler under the caller's credential, so an unpermitted route fails like the direct route. In auto mode `callCommands` returns the concrete `"<METHOD> <path>"` from its arguments; a job that names that route clears the call, anything else does not.
- **REQ-AG-54 Secret stays in the host process.** `publishLoopback()` exports only `KEIMLING_HOST`. `commandEnv` strips `KEIMLING_SECRET`, `KEIMLING_ACCESS_SECRET` and `KEIMLING_AGENT_TOKEN` from every exec child (including interactive exec, devcontainer CLI and plugin hooks). Same-UID `exec` can still read process memory or files; the goal is an agent that does not need the secret, not an OS sandbox.
