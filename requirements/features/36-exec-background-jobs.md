# Feature: Background exec jobs

## REQ-BGX-1 Long exec commands move to the background

- **Statement:** A non-interactive `exec` command that is still running after 30 seconds shall keep running as a background job instead of being killed or blocking the tool call. The tool result shall name the background job id and report output so far. The job's fixed `timeout_seconds` (maximum total runtime) shall still bound how long it may run. The model shall be able to inspect status and output with `job_status` and stop the job with `job_stop`. Non-interactive `timeout_seconds` shall accept up to 3600 seconds, and the default when omitted or zero shall be 120 seconds. Interactive `exec` stays a foreground PTY command.
- **Origin:** User, 2026-12-24 (quote: "Timeout von exec: Aktuell haben wir glaube ich einen default timeout von 120 Sekunden. Ich habe mich gefragt, ob man das nicht irgendwie so regeln kann, dass er nach 30 sekunden oder so automatischeinen job in den hintergrund legt, wenn er bis dahin nciht abgeschlossen ist und das model dann nur darüber informiert, dass der job noch läuft und das model kann sich dann über den status/output informieren.").
- **Rationale:** Killing commands at a hard cap pushed models to refuse long tasks or invent workarounds such as shell backgrounding and sleeps.
- **Fit criterion:** A command still running after 30 seconds returns `background_job=job-1` with its output so far and keeps running. `job_status` returns running output immediately or waits up to 30 seconds and then reports `state=exited`, `state=timed_out`, or `state=error` with exit code and output. `job_stop` kills the process group. Output for jobs started with credential placeholders keeps secrets redacted. A command finishing inside the foreground grace still returns the normal `exit_code=...` result.
- **Priority:** shall
- **Status:** confirmed
