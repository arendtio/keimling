# User stories: Agents

## US-10 — Create an agent from a definition

**As** a user, **I want** to pick or create a **definition** then name an **instance**, **so that** I reuse prompts.

**Acceptance:** picker + create definition; instance name; ACL = current workspace; no default agent.

## US-11 — Stable sidebar while chatting with an agent

**As** a user, **I want** workspace threads to stay visible when an agent is open, **so that** I can jump back.

**Acceptance:** Agents under Threads; paper shows agent main thread; thread click returns to workspace; green only while busy.

## US-12 — Manage definitions

**As** a user, **I want** to edit and delete definitions, **so that** I can maintain the catalog.

**Acceptance:** Edit name/instructions. Each definition in the list has Delete. Delete asks for confirmation and fails if instances still use the definition.

## US-13 — Alarms

**As** an agent, **I want** relative and absolute alarms, **so that** I can wake myself later.

**Acceptance:** traces REQ-WC-6. `create_watch` / `list_watches` / `cancel_watch`. A time and no condition persists across a worker restart, starts the instance when it is due and the process is not running, then the wake runs when idle.

## US-14 — Inter-agent messaging

**As** an agent, **I want** to message peers on my ACL, **so that** agents can collaborate.

**Acceptance:** `list_agents` and `message_agent`; the user sets contacts in Manage agents; the link works both ways; durable queue.

## US-15 — Teams

**As** a user, **I want** to save a set of definitions as a team and spawn them, **so that** I can start a group quickly.

**Acceptance:** create/list/delete team; spawn creates the stored initial number of instances per definition (missing means one, zero spawns none), puts them in that team, and wires peer ACL between them; spawned instances inherit the spawner's team by default and can name another team or none; instances of one team can reach and control each other; traces REQ-AG-48 and REQ-AG-49.

## US-23 — Keep working while a run continues

**As** a user, **I want** to change thread, agent, or workspace, open settings and other dialogs, and queue a message in any thread while a run continues, **so that** I am not stuck on that run.

**Acceptance:** traces REQ-AG-11. The run's record stays intact. A message queued on another thread waits there.

## US-25 — Message an agent from a workspace thread

**As** a user, **I want** to address an agent that belongs to this workspace from a normal thread, by name, and pick the instance when the name is not enough, **so that** I can hand it a message without leaving the thread.

**Acceptance:** traces REQ-AG-15. The choice list is fully visible. The delivered text does not include the name used to pick the instance.

## US-26 — Answer the sender

**As** a user, **I want** an agent that chooses to answer to send that answer back to the thread or agent that wrote, **so that** I see the reply where I asked.

**Acceptance:** traces REQ-AG-16, REQ-AG-17, and REQ-AG-26. The agent's own channel is not a broadcast. An agent does not have to answer. The incoming line names the workspace thread that sent the message, by that thread's id, not by the agent instance's own thread id. Writing the result in the agent's own chat does not deliver it. On the turn a result comes back, the model is told the original sender's id and the text to pass on.

## US-27 — Say enough for the recipient

**As** a user, **I want** an agent that writes to another agent or a thread to include what that recipient needs, **so that** the recipient is not left guessing about an alarm or an event it never saw.

**Acceptance:** traces REQ-AG-18.

## US-28 — Stop one agent and keep moving

**As** a user, **I want** stop to abort that agent or thread at once, **so that** it spends no further tokens and leaves no command running, while I keep moving through the app.

**Acceptance:** traces REQ-AG-19. The sidebar stop and the chat interrupt are the same stop. After stop, that run starts no further model request and leaves no command running, including a background one. A due alarm does not start the agent again until the user sends it a message. The alarm remains.

## US-29 — Reset an instance

**As** a user, **I want** to reset an agent instance to a fresh context of its type, **so that** it forgets the conversation without losing who it is.

**Acceptance:** traces REQ-AG-20.

## US-30 — Read the raw context

**As** a user, **I want** to read the raw context behind the token count, **so that** a one-line charter does not hide where the tokens went.

**Acceptance:** traces REQ-AG-21.

## US-31 — A repeated request stays between the agents

**As** a user, **I want** an agent I told to ask another agent on a schedule to set that alarm itself and to keep the reply between them, **so that** the other agent is not told to set the alarm and the result is not redirected to me.

**Acceptance:** traces REQ-AG-22.

## US-24 — Opened messages stay open

**As** a user, **I want** an opened message to stay open when a later message arrives, **so that** I can keep reading it.

**Acceptance:** traces REQ-AG-12.

## US-16 — Change workspace within ACL

**As** an agent, **I want** `change_workspace`, **so that** I can `cd` among allowed roots.

## US-17 — Choose workspaces and tools for an instance

**As** a user, **I want** to grant each agent instance a subset of the existing workspaces and a subset of the tools, **so that** an agent can work across workspaces without having every tool.

