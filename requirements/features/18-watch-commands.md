# Feature: Watch commands

Time alarms stay. A watch is an additional way for an agent to be woken.

## REQ-WC-1 A check runs without the model

- **Bin:** explicit requirement
- **Statement:** An agent shall be able to run a check at a regular interval without starting the model. The model shall start only when the check matches.
- **Origin:** User, 2026-11-07 (quote: "nicht jedes Mal das LLM starten, um diesen Befehl auszuführen, sondern man könnte diesen Befehl im Hintergrund irgendwo laufen lassen als deterministisches Programm und erst wenn es einen bestimmten Wert hat, dann wird das LLM informiert" and "führe alle 10 Sekunden diesen Befehl aus und wenn er sich ändert, dann sag mir Bescheid").
- **Rationale:** A clock alarm starts the model on every ring so it can look whether anything happened. The look itself does not need the model.
- **Fit criterion:** A watch with a 10 second interval runs its check on that interval while the model is idle. Intervals whose result does not match do not start a model request. A matching result starts the agent and includes that result.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-2 The check can be any granted tool, including a chain

- **Bin:** explicit constraint
- **Statement:** The check shall be a shell command, an MCP call, or any other tool the agent may use, and it shall be possible to chain tools, including data processing.
- **Origin:** User, 2026-11-07 (quote: "Die Befehle, die dafür genutzt werden können, sollen sowohl MCP-Befehle sein können … als auch Befehle, die auf der Shell ausgeführt werden" and "eigentlich alle Tools sollen möglich sein" and "eine Verkettung von Tools, beispielsweise mit dem Data Processing").
- **Rationale:** Shell and MCP are both tools. A chain lets the check reduce a large result before the comparison.
- **Fit criterion:** One watch can run a shell command. Another can run an MCP tool. Another can run a tool and then data processing on that result. The condition sees the chain's result. A tool the agent is not allowed to use is not a watch step.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-3 The result is compared before the agent is told

- **Bin:** explicit requirement
- **Statement:** A watch shall compare the result with a condition. Two conditions are a result that equals a given value, and a result that changed.
- **Origin:** User, 2026-11-07 (quote: "wenn der einen Rückgabewert X hat. Dann bitte, ja, starte mich" and "wenn er sich ändert, dann sag mir Bescheid" and "es muss natürlich irgendwie eine Form von Rückgabewertprüfung geben").
- **Rationale:** Without a comparison, every interval would wake the model, which is the cost this watch exists to avoid.
- **Fit criterion:** A watch waiting for a value X wakes the agent on every run whose result is X, including when X was already the result last time. A watch waiting for a change wakes the agent when the result differs from the previous result. A result that does not match does not wake the agent. When the last step's answer is a result envelope such as `{"ref":"r2","type":"bool","value":true}`, the condition sees the value (`true`), so a data processing step that returns a boolean is the condition. The wake delivers the last step's value; a step marked `keep: true` delivers that step's value instead, so a check and its payload can come from different steps of the same run, and the payload's result reference is resolved back to its value.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-4 A watch stays until the agent turns it off

- **Bin:** explicit requirement
- **Statement:** A watch shall stay active until the agent that created it deactivates it.
- **Origin:** User, 2026-11-07 (quote: "eine Überwachung sollte so lang aktiv bleiben, bis sie vom agenten wieder deaktiviert wird").
- **Rationale:** A match is a signal, not the end of the watch.
- **Fit criterion:** After a match, the same watch is still active. It ends when that agent deactivates it, and then it no longer runs.

## REQ-WC-8 A watch belongs to one instance

- **Bin:** explicit requirement
- **Statement:** A watch belongs to the agent instance that created it. That instance lists only its own watches. Deleting the instance removes them and stops their file watches and command processes.
- **Origin:** User, 2026-11-07 (quote: "watches agent instanz spezifisch sind, also jede agent instanz sieht nur ihre watches und diese werden automatisch bereinigt wenn man den agent löscht").
- **Rationale:** A deleted instance must not leave a check running, and one instance must not see another instance's watches.
- **Fit criterion:** `list_watches` on an instance returns only the watches stored for that instance. After the instance is deleted, its watch file is gone and a command it started is no longer running. Another instance's watches are unchanged.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-5 A watch can wait for an event instead of an interval

