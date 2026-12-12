# User stories: Chat files

## US-45 — Refer to a file with @

**As** a user, **I want** to name a file with `@` in the window or the terminal, **so that** the agent reads that file and the project copy stays where it is.

**Acceptance:** traces REQ-CF-2 and REQ-CF-7. `@NOTES.md` keeps the workspace file at its path. `@Entertainer` still addresses that agent.

## US-46 — Drop a file into the chat

**As** a user, **I want** to drop a file into the chat, **so that** the agent can read it without that drop becoming a project file.

**Acceptance:** traces REQ-CF-1 and REQ-CF-3. The dropped file is stored outside the workspace. Removing the chip before send takes the file off the message. Dragging a local file onto the chat stores that same temporary copy and shows the file name. The composer text stays free of `file:///`. The chat stays on screen; the window does not navigate to the file.

## US-47 — Let the model see or hear only when it can

**As** a user, **I want** seeing and hearing to turn on when the model catalog says the model can do that, **so that** I can switch them off and still ask for OCR.

**Acceptance:** traces REQ-CF-4, REQ-CF-5, and REQ-CF-6. A text file is included as text. An image path remains either way. While seeing is on, only the newest picture travels as bytes, and the user can choose the chat or the delegate for it (US-50). A model with no reported capability has no switch.

## US-50 — Ask about an image without the pixels staying

**As** a user, **I want** the chat model to look at an attached image itself when it can see, and an older image to stay askable through a delegate, **so that** I get the picture explained in the same conversation instead of a detour, and the pixels do not travel on every later turn.

**Acceptance:** traces REQ-CF-8, REQ-CF-9, REQ-CF-10, and REQ-CF-11. With a seeing chat model and "Into the chat", the request carries the newest picture and the answer refers to it. A later request carries only the older picture's path. With "Through delegate", or a chat model that cannot see, the path and the hint remain. A delegate call with that path answers the user's question in the user's words and includes an earlier fact the question depends on. It does not replace the question with a request to describe every detail. A second call can use the same path. With seeing off, that call sends no bytes and the path remains for tools.