**Acceptance:** traces to REQ-AG-1 and REQ-AG-2. The user sees the existing workspaces and which of them this instance may use, and can work in each granted workspace. The user sees which tools this instance may use. A tool that was not granted cannot be called. The default before a choice is not specified.

## US-18 — Open the same main channel from each granted workspace

**As** a user, **I want** an agent's one main channel to appear in every workspace it may use, **so that** I can read the same process wherever I am.

**Acceptance:** traces to REQ-AG-3. Opening the instance from W1 and from W2 shows one conversation, including requests the user put in.

## US-19 — See a message in both agents' channels

**As** a user, **I want** a message from agent A to agent B to show in A's channel as sent to B and in B's channel as received from A, **so that** each main channel shows that part of the process.

**Acceptance:** traces to REQ-AG-4.

## US-20 — Grant tools by topic, reading apart from writing

**As** a user, **I want** tool access grouped by the kind of work, with reading and writing as separate choices, **so that** I can allow an agent to read files without letting it edit or write them, and see which tools a choice covers.

**Acceptance:** traces to REQ-AG-7. File reading is separate from file editing and writing, and those two are one writing choice. Listing alarms is separate from setting and cancelling them. The names of the tools sit beside the choice. An instance cannot turn on a tool its definition does not grant.

## US-21 — Include or leave out a whole MCP server

**As** a user, **I want** each MCP server as its own choice, with that server’s tools listed beside it, **so that** I can allow one server and not another without guessing which of its tools write.

**Acceptance:** traces to REQ-AG-8. Including a server makes its tools available. Leaving it out does not. The tools are not split into reading and writing. An instance cannot include a server its definition does not include.

## US-22 — Choose which agents may contact each other

**As** a user, **I want** to say which instances may contact each other while managing agents, **so that** they can reply to one another and cannot message everyone.

**Acceptance:** traces to REQ-AG-9. Including B on A lets A message B and B message A. Neither can message an instance that was not included. The user changes this set while managing instances.

## US-36 — Know the working directory

**As** an agent, **I want** the workspace information to include the directory commands start in, **so that** I do not have to discover it with a shell command.

**Acceptance:** traces REQ-WS-1.

## US-84 — Keep working after the working directory disappeared

**As** an agent, **I want** a command to still run after my working directory was removed, **so that** a cleaned-up worktree does not end my work.

**Acceptance:** traces REQ-WS-12. When the directory is gone, the command runs in the workspace root and the reply says so once. The next command runs there without a second notice and without a failure. A shell that cannot be started is reported as the shell, not as the directory. A `cd` to a missing path inside the command stays the command's own error.

## US-38 — The agent’s model comes from its definition

**As** a user, **I want** an agent chat to use the model on its definition, **so that** the chat box does not quietly pick a different one.

**Acceptance:** traces REQ-AG-24 and REQ-AG-25. The agent chat shows the model and does not change it. The instance editor can set a model for that instance only. Empty there uses the definition. Empty on the definition uses Settings. Another instance of the same definition is unchanged.

## US-39 — An agent definition owns its approval mode

**As** a user, **I want** the approval mode and the auto review prompt on the agent definition, **so that** its instances keep working without a prompt I am not watching.

**Acceptance:** traces REQ-AG-27, REQ-AG-28, REQ-AG-29, and REQ-AG-36. The instance has neither a mode nor a review prompt. Auto judges uncleared calls with the definition prompt, refuses when that judgment would ask, and continues. A call whose command is named in the confirmed job is allowed without that judgment. Ask asks in the main channel and warns that this can block. Reset binds the prompt back to the factory text. A workspace thread is unchanged.

## US-40 — Develop an agent from the conversation

**As** a user, **I want** a conversation to read the starting prompt, save an agent or a team, and start it here, **so that** the prompt is developed in the chat and an agent can start another one when its tools allow that.

**Acceptance:** traces REQ-AG-30, REQ-AG-31, REQ-AG-32, REQ-AG-33, REQ-AG-34, and REQ-AG-35. A workspace thread can message an instance in that workspace, stop it without a confirmation, and delete it with a confirmation. Yolo asks for none of these. The read returns the instructions a blank definition stores. Save from a thread or an agent creates or updates that definition. Start binds the instance to the workspace the call is running in, and an agent cannot start one in a workspace it cannot use. A team save and start does the same, one instance per definition. A definition that grants every tool is offered these tools. A fixed tool list is offered them only when they are on that list.

## US-37 — An agent prompt that is about that agent

**As** a user, **I want** an agent instance to be instructed as that agent, **so that** it is not also told it is the workspace assistant.

**Acceptance:** traces REQ-AG-23.

## US-76 — Stay at the bottom of the chat

**As** a user, **I want** the chat to stay put while nothing new is happening, **so that** resting at the bottom does not slip and ask me to scroll again.

**Acceptance:** traces REQ-AG-37. Scrolled to the bottom, with no agent changing state, the next background refresh leaves that position. A real change of who is running still shows in the list.