- **Bin:** explicit requirement
- **Statement:** An agent shall be able to set a watch with no interval. A watch on a file or directory shall notify the agent when that path changes. A command-line command shall be able to run the same way, staying open and reporting when it produces a result.
- **Origin:** User, 2026-11-07 (quote: "es sollte auch die Möglichkeit geben, Async Befehle zu bauen" and "eine Überwachung auf ein Verzeichnis oder eine Datei" and "sobald sich was ändert und man kein fixes Intervall festlegen muss" and "dafür könnte man fsnotify fix mit einbauen, aber auch andere Befehle (auf der CLI) sollen funktionieren"). This replaces the earlier decision to leave filesystem notifications out of the first step.
- **Rationale:** Polling a file on a timer spends runs that an event can replace. The same shape should fit a command that waits and then speaks.
- **Fit criterion:** A directory watch has no interval and wakes the agent when the directory changes. A long-running command has no interval and wakes the agent from its output when the condition matches. Both stay until the agent deactivates them.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-6 Watch replaces alarm

- **Bin:** explicit constraint
- **Statement:** The agent shall set, list, and turn off watches, and shall not have separate alarm tools. A watch with a time and no condition shall wake the agent the way an alarm did.
- **Origin:** User, 2026-11-07 (quote: "können wir das nicht vereinfachen und alarm streichen und nur noch watch nutzen? ein set_watch ohne bedingung wäre dann praktisch das gleiche wie bisher alarm und wir sparen uns ein paar kleine manage tools" and "sollten wir es vielleicht create_watch nennen, sonst könnte man auch denken man stellt damit eine Uhrzeit?" and "alarms.json müssen wir nicht weiter supporten. stattdessen gerne eher sowas wie watch/watcher/watchers.json" and "Eine dauerhafte Prüfung alle 10 Sekunden mit Nachrichten hier kann ich nicht zuverlässig ausführen" and "hast Du nicht die Möglichkeit create_watch zu nutzen?").
- **Rationale:** A time wake and a conditional wake are the same job. Two tool sets make the agent choose a name for one job.
- **Fit criterion:** The tools are `create_watch`, `list_watches`, and `cancel_watch`. There is no `set_alarm`, `list_alarms`, `cancel_alarm`, or `set_watch`. A watch with a time and no condition wakes once for a time such as "in 2m" or "at 15:04", and wakes on each interval for "every 30s" until the agent cancels it. The instructions tell the agent that `create_watch` wakes only itself. The list is stored as `watches.json` in the instance directory. An existing `alarms.json` is not read. A workspace thread with a running wake loop is offered the same tools. The check runs while a model reply is still in progress.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-7 (superseded by REQ-WC-9) A workspace chat offers an agent for a watch

- **Bin:** explicit requirement
- **Statement:** A workspace chat shall not set a watch. It shall know that an agent can, tell the user that, and after the user agrees create an agent, start an instance, and hand that instance the requested job.
- **Origin:** User, 2026-11-07 (quote: "ein normaler Chat keine Watch einstellen sollte, sondern dass das eben genau die Funktion eines Agenten ist" and "der Thread weiß, welche zusätzlichen Möglichkeiten ein Agent hat" and "dass er selbst das nicht kann, weil er kein Agent ist und dass er aber einen Agenten erstellen kann" and "wenn der User das möchte, dann sollte er in dem Moment auch einen Agent erstellen, der genau diese Funktion auch direkt umsetzt" and "erstellen und instanziieren können und auch damit starten" and "das sollten wir in das agentische Muster bringen und nicht an den Workspace hängen" and "die instruktionen sind beim anlegen des agenten noch nicht automatisch spezifisch genug" and "ob der thread eigentlich seine eigene id kennt?").
- **Rationale:** A watch that keeps running is what an agent is for. Giving the workspace that loop would make the workspace an agent. A vague job is not a purpose the later approval can match, and the workspace can name the thread only when it knows that thread's id.
- **Fit criterion:** A workspace thread has no `create_watch`. Its instructions say a watch belongs to an agent, this chat cannot set one, and they include this thread's id. After the user agrees, the chat saves a definition whose job names the concrete check and that thread id as the place to message, starts an instance, and queues that job as the instance's first message. The workspace does not run the check. A match is shown in the agent channel as a Watch report, with the result, and not as a message from the user. It does not open a new chapter.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-9 A workspace thread keeps its own watches

- **Bin:** explicit decision
- **Statement:** A workspace thread shall have the same watch tools as an agent instance, shall store its watches in the thread directory, and shall wake on them. This replaces REQ-WC-7: the thread no longer has to hand a watch to an agent.
- **Origin:** User, 2026-11-21 (quote: "normal threads do not have access to alarms and watches, like agents. at one point I thought it would make sense, but now I think otherwise. so normal threads should also have access to those tools.").
- **Rationale:** A thread that runs work needs to be woken for that work, not be told it cannot keep a clock.
- **Fit criterion:** `create_watch`, `list_watches`, and `cancel_watch` are offered in a workspace thread whenever that process runs a wake loop. The watches are stored as `watches.json` in the thread directory and a due wake is queued as that thread's wake. A thread without a wake loop, such as the CLI, is not offered the tools and `create_watch` says so. A chat keeps every watch kind an agent instance keeps: a clock time, an interval, a file or directory source, a long-running command, and a chain of tool steps. The workspace pump arms those processes and watchers for each thread, and the process list sits beside the watches as `watch-pids.json`. A watch command starts in the thread's working directory, and a relative `path` is resolved against it, exactly as `exec` and `read_file` do.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-10 A missed wake is replayed once after a restart

- **Bin:** explicit requirement
- **Statement:** When the process was gone while a watch fell due, it shall queue the wake on the next start and process it, once, instead of waiting for the user to write again.
- **Origin:** User, 2026-11-21 (quote: "after the backend is back the thread does not continue the work. instead the user has to trigger it again. So I think when the backend goes up again, it should queue and process most recent missed alarms.").
- **Rationale:** A backend update kills the process. The work it owed must not depend on the user remembering it.
- **Fit criterion:** A watch that fell due while the process was down is queued at the next start, and a restart after the queue was written does not queue it twice. A one-shot watch is removed only after its wake was handled; a wake that cannot start a run stays queued for a bounded number of retries. A due wake older than a day is dropped instead of replayed. A recurring watch continues on its interval and does not catch up on missed occurrences.
- **Priority:** shall
- **Status:** confirmed

## REQ-WC-11 A watch is active or inactive, and inactive never fires

- **Bin:** explicit requirement
- **Statement:** Every watch shall be either active (it can still fire) or inactive (it cannot), and an inactive watch shall never be armed, queued, or restarted. A watch is inactive when it was switched off, when its file or command process ended, or when it is a one-shot time watch whose moment lies more than the day of the replay window in the past. An inactive watch shall stay in the watch file so it can be switched on again, except for an expired one-shot, which is dropped. One predicate shall decide this for every runner, for the pumps, and for the sidebar. The user shall be able to switch a watch off and on from the Now view, and switching off shall stop its process and drop its queued wakes. Switching on an ended command watch shall let its process start again.
- **Origin:** User, 2026-12-05 (quote: "Aus meiner Sicht gibt es zwei arten von watches: aktive und inaktive. Bei aktive lösen aktuell oder in der zukunft etwas aus und inaktive sind abgelaufen oder abgeschaltet. Ich möchte in der Liste nur aktive sehen." and "wäre es auch super, wenn man in der rechten sidebar die möglichkeit hätte manuell ein watch zu deaktivieren").
- **Rationale:** A watch file collected rows that could never fire again — an ended command watch, an interval nobody cancelled — and the sidebar showed all of them, so the list stopped answering its one question: what will wake this chat. Deactivating by hand is the same decision the agent's `cancel_watch` makes, minus the loss.
- **Fit criterion:** See `docs/watches.md` for the state table and the runner matrix. A disabled time watch past its moment queues no wake while its active neighbour in the same file does. A disabled or ended watch gets no file watcher and no command process, and `agentWatchNeedsProcess` ignores it. Switching a watch off in the Now view removes its row from the active list at once, leaves the entry in `watches.json` with `disabled: true`, kills its command process, and drops its queued wakes; switching it on restores the row and clears an ended command's `exited`, so its process starts on the next pump. `list_watches` marks an inactive watch so the agent sees it too. The rules are unit-tested (`src/watch_state_test.go`).
- **Priority:** shall
- **Status:** confirmed
